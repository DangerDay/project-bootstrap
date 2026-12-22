package server

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/chat"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// chatOf is GET chat, decoded.
func (h *harness) chatOf(id int) (state string, msgs []map[string]any, session map[string]any) {
	h.t.Helper()
	m := h.want(h.call("GET", "/api/cards/"+strconv.Itoa(id)+"/chat", nil), 200).json(h.t)
	state, _ = m["state"].(string)
	session, _ = m["session"].(map[string]any)
	for _, x := range m["messages"].([]any) {
		msgs = append(msgs, x.(map[string]any))
	}
	return
}

// settled waits until id's chat is not running and holds n messages.
func (h *harness) settled(id, n int) (string, []map[string]any) {
	h.t.Helper()
	var state string
	var msgs []map[string]any
	eventually(h.t, "chat turn to finish", func() bool {
		state, msgs, _ = h.chatOf(id)
		return state != "running" && len(msgs) >= n
	})
	return state, msgs
}

func TestChatTurnAppliesPatch(t *testing.T) {
	h := serve(t, nil, nil)
	id := addTask(t, h.st, "Export json", true)
	usd := 0.25
	h.runner.set(func(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error) {
		onDelta("Here is ")
		onDelta("a sharper card.")
		res := reply("Here is a sharper card.\n```card-patch\n{\"goal\": \"export supports --json\", \"done_when\": [\"go test passes\"], \"ready\": true, \"color\": \"red\"}\n```", "sess-1")
		res.USD = &usd
		return res, nil
	})
	s := h.open("", nil)
	s.next(isEvent("server.hello"), "hello")

	r := h.want(h.call("POST", "/api/cards/"+strconv.Itoa(id)+"/chat", map[string]any{"text": "make it sharp"}), 202).json(t)
	if r["id"] != "m1" {
		t.Fatalf("message id %v", r["id"])
	}
	s.next(func(f sseFrame) bool { return f.event == "chat.state" && strings.Contains(f.data, `"running"`) }, "running")
	d := dataOf(t, s.next(isEvent("chat.delta"), "delta"))
	if d["id"] != "m2" || d["text"] != "Here is " || d["card"] != float64(id) {
		t.Fatalf("delta = %v", d)
	}
	s.next(func(f sseFrame) bool { return f.event == "chat.state" && strings.Contains(f.data, `"idle"`) }, "idle")

	state, msgs := h.settled(id, 2)
	if state != "idle" {
		t.Fatalf("state %s", state)
	}
	user, bot := msgs[0], msgs[1]
	if user["id"] != "m1" || user["role"] != "user" || user["to"] != "card-agent" || user["text"] != "make it sharp" {
		t.Fatalf("user line %v", user)
	}
	if bot["id"] != "m2" || bot["role"] != "assistant" || bot["text"] != "Here is a sharper card." {
		t.Fatalf("assistant line %v", bot)
	}
	patch := bot["patch"].(map[string]any)
	if mustJSON(patch["applied"]) != `["goal","done_when","ready"]` || !strings.Contains(mustJSON(patch["rejected"]), `"color"`) {
		t.Fatalf("patch outcome %v", patch)
	}

	v, err := h.st.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if v.Card.Goal != "export supports --json" || !v.Live.SuggestReady || !v.Card.HasBadge("draft") {
		t.Fatalf("card after patch: goal %q suggest %v badges %v", v.Card.Goal, v.Live.SuggestReady, v.Card.Badges)
	}
	if v.Card.Cost.Tokens != 1200 || v.Card.Cost.USD == nil || *v.Card.Cost.USD != 0.25 {
		t.Fatalf("cost %+v", v.Card.Cost)
	}
	var sess chatSession
	if err := h.st.ReadRuntime(chatFile(id), &sess); err != nil {
		t.Fatal(err)
	}
	if sess.SessionID != "sess-1" || sess.Client != "claude" || sess.Model != "test-model" || sess.Turns != 1 || sess.Cost.Tokens != 1200 {
		t.Fatalf("session file %+v", sess)
	}
	_, _, session := h.chatOf(id)
	if session["client"] != "claude" {
		t.Fatalf("session view %v", session)
	}

	// The transcript lines were logged as chat.message events.
	evs, _ := h.st.ReadEvents(0)
	var roles []string
	for _, e := range evs {
		if e.Type == "chat.message" {
			var d struct {
				Message chatMessage `json:"message"`
			}
			json.Unmarshal(e.Data, &d)
			roles = append(roles, e.By+":"+d.Message.Role)
		}
	}
	if strings.Join(roles, ",") != "ui:user,card-agent:assistant" {
		t.Fatalf("chat.message events %v", roles)
	}

	// The next turn resumes the saved session.
	h.runner.set(nil)
	h.want(h.call("POST", "/api/cards/"+strconv.Itoa(id)+"/chat", map[string]any{"text": "again"}), 202)
	h.settled(id, 4)
	reqs := h.runner.requests()
	if len(reqs) != 2 || reqs[0].SessionID != "" || reqs[1].SessionID != "sess-1" || reqs[1].Root != h.st.Root() {
		t.Fatalf("requests %+v", reqs)
	}
	if reqs[0].Context == nil || reqs[0].Context.Card.ID != id || reqs[0].Context.Card.Lane != "ready" {
		t.Fatalf("context %+v", reqs[0].Context)
	}
}

