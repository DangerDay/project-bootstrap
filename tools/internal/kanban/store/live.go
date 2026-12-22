package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Phases a working agent reports.
const (
	PhaseWorking   = "working"
	PhaseVerifying = "verifying"
	PhaseLanding   = "landing"
)

const liveSchema = 1

// Live is runtime/live.json: what the page and list show about running work. Never committed.
type Live struct {
	Schema     int                   `json:"schema"`
	Cards      map[string]*LiveCard  `json:"cards"`
	Agents     map[string]*LiveAgent `json:"agents"`
	LastVerify *LastVerify           `json:"last_verify"`
	// Orchestrator is what the orchestrator's session last did, from its main-session hooks.
	Orchestrator *OrchestratorActivity `json:"orchestrator,omitempty"`
}

// OrchestratorActivity is the lease holder's session as its hooks see it (CONTRACT.md section 8):
// working after a prompt or a tool call, idle when its turn ends. Offline is not stored; readers
// derive it from the lease.
type OrchestratorActivity struct {
	State      string `json:"state"`
	Client     string `json:"client"`
	Session    string `json:"session"`
	LastTool   string `json:"last_tool"`
	LastTarget string `json:"last_target"`
	LastAt     string `json:"last_at"`
	Since      string `json:"since"`
}

// LiveCard is one card's live state, keyed by its decimal id.
type LiveCard struct {
	Phase        string       `json:"phase"`
	Note         string       `json:"note"`
	NoteAt       string       `json:"note_at"`
	Verify       *Verify      `json:"verify"`
	LastActivity string       `json:"last_activity"`
	Stop         *StopRequest `json:"stop"`
	SuggestReady bool         `json:"suggest_ready"`
	// Git is what the landing brought into main, kept while the card sits in Review.
	Git *GitSummary `json:"git,omitempty"`
}

// GitSummary is what a landing brought into main (CONTRACT.md section 4.2): the commits main lacked
// and the files they changed, between main's tip before the merge and the landed tip. It sits on
// a Review card's live entry, so it lasts through server restarts, and goes when the card leaves.
type GitSummary struct {
	Branch       string `json:"branch"`
	Ahead        int    `json:"ahead"`
	FilesChanged int    `json:"files_changed"`
	// Base and Tip are main's tip before the merge and the landed tip, so the page can list and
	// show what landed (base...tip). Empty for a landing recorded before they were kept.
	Base string `json:"base,omitempty"`
	Tip  string `json:"tip,omitempty"`
}

// Verify is a check result an agent reported with note --verify.
type Verify struct {
	Status string `json:"status"`
	Text   string `json:"text"`
	At     string `json:"at"`
}

// LastVerify is the board's most recent verify result, for the header.
type LastVerify struct {
	Card   int    `json:"card"`
	Status string `json:"status"`
	Text   string `json:"text"`
	At     string `json:"at"`
}

// StopRequest is the user's stop on an In flight card: what the orchestrator should do after
// stopping the agent.
type StopRequest struct {
	Then      string `json:"then"`
	Requested string `json:"requested"`
}

// LiveAgent is one agent a hook reported, keyed "<client>:<agent_id>". Card is 0 when it could
// not be mapped to a card.
type LiveAgent struct {
	Client    string  `json:"client"`
	AgentID   string  `json:"agent_id"`
	Session   string  `json:"session"`
	Label     string  `json:"label"`
	AgentType string  `json:"agent_type"`
	Model     string  `json:"model"`
	Card      int     `json:"card"`
	Started   string  `json:"started"`
	LastSeen  string  `json:"last_seen"`
	Stopped   *string `json:"stopped"`
	// LastTool and LastTarget are what the agent last did (post-tool-use, at most every 10 s): the
	// tool's name and a short target, a file relative to its repository or worktree, or a
	// command's first word and first argument. Never a secret, never a path outside the project.
	LastTool   string `json:"last_tool"`
	LastTarget string `json:"last_target"`
	// Tokens is what the agent's transcript says it used, read at subagent-stop.
	Tokens int64 `json:"tokens"`
	// Said is the agent's latest message, one line of at most 240 runes, and SaidAt when it
	// wrote it. RunTokens is what its transcript says it used so far, read while it runs: display
	// only, never added to the card's cost. All three come from Tally's incremental reads.
	Said      string           `json:"said"`
	SaidAt    string           `json:"said_at"`
	RunTokens int64            `json:"run_tokens"`
	Tally     *TranscriptTally `json:"tally,omitempty"`
}

