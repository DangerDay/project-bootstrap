package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

var ui = actor("ui")

type healthBody struct {
	OK       bool   `json:"ok"`
	PID      int    `json:"pid"`
	Instance string `json:"instance"`
	Port     int    `json:"port"`
	Version  string `json:"version"`
	Tabs     int64  `json:"tabs"`
}

// health is GET /api/health; ?stream=<id> is also a page's answer to that stream's server.ping.
func (s *server) health(w http.ResponseWriter, r *http.Request) error {
	if id := r.URL.Query().Get("stream"); id != "" {
		s.beatStream(id)
	}
	s.writeJSON(w, http.StatusOK, healthBody{OK: true, PID: s.pid, Instance: s.instance, Port: s.port, Version: s.version,
		Tabs: s.liveTabs()})
	return nil
}

// serverView is the board view's "server" object (contract section 5.3), with additions the
// page uses: leftover_paths (the first 20 leftovers), commit_url (origin's commit link with a
// {sha} placeholder, omitted when origin is not GitHub, GitLab, or Bitbucket), git (what the
// git poller last saw per In flight card, and for a Review card what its landing brought in,
// keyed by id), and orchestrator_seen (the last event
// seq the orchestrator's watch read, 0 when unknown).
type serverView struct {
	Tabs             int64              `json:"tabs"`
	StatusPhase      string             `json:"status_phase"`
	Leftovers        int                `json:"leftovers"`
	LeftoverPaths    []string           `json:"leftover_paths"`
	Cost             any                `json:"cost"`
	CommitURL        string             `json:"commit_url,omitempty"`
	Git              map[string]gitView `json:"git"`
	OrchestratorSeen int64              `json:"orchestrator_seen"`
}

func (s *server) board(w http.ResponseWriter, r *http.Request) error {
	sn, err := s.st.Snapshot()
	if err != nil {
		return err
	}
	bv := sn.BoardView()
	s.trackMu.Lock()
	sv := serverView{Tabs: s.liveTabs(), StatusPhase: statusPhase(s.st.Root()), Leftovers: len(s.leftovers.paths),
		LeftoverPaths: shownPaths(s.leftovers.paths), CommitURL: s.commitURL, Git: map[string]gitView{}}
	if lease := sn.Lease; lease.Connected && lease.Session == s.seen.session {
		sv.OrchestratorSeen = s.seen.seq
	}
	for id, g := range s.gitState {
		if g.emitted != nil {
			sv.Git[strconv.Itoa(id)] = *g.emitted
		}
	}
	s.trackMu.Unlock()
	// Review cards keep the summary their landing recorded (live.json), through restarts.
	for _, id := range sn.Board.Lanes.Review {
		if lc := sn.Live.Cards[strconv.Itoa(id)]; lc != nil && lc.Git != nil {
			sv.Git[strconv.Itoa(id)] = gitView{Branch: lc.Git.Branch, Ahead: lc.Git.Ahead, FilesChanged: lc.Git.FilesChanged, Merged: true}
		}
	}
	bv.Server = sv
	s.writeJSON(w, http.StatusOK, bv)
	return nil
}

func (s *server) getCard(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	v, err := s.st.Get(id)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, v)
	return nil
}

type newCardBody struct {
	Title       *string            `json:"title"`
	Why         string             `json:"why"`
	Goal        string             `json:"goal"`
	DoneWhen    []string           `json:"done_when"`
	Constraints []store.Constraint `json:"constraints"`
	Scope       []string           `json:"scope"`
	StartHere   []string           `json:"start_here"`
	WaitsOn     []int              `json:"waits_on"`
	Draft       *bool              `json:"draft"`
	Position    string             `json:"position"`
	Chat        string             `json:"chat"`
}

func (s *server) createCard(w http.ResponseWriter, r *http.Request) error {
	var in newCardBody
	if err := decode(r, &in); err != nil {
		return err
	}
	title := "New card"
	if in.Title != nil && store.OneLine(*in.Title) != "" {
		title = *in.Title
	}
	if in.Position != "" && in.Position != "top" && in.Position != "bottom" {
		return badRequest("position is top or bottom, got %q", in.Position)
	}
	draft := in.Draft == nil || *in.Draft
	v, err := s.st.Add(ui, store.NewTask{Title: title, Why: in.Why, Goal: in.Goal, DoneWhen: in.DoneWhen,
		Constraints: in.Constraints, Scope: in.Scope, StartHere: in.StartHere, WaitsOn: in.WaitsOn, Draft: draft,
		Top: in.Position == "top"})
	if err != nil {
		return err
	}
	if text := strings.TrimSpace(in.Chat); text != "" {
		if _, err := s.postMessage(v.Card.ID, text, ""); err != nil {
			s.log.Warn("first chat turn did not start", "card", v.Card.ID, "err", err)
		}
	}
	s.writeJSON(w, http.StatusCreated, v)
	return nil
}

// nullable are the edit keys an empty string clears; JSON null means the same for them.
var nullable = map[string]bool{"ask": true, "branch": true, "recommendation": true}

