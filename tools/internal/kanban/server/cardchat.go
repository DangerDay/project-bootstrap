package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/chat"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

const (
	maxChatText       = 20000   // characters in one user message
	transcriptCap     = 1 << 20 // bytes kept per card transcript
	eventTextCap      = 4000    // characters of a message carried in a chat.message event
	chatMessagesShown = 500     // newest transcript lines GET chat returns
	chatSessionSchema = 1
)

// chatMessage is one transcript line, runtime/chat/NNNN.jsonl (contract section 1.4).
type chatMessage struct {
	ID    string        `json:"id"`
	At    string        `json:"at"`
	To    string        `json:"to"`
	Role  string        `json:"role"`
	Text  string        `json:"text"`
	Patch *patchOutcome `json:"patch"`
	// Model on a card agent reply (or failure) is the model that answered; on a user line it is
	// the turn's requested override as sent, such as "orchestrator". Cost is a reply's turn cost.
	Model string      `json:"model,omitempty"`
	Cost  *store.Cost `json:"cost,omitempty"`
	// SendBack is a review reply's suggested send-back note (contract section 10, review mode).
	SendBack string `json:"send_back,omitempty"`
}

type patchOutcome struct {
	Applied  []string          `json:"applied"`
	Rejected []store.Rejection `json:"rejected"`
}

// chatSession is runtime/chat/NNNN.json.
type chatSession struct {
	Schema    int        `json:"schema"`
	Card      int        `json:"card"`
	Client    string     `json:"client"`
	Model     string     `json:"model"`
	SessionID string     `json:"session_id"`
	Created   string     `json:"created"`
	Updated   string     `json:"updated"`
	Turns     int        `json:"turns"`
	Cost      store.Cost `json:"cost"`
	// Reported is the client's own running report for SessionID after the last turn. Both clients
	// report a resumed session's totals, so the next turn's cost is the difference.
	Reported *chat.Totals `json:"reported,omitempty"`
	// Mode is the session's card agent mode: "" shapes the card, "review" reviews what landed. A
	// turn in another mode starts a new session.
	Mode string `json:"mode,omitempty"`
}

// cardChat is the server's in-memory state for one card's chat. It is lost on restart, which
// only resets the state to idle.
type cardChat struct {
	loaded  bool
	next    int // next message number
	running bool
	cancel  context.CancelFunc
	state   string // idle, running, error
	errText string
}

func chatFile(id int) string { return "chat/" + store.CardFileName(id) }

func transcriptFile(id int) string {
	return "chat/" + strings.TrimSuffix(store.CardFileName(id), ".json") + ".jsonl"
}

// readTranscript is the card's transcript lines, oldest first. Unreadable lines are skipped.
func (s *server) readTranscript(id int) ([]json.RawMessage, error) {
	p, err := s.st.RuntimePath(transcriptFile(id))
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []json.RawMessage
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || !json.Valid(line) {
			continue
		}
		out = append(out, json.RawMessage(append([]byte{}, line...)))
	}
	return out, nil
}

// chatState is id's chat entry, loading the next message number from the transcript the first
// time. Callers hold chatMu.
func (s *server) chatState(id int) *cardChat {
	cc := s.chats[id]
	if cc == nil {
		cc = &cardChat{state: "idle"}
		s.chats[id] = cc
	}
	if !cc.loaded {
		cc.loaded = true
		cc.next = 1
		lines, _ := s.readTranscript(id)
		for _, l := range lines {
			var m struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(l, &m) == nil && strings.HasPrefix(m.ID, "m") {
				if n, err := strconv.Atoi(m.ID[1:]); err == nil && n >= cc.next {
					cc.next = n + 1
				}
			}
		}
	}
	return cc
}

func (s *server) readSession(id int) *chatSession {
	var cs chatSession
	if err := s.st.ReadRuntime(chatFile(id), &cs); err != nil || cs.Schema != chatSessionSchema || cs.Card != id {
		return nil
	}
	return &cs
}