// TranscriptTally is how far the hooks have read an agent's transcript (CONTRACT.md section 8,
// agent words and running tokens): the file, the offset of the next unread line, and the token
// sum so far. Claude writes one message over several lines with the same id and a growing output
// count, so the message still being read is kept apart (LastID, LastIn, LastOut) until the next
// id folds it into Sum. For Codex, Sum is the last cumulative total.
type TranscriptTally struct {
	Path    string `json:"path"`
	Off     int64  `json:"off"`
	Sum     int64  `json:"sum"`
	LastID  string `json:"last_id"`
	LastIn  int64  `json:"last_in"`
	LastOut int64  `json:"last_out"`
}

// Total is the tokens counted so far.
func (t *TranscriptTally) Total() int64 {
	if t == nil {
		return 0
	}
	return t.Sum + t.LastIn + t.LastOut
}

func newLive() *Live {
	return &Live{Schema: liveSchema, Cards: map[string]*LiveCard{}, Agents: map[string]*LiveAgent{}}
}

// Card is id's live entry, created if missing.
func (l *Live) Card(id int) *LiveCard {
	lc := l.Cards[idKey(id)]
	if lc == nil {
		lc = &LiveCard{}
		l.Cards[idKey(id)] = lc
	}
	return lc
}

// readLive reads live.json; a missing, broken, or unknown-schema file is a fresh one.
func (s *Store) readLive() *Live {
	l := newLive()
	data, err := readFile(s.path("runtime", "live.json"))
	if err != nil {
		return l
	}
	var got Live
	if json.Unmarshal(data, &got) != nil || got.Schema != liveSchema {
		return l
	}
	if got.Cards != nil {
		l.Cards = got.Cards
	}
	if got.Agents != nil {
		l.Agents = got.Agents
	}
	for k, v := range l.Cards {
		if v == nil {
			delete(l.Cards, k)
		}
	}
	for k, v := range l.Agents {
		if v == nil {
			delete(l.Agents, k)
		}
	}
	l.LastVerify = got.LastVerify
	l.Orchestrator = got.Orchestrator
	return l
}

// PeekLive reads live.json without the lock: a consistent file, maybe a moment old. Hooks use it
// to decide whether they need the lock at all.
func (s *Store) PeekLive() *Live { return s.readLive() }

func (t *tx) loadLive() *Live {
	if t.live == nil {
		t.live = t.s.readLive()
	}
	return t.live
}

func (t *tx) liveCard(id int) *LiveCard {
	t.liveDirty = true
	return t.loadLive().Card(id)
}

// clearLive drops a card's live entry, as when it leaves In flight.
func (t *tx) clearLive(id int) {
	l := t.loadLive()
	if _, ok := l.Cards[idKey(id)]; ok {
		delete(l.Cards, idKey(id))
		t.liveDirty = true
	}
}

// cleanLive keeps live entries only for In flight cards, Review cards (their verify and git
// summary), and Ready drafts the card agent suggested marking ready, and forgets agents stopped
// over a day ago.
func (t *tx) cleanLive() {
	l := t.live
	for key, lc := range l.Cards {
		var id int
		fmt.Sscan(key, &id)
		lane, _, ok := t.board.Lanes.Find(id)
		keep := ok && (lane == InFlight || lane == Review || (lane == Ready && lc.SuggestReady))
		if !keep {
			delete(l.Cards, key)
			t.liveDirty = true
		}
	}
	for key, a := range l.Agents {
		if a.Stopped == nil {
			continue
		}
		if at, ok := parseStamp(*a.Stopped); ok && t.now.Sub(at) > 24*time.Hour {
			delete(l.Agents, key)
			t.liveDirty = true
		}
	}
}

