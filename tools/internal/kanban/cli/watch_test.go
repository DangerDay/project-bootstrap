package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

func TestBatchSettle(t *testing.T) {
	t0 := time.Date(2026, 10, 2, 14, 0, 0, 0, time.UTC)
	b := &batch{}
	if b.due(t0) {
		t.Fatal("empty batch is due")
	}
	b.add(watchItem{card: 12, kind: "ready", text: "ready k12"}, t0)
	if b.due(t0.Add(2900 * time.Millisecond)) {
		t.Fatal("due before 3 s")
	}
	if !b.due(t0.Add(3 * time.Second)) {
		t.Fatal("not due after 3 s")
	}
	// The user is still editing: each ui event restarts the timer, but never past 30 s.
	for s := 2; s < 40; s += 2 {
		b.touch(t0.Add(time.Duration(s) * time.Second))
		now := t0.Add(time.Duration(s)*time.Second + time.Second)
		if want := now.Sub(t0) >= 30*time.Second; b.due(now) != want {
			t.Fatalf("at %s due=%v, want %v", now.Sub(t0), b.due(now), want)
		}
	}
	// Same card and kind keeps the newest; other kinds stay.
	b = &batch{}
	b.add(watchItem{card: 9, kind: "message", text: "message k9: \"one\""}, t0)
	b.add(watchItem{card: 7, kind: "answered", text: "answered k7 \"A\""}, t0)
	b.add(watchItem{card: 9, kind: "message", text: "message k9: \"two\""}, t0)
	b.add(watchItem{card: 9, kind: "stop", text: "stop k9 then drop"}, t0)
	if got := watchLine(b.items); got != `agent-kanban: message k9: "two"; answered k7 "A"; stop k9 then drop` {
		t.Fatalf("line %q", got)
	}
	// Touching an empty batch does nothing.
	empty := &batch{}
	empty.touch(t0)
	if empty.due(t0.Add(time.Hour)) {
		t.Fatal("touched empty batch is due")
	}
}

func TestWatchLineCap(t *testing.T) {
	var items []watchItem
	for i := 1; i <= 40; i++ {
		items = append(items, watchItem{card: i, kind: "ready", text: "ready k" + jsonInt(i) + " \"" + strings.Repeat("x", 57) + "...\""})
	}
	line := watchLine(items)
	if len(line) >= 800 {
		t.Fatalf("line is %d characters", len(line))
	}
	if !strings.HasSuffix(line, " more (run list)") || !strings.Contains(line, "; and ") {
		t.Fatalf("line %q", line)
	}
	short := watchLine(items[:2])
	if strings.Contains(short, "more") {
		t.Fatalf("short line %q", short)
	}
}

