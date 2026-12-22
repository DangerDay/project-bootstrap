package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

func TestBriefGolden(t *testing.T) {
	p := newProject(t)
	p.must("add", "--title", "Add --json flag to export", "--why", "Users want to pipe export output into jq.",
		"--goal", "export supports --json with the same fields as the table output.",
		"--done-when", "npm test passes with a new --json test", "--constraint", "No new runtime deps",
		"--source", "AGENTS.md", "--scope", "src/export/")
	// The default brief is addressed to the agent: the subagent hook puts it in its context.
	out := p.must("brief", "1")
	want := "Card k1: Add --json flag to export\n" +
		"Goal: export supports --json with the same fields as the table output.\n" +
		"Why: Users want to pipe export output into jq.\n" +
		"Constraints:\n- No new runtime deps (AGENTS.md)\n" +
		"Scope: src/export/\n" +
		"Done when:\n- npm test passes with a new --json test\n" +
		"Report: files changed; commands run, exit status, verdict; uncertainty; `Did NOT do/check: ...`.\n" +
		"End it with one line: `VERIFY: pass|fail <check: result>`. Run the Done when checks once, after your last edit. Work alone; commit on your branch before reporting; never edit .agent-kanban/.\n"
	if out != want {
		t.Fatalf("brief printed\n%s\nwant\n%s", out, want)
	}
	// v1.0's brief was 600 bytes for this card; the card's own text is most of it now. 560 with the
	// line that asks for the checks once, after the last edit: agents re-ran them up to 9 times.
	if len(out) > 560 {
		t.Fatalf("brief is %d bytes", len(out))
	}
	// Hooks and git show the agent working and the stop hook records its VERIFY line, so the brief
	// asks for no board calls at all.
	for _, s := range []string{"phase", "<progress>", "note ", "agent-kanban/agent-kanban"} {
		if strings.Contains(out, s) {
			t.Fatalf("brief still asks for board calls (%q):\n%s", s, out)
		}
	}
	if same := p.must("brief", "1", "--model", "sonnet"); same != want {
		t.Fatalf("--model changed the agent's brief:\n%s", same)
	}

	// --dispatch is the orchestrator's: one spawn line, label and prompt included. Hooks start the
	// card, so there is no command to run first.
	out = p.must("brief", "1", "--dispatch", "--model", "sonnet")
	want = "Spawn: Agent tool, name \"k1-add-json-flag-sonnet\", description starting \"[sonnet]\", " +
		"prompt \"You work card k1. Your brief is in context; if missing, run `.agent-kanban/agent-kanban brief 1 --model sonnet` (Bash tool).\"\n"
	if out != want {
		t.Fatalf("brief --dispatch printed\n%s\nwant\n%s", out, want)
	}
	out = p.must("brief", "k1", "--dispatch", "--model", "gpt-5.5", "--client", "codex")
	want = "Spawn: spawn_agent, task_name \"k1_add_json_flag_gpt_5_5\", fork_turns \"none\", model gpt-5.5, " +
		"message \"You work card k1. Your brief is in context; if missing, run `.agent-kanban/agent-kanban brief 1 --model gpt-5.5`.\"\n"
	if out != want {
		t.Fatalf("codex dispatch printed\n%s\nwant\n%s", out, want)
	}
	// Without --model the label keeps a placeholder the orchestrator replaces.
	out = p.must("brief", "1", "--dispatch")
	if !strings.HasPrefix(out, `Spawn: Agent tool, name "k1-add-json-flag-<model>", description starting "[<model>]"`) {
		t.Fatalf("placeholder dispatch:\n%s", out)
	}
	// --json keeps the manual start command, for clients without hooks: a known branch and a model
	// with spaces go into it, quoted where a shell needs it.
	p.must("edit", "1", "--branch", "agent/k1")
	out = p.must("brief", "1", "--dispatch", "--model", "Opus 5.5", "--json")
	if !strings.Contains(out, `"start": ".agent-kanban/agent-kanban start 1 --agent k1-add-json-flag-opus-5-5 --model \"Opus 5.5\" --branch agent/k1"`) {
		t.Fatalf("branch dispatch json:\n%s", out)
	}
	p.must("edit", "1", "--clear", "branch")

	// Windows: Codex runs PowerShell, so its prompt names the .cmd launcher. The brief itself names
	// no launcher, so it is the same everywhere.
	p.goos = "windows"
	if out = p.must("brief", "1"); out != p.must("brief", "1", "--client", "codex") || strings.Contains(out, "PowerShell") {
		t.Fatalf("windows brief:\n%s", out)
	}
	out = p.must("brief", "1", "--dispatch", "--model", "o3", "--client", "codex")
	if !strings.Contains(out, `task_name "k1_add_json_flag_o3"`) || !strings.Contains(out, "run `"+`.agent-kanban\agent-kanban.cmd brief 1 --model o3`+"`.\"") {
		t.Fatalf("windows codex dispatch:\n%s", out)
	}
	if out = p.must("brief", "1", "--dispatch", "--model", "haiku"); !strings.Contains(out, "`.agent-kanban/agent-kanban brief 1 --model haiku` (Bash tool)") {
		t.Fatalf("windows claude dispatch:\n%s", out)
	}
	p.goos = "linux"

	// The session's client is the default: a Codex orchestrator dispatching.
	t.Setenv("AGENT_KANBAN_SESSION", "s")
	t.Setenv("AGENT_KANBAN_CLIENT", "codex")
	if out := p.must("brief", "1", "--dispatch", "--model", "o3"); !strings.HasPrefix(out, "Spawn: spawn_agent, task_name \"k1_add_json_flag_o3\"") {
		t.Fatalf("session client dispatch:\n%s", out)
	}
	t.Setenv("AGENT_KANBAN_SESSION", "")
	p.expect(2, "brief", "1", "--client", "gemini")

	// Empty sections are left out; sources and waits-on.
	p.must("add", "--title", "Second", "--goal", "g", "--done-when", "d", "--constraint", "No source")
	p.must("add", "--title", "Third", "--goal", "g", "--done-when", "d", "--waits-on", "1", "--waits-on", "2")
	p.must("add", "--title", "Fourth", "--goal", "g", "--done-when", "d")
	t.Setenv("AGENT_KANBAN_SESSION", "orch")
	t.Setenv("AGENT_KANBAN_CLIENT", "claude")
	// The first agent-form brief 1 above started the card (brief's fallback start).
	p.must("land", "1", "--commit", "abcdef1")
	p.must("add", "--title", "Fifth", "--goal", "g", "--done-when", "d", "--waits-on", "4")
	p.must("delete", "4")
	out = p.must("brief", "2")
	if !strings.Contains(out, "Goal: g\nConstraints:\n- No source\nDone when:\n- d\n") || strings.Contains(out, "Why:") || strings.Contains(out, "Scope:") {
		t.Fatalf("second brief:\n%s", out)
	}
	if out = p.must("brief", "3"); !strings.Contains(out, "Goal: g\nWaits on: k1 (done), k2\nDone when:\n") {
		t.Fatalf("third brief:\n%s", out)
	}
	if out = p.must("brief", "5"); !strings.Contains(out, "Goal: g\nDone when:\n") {
		t.Fatalf("fifth brief:\n%s", out)
	}

	p.must("add", "--title", "Draft", "--draft")
	p.expect(6, "brief", "6")
	p.must("decide", "--question", "Q?", "--option", "A", "--option", "B")
	p.expect(6, "brief", "7")
	p.expect(3, "brief", "99")
	out = p.must("brief", "2", "--model", "haiku", "--json")
	for _, s := range []string{`"label": "k2-second-haiku"`, `"start": ".agent-kanban/agent-kanban start 2 --agent k2-second-haiku --model haiku"`,
		`"prompt": "You work card k2. Your brief is in context;`, `"spawn": "Agent tool, name \"k2-second-haiku\"`, `"brief": "Card k2: Second\n`} {
		if !strings.Contains(out, s) {
			t.Fatalf("brief --json lacks %q:\n%s", s, out)
		}
	}
	// start's usage error points at the dispatch command.
	if _, errOut := p.expect(2, "start", "2"); !strings.Contains(errOut, "brief 2 --dispatch --model M prints the exact command") {
		t.Fatalf("start error %q", errOut)
	}
}

