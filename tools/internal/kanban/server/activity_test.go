package server

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// TestActivity: GET /api/activity lists the feed's events newest first with a short text, counts
// today's landings, reviews, and verify results (an event before local midnight does not count),
// and sums today's tokens and the card agent's dollars from costs.json.
func TestActivity(t *testing.T) {
	st := newStore(t)
	hook := store.Actor{By: "hook", Session: "orch", Client: "claude"}
	// Yesterday: a landing that is in the feed but not in today's numbers.
	clock := st.Now
	st.Now = func() time.Time { return time.Now().Add(-48 * time.Hour) }
	old := addTask(t, st, "Old work", false)
	startTask(t, st, old, "")
	if _, err := st.Land(cli, old, "1111111"); err != nil {
		t.Fatal(err)
	}
	st.Now = clock

	id := addTask(t, st, "Add a --shout flag", false)
	if _, err := st.Start(hook, id, store.AgentRef{Label: "k2-add-a-shout-sonnet", Model: "sonnet"}, ""); err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.Note(hook, id, "go test ./... ok", "pass"))
	must(st.Note(hook, id, "lint failed", "fail"))
	must(st.UpdateLive(hook, func(l *store.Live, emit store.EmitFunc) error {
		a := &store.LiveAgent{Client: "claude", AgentID: "a1", Label: "k2-add-a-shout-sonnet", Card: id, Tokens: 95442}
		l.Agents["claude:a1"] = a
		emit("agent.stopped", id, map[string]any{"agent": *a})
		return nil
	}))
	if _, err := st.Land(cli, id, "4c5afd5e6f"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Reviewed(store.Actor{By: "ui"}, id); err != nil {
		t.Fatal(err)
	}
	dropped := addTask(t, st, "Drop me", false)
	if _, err := st.Drop(cli, dropped); err != nil {
		t.Fatal(err)
	}
	dec, err := st.Decide(cli, store.NewDecision{Question: "Which cache backend?", Options: []store.NewOption{{Label: "LRU"}, {Label: "Redis"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Answer(store.Actor{By: "ui"}, dec.Card.ID, "b", ""); err != nil {
		t.Fatal(err)
	}
	usd := 0.0125
	if _, err := st.AddCost(store.Actor{By: "server"}, id, 3000, &usd); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddCost(hook, id, 95442, nil); err != nil {
		t.Fatal(err)
	}

	h := serve(t, st, nil)
	m := h.want(h.call("GET", "/api/activity", nil), 200).json(t)
	var got struct {
		Recent []activityItem `json:"recent"`
		Today  activityToday  `json:"today"`
	}
	raw, _ := json.Marshal(m)
	json.Unmarshal(raw, &got)
	var lines []string
	for _, it := range got.Recent {
		lines = append(lines, it.Kind+"|"+strconv.Itoa(it.Card)+"|"+it.Title+"|"+it.Text)
	}
	d := strconv.Itoa(dec.Card.ID)
	want := []string{
		"answered|" + d + "|Which cache backend?|k" + d + " answered: Redis",
		"decision|" + d + "|Which cache backend?|k" + d + " decision: Which cache backend?",
		"dropped|3|Drop me|k3 dropped",
		"reviewed|2|Add a --shout flag|k2 reviewed",
		"landed|2|Add a --shout flag|k2 landed 4c5afd5",
		"agent_stopped|2|Add a --shout flag|k2 k2-add-a-shout-sonnet stopped, 95.4k tokens",
		"verify|2|Add a --shout flag|verify fail: lint failed",
		"verify|2|Add a --shout flag|verify pass: go test ./... ok",
		"started|2|Add a --shout flag|k2 started: k2-add-a-shout-sonnet",
		"landed|1|Old work|k1 landed 1111111",
		"started|1|Old work|k1 started: work",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("recent:\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if got.Recent[0].At == "" {
		t.Fatal("items carry no time")
	}
	wantToday := activityToday{Landed: 1, Reviewed: 1, InReview: 1, VerifyPass: 1, VerifyFail: 1, Tokens: 98442}
	if got.Today.USD == nil || *got.Today.USD != usd {
		t.Fatalf("today usd %v", got.Today.USD)
	}
	got.Today.USD = nil
	if got.Today != wantToday {
		t.Fatalf("today %+v, want %+v", got.Today, wantToday)
	}

	if m := h.want(h.call("GET", "/api/activity?limit=2", nil), 200).json(t); len(m["recent"].([]any)) != 2 {
		t.Fatalf("limit 2: %v", m["recent"])
	}
	for _, bad := range []string{"0", "201", "x"} {
		if r := h.call("GET", "/api/activity?limit="+bad, nil); r.status != 400 || r.code(t) != "bad_request" {
			t.Fatalf("limit %s: %d %s", bad, r.status, r.body)
		}
	}

	// The stream carries the same item as data.activity on feed events, and nothing on others.
	s := h.open("", nil)
	again := addTask(t, st, "Live one", false)
	startTask(t, st, again, "")
	var frame struct {
		Data struct {
			Cause    string        `json:"cause"`
			Activity *activityItem `json:"activity"`
		} `json:"data"`
	}
	if f := s.next(func(f sseFrame) bool { return f.event == "card.created" }, "add event"); json.Unmarshal([]byte(f.data), &frame) != nil || frame.Data.Activity != nil || frame.Data.Cause != "add" {
		t.Fatalf("a plain add carries a feed kind: %s", f.data)
	}
	f := s.next(func(f sseFrame) bool { return f.event == "card.moved" }, "start event")
	if json.Unmarshal([]byte(f.data), &frame) != nil || frame.Data.Cause != "start" || frame.Data.Activity == nil ||
		*frame.Data.Activity != (activityItem{At: frame.Data.Activity.At, Kind: "started", Card: again, Title: "Live one", Text: "k" + strconv.Itoa(again) + " started: work"}) {
		t.Fatalf("stream frame %s", f.data)
	}
}

// TestFeedItemKinds: the rest of the feed's kinds, events that are not feed items, and the cap.
func TestFeedItemKinds(t *testing.T) {
	ev := func(typ string, card int, data string) store.Event {
		return store.Event{Seq: 1, At: "2026-10-02T14:00:00.000Z", Type: typ, Card: card, Data: json.RawMessage(data)}
	}
	for _, c := range []struct {
		ev         store.Event
		kind, text string
	}{
		{ev("card.created", 15, `{"cause":"sendback","view":{"title":"Add --shout","reopened_from":12}}`), "sendback", "k12 sent back as k15"},
		{ev("card.moved", 9, `{"cause":"requeue","view":{"title":"Migrate"}}`), "requeued", "k9 requeued"},
		{ev("agent.stopped", 0, `{"agent":{"label":"helper","tokens":950}}`), "agent_stopped", "helper stopped, 950 tokens"},
		{ev("agent.stopped", 4, `{"agent":{"label":"","tokens":0}}`), "agent_stopped", "k4 an agent stopped"},
		{ev("verify.result", 4, `{"status":"pass","text":"`+strings.Repeat("x", 200)+`"}`), "verify", "verify pass: " + strings.Repeat("x", 104) + "..."},
	} {
		it, ok := feedItem(c.ev)
		if !ok || it.Kind != c.kind || it.Text != c.text || len(it.Text) > feedTextMax {
			t.Errorf("%s %s: %v %+v, want %s %q", c.ev.Type, c.ev.Data, ok, it, c.kind, c.text)
		}
	}
	for _, e := range []store.Event{ev("card.moved", 1, `{"cause":"reorder"}`), ev("card.moved", 1, `{"cause":"sendback"}`),
		ev("card.created", 1, `{"cause":"add"}`), ev("agent.activity", 1, `{"tool":"Bash"}`), ev("git.activity", 1, `{}`),
		ev("card.moved", 1, `not json`)} {
		if it, ok := feedItem(e); ok {
			t.Errorf("%s %s is a feed item: %+v", e.Type, e.Data, it)
		}
	}
}

// TestActivityStatus: /api/activity's orchestrator (recorded state, idle for a new holder,
// offline without a live lease), the minute buckets of activity events, and the plan usage block
// with missing parts left out.
func TestActivityStatus(t *testing.T) {
	st := newStore(t)
	h := serve(t, st, nil)
	get := func() map[string]any {
		t.Helper()
		return h.want(h.call("GET", "/api/activity", nil), 200).json(t)
	}
	orch := func() map[string]any { return get()["orchestrator"].(map[string]any) }
	if o := orch(); o["state"] != "offline" || o["since"] != "" {
		t.Fatalf("no lease, nothing recorded: %v", o)
	}
	holder := store.Actor{By: "hook", Session: "orch", Client: "claude"}
	if _, err := st.AcquireLease(holder); err != nil {
		t.Fatal(err)
	}
	if o := orch(); o["state"] != "idle" || o["client"] != "claude" || o["since"] == "" {
		t.Fatalf("a holder that recorded nothing: %v", o)
	}
	now := time.Now().UTC()
	at := now.Format(time.RFC3339Nano)
	if err := st.UpdateLive(holder, func(l *store.Live, emit store.EmitFunc) error {
		l.Orchestrator = &store.OrchestratorActivity{State: "working", Client: "claude", Session: "orch",
			LastTool: "Bash", LastTarget: "go test", LastAt: at, Since: at}
		emit("orchestrator.activity", 0, map[string]any{"state": "working"})
		emit("agent.activity", 1, map[string]any{"agent": "claude:a1"})
		emit("agent.activity", 1, map[string]any{"agent": "claude:a2"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	m := get()
	o := m["orchestrator"].(map[string]any)
	if o["state"] != "working" || o["last_tool"] != "Bash" || o["last_target"] != "go test" || o["last_at"] != at || o["since"] != at {
		t.Fatalf("recorded state: %v", o)
	}
	mins := m["minutes"].([]any)
	lastMin := mins[len(mins)-1].(map[string]any)
	firstMin := mins[0].(map[string]any)
	if len(mins) != 60 || lastMin["agents"] != float64(2) || lastMin["orchestrator"] != float64(1) ||
		lastMin["t"] != now.Truncate(time.Minute).Format(time.RFC3339) ||
		firstMin["t"] != now.Truncate(time.Minute).Add(-59*time.Minute).Format(time.RFC3339) || firstMin["agents"] != float64(0) {
		t.Fatalf("minutes: first %v, last %v (%d)", firstMin, lastMin, len(mins))
	}
	if u := m["usage"].(map[string]any); len(u) != 0 {
		t.Fatalf("usage with no data: %v", u)
	}
	if err := st.UpdateUsage(holder, func(u *store.Usage) {
		u.Claude = &store.ClaudeUsage{FiveHour: &store.UsageWindow{UsedPercent: 23.5, ResetsAt: "2026-10-02T19:00:00Z"}, At: at}
		u.Codex = &store.CodexUsage{Windows: []store.UsageWindow{{Label: "Weekly", UsedPercent: 5, WindowMinutes: 10080, ResetsAt: "2026-10-09T21:10:25Z"}}, PlanType: "plus", At: at}
	}); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(get()["usage"])
	want := `{"claude":{"five_hour":{"used_percent":23.5,"resets_at":"2026-10-02T19:00:00Z"},"at":"` + at + `"},` +
		`"codex":{"windows":[{"label":"Weekly","used_percent":5,"window_minutes":10080,"resets_at":"2026-10-09T21:10:25Z"}],"plan_type":"plus","at":"` + at + `"}}`
	var gotU, wantU any
	json.Unmarshal(raw, &gotU)
	json.Unmarshal([]byte(want), &wantU)
	if !reflect.DeepEqual(gotU, wantU) {
		t.Fatalf("usage\n%s\nwant\n%s", raw, want)
	}
	if err := st.ReleaseLease(holder); err != nil {
		t.Fatal(err)
	}
	if o := orch(); o["state"] != "offline" || o["since"] != at || o["last_tool"] != "Bash" {
		t.Fatalf("after the lease went: %v", o)
	}
}