func jsonInt(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestActionable(t *testing.T) {
	ev := func(typ string, card int, data map[string]any) store.Event {
		raw, _ := json.Marshal(data)
		return store.Event{Seq: 1, Type: typ, Card: card, By: "ui", Data: raw}
	}
	long := strings.Repeat("y", 70)
	cases := []struct {
		ev   store.Event
		want string
	}{
		{ev("card.updated", 12, map[string]any{"cause": "ready", "view": map[string]any{"title": "Add --json flag to export"}}), `ready k12 "Add --json flag to export"`},
		{ev("card.updated", 12, map[string]any{"cause": "edit", "view": map[string]any{"title": "x"}}), ""},
		{ev("card.created", 13, map[string]any{"cause": "add", "view": map[string]any{"title": long, "lane": "ready", "badges": []string{}}}), `ready k13 "` + strings.Repeat("y", 57) + `..."`},
		{ev("card.created", 14, map[string]any{"cause": "add", "view": map[string]any{"title": "d", "lane": "ready", "badges": []string{"draft"}}}), ""},
		{ev("card.created", 15, map[string]any{"cause": "decide", "view": map[string]any{"title": "d", "lane": "waiting_on_me", "badges": []string{}}}), ""},
		{ev("card.moved", 7, map[string]any{"cause": "answer", "answer": map[string]any{"option": "a", "label": "In-process LRU", "note": ""}}), `answered k7 "In-process LRU"`},
		{ev("card.moved", 7, map[string]any{"cause": "answer", "answer": map[string]any{"option": "b", "label": "Redis", "note": "fine for now"}}), `answered k7 "Redis" note: "fine for now"`},
		{ev("card.moved", 7, map[string]any{"cause": "reorder"}), ""},
		{ev("card.moved", 25, map[string]any{"cause": "reply", "reply": map[string]any{"option": "a", "label": "Allow", "note": ""}}), `answered k25 "Allow"`},
		{ev("card.moved", 25, map[string]any{"cause": "reply", "reply": map[string]any{"option": nil, "label": "", "note": "use 8080"}}), `answered k25 note: "use 8080"`},
		{ev("card.moved", 25, map[string]any{"cause": "reply", "reply": map[string]any{"option": "b", "label": "Not now", "note": "ask next week"}}), `answered k25 "Not now" note: "ask next week"`},
		{ev("card.moved", 25, map[string]any{"cause": "requeue"}), ""},
		{ev("chat.message", 9, map[string]any{"message": map[string]any{"to": "orchestrator", "role": "user", "text": "stop\nplease"}}), `message k9: "stop please"`},
		{ev("chat.message", 9, map[string]any{"message": map[string]any{"to": "card-agent", "role": "user", "text": "hi"}}), ""},
		{ev("chat.message", 9, map[string]any{"message": map[string]any{"to": "orchestrator", "role": "assistant", "text": "hi"}}), ""},
		{ev("stop.requested", 9, map[string]any{"then": "requeue"}), "stop k9 then requeue"},
		{ev("card.deleted", 9, map[string]any{"from": "in_flight", "cause": "delete"}), "deleted k9 while in flight: stop its agent"},
		{ev("card.deleted", 9, map[string]any{"from": "ready", "cause": "delete"}), ""},
		{ev("card.deleted", 9, map[string]any{"from": "in_flight", "cause": "prune"}), ""},
		{ev("agent.note", 9, map[string]any{"text": "x"}), ""},
		{ev("card.updated", 12, map[string]any{"cause": "ready", "truncated": true}), "ready k12"},
	}
	for i, c := range cases {
		it, ok := actionable(c.ev)
		if got := it.text; ok != (c.want != "") || got != c.want {
			t.Errorf("case %d (%s): got %q ok=%v, want %q", i, c.ev.Type, got, ok, c.want)
		}
	}
}

func TestWatchOnceCursorAndLease(t *testing.T) {
	p := newProject(t)
	p.must("add", "--title", "Draft one", "--draft", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Busy", "--goal", "g", "--done-when", "d")
	as(t, "orch")
	// The first watch of a session starts at the current end and reports nothing old.
	if out := p.must("watch", "--once"); out != "" {
		t.Fatalf("first watch printed %q", out)
	}
	p.must("start", "2", "--agent", "k2-busy-sonnet", "--model", "sonnet")
	st := p.store()
	ui := store.Actor{By: "ui"}
	if _, err := st.MarkReady(ui, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Decide(ui, store.NewDecision{Question: "Which?", Options: []store.NewOption{{Label: "A"}, {Label: "B"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Answer(ui, 3, "b", "go"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RequestStop(ui, 2, "drop"); err != nil {
		t.Fatal(err)
	}
	st.Emit(ui, "chat.message", 2, map[string]any{"message": map[string]any{"to": "orchestrator", "role": "user", "text": "hurry"}})
	// The watcher's own session's changes are never actionable.
	p.must("add", "--title", "Mine", "--goal", "g", "--done-when", "d")
	out := p.must("watch", "--once")
	want := "agent-kanban: ready k1 \"Draft one\"; answered k3 \"B\" note: \"go\"; stop k2 then drop; message k2: \"hurry\"\n"
	if out != want {
		t.Fatalf("watch --once printed %q, want %q", out, want)
	}
	if out := p.must("watch", "--once"); out != "" {
		t.Fatalf("second watch printed %q", out)
	}
	var cur watchCursor
	if err := st.ReadRuntime("watch/orch.json", &cur); err != nil || cur.Session != "orch" || cur.LastSeq == 0 {
		t.Fatalf("cursor %+v %v", cur, err)
	}
	// Another live session holds the lease: exit 5 with the contract's message.
	as(t, "rival")
	_, errOut := p.expect(5, "watch", "--once")
	if errOut != "agent-kanban: another session (claude) is the orchestrator\n" {
		t.Fatalf("lease stderr %q", errOut)
	}
	// Sessions keep separate cursors; odd characters are replaced.
	if got := cursorName("a/b:c d"); got != "watch/a_b_c_d.json" {
		t.Fatalf("cursor name %q", got)
	}
	if got := cursorName(""); got != "watch/anonymous.json" {
		t.Fatalf("anonymous cursor %q", got)
	}
	t.Setenv("AGENT_KANBAN_SESSION", "")
	if _, errOut, code := p.run("watch", "--once"); code != 0 || !strings.Contains(errOut, "another session (claude) is the orchestrator") {
		t.Fatalf("anonymous watch: %d %q", code, errOut)
	}
	p.expect(2, "watch", "--for", "soon")
	p.expect(2, "watch", "extra")
}

// syncBuf is a writer the watch loop and the test share.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// The timings leave wide margins, because every package's tests share the machine: edits come
// well inside the settle time, and the deadline is far past it.
func TestWatchLoop(t *testing.T) {
	oldSettle, oldPoll, oldMax := watchSettle, watchPoll, watchMaxWait
	watchSettle, watchPoll, watchMaxWait = 1500*time.Millisecond, 10*time.Millisecond, 20*time.Second
	defer func() { watchSettle, watchPoll, watchMaxWait = oldSettle, oldPoll, oldMax }()

	p := newProject(t)
	p.must("add", "--title", "Draft", "--draft", "--goal", "g", "--done-when", "d")
	as(t, "orch")
	p.must("watch", "--once") // creates the cursor at the current end

	out := &syncBuf{}
	env := p.env("")
	env.Now = time.Now
	env.Stdout, env.Stderr = out, out
	done := make(chan int, 1)
	go func() { done <- Main([]string{"watch", "--for", "5s"}, env) }()

	st := p.store()
	st.Now = time.Now
	ui := store.Actor{By: "ui"}
	time.Sleep(50 * time.Millisecond)
	if _, err := st.MarkReady(ui, 1); err != nil {
		t.Fatal(err)
	}
	// Edits by the user keep the batch open; the line comes once they settle. A gap the machine
	// stretched past the settle time proves nothing, so only a short one is checked.
	last := time.Now()
	for i := 0; i < 3; i++ {
		time.Sleep(100 * time.Millisecond)
		st.Edit(ui, 1, store.Patch{Why: strPtr("edit " + jsonInt(i))}, nil, "edit")
		if s := out.String(); s != "" && time.Since(last) < watchSettle/2 {
			t.Fatalf("printed before the user settled: %q", s)
		}
		last = time.Now()
	}
	code := <-done
	if code != 0 {
		t.Fatalf("watch exit %d: %s", code, out.String())
	}
	if got := out.String(); got != "agent-kanban: ready k1 \"Draft\"\n" {
		t.Fatalf("watch printed %q", got)
	}
	// The flush advanced the cursor: a catch-up finds nothing.
	if out := p.must("watch", "--once"); out != "" {
		t.Fatalf("catch-up printed %q", out)
	}
}
