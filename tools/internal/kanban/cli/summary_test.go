package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// summaryBoard fills a board with one card in every state the summary reports.
func summaryBoard(t *testing.T) *project {
	t.Helper()
	p := newProject(t)
	as(t, "orch")
	p.must("add", "--title", "Add --json flag to export", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Draft thing", "--draft", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Rename config loader", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Blocked one", "--goal", "g", "--done-when", "d", "--waits-on", "3")
	p.must("add", "--title", "Migrate DB layer", "--goal", "g", "--done-when", "d")
	p.must("start", "5", "--agent", "k5-migrate-db-layer-sonnet", "--model", "sonnet")
	p.must("decide", "--question", "Which cache backend?", "--option", "In-process LRU", "--option", "Redis")
	p.must("add", "--title", "Confirm API rename", "--goal", "g", "--done-when", "d")
	p.must("wait-on-me", "7", "--reason", "which name do you prefer")
	p.must("decide", "--title", "Cache backend", "--question", "Which cache?", "--option", "In-process LRU", "--option", "Redis")
	p.now = fixedNow.Add(12 * time.Minute)
	st, ui := p.store(), store.Actor{By: "ui"}
	if _, err := st.Answer(ui, 8, "b", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Phase(store.Actor{By: "cli"}, 5, "verifying"); err != nil {
		t.Fatal(err)
	}
	if err := st.Note(store.Actor{By: "hook"}, 5, "go test ./... ok", "pass"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RequestStop(ui, 5, "requeue"); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSummaryGolden(t *testing.T) {
	p := summaryBoard(t)
	out := p.must("list", "--summary")
	want := "This is the current board; no `list` needed. Merging a card's branch into main lands it; no `land` needed.\n" +
		"Board: 4 ready (2 to dispatch, 1 draft, 1 blocked), 1 in flight, 2 waiting on me, 1 done.\n" +
		"Dispatch top first with the Agent tool: name = the label with <model> filled in (lowercase, - for other chars), description \"[<model>] <task>\", " +
		"prompt \"You work card k<id>. Your brief is in context; if missing, run `.agent-kanban/agent-kanban brief <id> --model <model>` (Bash tool).\"\n" +
		"  k1 Add --json flag to export: k1-add-json-flag-<model>\n" +
		"  k3 Rename config loader: k3-rename-config-loader-<model>\n" +
		"Blocked until what they wait on merges:\n" +
		"  k4 Blocked one (after k3): k4-blocked-one-<model>\n" +
		"In flight: k5 Migrate DB layer (k5-migrate-db-layer-sonnet, 12m, verifying, stop: requeue, verify pass)\n" +
		"Waiting on me: k6 Which cache backend? [decision]; k7 Confirm API rename (ask: which name do you prefer)\n" +
		"Answered, not recorded: k8 Cache backend: b (Redis)\n" +
		"Record each where it belongs, then `land <id> --recorded-in <path>`.\n"
	if out != want {
		t.Fatalf("list --summary printed\n%s\nwant\n%s", out, want)
	}
	if len(out) > 1024 {
		t.Fatalf("summary is %d bytes", len(out))
	}
	// Codex dispatches with spawn_agent and underscore labels; on Windows its launcher is the .cmd.
	p.goos = "windows"
	out = p.must("list", "--summary", "--client", "codex")
	if !strings.Contains(out, "Dispatch top first with spawn_agent: task_name = the label with <model> filled in (lowercase, _ for other chars), fork_turns \"none\", model <model>, "+
		"message \"You work card k<id>. Your brief is in context; if missing, run `"+`.agent-kanban\agent-kanban.cmd brief <id> --model <model>`+"`.\"\n") ||
		!strings.Contains(out, "  k1 Add --json flag to export: k1_add_json_flag_<model>\n") {
		t.Fatalf("codex summary:\n%s", out)
	}
	p.goos = "linux"
	out = p.must("list", "--summary", "--json")
	var js struct {
		Summary string `json:"summary"`
	}
	if json.Unmarshal([]byte(out), &js) != nil || js.Summary != want {
		t.Fatalf("list --summary --json:\n%s", out)
	}
	p.expect(2, "list", "--summary", "--lane", "ready")
	p.expect(2, "list", "--client", "codex")

	// Another session holds the lease: the summary says so before the counts.
	as(t, "rival")
	if out := p.must("list", "--summary"); !strings.HasPrefix(out, summaryHead+"\nAnother session (claude) is the orchestrator: read and add cards here, but do not dispatch.\nBoard: ") {
		t.Fatalf("rival summary:\n%s", out)
	}

	// An empty board is the opening line and the counts.
	q := newProject(t)
	if out := q.must("list", "--summary"); out != summaryHead+"\nBoard: 0 ready, 0 in flight, 0 waiting on me, 0 done.\n" {
		t.Fatalf("empty summary %q", out)
	}
}

func TestSummaryCaps(t *testing.T) {
	p := newProject(t)
	for i := 0; i < 8; i++ {
		p.must("add", "--title", "Task number "+jsonInt(i+1)+" with a title long enough to be cut somewhere past sixty characters", "--goal", "g", "--done-when", "d")
	}
	out := p.must("list", "--summary")
	if !strings.Contains(out, "  k5 Task number 5 with a title long enough to be cut somewher...: k5-task-number-5-<model>\n  and 3 more (run list)\n") ||
		strings.Contains(out, "k6 ") {
		t.Fatalf("summary:\n%s", out)
	}
	if len(out) > 1024 {
		t.Fatalf("summary is %d bytes", len(out))
	}
}

// TestSummaryBlocked: blocked Ready cards follow the dispatchable ones with what they wait on and
// their labels, at most 3, so a merge that unblocks one needs no list. With nothing to dispatch
// yet, the spawn template still comes first.
func TestSummaryBlocked(t *testing.T) {
	p := newProject(t)
	as(t, "orch")
	p.must("add", "--title", "Add a --version flag", "--goal", "g", "--done-when", "d")
	p.must("start", "1", "--agent", "k1-add-a-version-haiku", "--model", "haiku")
	p.must("add", "--title", "Second", "--goal", "g", "--done-when", "d")
	for i := 0; i < 5; i++ {
		p.must("add", "--title", "Waits number "+jsonInt(i+1), "--goal", "g", "--done-when", "d", "--waits-on", "1", "--waits-on", "2")
	}
	p.must("add", "--title", "Waits for k1", "--goal", "g", "--done-when", "d", "--waits-on", "1", "--draft")
	out := p.must("list", "--summary")
	want := "Board: 7 ready (1 to dispatch, 1 draft, 5 blocked), 1 in flight, 0 waiting on me, 0 done.\n" +
		"Dispatch top first with the Agent tool: name = the label with <model> filled in (lowercase, - for other chars), description \"[<model>] <task>\", " +
		"prompt \"You work card k<id>. Your brief is in context; if missing, run `.agent-kanban/agent-kanban brief <id> --model <model>` (Bash tool).\"\n" +
		"  k2 Second: k2-second-<model>\n" +
		"Blocked until what they wait on merges:\n" +
		"  k3 Waits number 1 (after k1, k2): k3-waits-number-1-<model>\n" +
		"  k4 Waits number 2 (after k1, k2): k4-waits-number-2-<model>\n" +
		"  k5 Waits number 3 (after k1, k2): k5-waits-number-3-<model>\n" +
		"  and 2 more (run list)\n" +
		"In flight: k1 Add a --version flag (k1-add-a-version-haiku, 0s)\n"
	if out != summaryHead+"\n"+want {
		t.Fatalf("summary:\n%s\nwant\n%s", out, want)
	}
	// Only blocked cards: the template is there for when they unblock.
	p.must("start", "2", "--agent", "k2-second-haiku", "--model", "haiku")
	out = p.must("list", "--summary")
	if !strings.Contains(out, "Dispatch top first with the Agent tool:") || strings.Contains(out, "  k2 Second") ||
		!strings.Contains(out, "(Bash tool).\"\nBlocked until what they wait on merges:\n  k3 Waits number 1 (after k1, k2)") {
		t.Fatalf("summary with only blocked cards:\n%s", out)
	}
	// Codex labels.
	if out = p.must("list", "--summary", "--client", "codex"); !strings.Contains(out, "  k3 Waits number 1 (after k1, k2): k3_waits_number_1_<model>\n") {
		t.Fatalf("codex summary:\n%s", out)
	}
}

// TestHookSummaryAndPromptSubmit runs the injecting hooks through Main: session-start injects
// the list --summary text and starts the session's cursor; prompt-submit injects what changed
// since, once, sharing the cursor with watch.
func TestHookSummaryAndPromptSubmit(t *testing.T) {
	p := summaryBoard(t)
	t.Setenv("AGENT_KANBAN_SESSION", "")
	t.Setenv("AGENT_KANBAN_NO_SERVER", "1")
	payload := func(event string) string {
		data, _ := json.Marshal(map[string]any{"session_id": "orch", "cwd": p.root, "hook_event_name": event, "source": "startup", "prompt": "go"})
		return string(data)
	}
	var hookOut struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	spawns, start := p.spawned(), time.Now()
	out, errOut, code := p.runIn(payload("SessionStart"), "hook", "session-start", "--client", "claude")
	took := time.Since(start)
	if code != 0 || errOut != "" || json.Unmarshal([]byte(out), &hookOut) != nil || hookOut.HookSpecificOutput.HookEventName != "SessionStart" {
		t.Fatalf("session-start: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	as(t, "orch")
	if got, want := hookOut.HookSpecificOutput.AdditionalContext, p.must("list", "--summary"); got != want {
		t.Fatalf("injected\n%s\nlist --summary\n%s", got, want)
	}
	t.Setenv("AGENT_KANBAN_SESSION", "")
	if took > 2500*time.Millisecond {
		t.Fatalf("session-start took %s", took)
	}
	if p.spawned() != spawns {
		t.Fatal("session-start started a server with AGENT_KANBAN_NO_SERVER")
	}
	if _, ok := readCursor(p.store(), "watch/orch.json"); !ok {
		t.Fatal("session-start started no cursor")
	}

	// Nothing new: prompt-submit prints nothing.
	if out, errOut, code := p.runIn(payload("UserPromptSubmit"), "hook", "prompt-submit", "--client", "claude"); out != "" || errOut != "" || code != 0 {
		t.Fatalf("quiet prompt-submit: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// The user marks a card ready and answers a decision in the page.
	st, ui := p.store(), store.Actor{By: "ui"}
	if _, err := st.MarkReady(ui, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Answer(ui, 6, "a", ""); err != nil {
		t.Fatal(err)
	}
	out, _, _ = p.runIn(payload("UserPromptSubmit"), "hook", "UserPromptSubmit", "--client", "claude")
	if json.Unmarshal([]byte(out), &hookOut) != nil || hookOut.HookSpecificOutput.HookEventName != "UserPromptSubmit" ||
		hookOut.HookSpecificOutput.AdditionalContext != `agent-kanban: ready k2 "Draft thing"; answered k6 "In-process LRU"` {
		t.Fatalf("prompt-submit printed %q", out)
	}
	// Reported once: neither the next prompt nor watch reports it again.
	if out, _, _ := p.runIn(payload("UserPromptSubmit"), "hook", "prompt-submit", "--client", "claude"); out != "" {
		t.Fatalf("second prompt-submit printed %q", out)
	}
	as(t, "orch")
	if out := p.must("watch", "--once"); out != "" {
		t.Fatalf("watch after prompt-submit printed %q", out)
	}
}

// TestWatchSkipsWhatPromptSubmitReported: a watch batch waiting to settle drops the items the
// prompt-submit hook reported meanwhile, and the shared cursor never moves back.
func TestWatchSkipsWhatPromptSubmitReported(t *testing.T) {
	p := newProject(t)
	as(t, "orch")
	st := p.store()
	saveCursor(st, "watch/orch.json", "orch", 10)
	r := &runner{actor: store.Actor{By: "cli", Session: "orch"}}
	w := &watcher{r: r, st: st, name: "watch/orch.json", saved: 10}
	items := []watchItem{{card: 1, kind: "ready", text: "ready k1", seq: 11}, {card: 2, kind: "ready", text: "ready k2", seq: 14}}
	if got := w.unseen(items); len(got) != 2 {
		t.Fatalf("nothing reported elsewhere, kept %v", got)
	}
	// prompt-submit read up to 12 meanwhile.
	saveCursor(st, "watch/orch.json", "orch", 12)
	if got := w.unseen(items); len(got) != 1 || got[0].card != 2 {
		t.Fatalf("kept %v", got)
	}
	w.save(11)
	if cur, _ := readCursor(st, "watch/orch.json"); cur != 12 || w.saved != 12 {
		t.Fatalf("cursor moved back: %d, saved %d", cur, w.saved)
	}
	w.save(15)
	if cur, _ := readCursor(st, "watch/orch.json"); cur != 15 {
		t.Fatalf("cursor %d", cur)
	}
}

// TestAutoEventsDoNotWake: what the hooks and the git poller do on their own (start a card, land
// it, unblock the cards waiting on it, record a verify result, note a refused landing) never wakes
// the orchestrator.
func TestAutoEventsDoNotWake(t *testing.T) {
	p := newProject(t)
	p.must("add", "--title", "Work", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Next", "--goal", "g", "--done-when", "d", "--waits-on", "1")
	st := p.store()
	from, _ := st.LastSeq()
	hook := store.Actor{By: "hook", Session: "orch", Client: "claude"}
	git := store.Actor{By: "git"}
	if _, err := st.Start(hook, 1, store.AgentRef{Label: "k1-work-haiku", Model: "haiku"}, "agent/k1"); err != nil {
		t.Fatal(err)
	}
	if err := st.Note(hook, 1, "go test ok", "pass"); err != nil {
		t.Fatal(err)
	}
	if err := st.Note(git, 1, "branch agent/k1 is merged into main but touches .agent-kanban/", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LandMerged(git, 1, "agent/k1", "abcdef1"); err != nil {
		t.Fatal(err)
	}
	evs, err := st.ReadEvents(from)
	if err != nil {
		t.Fatal(err)
	}
	var causes []string
	for _, ev := range evs {
		var d struct {
			Cause string `json:"cause"`
		}
		json.Unmarshal(ev.Data, &d)
		causes = append(causes, ev.Type+"/"+d.Cause)
		if it, ok := actionable(ev); ok {
			t.Errorf("%s (%s) wakes the orchestrator: %q", ev.Type, d.Cause, it.text)
		}
	}
	for _, want := range []string{"card.moved/start", "verify.result/", "agent.note/", "card.moved/land", "card.updated/unblocked"} {
		if !strings.Contains(strings.Join(causes, " "), want) {
			t.Errorf("no %s event among %v", want, causes)
		}
	}
	as(t, "reader")
	saveCursor(st, cursorName("reader"), "reader", from)
	if line, err := pendingLine(st, "reader"); err != nil || line != "" {
		t.Fatalf("pending %q %v", line, err)
	}
}