func TestChatBusyAndValidation(t *testing.T) {
	h := serve(t, nil, nil)
	id := addTask(t, h.st, "Slow", true)
	release := make(chan struct{})
	h.runner.set(func(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error) {
		<-release
		return reply("done", "s"), nil
	})
	p := "/api/cards/" + strconv.Itoa(id) + "/chat"
	h.want(h.call("POST", p, map[string]any{"text": "first"}), 202)
	if r := h.call("POST", p, map[string]any{"text": "second"}); r.status != 409 || r.code(t) != "busy" {
		t.Fatalf("second turn: %d %s", r.status, r.body)
	}
	if state, _, _ := h.chatOf(id); state != "running" {
		t.Fatalf("state %s", state)
	}
	close(release)
	h.settled(id, 2)
	if r := h.call("POST", p, map[string]any{"text": "  "}); r.code(t) != "bad_request" {
		t.Fatalf("empty text: %s", r.body)
	}
	if r := h.call("POST", "/api/cards/999/chat", map[string]any{"text": "hi"}); r.status != 404 {
		t.Fatalf("missing card: %d", r.status)
	}
	if r := h.call("GET", "/api/cards/999/chat", nil); r.status != 404 {
		t.Fatalf("missing card chat: %d", r.status)
	}
}

func TestChatSessionLostRetries(t *testing.T) {
	h := serve(t, nil, nil)
	id := addTask(t, h.st, "Lost", true)
	if err := h.st.WriteRuntime(chatFile(id), chatSession{Schema: 1, Card: id, Client: "claude", SessionID: "gone"}); err != nil {
		t.Fatal(err)
	}
	h.runner.set(func(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error) {
		if req.SessionID != "" {
			return &chat.Result{SessionID: req.SessionID}, chat.ErrSessionLost
		}
		return reply("fresh start", "new-session"), nil
	})
	h.want(h.call("POST", "/api/cards/"+strconv.Itoa(id)+"/chat", map[string]any{"text": "hello"}), 202)
	state, msgs := h.settled(id, 2)
	if state != "idle" || msgs[1]["text"] != "fresh start" {
		t.Fatalf("state %s msgs %v", state, msgs)
	}
	reqs := h.runner.requests()
	if len(reqs) != 2 || reqs[0].SessionID != "gone" || reqs[1].SessionID != "" {
		t.Fatalf("requests %+v", reqs)
	}
	var sess chatSession
	h.st.ReadRuntime(chatFile(id), &sess)
	if sess.SessionID != "new-session" {
		t.Fatalf("session %+v", sess)
	}
}