// TestBriefStartsReadyCard: an agent that runs its own brief for a Ready card nothing started
// (its spawn had no label for the hooks) starts it, with actor agent, a label derived from the
// card, and model unknown; the hooks' timing rule then maps the agent to it. The orchestrator's
// forms (--dispatch, --json) never start anything, and a card already In flight is left alone.
func TestBriefStartsReadyCard(t *testing.T) {
	p := newProject(t)
	t.Setenv("AGENT_KANBAN_NO_SERVER", "1")
	p.must("add", "--title", "Fix login", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Blocked", "--goal", "g", "--done-when", "d", "--waits-on", "1")
	p.must("add", "--title", "By hand", "--goal", "g", "--done-when", "d")
	lane := func(id int) *store.View {
		v, err := p.store().Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	p.must("brief", "1", "--dispatch", "--model", "haiku")
	p.must("brief", "1", "--json")
	if v := lane(1); v.Lane != store.Ready {
		t.Fatalf("orchestrator forms started the card: %s", v.Lane)
	}

	// An unlabelled Claude agent spawns (no Agent name, so no meta label) and maps to nothing.
	tp := filepath.Join(p.root, "t", "orch.jsonl")
	hook := func(event string) {
		payload, _ := json.Marshal(map[string]any{"session_id": "orch", "transcript_path": tp, "cwd": p.root,
			"agent_id": "a1", "agent_type": "general-purpose", "tool_name": "Bash", "hook_event_name": event})
		if out, errOut, code := p.runIn(string(payload), "hook", event, "--client", "claude"); out != "" || errOut != "" || code != 0 {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", event, code, out, errOut)
		}
	}
	hook("SubagentStart")
	if a := p.store().PeekLive().Agents["claude:a1"]; a == nil || a.Card != 0 {
		t.Fatalf("unlabelled agent mapped: %+v", a)
	}
	// It falls back to running its brief, which starts the card.
	t.Setenv("CLAUDE_CODE_SESSION_ID", "orch")
	brief := p.must("brief", "1")
	if !strings.HasPrefix(brief, "Card k1: Fix login\n") {
		t.Fatalf("brief:\n%s", brief)
	}
	v := lane(1)
	if v.Lane != store.InFlight || v.Card.Agent == nil || v.Card.Agent.Label != "k1-fix-login-unknown" || v.Card.Agent.Model != "unknown" || v.Card.Agent.Client != "claude" {
		t.Fatalf("after brief: %s %+v", v.Lane, v.Card.Agent)
	}
	evs, _ := p.store().ReadEvents(0)
	by := ""
	for _, ev := range evs {
		if ev.Type == "card.moved" && ev.Card == 1 {
			by = ev.By
		}
	}
	if by != "agent" {
		t.Fatalf("start by %q", by)
	}
	// Its next tool call maps it to the card it started (one In flight card started just now).
	hook("PostToolUse")
	if a := p.store().PeekLive().Agents["claude:a1"]; a == nil || a.Card != 1 {
		t.Fatalf("agent after its next tool call: %+v", a)
	}
	// Again: nothing changes. A blocked card is not started; a card started by hand keeps its agent.
	p.must("brief", "1")
	if v := lane(1); v.Card.Agent.Label != "k1-fix-login-unknown" {
		t.Fatalf("restarted: %+v", v.Card.Agent)
	}
	p.must("brief", "2")
	if v := lane(2); v.Lane != store.Ready {
		t.Fatalf("blocked card started: %s", v.Lane)
	}
	p.must("start", "3", "--agent", "k3-by-hand-sonnet", "--model", "sonnet")
	p.must("brief", "3")
	if v := lane(3); v.Card.Agent.Label != "k3-by-hand-sonnet" {
		t.Fatalf("hand start replaced: %+v", v.Card.Agent)
	}
	// The spawn prompt's fallback passes the model, so the card names it without hooks too;
	// an unfilled <model> is still unknown.
	p.must("add", "--title", "With model", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Placeholder", "--goal", "g", "--done-when", "d")
	p.must("brief", "4", "--model", "sonnet")
	if a := lane(4).Card.Agent; a == nil || a.Label != "k4-with-model-sonnet" || a.Model != "sonnet" {
		t.Fatalf("brief --model started %+v", a)
	}
	p.must("brief", "5", "--model", "<model>")
	if a := lane(5).Card.Agent; a == nil || a.Model != "unknown" {
		t.Fatalf("brief --model <model> started %+v", a)
	}
}

// TestStartHere: add and edit take --start-here like the other list flags, show prints it when set,
// and the brief has it after Scope, one item per line.
func TestStartHere(t *testing.T) {
	p := newProject(t)
	p.must("add", "--title", "Fix login", "--goal", "g", "--done-when", "d", "--scope", "src/auth/",
		"--start-here", "src/auth/login.go: checkPassword", "--start-here", "the failing test in auth_test.go")
	out := p.must("brief", "1")
	if !strings.Contains(out, "Scope: src/auth/\nStart here:\n- src/auth/login.go: checkPassword\n- the failing test in auth_test.go\nDone when:\n") {
		t.Fatalf("brief:\n%s", out)
	}
	if out := p.must("show", "1"); !strings.Contains(out, "scope:\n  - src/auth/\nstart here:\n  - src/auth/login.go: checkPassword\n  - the failing test in auth_test.go\nwaits on: none\n") {
		t.Fatalf("show:\n%s", out)
	}
	if out := p.must("edit", "1", "--start-here", "README first"); out != "k1 updated: start_here\n" {
		t.Fatalf("edit printed %q", out)
	}
	if out := p.must("brief", "1"); !strings.Contains(out, "Start here:\n- README first\nDone when:") {
		t.Fatalf("brief after edit:\n%s", out)
	}
	p.must("edit", "1", "--clear", "start-here")
	if out := p.must("brief", "1"); strings.Contains(out, "Start here") {
		t.Fatalf("brief after clear:\n%s", out)
	}
	if out := p.must("show", "1"); strings.Contains(out, "start here") {
		t.Fatalf("show after clear:\n%s", out)
	}
	p.expect(2, "edit", "1", "--start-here", "x", "--clear", "start_here")
	// The store's limits hold: at most 6 items.
	args := []string{"edit", "1"}
	for i := 0; i < 7; i++ {
		args = append(args, "--start-here", "item "+jsonInt(i))
	}
	p.expect(6, args...)
}

// TestAgentText is what the subagent hook will put in a spawned agent's context: the brief for a
// card it can work, else why it must stop.
func TestAgentText(t *testing.T) {
	p := newProject(t)
	as(t, "orch")
	p.must("add", "--title", "Ready one", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Shaping", "--draft")
	p.must("add", "--title", "Waits", "--goal", "g", "--done-when", "d", "--waits-on", "1")
	p.must("decide", "--question", "Which?", "--option", "A", "--option", "B")
	p.must("add", "--title", "Landed", "--goal", "g", "--done-when", "d")
	p.must("start", "5", "--agent", "k5-landed-haiku", "--model", "haiku")
	p.must("land", "5", "--commit", "abcdef1")
	sn, err := p.store().Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	v, _ := sn.View(1)
	if got := agentText(sn, 1); got != renderBrief(sn, v) || !strings.HasPrefix(got, "Card k1: Ready one\n") {
		t.Fatalf("ready card:\n%s", got)
	}
	for id, why := range map[int]string{
		2:  "is a draft the user is still shaping",
		3:  "is blocked by k1",
		4:  "is a decision for the user, not a task",
		5:  "is already done",
		99: "is not on the board",
	} {
		want := "Card k" + jsonInt(id) + " " + why + ". Do not start work: stop and report that to the orchestrator.\n"
		if got := agentText(sn, id); got != want {
			t.Errorf("k%d: got %q, want %q", id, got, want)
		}
	}
}

// TestStartAndLandByHandAfterTheHooks: start for the agent the hook already started, and land for
// a card the git poller already landed, succeed instead of failing.
func TestStartAndLandByHandAfterTheHooks(t *testing.T) {
	p := newProject(t)
	as(t, "orch")
	p.must("add", "--title", "Fix login", "--goal", "g", "--done-when", "d")
	st := p.store()
	hook := store.Actor{By: "hook", Session: "orch", Client: "claude"}
	if _, err := st.Start(hook, 1, store.AgentRef{Label: "k1-fix-login-sonnet", Model: "sonnet", Client: "claude"}, ""); err != nil {
		t.Fatal(err)
	}
	if out := p.must("start", "1", "--agent", "k1-fix-login-sonnet", "--model", "sonnet"); out != "k1 started: k1-fix-login-sonnet (sonnet)\n" {
		t.Fatalf("start again printed %q", out)
	}
	// Another label is a second dispatch of a card already in flight: still refused.
	p.expect(6, "start", "1", "--agent", "k1-fix-login-opus", "--model", "opus")

	if _, err := st.LandMerged(store.Actor{By: "git"}, 1, "nope", "abcdef1"); err != nil {
		t.Fatal(err)
	}
	if v, _ := st.Get(1); v.Lane != store.InFlight {
		t.Fatalf("landed on the wrong branch: %s", v.Lane)
	}
	p.must("edit", "1", "--branch", "agent/k1")
	if _, err := st.LandMerged(store.Actor{By: "git"}, 1, "agent/k1", "abcdef1"); err != nil {
		t.Fatal(err)
	}
	if out := p.must("land", "1", "--commit", "1234567"); out != "k1 already landed abcdef1\n" {
		t.Fatalf("land again printed %q", out)
	}
	// A card that is not landed still fails as before.
	p.must("add", "--title", "Other", "--goal", "g", "--done-when", "d")
	p.expect(6, "land", "2", "--commit", "abcdef1")
}

func TestBriefLabel(t *testing.T) {
	for _, c := range []struct {
		title, model, client, want string
	}{
		{"Add --json flag to export", "sonnet", "claude", "k12-add-json-flag-sonnet"},
		{"Add --json flag to export", "gpt-5.5", "codex", "k12_add_json_flag_gpt_5_5"},
		{"Migrate DB layer", "Opus 5.5", "claude", "k12-migrate-db-layer-opus-5-5"},
		{"Fix the bug in the parser", "haiku", "claude", "k12-fix-the-bug-haiku"},
		{"Internationalization localization refactoring", "m", "claude", "k12-internationalization-m"},
		{"Supercalifragilisticexpialidocious-and-more", "m", "claude", "k12-supercalifragilisticexpi-m"},
		{"!!!", "sonnet", "claude", "k12-sonnet"},
		{"Écrire la doc", "", "claude", "k12-crire-la-doc-<model>"},
		{"Make it work", "!!", "claude", "k12-make-it-work-<model>"},
		{"To the top", "x", "claude", "k12-to-the-top-x"},
		{"Wire up the", "x", "claude", "k12-wire-up-x"},
	} {
		if got := briefLabel(12, c.title, c.model, c.client); got != c.want {
			t.Errorf("briefLabel(%q, %q, %s) = %q, want %q", c.title, c.model, c.client, got, c.want)
		}
	}
}