// Note records a working agent's one-line progress on any listed card; it doubles as a
// heartbeat. With verify "pass" or "fail" it is a verify result instead.
func (s *Store) Note(a Actor, id int, text, verify string) error {
	text = OneLine(text)
	if text == "" {
		return errorf(CodeBadRequest, "a note needs text")
	}
	if len([]rune(text)) > maxText {
		text = string([]rune(text)[:maxText])
	}
	if verify != "" && verify != "pass" && verify != "fail" {
		return errorf(CodeBadRequest, "--verify is pass or fail, got %q", verify)
	}
	_, err := s.update(a, func(t *tx) error {
		if _, _, err := t.mustCard(id); err != nil {
			return err
		}
		lc := t.liveCard(id)
		at := stampMs(t.now)
		lc.LastActivity = at
		if verify != "" {
			lc.Verify = &Verify{Status: verify, Text: text, At: at}
			t.live.LastVerify = &LastVerify{Card: id, Status: verify, Text: text, At: at}
			t.emit("verify.result", id, map[string]any{"status": verify, "text": text}, true)
			return nil
		}
		lc.Note, lc.NoteAt = text, at
		t.emit("agent.note", id, map[string]any{"text": text}, true)
		return nil
	})
	return err
}

// Phase records a working agent's phase: working, verifying, or landing.
func (s *Store) Phase(a Actor, id int, phase string) error {
	phase = strings.ToLower(strings.TrimSpace(phase))
	if phase != PhaseWorking && phase != PhaseVerifying && phase != PhaseLanding {
		return errorf(CodeBadRequest, "phase is working, verifying, or landing, got %q", phase)
	}
	_, err := s.update(a, func(t *tx) error {
		if _, _, err := t.mustCard(id); err != nil {
			return err
		}
		lc := t.liveCard(id)
		lc.Phase = phase
		lc.LastActivity = stampMs(t.now)
		t.emit("agent.phase", id, map[string]any{"phase": phase}, true)
		return nil
	})
	return err
}

// Touch records activity on a card at a given time (a git change the server saw) without an
// event; the caller emits its own.
func (s *Store) Touch(a Actor, id int, at time.Time) error {
	_, err := s.update(a, func(t *tx) error {
		if _, _, err := t.mustCard(id); err != nil {
			return err
		}
		lc := t.liveCard(id)
		if prev, ok := parseStamp(lc.LastActivity); !ok || at.After(prev) {
			lc.LastActivity = stampMs(at)
		}
		return nil
	})
	return err
}

// SuggestReady sets or clears the card agent's suggestion to mark a Ready draft ready. Only the
// user's click (MarkReady) does the transition.
func (s *Store) SuggestReady(a Actor, id int, on bool) error {
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if on && (lane != Ready || !c.HasBadge(BadgeDraft)) {
			return errorf(CodeInvalid, "k%d is not a draft in ready", id)
		}
		lc := t.liveCard(id)
		if lc.SuggestReady == on {
			return nil
		}
		lc.SuggestReady = on
		t.emit("card.updated", id, map[string]any{"fields": []string{"suggest_ready"}, "cause": "suggest"}, true)
		return nil
	})
	return err
}

// RequestStop is the page's stop button on an In flight card; then is requeue or drop. The card
// shows stopping until the orchestrator requeues or drops it.
func (s *Store) RequestStop(a Actor, id int, then string) (*View, error) {
	if then != "requeue" && then != "drop" {
		return nil, errorf(CodeBadRequest, "then is requeue or drop, got %q", then)
	}
	var v *View
	_, err := s.update(a, func(t *tx) error {
		_, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if lane != InFlight {
			return errorf(CodeInvalid, "k%d is in %s; only in_flight cards can be stopped", id, lane)
		}
		lc := t.liveCard(id)
		lc.Stop = &StopRequest{Then: then, Requested: stampMs(t.now)}
		t.emit("stop.requested", id, map[string]any{"then": then}, true)
		v = t.view(id)
		return nil
	})
	return v, err
}