func TestChatErrorAndStalePatch(t *testing.T) {
	h := serve(t, nil, nil)
	id := addTask(t, h.st, "Racy", true)
	p := "/api/cards/" + strconv.Itoa(id) + "/chat"

	h.runner.set(func(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error) {
		return &chat.Result{}, chat.ErrClientMissing
	})
	h.want(h.call("POST", p, map[string]any{"text": "hi"}), 202)
	state, msgs := h.settled(id, 2)
	if state != "error" || msgs[1]["role"] != "system" || !strings.Contains(msgs[1]["text"].(string), "not installed") {
		t.Fatalf("state %s msgs %v", state, msgs)
	}

	// The user changes the goal while the agent replies: the agent's goal is refused.
	h.runner.set(func(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error) {
		g := "the user's goal"
		if _, err := h.st.Edit(store.Actor{By: "ui"}, id, store.Patch{Goal: &g}, nil, "edit"); err != nil {
			t.Error(err)
		}
		return reply("ok\n```card-patch\n{\"goal\": \"agent goal\", \"why\": \"because\"}\n```", "s"), nil
	})
	h.want(h.call("POST", p, map[string]any{"text": "set the goal"}), 202)
	_, msgs = h.settled(id, 4)
	patch := msgs[3]["patch"].(map[string]any)
	if mustJSON(patch["applied"]) != `["why"]` || !strings.Contains(mustJSON(patch["rejected"]), store.ReasonChanged) {
		t.Fatalf("patch %v", patch)
	}
	v, _ := h.st.Get(id)
	if v.Card.Goal != "the user's goal" || v.Card.Why != "because" {
		t.Fatalf("card goal %q why %q", v.Card.Goal, v.Card.Why)
	}
}

func TestChatInFlightGoesToOrchestrator(t *testing.T) {
	h := serve(t, nil, nil)
	id := addTask(t, h.st, "Running", false)
	startTask(t, h.st, id, "agent/k1")
	r := h.want(h.call("POST", "/api/cards/"+strconv.Itoa(id)+"/chat", map[string]any{"text": "use the v2 API"}), 202).json(t)
	if r["id"] != "m1" {
		t.Fatalf("id %v", r["id"])
	}
	_, msgs, _ := h.chatOf(id)
	if len(msgs) != 1 || msgs[0]["to"] != "orchestrator" || msgs[0]["role"] != "user" {
		t.Fatalf("msgs %v", msgs)
	}
	if n := len(h.runner.requests()); n != 0 {
		t.Fatalf("runner called %d times for an In flight card", n)
	}
	evs, _ := h.st.ReadEvents(0)
	last := evs[len(evs)-1]
	if last.Type != "chat.message" || last.Card != id || !strings.Contains(string(last.Data), `"to":"orchestrator"`) {
		t.Fatalf("last event %s %s", last.Type, last.Data)
	}
}

func TestChatCancelledOnDelete(t *testing.T) {
	h := serve(t, nil, nil)
	id := addTask(t, h.st, "Doomed", true)
	cancelled := make(chan struct{})
	h.runner.set(func(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error) {
		<-ctx.Done()
		close(cancelled)
		return &chat.Result{}, ctx.Err()
	})
	h.want(h.call("POST", "/api/cards/"+strconv.Itoa(id)+"/chat", map[string]any{"text": "hi"}), 202)
	eventually(t, "turn started", func() bool { return len(h.runner.requests()) == 1 })
	// Deleted by the CLI: the server learns it from the event log.
	if err := h.st.Delete(cli, id); err != nil {
		t.Fatal(err)
	}
	eventually(t, "turn cancelled", func() bool {
		select {
		case <-cancelled:
			return true
		default:
			return false
		}
	})
}