type chatView struct {
	Session  *chatSessionView  `json:"session"`
	State    string            `json:"state"`
	Error    string            `json:"error,omitempty"`
	Messages []json.RawMessage `json:"messages"`
}

type chatSessionView struct {
	Client string `json:"client"`
	Model  string `json:"model"`
}

func (s *server) getChat(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	if _, err := s.st.Get(id); err != nil {
		return err
	}
	out := chatView{State: "idle", Messages: []json.RawMessage{}}
	if cs := s.readSession(id); cs != nil {
		out.Session = &chatSessionView{Client: cs.Client, Model: cs.Model}
	}
	s.chatMu.Lock()
	if cc := s.chats[id]; cc != nil {
		out.State, out.Error = cc.state, cc.errText
	}
	s.chatMu.Unlock()
	lines, err := s.readTranscript(id)
	if err != nil {
		return err
	}
	if len(lines) > chatMessagesShown {
		lines = lines[len(lines)-chatMessagesShown:]
	}
	out.Messages = append(out.Messages, lines...)
	s.writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *server) postChat(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	var in struct {
		Text  string `json:"text"`
		Model string `json:"model"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return badRequest("text is required")
	}
	if utf8.RuneCountInString(text) > maxChatText {
		return badRequest("a message is at most %d characters", maxChatText)
	}
	if in.Model != "" && (!safeModel.MatchString(in.Model) || len(in.Model) > 200) {
		return badRequest("model is fast, orchestrator, or a model name, got %q", in.Model)
	}
	msgID, err := s.postMessage(id, text, in.Model)
	if err != nil {
		return err
	}
	s.writeJSON(w, http.StatusAccepted, map[string]string{"id": msgID})
	return nil
}

// postMessage records the user's message. On an In flight card it is a message to the
// orchestrator, which watch picks up from the chat.message event. Anywhere else it starts a card
// agent turn, one per card at a time. model, when set, overrides settings.card_agent.model for
// this turn only ("orchestrator" is the page's think-harder button).
func (s *server) postMessage(id int, text, model string) (string, error) {
	v, err := s.st.Get(id)
	if err != nil {
		return "", err
	}
	s.chatMu.Lock()
	cc := s.chatState(id)
	if v.Lane == store.InFlight {
		msgID := "m" + strconv.Itoa(cc.next)
		cc.next++
		s.chatMu.Unlock()
		err := s.record(id, ui, chatMessage{ID: msgID, To: "orchestrator", Role: "user", Text: text})
		return msgID, err
	}
	if cc.running {
		s.chatMu.Unlock()
		return "", &httpError{http.StatusConflict, "busy", fmt.Sprintf("k%d: the card agent is still replying", id)}
	}
	select {
	case <-s.quit:
		s.chatMu.Unlock()
		return "", &httpError{http.StatusServiceUnavailable, store.CodeInternal, "the server is stopping"}
	default:
	}
	msgID := "m" + strconv.Itoa(cc.next)
	replyID := "m" + strconv.Itoa(cc.next+1)
	cc.next += 2
	ctx, cancel := context.WithCancel(s.ctx)
	cc.running, cc.cancel, cc.state, cc.errText = true, cancel, "running", ""
	s.turns.Add(1)
	s.chatMu.Unlock()

	// The user line keeps the requested override as sent ("orchestrator" marks a think-harder ask).
	if err := s.record(id, ui, chatMessage{ID: msgID, To: "card-agent", Role: "user", Text: text, Model: model}); err != nil {
		s.log.Warn("transcript", "card", id, "err", err)
	}
	s.hub.send("chat.state", map[string]any{"card": id, "state": "running"})
	mode := chat.ModeShape
	if v.Lane == store.Review {
		mode = chat.ModeReview
	}
	go s.turn(ctx, id, text, replyID, v.Card, model, mode)
	return msgID, nil
}

// record appends a transcript line and logs it as a chat.message event.
func (s *server) record(id int, by store.Actor, m chatMessage) error {
	m.At = stampMs(s.now())
	line, err := store.MarshalCompact(m)
	if err != nil {
		return err
	}
	if err := s.st.AppendRuntime(transcriptFile(id), line, transcriptCap); err != nil {
		return err
	}
	ev := m
	if utf8.RuneCountInString(ev.Text) > eventTextCap {
		ev.Text = string([]rune(ev.Text)[:eventTextCap])
	}
	_, err = s.st.Emit(by, "chat.message", id, map[string]any{"message": ev})
	return err
}

// cancelTurn stops id's running card agent turn, as when the card is deleted.
func (s *server) cancelTurn(id int) {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if cc := s.chats[id]; cc != nil && cc.cancel != nil {
		cc.cancel()
	}
}

// turn runs one card agent turn (contract section 10) and records its outcome.
func (s *server) turn(ctx context.Context, id int, text, replyID string, base *store.Card, override, mode string) {
	state, errText := "idle", ""
	defer func() {
		s.chatMu.Lock()
		if cc := s.chats[id]; cc != nil {
			cc.running, cc.cancel, cc.state, cc.errText = false, nil, state, errText
		}
		s.chatMu.Unlock()
		msg := map[string]any{"card": id, "state": state}
		if errText != "" {
			msg["error"] = errText
		}
		s.hub.send("chat.state", msg)
		s.turns.Done()
	}()

	client, model := s.cardAgent(override)
	sess := s.readSession(id)
	sessionID := ""
	var prior chat.Totals
	// A session belongs to one mode: reviewing what landed starts fresh, with its own prompt.
	if sess != nil && sess.Client == string(client) && sess.Mode == mode {
		sessionID = sess.SessionID
		if sess.Reported != nil {
			prior = *sess.Reported
		}
	}
	cctx := s.chatContext(id, base)
	if mode == chat.ModeReview {
		cctx.Review = s.reviewContext(ctx, id)
	}
	req := chat.Request{CardID: id, Message: text, Context: cctx, Client: client,
		Model: model, Root: s.st.Root(), SessionID: sessionID, Prior: prior, Mode: mode}
	onDelta := func(chunk string) {
		s.hub.send("chat.delta", map[string]any{"card": id, "id": replyID, "text": chunk})
	}
	res, err := s.runner.Run(ctx, req, onDelta)
	if errors.Is(err, chat.ErrSessionLost) && req.SessionID != "" && ctx.Err() == nil {
		s.addCost(id, res)
		req.SessionID, req.Prior = "", chat.Totals{}
		res, err = s.runner.Run(ctx, req, onDelta)
	}
	s.addCost(id, res)
	if err == nil && res == nil {
		err = errors.New("the card agent returned no result")
	}
	if ctx.Err() != nil {
		// Deleted or shutting down: the card or the server is going away, so record nothing.
		return
	}
	if res != nil && res.SessionID != "" {
		s.saveSession(id, sess, client, model, override != "", mode, res, err == nil)
	}
	used, cost := model, turnCost(res)
	if res != nil && res.Model != "" {
		used = res.Model
	}
	if err != nil {
		state, errText = "error", chatErrorText(client, err)
		s.record(id, actor("server"), chatMessage{ID: replyID, To: "card-agent", Role: "system",
			Text: "card agent failed: " + errText, Model: used, Cost: cost})
		return
	}
	var outcome *patchOutcome
	sendBack := ""
	if mode == chat.ModeReview {
		// Review never changes the card; its reply may carry a send-back note for the page to offer.
		sendBack = res.SendBack
	} else {
		outcome = s.applyPatch(id, res.Patch, base)
	}
	if err := s.record(id, actor("card-agent"), chatMessage{ID: replyID, To: "card-agent", Role: "assistant",
		Text: res.Text, Patch: outcome, Model: used, Cost: cost, SendBack: sendBack}); err != nil {
		s.log.Warn("transcript", "card", id, "err", err)
	}
}

func chatErrorText(client chat.Client, err error) string {
	if errors.Is(err, chat.ErrClientMissing) {
		return fmt.Sprintf("%s is not installed or not on PATH; pick another client in settings", client)
	}
	msg := strings.TrimSpace(err.Error())
	if utf8.RuneCountInString(msg) > 400 {
		msg = string([]rune(msg)[:400])
	}
	return msg
}

// turnCost is a turn's cost for its transcript line, nil when it reported none.
func turnCost(res *chat.Result) *store.Cost {
	if res == nil || (res.Tokens <= 0 && res.USD == nil) {
		return nil
	}
	return &store.Cost{Tokens: res.Tokens, USD: res.USD}
}

func (s *server) addCost(id int, res *chat.Result) {
	if res == nil || (res.Tokens <= 0 && res.USD == nil) {
		return
	}
	if _, err := s.st.AddCost(actor("server"), id, res.Tokens, res.USD); err != nil {
		s.log.Debug("chat cost", "card", id, "err", err)
	}
}

// saveSession records the turn in chat/NNNN.json. A turn with a model override (think harder)
// leaves the session's model naming the usual one, which is what the chat header shows.
func (s *server) saveSession(id int, prev *chatSession, client chat.Client, model string, override bool, mode string, res *chat.Result, ok bool) {
	now := stampMs(s.now())
	cs := chatSession{Schema: chatSessionSchema, Card: id, Created: now}
	if prev != nil && prev.Client == string(client) {
		cs = *prev
	}
	cs.Client, cs.SessionID, cs.Updated, cs.Mode = string(client), res.SessionID, now, mode
	totals := res.Totals
	cs.Reported = &totals
	if !override || cs.Model == "" {
		cs.Model = model
		if res.Model != "" {
			cs.Model = res.Model
		}
	}
	if ok {
		cs.Turns++
	}
	cs.Cost.Tokens += res.Tokens
	if res.USD != nil {
		usd := *res.USD
		if cs.Cost.USD != nil {
			usd += *cs.Cost.USD
		}
		cs.Cost.USD = &usd
	}
	if err := s.st.WriteRuntime(chatFile(id), cs); err != nil {
		s.log.Warn("chat session", "card", id, "err", err)
	}
}

// applyPatch applies the reply's card-patch as a stale-checked edit against the card as it was
// when the turn started. The store sets suggest_ready for "ready": true in the same transaction.
func (s *server) applyPatch(id int, p *chat.Patch, base *store.Card) *patchOutcome {
	if p == nil {
		return nil
	}
	out := &patchOutcome{Applied: []string{}, Rejected: []store.Rejection{}}
	raw := map[string]json.RawMessage{}
	put := func(key string, ok bool, v any) {
		if !ok {
			return
		}
		if b, err := json.Marshal(v); err == nil {
			raw[key] = b
		}
	}
	put("title", p.Title != nil, p.Title)
	put("why", p.Why != nil, p.Why)
	put("goal", p.Goal != nil, p.Goal)
	put("done_when", p.DoneWhen != nil, p.DoneWhen)
	put("constraints", p.Constraints != nil, p.Constraints)
	put("scope", p.Scope != nil, p.Scope)
	put("start_here", p.StartHere != nil, p.StartHere)
	put("waits_on", p.WaitsOn != nil, p.WaitsOn)
	put("ready", p.Ready, true)
	if len(raw) > 0 {
		res, err := s.st.ApplyPatch(actor("card-agent"), id, raw, base)
		if err != nil {
			out.Rejected = append(out.Rejected, store.Rejection{Reason: err.Error()})
		} else {
			out.Applied = append(out.Applied, res.Applied...)
			out.Rejected = append(out.Rejected, res.Rejected...)
		}
	}
	for _, r := range p.Rejected {
		out.Rejected = append(out.Rejected, store.Rejection{Field: r.Field, Reason: r.Reason})
	}
	return out
}

// chatContext is what the card agent sees besides the user's text: the card now and a board
// summary.
func (s *server) chatContext(id int, base *store.Card) *chat.Context {
	c := base
	lane := ""
	sn, err := s.st.Snapshot()
	var board []chat.BoardCard
	if err == nil {
		if v, ok := sn.View(id); ok {
			c, lane = v.Card, string(v.Lane)
		}
		for _, l := range store.AllLanes {
			// The card agent's board knows four lanes; landed work waiting for review is done to it,
			// listed first as the newest.
			name := string(l)
			if l == store.Review {
				name = string(store.Done)
			}
			for _, other := range sn.Board.Lanes.Get(l) {
				oc := sn.Cards[other]
				if other == id || oc == nil {
					continue
				}
				board = append(board, chat.BoardCard{ID: other, Lane: name, Kind: string(oc.Kind), Title: oc.Title})
			}
		}
	}
	cs := chat.CardState{ID: id, Lane: lane, Title: c.Title, Why: c.Why, Goal: c.Goal, DoneWhen: c.DoneWhen,
		Scope: c.Scope, StartHere: c.StartHere, WaitsOn: c.WaitsOn}
	for _, k := range c.Constraints {
		cs.Constraints = append(cs.Constraints, chat.Constraint{Text: k.Text, Source: k.Source})
	}
	return &chat.Context{Card: cs, Board: board}
}

// reviewContext is what landed for a Review card, for a review mode turn (contract section 10):
// the commit and range, the changed files, the VERIFY result, and the agent's newest report.
// What git cannot tell in time is left out; the turn still runs.
func (s *server) reviewContext(ctx context.Context, id int) *chat.Review {
	v, err := s.st.Get(id)
	if err != nil || v.Card.Landed == nil {
		return nil
	}
	rv := &chat.Review{Commit: *v.Card.Landed}
	if v.Card.Branch != nil {
		rv.Branch = *v.Card.Branch
	}
	if vr := v.Live.Verify; vr != nil && vr.Status != "" {
		rv.Verify = strings.TrimSpace(vr.Status + ": " + vr.Text)
	}
	gctx, cancel := context.WithTimeout(ctx, changesTimeout)
	defer cancel()
	if lr, err := s.landedRange(gctx, v); err == nil {
		rv.Base, rv.Tip = lr.base, lr.tip
		if files, err := s.changedFiles(gctx, lr); err == nil {
			for _, f := range files {
				rv.Files = append(rv.Files, chat.ReviewFile{Path: f.Path, OldPath: f.OldPath, Status: f.Status,
					Added: f.Added, Deleted: f.Deleted, Binary: f.Binary})
			}
		}
	}
	if items, err := s.st.ReadActivity(id); err == nil {
		for i := len(items) - 1; i >= 0; i-- {
			if items[i].Kind == store.ActivityReport {
				rv.Report = items[i].Text
				break
			}
		}
	}
	return rv
}

// cardAgent resolves settings.card_agent to a concrete client and model (contract section 10):
// "auto" is the lease holder's client, else claude; "fast" is the client's small model
// (chat.FastModel); "orchestrator" is the model the lease holder's session runs, else empty,
// which is the client's own default. override, when set, replaces the model setting for one turn
// and resolves the same way.
func (s *server) cardAgent(override string) (client chat.Client, model string) {
	ca := store.CardAgent{Client: "auto", Model: store.ModelFast}
	if sn, err := s.st.Snapshot(); err == nil {
		ca = sn.Board.Settings.CardAgent
	}
	lease, _ := s.st.Lease()
	client = chat.Client(ca.Client)
	if ca.Client == "" || ca.Client == "auto" {
		client = chat.Claude
		if lease.Connected && lease.Client == string(chat.Codex) {
			client = chat.Codex
		}
	}
	model = ca.Model
	if override != "" {
		model = override
	}
	switch model {
	case store.ModelFast:
		model = chat.FastModel(client)
	case "", store.ModelOrchestrator:
		model = ""
		if lease.Connected && lease.Client == string(client) {
			model = s.modelOf(lease.Client, lease.Session)
		}
	}
	return client, model
}