// parsePatch decodes one side of an edit body. Absent or null means no patch.
func parsePatch(raw json.RawMessage, side string) (*store.Patch, error) {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return nil, badRequest("%s must be an object", side)
	}
	for k, v := range keys {
		if string(bytes.TrimSpace(v)) != "null" {
			continue
		}
		if !nullable[k] {
			return nil, badRequest("%s.%s cannot be null", side, k)
		}
		keys[k] = json.RawMessage(`""`)
	}
	norm, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	var p store.Patch
	if err := decodeBytes(norm, &p); err != nil {
		return nil, badRequest("%s: %v", side, err)
	}
	return &p, nil
}

func (s *server) editCard(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	var in struct {
		Set  json.RawMessage `json:"set"`
		Base json.RawMessage `json:"base"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	set, err := parsePatch(in.Set, "set")
	if err != nil {
		return err
	}
	base, err := parsePatch(in.Base, "base")
	if err != nil {
		return err
	}
	if set == nil || len(set.Fields()) == 0 {
		return badRequest("set must hold at least one field")
	}
	if base == nil {
		return badRequest("missing base: send the values the edit was based on")
	}
	v, err := s.st.Edit(ui, id, *set, base, "edit")
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *server) deleteCard(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	if err := s.st.Delete(ui, id); err != nil {
		return err
	}
	s.cancelTurn(id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) markReady(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	v, err := s.st.MarkReady(ui, id)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, v)
	return nil
}

type moveResult struct {
	Lane  store.Lane `json:"lane"`
	Order []int      `json:"order"`
}

func (s *server) moveCard(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	var in struct {
		Before *int `json:"before"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	before := 0
	if in.Before != nil {
		if *in.Before <= 0 {
			return badRequest("before is a card id or null, got %d", *in.Before)
		}
		before = *in.Before
	}
	order, err := s.st.Reorder(ui, id, before)
	if err != nil {
		return err
	}
	res := moveResult{Order: order}
	if v, err := s.st.Get(id); err == nil {
		res.Lane = v.Lane
	}
	s.writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *server) stopCard(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	var in struct {
		Then string `json:"then"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	v, err := s.st.RequestStop(ui, id, in.Then)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *server) reopenCard(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	v, err := s.st.Reopen(ui, id)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusCreated, v)
	return nil
}

// reviewedCard moves a card from Review to the top of Done.
func (s *server) reviewedCard(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	v, err := s.st.Reviewed(ui, id)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, v)
	return nil
}

// reviewedAll moves every card in Review to Done and answers with their ids.
func (s *server) reviewedAll(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	ids, err := s.st.ReviewedAll(ui)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, struct {
		Reviewed []int `json:"reviewed"`
	}{ids})
	return nil
}

// sendBackCard returns a card in Review for more work: a new task at the top of Ready (a draft
// unless ready), with the note as its why. It answers with the new card.
func (s *server) sendBackCard(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	var in struct {
		Note  string `json:"note"`
		Ready bool   `json:"ready"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	v, err := s.st.SendBack(ui, id, in.Note, in.Ready)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *server) answerCard(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	var in struct {
		Option string `json:"option"`
		Note   string `json:"note"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Option) == "" {
		return badRequest("option is required")
	}
	v, err := s.st.Answer(ui, id, in.Option, in.Note)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, v)
	return nil
}

// replyCard answers a task waiting on the user: an option, a one-line note, or both. The task goes
// to the top of Ready with the reply, and the orchestrator hears it as it hears a decision answer.
func (s *server) replyCard(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	var in struct {
		Option *string `json:"option"`
		Note   *string `json:"note"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	option, note := "", ""
	if in.Option != nil {
		option = *in.Option
	}
	if in.Note != nil {
		note = *in.Note
	}
	if strings.ContainsAny(note, "\r\n") {
		return badRequest("note is one line")
	}
	if strings.TrimSpace(option) == "" && store.OneLine(note) == "" {
		return badRequest("send option, note, or both")
	}
	v, err := s.st.Reply(ui, id, option, note)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusOK, v)
	return nil
}

type settingsBody struct {
	Settings *store.Settings `json:"settings"`
	Cats     *[]store.Cat    `json:"cats"`
}

func (s *server) patchSettings(w http.ResponseWriter, r *http.Request) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}")
	}
	var in settingsBody
	if err := decodeBytes(data, &in); err != nil {
		return err
	}
	if in.Settings == nil && in.Cats == nil {
		return badRequest("send settings, cats, or both")
	}
	// settings.review came with schema 3. A settings object without it (a page from before) keeps
	// the board's value rather than turning Review off.
	if in.Settings != nil {
		var raw struct {
			Settings map[string]json.RawMessage `json:"settings"`
		}
		if json.Unmarshal(data, &raw) == nil {
			if _, has := raw.Settings["review"]; !has {
				sn, err := s.st.Snapshot()
				if err != nil {
					return err
				}
				in.Settings.Review = sn.Board.Settings.Review
			}
		}
	}
	if err := s.st.UpdateSettings(ui, in.Settings, in.Cats); err != nil {
		return err
	}
	sn, err := s.st.Snapshot()
	if err != nil {
		return err
	}
	cats := append([]store.Cat{}, sn.Board.Cats...)
	s.writeJSON(w, http.StatusOK, settingsBody{Settings: &sn.Board.Settings, Cats: &cats})
	return nil
}

func (s *server) shutdown(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}); err != nil {
		return err
	}
	s.writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
	s.requestStop("shutdown request")
	return nil
}