func TestNewCardWithChat(t *testing.T) {
	h := serve(t, nil, nil)
	m := h.want(h.call("POST", "/api/cards", map[string]any{"chat": "a card for exporting json"}), 201).json(t)
	id := int(m["id"].(float64))
	h.settled(id, 2)
	reqs := h.runner.requests()
	if len(reqs) != 1 || reqs[0].Message != "a card for exporting json" || reqs[0].CardID != id {
		t.Fatalf("requests %+v", reqs)
	}
}

func TestCardAgentResolution(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir()) // no local model cache: the fast Codex model stands
	h := serve(t, nil, nil)
	st := h.st
	// New boards use the fast model.
	if c, m := h.srv.cardAgent(""); c != chat.Claude || m != "sonnet" {
		t.Fatalf("new board, no lease: %s %q", c, m)
	}
	// Think harder: the orchestrator override, with no lease, is the client's default.
	if c, m := h.srv.cardAgent("orchestrator"); c != chat.Claude || m != "" {
		t.Fatalf("override, no lease: %s %q", c, m)
	}
	if _, err := st.AcquireLease(store.Actor{By: "cli", Session: "T1", Client: "codex"}); err != nil {
		t.Fatal(err)
	}
	if c, m := h.srv.cardAgent(""); c != chat.Codex || m != "gpt-6-luna" {
		t.Fatalf("codex lease, fast: %s %q", c, m)
	}
	if c, m := h.srv.cardAgent("orchestrator"); c != chat.Codex || m != "model-of-T1" {
		t.Fatalf("codex lease, think harder: %s %q", c, m)
	}
	sn, _ := st.Snapshot()
	set := sn.Board.Settings
	set.CardAgent = store.CardAgent{Client: "auto", Model: "orchestrator"}
	if err := st.UpdateSettings(cli, &set, nil); err != nil {
		t.Fatal(err)
	}
	if c, m := h.srv.cardAgent(""); c != chat.Codex || m != "model-of-T1" {
		t.Fatalf("codex lease: %s %q", c, m)
	}
	if c, m := h.srv.cardAgent("fast"); c != chat.Codex || m != "gpt-6-luna" {
		t.Fatalf("fast override: %s %q", c, m)
	}
	set.CardAgent = store.CardAgent{Client: "claude", Model: "orchestrator"}
	if err := st.UpdateSettings(cli, &set, nil); err != nil {
		t.Fatal(err)
	}
	// The holder runs codex, so its model means nothing to claude: use claude's default.
	if c, m := h.srv.cardAgent(""); c != chat.Claude || m != "" {
		t.Fatalf("claude with codex lease: %s %q", c, m)
	}
	set.CardAgent = store.CardAgent{Client: "auto", Model: "haiku"}
	st.UpdateSettings(cli, &set, nil)
	if c, m := h.srv.cardAgent(""); c != chat.Codex || m != "haiku" {
		t.Fatalf("auto with model: %s %q", c, m)
	}
	if c, m := h.srv.cardAgent("sonnet"); c != chat.Codex || m != "sonnet" {
		t.Fatalf("named override: %s %q", c, m)
	}
	if _, m := h.srv.cardAgent("fast"); m != "gpt-6-luna" {
		t.Fatalf("fast override: %q", m)
	}
}