// EmitFunc appends an event to the running transaction. Card views are attached for the event
// types whose contract data carries one.
type EmitFunc func(typ string, card int, data map[string]any)

// UpdateLive runs fn on live.json under the lock and writes it back. Hook ingestion uses it to
// map agents and record activity; events fn emits are appended in the same transaction.
func (s *Store) UpdateLive(a Actor, fn func(l *Live, emit EmitFunc) error) error {
	_, err := s.update(a, func(t *tx) error {
		l := t.loadLive()
		t.liveDirty = true
		return fn(l, func(typ string, card int, data map[string]any) {
			t.emit(typ, card, data, viewTypes[typ])
		})
	})
	return err
}

// viewTypes are the event types whose data carries the card view (CONTRACT.md section 6.2).
var viewTypes = map[string]bool{
	"card.created": true, "card.updated": true, "card.moved": true,
	"agent.started": true, "agent.stopped": true, "agent.note": true, "agent.phase": true,
	"agent.stale": true, "verify.result": true, "stop.requested": true, "git.activity": true,
	"cost.updated": true,
}

// runtimeName checks that name stays inside runtime/.
func runtimeName(name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if name == "" || filepath.IsAbs(clean) || clean == "." || strings.HasPrefix(clean, "..") {
		return "", errorf(CodeBadRequest, "runtime file name %q must stay inside runtime/", name)
	}
	return clean, nil
}

// RuntimePath is the path of a file under runtime/, for packages that own a runtime file the
// store does not interpret.
func (s *Store) RuntimePath(name string) (string, error) {
	clean, err := runtimeName(name)
	if err != nil {
		return "", err
	}
	return s.path("runtime", clean), nil
}

func (s *Store) writeRuntimeJSON(name string, v any) error {
	p, err := s.RuntimePath(name)
	if err != nil {
		return err
	}
	data, err := encodeCanonical(v)
	if err != nil {
		return err
	}
	return writeFileAtomic(p, data, 0o600)
}

// ReadRuntime decodes runtime/<name> into v. A missing file returns an error matching
// fs.ErrNotExist.
func (s *Store) ReadRuntime(name string, v any) error {
	p, err := s.RuntimePath(name)
	if err != nil {
		return err
	}
	data, err := readFile(p)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// WriteRuntime replaces runtime/<name> with v as indented JSON, atomically, mode 0600.
func (s *Store) WriteRuntime(name string, v any) error { return s.writeRuntimeJSON(name, v) }

// RemoveRuntime deletes runtime/<name>; a missing file is fine.
func (s *Store) RemoveRuntime(name string) error {
	p, err := s.RuntimePath(name)
	if err != nil {
		return err
	}
	return removeFile(p)
}

// AppendRuntime appends one line to runtime/<name> (a newline is added) and, when the file
// passes maxBytes, rewrites it under the lock keeping the newest half. For logs and feeds such
// as chat transcripts, hook-errors.log, and activity/NNNN.jsonl.
func (s *Store) AppendRuntime(name string, line []byte, maxBytes int64) error {
	p, err := s.RuntimePath(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(append([]byte{}, line...), '\n'))
	info, serr := f.Stat()
	f.Close()
	if werr != nil {
		return werr
	}
	if serr != nil || maxBytes <= 0 || info.Size() <= maxBytes {
		return nil
	}
	release, ok, err := tryLockFile(s.path("runtime", "board.lock"), time.Second)
	if err != nil || !ok {
		return err
	}
	defer release()
	data, err := readFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return writeFileAtomic(p, keepTail(data, maxBytes/2), 0o600)
}

// keepTail is the newest whole lines of data that fit in limit bytes.
func keepTail(data []byte, limit int64) []byte {
	if int64(len(data)) <= limit {
		return data
	}
	cut := data[int64(len(data))-limit:]
	if i := bytes.IndexByte(cut, '\n'); i >= 0 {
		cut = cut[i+1:]
	}
	return cut
}