// A chat turn may ask for another model ("think harder"); the transcript line says which model
// answered and what the turn cost, and the next turn's cost is measured against the client's
// running report.
func TestChatThinkHarder(t *testing.T) {
	h := serve(t, nil, nil)
	id := addTask(t, h.st, "Hard one", true)
	p := "/api/cards/" + strconv.Itoa(id) + "/chat"
	usd := 0.004
	h.runner.set(func(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error) {
		res := reply("Shaped.", "sess-9")
		res.Model, res.USD = req.Model, &usd
		total := 0.01 * float64(len(h.runner.requests()))
		res.Totals = chat.Totals{Usage: chat.Usage{OutputTokens: int64(100 * len(h.runner.requests()))}, USD: &total}
		return res, nil
	})
	h.want(h.call("POST", p, map[string]any{"text": "first"}), 202)
	h.settled(id, 2)
	h.want(h.call("POST", p, map[string]any{"text": "think harder", "model": "orchestrator"}), 202)
	_, msgs := h.settled(id, 4)
	reqs := h.runner.requests()
	if reqs[0].Model != "sonnet" || reqs[1].Model != "" {
		t.Fatalf("models %q then %q", reqs[0].Model, reqs[1].Model)
	}
	if reqs[0].Prior.USD != nil || reqs[1].Prior.USD == nil || *reqs[1].Prior.USD != 0.01 || reqs[1].Prior.Usage.OutputTokens != 100 {
		t.Fatalf("prior totals %+v then %+v", reqs[0].Prior, reqs[1].Prior)
	}
	first, second := msgs[1], msgs[3]
	if first["model"] != "sonnet" || mustJSON(first["cost"]) != `{"tokens":1200,"usd":0.004}` {
		t.Fatalf("first reply line %v", first)
	}
	if _, ok := second["model"]; ok {
		t.Fatalf("a client default model is left out, got %v", second["model"])
	}
	if _, ok := msgs[0]["model"]; ok {
		t.Fatalf("a plain user line carries no model: %v", msgs[0])
	}
	if msgs[2]["model"] != "orchestrator" {
		t.Fatalf("the think-harder user line should keep the override: %v", msgs[2])
	}
	var sess chatSession
	h.st.ReadRuntime(chatFile(id), &sess)
	if sess.Reported == nil || sess.Reported.USD == nil || *sess.Reported.USD != 0.02 || sess.Turns != 2 {
		t.Fatalf("session %+v", sess)
	}
	// The chat header keeps naming the usual model after a think-harder turn.
	if _, _, session := h.chatOf(id); session["model"] != "sonnet" {
		t.Fatalf("session model after think harder: %v", session["model"])
	}
	for _, bad := range []string{"--model", "a b", strings.Repeat("m", 201)} {
		if r := h.call("POST", p, map[string]any{"text": "x", "model": bad}); r.code(t) != "bad_request" {
			t.Fatalf("model %q: %s", bad, r.body)
		}
	}
}

// A card-patch with start_here applies like any key.
func TestChatPatchStartHere(t *testing.T) {
	h := serve(t, nil, nil)
	id := addTask(t, h.st, "Pointers", true)
	h.runner.set(func(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error) {
		return reply("Here.\n```card-patch\n{\"start_here\": [\"src/cli.js:42 parseArgs(): add the case\"]}\n```", "s"), nil
	})
	h.want(h.call("POST", "/api/cards/"+strconv.Itoa(id)+"/chat", map[string]any{"text": "where do I start"}), 202)
	_, msgs := h.settled(id, 2)
	if mustJSON(msgs[1]["patch"].(map[string]any)["applied"]) != `["start_here"]` {
		t.Fatalf("patch %v", msgs[1]["patch"])
	}
	v, _ := h.st.Get(id)
	if len(v.Card.StartHere) != 1 || v.Card.StartHere[0] != "src/cli.js:42 parseArgs(): add the case" {
		t.Fatalf("start_here %q", v.Card.StartHere)
	}
	// The next turn shows the agent its own pointers in the card block.
	h.want(h.call("POST", "/api/cards/"+strconv.Itoa(id)+"/chat", map[string]any{"text": "again"}), 202)
	h.settled(id, 4)
	if reqs := h.runner.requests(); len(reqs[1].Context.Card.StartHere) != 1 {
		t.Fatalf("context %+v", reqs[1].Context.Card)
	}
	m := h.want(h.call("POST", "/api/cards", map[string]any{"title": "With pointers", "start_here": []string{"a.go:1 f()"}}), 201).json(t)
	if mustJSON(m["start_here"]) != `["a.go:1 f()"]` {
		t.Fatalf("created card %v", m["start_here"])
	}
}
