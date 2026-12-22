package hooks

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// run is one hook event with the options mod sets, returning what it printed.
func (b *board) run(event, client string, payload any, mod func(*Options)) string {
	b.t.Helper()
	raw, _ := json.Marshal(payload)
	var out bytes.Buffer
	// A busy test machine must not hit the 3 s production deadline; TestDeadlines covers deadlines.
	o := Options{Event: event, Client: client, Stdin: bytes.NewReader(raw), Stdout: &out, Cwd: b.root, Deadline: time.Minute,
		Now: func() time.Time { return b.now }, Getenv: b.env.get, Environ: b.env.list}
	if mod != nil {
		mod(&o)
	}
	Run(o)
	return out.String()
}

// noLabelWait runs f and fails if it waited for a label. It stretches metaWait far past what a slow
// machine needs for the work itself, so only a real wait can reach the limit.
func noLabelWait(t *testing.T, f func()) {
	t.Helper()
	old := metaWait
	metaWait = 20 * time.Second
	defer func() { metaWait = old }()
	start := time.Now()
	f()
	if d := time.Since(start); d > metaWait/2 {
		t.Fatalf("waited %s for a label", d)
	}
}

// errorsLog is runtime/hook-errors.log, "" when there is none.
func (b *board) errorsLog() string {
	data, _ := os.ReadFile(filepath.Join(b.root, ".agent-kanban", "runtime", "hook-errors.log"))
	return string(data)
}

// add adds a task and returns its id.
func (b *board) add(in store.NewTask) int {
	b.t.Helper()
	if in.Goal == "" && !in.Draft {
		in.Goal, in.DoneWhen = "g", []string{"d"}
	}
	v, err := b.store().Add(store.Actor{By: "cli"}, in)
	if err != nil {
		b.t.Fatal(err)
	}
	return v.Card.ID
}

// TestAutoStartClaude replays a Claude dispatch with no start call: the spawn's label names a
// Ready card, the subagent hook starts it with the agent's model and worktree branch, and the stop
// hook records the VERIFY line of the agent's final message.
func TestAutoStartClaude(t *testing.T) {
	t.Setenv("AGENT_KANBAN_ROOT", "")
	base := t.TempDir()
	root := filepath.Join(base, "proj")
	wt := filepath.Join(root, ".claude", "worktrees", "agent-ad38b2c54bf40f475")
	gitdir := filepath.Join(root, ".git", "worktrees", "agent-ad38b2c54bf40f475")
	os.MkdirAll(gitdir, 0o755)
	os.MkdirAll(wt, 0o755)
	os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("../..\n"), 0o644)
	os.WriteFile(filepath.Join(gitdir, "HEAD"), []byte("ref: refs/heads/worktree-agent-ad38b2c54bf40f475\n"), 0o644)
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.ToSlash(gitdir)+"\n"), 0o644)
	b := newBoardAt(t, root)
	vars := map[string]string{"PROJECT": root, "CLAUDE_PROJECTS": filepath.Join(base, "claude-projects")}
	const session = "a5049905-b2ff-4a0a-aec1-822c962fa9d1"
	b.add(store.NewTask{Title: "One"})
	b.add(store.NewTask{Title: "Two"})
	id := b.add(store.NewTask{Title: "Make version print greet-cli"})
	writeFixture(t, "claude-agent.meta.json", filepath.Join(vars["CLAUDE_PROJECTS"], session, "subagents", "agent-ad38b2c54bf40f475.meta.json"), vars)

	b.now = t0.Add(time.Second)
	if out := b.run("SubagentStart", "claude", fixture(t, "claude-subagent-start.json", vars), nil); out != "" {
		t.Fatalf("subagent-start printed %q", out)
	}
	v, _ := b.store().Get(id)
	if v.Lane != store.InFlight || v.Card.Agent == nil {
		t.Fatalf("card not started: %s %+v", v.Lane, v.Card.Agent)
	}
	if a := *v.Card.Agent; a.Label != "k3-make-version-print-greet-haiku" || a.Model != "haiku" || a.Client != "claude" || a.Started != "2026-10-02T14:00:01Z" {
		t.Fatalf("agent %+v", a)
	}
	if v.Card.Branch == nil || *v.Card.Branch != "worktree-agent-ad38b2c54bf40f475" {
		t.Fatalf("branch %v", v.Card.Branch)
	}
	// The start comes first, as a dispatch does, then the hook's agent.started; the hook took the
	// lease for the orchestrator's session, as start would.
	var kinds []string
	for _, ev := range b.events("") {
		if ev.Card == id {
			kinds = append(kinds, ev.Type+"/"+ev.By)
		}
	}
	if strings.Join(kinds, " ") != "card.created/cli card.moved/hook agent.started/hook" {
		t.Fatalf("events %v", kinds)
	}
	if ls, _ := b.store().Lease(); !ls.HeldBy(session) {
		t.Fatalf("lease %+v", ls)
	}
	if a := b.agent("claude:ad38b2c54bf40f475"); a == nil || a.Card != id {
		t.Fatalf("live agent %+v", a)
	}

	// The final message ends with the VERIFY line; the stop hook records it like note --verify.
	stop := fixture(t, "claude-subagent-stop.json", vars)
	stop["last_assistant_message"] = "Changed bin/greet.js.\nDid NOT do/check: Windows shell.\n**VERIFY:** pass `node --test`: 3 passing"
	b.now = t0.Add(50 * time.Second)
	b.run("SubagentStop", "claude", stop, nil)
	v, _ = b.store().Get(id)
	if vr := v.Live.Verify; vr == nil || vr.Status != "pass" || vr.Text != "`node --test`: 3 passing" {
		t.Fatalf("verify %+v", v.Live.Verify)
	}
	results := b.events("verify.result")
	if len(results) != 1 || results[0].Card != id || results[0].By != "hook" {
		t.Fatalf("verify.result %+v", results)
	}
	// The same result again, as when the agent also ran note --verify, is not recorded twice.
	b.run("SubagentStop", "claude", stop, nil)
	if n := len(b.events("verify.result")); n != 1 {
		t.Fatalf("%d verify.result events", n)
	}
	if log := b.errorsLog(); log != "" {
		t.Fatalf("hook errors: %s", log)
	}
}

// TestAutoStartCodexLateLabel: Codex writes the child's rollout, which holds the label, after
// SubagentStart. The agent maps on its first tool call, which also starts its card.
func TestAutoStartCodexLateLabel(t *testing.T) {
	t.Setenv("AGENT_KANBAN_ROOT", "")
	old := metaWait
	metaWait = 20 * time.Millisecond
	defer func() { metaWait = old }()
	base := t.TempDir()
	root := filepath.Join(base, "proj")
	b := newBoardAt(t, root)
	sessions := filepath.Join(base, "codex-sessions")
	vars := map[string]string{"PROJECT": root, "CODEX_SESSIONS": sessions}
	const child = "01a0feeb-8e1a-7a51-9b4b-2896c213cd30"
	for _, title := range []string{"One", "Two", "Three", "Add a shout flag"} {
		b.add(store.NewTask{Title: title})
	}
	os.MkdirAll(sessions, 0o755)

	b.now = t0.Add(time.Second)
	b.run("SubagentStart", "codex", fixture(t, "codex-subagent-start.json", vars), nil)
	if a := b.agent("codex:" + child); a == nil || a.Card != 0 {
		t.Fatalf("agent before its rollout %+v", a)
	}
	if v, _ := b.store().Get(4); v.Lane != store.Ready {
		t.Fatalf("started without a label: %s", v.Lane)
	}
	writeFixture(t, "codex-child-rollout.jsonl", filepath.Join(sessions, "rollout-2026-10-02T18-20-45-"+child+".jsonl"), vars)
	b.now = t0.Add(5 * time.Second)
	b.run("PostToolUse", "codex", fixture(t, "codex-post-tool-use.json", vars), nil)
	v, _ := b.store().Get(4)
	if v.Lane != store.InFlight || v.Card.Agent == nil || v.Card.Agent.Label != "k4_add_a_shout_flag_gpt_6_luna" ||
		v.Card.Agent.Model != "gpt-6-luna" || v.Card.Agent.Client != "codex" || v.Card.Branch != nil {
		t.Fatalf("after the first tool call: %s %+v", v.Lane, v.Card.Agent)
	}
	if a := b.agent("codex:" + child); a.Card != 4 {
		t.Fatalf("agent %+v", a)
	}

	stop := fixture(t, "codex-subagent-stop.json", vars)
	stop["last_assistant_message"] = "Added --shout.\nVERIFY: FAIL node --test: 1 failing (shout.test.js)\nDid NOT do/check: docs."
	b.now = t0.Add(80 * time.Second)
	b.run("SubagentStop", "codex", stop, nil)
	if vr := b.store().PeekLive().Cards["4"].Verify; vr == nil || vr.Status != "fail" || vr.Text != "node --test: 1 failing (shout.test.js)" {
		t.Fatalf("verify %+v", vr)
	}
	// No VERIFY line: nothing recorded.
	stop["last_assistant_message"] = "done"
	b.run("SubagentStop", "codex", stop, nil)
	if n := len(b.events("verify.result")); n != 1 {
		t.Fatalf("%d verify.result events", n)
	}
}

func TestAutoStartRules(t *testing.T) {
	b := newBoard(t)
	tp := filepath.Join(b.root, "transcripts", "orch.jsonl")
	spawn := func(agentID string, meta map[string]any) {
		b.t.Helper()
		b.meta("orch", agentID, meta)
		b.run("SubagentStart", "claude", map[string]any{"session_id": "orch", "transcript_path": tp,
			"cwd": b.root, "agent_id": agentID}, nil)
	}
	lane := func(id int) store.Lane {
		v, err := b.store().Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return v.Lane
	}
	ready := b.add(store.NewTask{Title: "Ready"})
	draft := b.add(store.NewTask{Title: "Draft", Draft: true})
	dep := b.add(store.NewTask{Title: "Dependency"})
	blocked := b.add(store.NewTask{Title: "Blocked", WaitsOn: []int{dep}})

	// No model in the meta file: the [model] the description starts with.
	spawn("a1", map[string]any{"name": "k1-ready-opus", "description": "[opus] ready work"})
	if v, _ := b.store().Get(ready); v.Lane != store.InFlight || v.Card.Agent.Model != "opus" || v.Card.Branch != nil {
		t.Fatalf("ready card: %s %+v", v.Lane, v.Card.Agent)
	}
	// Drafts and blocked cards are never started, though their agents still map to them.
	spawn("a2", map[string]any{"name": "k2-draft-haiku", "model": "haiku"})
	spawn("a3", map[string]any{"name": "k4-blocked-haiku", "model": "haiku"})
	if lane(draft) != store.Ready || lane(blocked) != store.Ready {
		t.Fatalf("draft %s, blocked %s", lane(draft), lane(blocked))
	}
	if b.agent("claude:a2").Card != draft || b.agent("claude:a3").Card != blocked {
		t.Fatal("agents of unstartable cards are not mapped")
	}
	// In flight under the same label: nothing happens. Under another label: left alone, one line
	// in hook-errors.log.
	spawn("a4", map[string]any{"name": "k1-ready-opus", "model": "opus"})
	if log := b.errorsLog(); log != "" {
		t.Fatalf("same label logged: %s", log)
	}
	spawn("a5", map[string]any{"name": "k1-ready-sonnet", "model": "sonnet"})
	if v, _ := b.store().Get(ready); v.Card.Agent.Label != "k1-ready-opus" {
		t.Fatalf("label replaced: %+v", v.Card.Agent)
	}
	if log := b.errorsLog(); strings.Count(log, "\n") != 1 || !strings.Contains(log, "hook SubagentStart (claude): k1 is in flight as k1-ready-opus; left it there for k1-ready-sonnet") {
		t.Fatalf("hook-errors.log: %q", log)
	}
	// Another session holds the lease: its card is not started, and the log says why.
	other := b.add(store.NewTask{Title: "Other"})
	if err := b.store().ReleaseLease(store.Actor{By: "cli", Session: "orch"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.store().AcquireLease(store.Actor{By: "cli", Session: "rival", Client: "codex"}); err != nil {
		t.Fatal(err)
	}
	spawn("a6", map[string]any{"name": "k5-other-haiku", "model": "haiku"})
	if lane(other) != store.Ready || !strings.Contains(b.errorsLog(), "k5 not started for k5-other-haiku: another session is the orchestrator") {
		t.Fatalf("lease held: %s; log %q", lane(other), b.errorsLog())
	}
	// Labels without a card id, or naming no card, start nothing.
	spawn("a7", map[string]any{"name": "helper-haiku"})
	spawn("a8", map[string]any{"name": "k99-ghost-haiku"})
	if lane(dep) != store.Ready {
		t.Fatalf("dependency %s", lane(dep))
	}
}

func TestModelFor(t *testing.T) {
	for _, c := range []struct {
		in   agentInfo
		want string
	}{
		{agentInfo{model: "sonnet", description: "[opus] x"}, "sonnet"},
		{agentInfo{model: "inherit", description: "[opus 5.5] x"}, "opus 5.5"},
		{agentInfo{description: " [haiku] x"}, "haiku"},
		{agentInfo{description: "no bracket"}, "unknown"},
		{agentInfo{description: "[] empty"}, "unknown"},
	} {
		if got := modelFor(c.in); got != c.want {
			t.Errorf("modelFor(%+v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestVerifyLine(t *testing.T) {
	for _, c := range []struct {
		msg, status, text string
	}{
		{"all good\nVERIFY: pass go test ./... ok", "pass", "go test ./... ok"},
		{"VERIFY: FAIL npm test: 2 failing\r\nDid NOT do/check: e2e\r\n", "fail", "npm test: 2 failing"},
		{"- **VERIFY:** pass - node --test ok", "pass", "node --test ok"},
		{"`VERIFY: pass go vet clean`", "pass", "go vet clean"},
		{"VERIFY: pass `Get-Content hello.txt` prints `hello`", "pass", "`Get-Content hello.txt` prints `hello`"},
		{"**VERIFY: fail npm test: 2 failing**", "fail", "npm test: 2 failing"},
		{"> verify: passed", "pass", "(no details)"},
		{"VERIFY: fail first\nmore\nVERIFY: pass second", "pass", "second"},
		{"VERIFY: pass real\nEnd it with one line: `VERIFY: pass|fail <check: result>`.\nVERIFY: pass|fail <check: result>\nVERIFY: pass <check: result>", "pass", "real"},
		{"Verified: pass", "", ""},
		{"VERIFY: passing", "", ""},
		{"VERIFY pass x", "", ""},
		{"", "", ""},
	} {
		status, text, ok := verifyLine(c.msg)
		if ok != (c.status != "") || status != c.status || text != c.text {
			t.Errorf("verifyLine(%q) = %q %q %v, want %q %q", c.msg, status, text, ok, c.status, c.text)
		}
	}
}

// TestInjectingEvents: session-start and prompt-submit print one hookSpecificOutput object, only
// when they have something to say and only within their deadline. session-start brings the board
// up on startup and resume, never on a compaction or a clear.
func TestInjectingEvents(t *testing.T) {
	b := newBoard(t)
	calls, ups := 0, 0
	texts := func(o *Options) {
		o.Summary = func(st *store.Store, a store.Actor, client string) (string, error) {
			calls++
			return "Board: <summary> for " + a.Session + " (" + client + ")", nil
		}
		o.Pending = func(st *store.Store, a store.Actor) (string, error) {
			calls++
			return `agent-kanban: ready k1 "A & B"`, nil
		}
		o.Up = func(*store.Store) { ups++ }
	}
	out := b.run("SessionStart", "claude", map[string]any{"session_id": "orch", "cwd": b.root, "source": "startup"}, texts)
	want := `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"Board: <summary> for orch (claude)"}}` + "\n"
	if out != want || ups != 1 {
		t.Fatalf("session-start printed %q (want %q), %d ups", out, want, ups)
	}
	if ls, _ := b.store().Lease(); !ls.HeldBy("orch") {
		t.Fatalf("lease %+v", ls)
	}
	for _, source := range []string{"compact", "clear"} {
		if out := b.run("session-start", "claude", map[string]any{"session_id": "orch", "cwd": b.root, "source": source}, texts); out != want || ups != 1 {
			t.Fatalf("%s: printed %q, %d ups", source, out, ups)
		}
	}
	if b.run("session-start", "claude", map[string]any{"session_id": "orch", "cwd": b.root, "source": "resume"}, texts); ups != 2 {
		t.Fatalf("resume: %d ups", ups)
	}
	// session-summary is the summary alone, for a config that brings the board up elsewhere.
	if out := b.run("session-summary", "claude", map[string]any{"session_id": "orch", "cwd": b.root, "source": "startup"}, texts); out != want || ups != 2 {
		t.Fatalf("session-summary: printed %q, %d ups", out, ups)
	}
	// The payload's event name wins, and Codex gets the same shape.
	out = b.run("session-start", "codex", map[string]any{"session_id": "orch", "cwd": b.root, "hook_event_name": "SessionStart"}, texts)
	if !strings.HasPrefix(out, `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"Board: <summary> for orch (codex)"}}`) {
		t.Fatalf("codex session-start printed %q", out)
	}
	out = b.run("UserPromptSubmit", "claude", map[string]any{"session_id": "orch", "cwd": b.root, "hook_event_name": "UserPromptSubmit", "prompt": "hi"}, texts)
	if out != `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"agent-kanban: ready k1 \"A & B\""}}`+"\n" {
		t.Fatalf("prompt-submit printed %q", out)
	}
	// Another session holds the lease: the summary still comes, saying so; prompt-submit says nothing.
	calls = 0
	if out := b.run("prompt-submit", "claude", map[string]any{"session_id": "rival", "cwd": b.root}, texts); out != "" || calls != 0 {
		t.Fatalf("rival prompt-submit printed %q after %d calls", out, calls)
	}
	if out := b.run("session-start", "claude", map[string]any{"session_id": "rival", "cwd": b.root}, texts); out == "" {
		t.Fatal("rival session got no summary")
	}
	// A subagent's prompt, nothing pending, or no text functions: nothing printed.
	if out := b.run("prompt-submit", "claude", map[string]any{"session_id": "orch", "agent_id": "a1", "cwd": b.root}, texts); out != "" {
		t.Fatalf("subagent prompt-submit printed %q", out)
	}
	quiet := func(o *Options) {
		o.Pending = func(*store.Store, store.Actor) (string, error) { return "", nil }
	}
	if out := b.run("prompt-submit", "claude", map[string]any{"session_id": "orch", "cwd": b.root}, quiet); out != "" {
		t.Fatalf("empty pending printed %q", out)
	}
	if out := b.run("session-start", "claude", map[string]any{"session_id": "orch", "cwd": b.root}, nil); out != "" {
		t.Fatalf("no summary function printed %q", out)
	}
	// Other events never print, whatever the functions. (SubagentStart prints only a card's
	// brief; this agent has no label.)
	old := metaWait
	metaWait = 0
	defer func() { metaWait = old }()
	for _, ev := range []string{"SubagentStart", "SubagentStop", "PostToolUse", "Stop", "SessionEnd"} {
		if out := b.run(ev, "claude", map[string]any{"session_id": "orch", "cwd": b.root, "agent_id": "z"}, texts); out != "" {
			t.Fatalf("%s printed %q", ev, out)
		}
	}
	// A summary that misses the deadline prints nothing.
	slow := func(o *Options) {
		o.Deadline = 200 * time.Millisecond
		o.Summary = func(*store.Store, store.Actor, string) (string, error) {
			time.Sleep(20 * time.Second)
			return "late", nil
		}
	}
	start := time.Now()
	if out := b.run("session-start", "claude", map[string]any{"session_id": "orch", "cwd": b.root}, slow); out != "" {
		t.Fatalf("late summary printed %q", out)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("waited %s past the deadline", d)
	}
}

// probeVars are the placeholders of the testdata/probe payloads, recorded on Windows with Claude
// Code 2.1.289 and codex-cli 0.158.0 (usernames replaced, paths templated).
func probeVars(base string) map[string]string {
	return map[string]string{"PROJECT": filepath.Join(base, "proj"), "CLAUDE_PROJECTS": filepath.Join(base, "claude-projects"),
		"CODEX_SESSIONS": filepath.Join(base, "codex-sessions")}
}

// briefOf is the agent text the cli gives a card; here a stand-in that names the card.
func briefOf(sn *store.Snapshot, id int) string {
	v, ok := sn.View(id)
	if !ok {
		return "missing"
	}
	return "Card k" + strconv.Itoa(id) + ": " + v.Card.Title + " (" + string(v.Lane) + ")\n"
}

func injected(t *testing.T, out string) (event, text string) {
	t.Helper()
	var o struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if out == "" {
		return "", ""
	}
	if err := json.Unmarshal([]byte(out), &o); err != nil || !strings.HasSuffix(out, "}\n") || strings.Count(out, "\n") != 1 {
		t.Fatalf("not one JSON object: %q", out)
	}
	return o.HookSpecificOutput.HookEventName, o.HookSpecificOutput.AdditionalContext
}

// TestProbeClaudeBrief replays Claude Code 2.1.289's SubagentStart: the label comes from the meta
// file written beside the session transcript; the hook starts the card and gives the agent its
// brief as SubagentStart additionalContext.
func TestProbeClaudeBrief(t *testing.T) {
	t.Setenv("AGENT_KANBAN_ROOT", "")
	base := t.TempDir()
	vars := probeVars(base)
	b := newBoardAt(t, vars["PROJECT"])
	id := b.add(store.NewTask{Title: "Probe the hooks"})
	const session = "cdd08db5-8ef4-4c9c-bb57-6aff48489329"
	meta := filepath.Join(vars["CLAUDE_PROJECTS"], session, "subagents", "agent-a3b787f0647290bf5.meta.json")
	os.MkdirAll(filepath.Dir(meta), 0o755)
	os.WriteFile(meta, []byte(`{"agentType":"general-purpose","description":"[haiku] probe","name":"k1-probe-the-hooks-haiku","model":"haiku"}`), 0o644)
	withBrief := func(o *Options) { o.Brief = briefOf }

	out := b.run("SubagentStart", "claude", fixture(t, "probe/claude-subagent-start.json", vars), withBrief)
	event, text := injected(t, out)
	if event != "SubagentStart" || text != "Your task card from the agent-kanban board:\nCard k1: Probe the hooks (ready)\n" {
		t.Fatalf("injected %q %q", event, text)
	}
	if v, _ := b.store().Get(id); v.Lane != store.InFlight || v.Card.Agent.Label != "k1-probe-the-hooks-haiku" || v.Card.Agent.Model != "haiku" {
		t.Fatalf("card %s %+v", v.Lane, v.Card.Agent)
	}
	stop := fixture(t, "probe/claude-subagent-stop.json", vars)
	stop["last_assistant_message"] = "Done.\nVERIFY: pass hooks fired: 3 of 3"
	if out := b.run("SubagentStop", "claude", stop, withBrief); out != "" {
		t.Fatalf("subagent-stop printed %q", out)
	}
	if v, _ := b.store().Get(id); v.Live.Verify == nil || v.Live.Verify.Text != "hooks fired: 3 of 3" {
		t.Fatalf("verify %+v", v.Live.Verify)
	}
	// The probe's own SessionStart and UserPromptSubmit payloads: the summary and the delta.
	texts := func(o *Options) {
		o.Summary = func(*store.Store, store.Actor, string) (string, error) { return "Board: summary", nil }
		o.Pending = func(*store.Store, store.Actor) (string, error) { return "agent-kanban: ready k2", nil }
	}
	b.store().ReleaseLease(store.Actor{By: "cli", Session: session})
	if event, text := injected(t, b.run("SessionStart", "claude", fixture(t, "probe/claude-session-start.json", vars), texts)); event != "SessionStart" || text != "Board: summary" {
		t.Fatalf("session-start injected %q %q", event, text)
	}
	if event, text := injected(t, b.run("UserPromptSubmit", "claude", fixture(t, "probe/claude-user-prompt-submit.json", vars), texts)); event != "UserPromptSubmit" || text != "agent-kanban: ready k2" {
		t.Fatalf("prompt-submit injected %q %q", event, text)
	}
}

// TestProbeCodexBrief replays codex-cli 0.158.0's SubagentStart, whose transcript_path is the
// child's rollout, already written: its session_meta.agent_path ends in the spawn's task_name.
func TestProbeCodexBrief(t *testing.T) {
	t.Setenv("AGENT_KANBAN_ROOT", "")
	base := t.TempDir()
	vars := probeVars(base)
	b := newBoardAt(t, vars["PROJECT"])
	b.add(store.NewTask{Title: "One"})
	id := b.add(store.NewTask{Title: "Probe the hooks"})
	const child = "01a10c62-d2e0-7051-a169-87478cd32d85"
	rollout := filepath.Join(vars["CODEX_SESSIONS"], "rollout-2026-10-05T09-06-05-"+child+".jsonl")
	vars["TASK_NAME"] = "k2_probe_the_hooks_gpt_6_luna"
	writeFixture(t, "probe/codex-child-rollout.jsonl", rollout, vars)
	withBrief := func(o *Options) { o.Brief = briefOf }

	start := fixture(t, "probe/codex-subagent-start.json", vars)
	var event, text string
	noLabelWait(t, func() { event, text = injected(t, b.run("SubagentStart", "codex", start, withBrief)) })
	if event != "SubagentStart" || text != "Your task card from the agent-kanban board:\nCard k2: Probe the hooks (ready)\n" {
		t.Fatalf("injected %q %q", event, text)
	}
	v, _ := b.store().Get(id)
	if v.Lane != store.InFlight || v.Card.Agent.Label != "k2_probe_the_hooks_gpt_6_luna" || v.Card.Agent.Model != "gpt-6-luna" || v.Card.Agent.Client != "codex" {
		t.Fatalf("card %s %+v", v.Lane, v.Card.Agent)
	}
	// A second agent given the same card id under another label is not the card's agent: no brief.
	other := strings.ReplaceAll(child, "d2e0", "d2e1")
	vars["TASK_NAME"] = "k2_review_gpt_6_luna"
	writeFixture(t, "probe/codex-child-rollout.jsonl", filepath.Join(vars["CODEX_SESSIONS"], "rollout-x-"+other+".jsonl"), vars)
	data, _ := os.ReadFile(filepath.Join(vars["CODEX_SESSIONS"], "rollout-x-"+other+".jsonl"))
	os.WriteFile(filepath.Join(vars["CODEX_SESSIONS"], "rollout-x-"+other+".jsonl"), bytes.ReplaceAll(data, []byte(child), []byte(other)), 0o644)
	start["agent_id"] = other
	start["transcript_path"] = filepath.Join(vars["CODEX_SESSIONS"], "rollout-x-"+other+".jsonl")
	if out := b.run("SubagentStart", "codex", start, withBrief); out != "" {
		t.Fatalf("second agent got %q", out)
	}
	// The probe's own SessionStart and UserPromptSubmit payloads inject the same way.
	texts := func(o *Options) {
		o.Summary = func(*store.Store, store.Actor, string) (string, error) { return "Board: summary", nil }
		o.Pending = func(*store.Store, store.Actor) (string, error) { return "agent-kanban: ready k3", nil }
	}
	if event, text := injected(t, b.run("SessionStart", "codex", fixture(t, "probe/codex-session-start.json", vars), texts)); event != "SessionStart" || text != "Board: summary" {
		t.Fatalf("session-start injected %q %q", event, text)
	}
	if event, text := injected(t, b.run("UserPromptSubmit", "codex", fixture(t, "probe/codex-user-prompt-submit.json", vars), texts)); event != "UserPromptSubmit" || text != "agent-kanban: ready k3" {
		t.Fatalf("prompt-submit injected %q %q", event, text)
	}
	// SubagentStop's final message: no VERIFY line in the probe's, so nothing recorded.
	stop := fixture(t, "probe/codex-subagent-stop.json", vars)
	stop["agent_id"] = child
	b.run("SubagentStop", "codex", stop, nil)
	if n := len(b.events("verify.result")); n != 0 {
		t.Fatalf("%d verify results from %q", n, stop["last_assistant_message"])
	}
}

// TestBriefTargets: which agents get a card's brief, and the stop text for cards they must not work.
func TestBriefTargets(t *testing.T) {
	b := newBoard(t)
	old := metaWait
	metaWait = 0
	defer func() { metaWait = old }()
	tp := filepath.Join(b.root, "transcripts", "orch.jsonl")
	spawn := func(agentID, label string) string {
		b.t.Helper()
		b.meta("orch", agentID, map[string]any{"name": label, "model": "haiku"})
		return b.run("SubagentStart", "claude", map[string]any{"session_id": "orch", "transcript_path": tp,
			"cwd": b.root, "agent_id": agentID}, func(o *Options) { o.Brief = briefOf })
	}
	b.add(store.NewTask{Title: "Ready one"})
	b.add(store.NewTask{Title: "Shaping", Draft: true})
	manual := b.add(store.NewTask{Title: "Started by hand"})
	if _, err := b.store().Start(store.Actor{By: "cli", Session: "orch", Client: "claude"}, manual,
		store.AgentRef{Label: "free-form-label", Model: "sonnet", Client: "claude"}, ""); err != nil {
		t.Fatal(err)
	}
	// Started by hand under a mistyped label, with no agent on it yet: the agent spawned for it gets it.
	typo := b.add(store.NewTask{Title: "Typo"})
	if _, err := b.store().Start(store.Actor{By: "cli", Session: "orch", Client: "claude"}, typo,
		store.AgentRef{Label: "k4_typo_haiku", Model: "haiku", Client: "claude"}, ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ agent, label, want string }{
		{"a1", "k1-ready-one-haiku", "Card k1: Ready one (ready)\n"},
		{"a2", "k1-ready-one-review", ""},                                   // k1 is in flight as a1's label now
		{"a3", "k2-shaping-haiku", "Card k2: Shaping (ready)\n"},            // the cli renders the stop text
		{"a4", "free-form-label", "Card k3: Started by hand (in_flight)\n"}, // rule 2: the In flight card's label
		{"a5", "k99-ghost-haiku", "missing"},
		{"a6", "helper-haiku", ""},
		{"a7", "k4-typo-haiku", "Card k4: Typo (in_flight)\n"},
		{"a8", "k4-typo-review", ""}, // a7 is working on it now
	} {
		_, text := injected(t, spawn(c.agent, c.label))
		want := ""
		if c.want != "" {
			want = briefIntro + c.want
		}
		if text != want {
			t.Errorf("%s (%s): got %q, want %q", c.agent, c.label, text, want)
		}
	}
}

// TestUnnamedClaudeSpawn: an orchestrator left the Agent name out (the probe saw haiku do it), so
// the meta file has no label. The hook does not wait for one; it reads the card from the agent's
// own prompt, the board's spawn line, and goes on as for a label: start, brief, mapping.
func TestUnnamedClaudeSpawn(t *testing.T) {
	b := newBoard(t)
	b.add(store.NewTask{Title: "One"})
	id := b.add(store.NewTask{Title: "Add a hello file"})
	subagents := filepath.Join(b.root, "transcripts", "orch", "subagents")
	os.MkdirAll(subagents, 0o755)
	os.WriteFile(filepath.Join(subagents, "agent-u1.meta.json"), []byte(`{"agentType":"claude","description":"[haiku] Add a hello file","spawnDepth":1}`), 0o644)
	os.WriteFile(filepath.Join(subagents, "agent-u1.jsonl"), []byte(`{"parentUuid":null,"isSidechain":true,"agentId":"u1","type":"user","message":{"role":"user","content":"You work card k2. Your brief is in context; if missing, run `+"`.agent-kanban/agent-kanban brief k2`"+` with the Bash tool."}}`+"\n"), 0o644)
	label := func(o *Options) {
		o.Brief = briefOf
		o.Label = func(c *store.Card, model, client string) string {
			return "k" + strconv.Itoa(c.ID) + "-derived-" + model + "-" + client
		}
	}
	payload := map[string]any{"session_id": "orch", "transcript_path": filepath.Join(b.root, "transcripts", "orch.jsonl"),
		"cwd": b.root, "agent_id": "u1", "agent_type": "claude"}
	var text string
	noLabelWait(t, func() { _, text = injected(t, b.run("SubagentStart", "claude", payload, label)) })
	if text != briefIntro+"Card k2: Add a hello file (ready)\n" {
		t.Fatalf("injected %q", text)
	}
	v, _ := b.store().Get(id)
	if v.Lane != store.InFlight || v.Card.Agent.Label != "k2-derived-haiku-claude" || v.Card.Agent.Model != "haiku" {
		t.Fatalf("card %s %+v", v.Lane, v.Card.Agent)
	}
	if a := b.agent("claude:u1"); a == nil || a.Card != id || a.Label != "k2-derived-haiku-claude" {
		t.Fatalf("agent %+v", a)
	}

	// The prompt as content parts works too; a prompt that is not the board's spawn line, or no
	// transcript at all, labels nothing.
	os.WriteFile(filepath.Join(subagents, "agent-u2.meta.json"), []byte(`{"agentType":"claude"}`), 0o644)
	os.WriteFile(filepath.Join(subagents, "agent-u2.jsonl"), []byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"You work card k1. Your brief is in context."}]}}`+"\n"), 0o644)
	payload["agent_id"] = "u2"
	if _, text := injected(t, b.run("SubagentStart", "claude", payload, label)); text != briefIntro+"Card k1: One (ready)\n" {
		t.Fatalf("content parts: %q", text)
	}
	os.WriteFile(filepath.Join(subagents, "agent-u3.meta.json"), []byte(`{"agentType":"claude"}`), 0o644)
	os.WriteFile(filepath.Join(subagents, "agent-u3.jsonl"), []byte(`{"type":"user","message":{"content":"Please look at card k1 for me."}}`+"\n"), 0o644)
	payload["agent_id"] = "u3"
	if out := b.run("SubagentStart", "claude", payload, label); out != "" {
		t.Fatalf("free-form prompt got %q", out)
	}
	if a := b.agent("claude:u3"); a == nil || a.Label != "" {
		t.Fatalf("free-form agent %+v", a)
	}

	// The smoke run saw Claude write both files about 830 ms after the hook fired: the hook waits
	// for them.
	third := b.add(store.NewTask{Title: "Late files"})
	go func() {
		time.Sleep(600 * time.Millisecond)
		os.WriteFile(filepath.Join(subagents, "agent-u4.jsonl"), []byte(`{"type":"user","message":{"content":"You work card k`+strconv.Itoa(third)+`. Your brief is in context."}}`+"\n"), 0o644)
		os.WriteFile(filepath.Join(subagents, "agent-u4.meta.json"), []byte(`{"agentType":"claude","description":"[sonnet] late"}`), 0o644)
	}()
	payload["agent_id"] = "u4"
	if _, text := injected(t, b.run("SubagentStart", "claude", payload, label)); text != briefIntro+"Card k3: Late files (ready)\n" {
		t.Fatalf("late files: %q", text)
	}
	if v, _ := b.store().Get(third); v.Lane != store.InFlight || v.Card.Agent.Label != "k3-derived-sonnet-claude" {
		t.Fatalf("late card %s %+v", v.Lane, v.Card.Agent)
	}
}

// TestClaudeSpawnFromParent: Claude Code 2.1.289 writes the agent's meta file only after the
// SubagentStart hooks return, so the hook finds the spawning Agent call in the parent's
// transcript instead (recorded in the smoke run: hook at .991, meta file 2.03 s later).
func TestClaudeSpawnFromParent(t *testing.T) {
	b := newBoard(t)
	b.add(store.NewTask{Title: "One"})
	b.add(store.NewTask{Title: "Two"})
	b.add(store.NewTask{Title: "Three"})
	parent := filepath.Join(b.root, "transcripts", "orch.jsonl")
	os.MkdirAll(filepath.Join(b.root, "transcripts", "orch", "subagents"), 0o755)
	call := func(id, name, prompt string) string {
		in := map[string]any{"description": "[haiku] x", "prompt": prompt}
		if name != "" {
			in["name"] = name
		}
		line, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant",
			"content": []any{map[string]any{"type": "tool_use", "id": id, "name": "Agent", "input": in}}}})
		return string(line) + "\n"
	}
	launched := func(id, agent string) string {
		line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user",
			"content": []any{map[string]any{"type": "tool_result", "tool_use_id": id,
				"content": []any{map[string]any{"type": "text", "text": "Async agent launched successfully.\nagentId: " + agent + " (internal ID)"}}}}}})
		return string(line) + "\n"
	}
	write := func(lines ...string) {
		os.WriteFile(parent, []byte(`{"type":"queue-operation"}`+"\n"+strings.Join(lines, "")), 0o644)
	}
	opts := func(o *Options) {
		o.Brief = briefOf
		o.Label = func(c *store.Card, model, client string) string {
			return "k" + strconv.Itoa(c.ID) + "-derived-" + model
		}
	}
	spawn := func(agent string) string {
		t.Helper()
		_, text := injected(t, b.run("SubagentStart", "claude", map[string]any{"session_id": "orch", "transcript_path": parent,
			"cwd": b.root, "agent_id": agent, "agent_type": "general-purpose"}, opts))
		return text
	}

	// One call, named: its name is the label, at once.
	write(call("toolu_A", "k1-one-haiku", "You work card k1."))
	noLabelWait(t, func() {
		if got := spawn("x1"); got != briefIntro+"Card k1: One (ready)\n" {
			t.Fatalf("named call: %q", got)
		}
	})
	if v, _ := b.store().Get(1); v.Card.Agent == nil || v.Card.Agent.Label != "k1-one-haiku" || v.Card.Agent.Model != "haiku" {
		t.Fatalf("k1 agent %+v", v.Card.Agent)
	}
	// x1's meta file now claims toolu_A; a new unnamed call names its card in the prompt.
	os.WriteFile(filepath.Join(b.root, "transcripts", "orch", "subagents", "agent-x1.meta.json"), []byte(`{"name":"k1-one-haiku","toolUseId":"toolu_A"}`), 0o644)
	write(call("toolu_A", "k1-one-haiku", "You work card k1."), call("toolu_B", "", "You work card k2. Your brief is in context."))
	if got := spawn("x2"); got != briefIntro+"Card k2: Two (ready)\n" {
		t.Fatalf("unnamed call: %q", got)
	}
	if v, _ := b.store().Get(2); v.Card.Agent == nil || v.Card.Agent.Label != "k2-derived-haiku" {
		t.Fatalf("k2 agent %+v", v.Card.Agent)
	}
	// Two unclaimed calls at once (parallel foreground spawns): no guess.
	os.WriteFile(filepath.Join(b.root, "transcripts", "orch", "subagents", "agent-x2.meta.json"), []byte(`{"toolUseId":"toolu_B"}`), 0o644)
	old := metaWait
	metaWait = 100 * time.Millisecond
	defer func() { metaWait = old }()
	write(call("toolu_C", "k3-three-haiku", "You work card k3."), call("toolu_D", "k1-one-review", "You work card k1."))
	if got := spawn("x3"); got != "" {
		t.Fatalf("ambiguous calls: %q", got)
	}
	// A background launch result names its agent: that settles it.
	write(call("toolu_C", "k3-three-haiku", "You work card k3."), call("toolu_D", "k1-one-review", "You work card k1."), launched("toolu_C", "x4"))
	if got := spawn("x4"); got != briefIntro+"Card k3: Three (ready)\n" {
		t.Fatalf("launched call: %q", got)
	}
	// Another agent's launch result claims its call, which leaves one.
	write(call("toolu_E", "k3-three-haiku", "You work card k3."), call("toolu_F", "", "Look around."), launched("toolu_E", "x5"))
	if _, ok := (&hook{client: "claude", payload: map[string]any{"transcript_path": parent, "agent_type": "general-purpose"}}).claudeSpawn("x6"); !ok {
		t.Fatal("the one unclaimed call was not found")
	}
	// A call of another agent type is not this agent's.
	if _, ok := (&hook{client: "claude", payload: map[string]any{"transcript_path": parent, "agent_type": "Explore"}}).claudeSpawn("x6"); ok {
		t.Fatal("a general-purpose call matched an Explore agent")
	}
}

// TestClearKeepsTheLease: /clear gives the conversation a new session id while the old one's lease
// is live. session-start with source "clear" passes it on within the same client; other sources,
// other clients, and a different known pid keep the old holder.
func TestClearKeepsTheLease(t *testing.T) {
	b := newBoard(t)
	start := func(session, client, source string) {
		b.run("SessionStart", client, map[string]any{"session_id": session, "cwd": b.root, "source": source}, nil)
	}
	start("s1", "claude", "startup")
	start("s2", "claude", "startup")
	if ls, _ := b.store().Lease(); !ls.HeldBy("s1") {
		t.Fatalf("a second startup took the lease: %+v", ls)
	}
	start("s3", "codex", "clear")
	if ls, _ := b.store().Lease(); !ls.HeldBy("s1") {
		t.Fatalf("another client's clear took the lease: %+v", ls)
	}
	start("s2", "claude", "clear")
	if ls, _ := b.store().Lease(); !ls.HeldBy("s2") || ls.Client != "claude" {
		t.Fatalf("clear did not take the lease: %+v", ls)
	}
	var reasons []string
	for _, ev := range b.events("orchestrator.disconnected") {
		var d struct{ Reason, Session string }
		json.Unmarshal(ev.Data, &d)
		reasons = append(reasons, d.Session+":"+d.Reason)
	}
	if strings.Join(reasons, " ") != "s1:replaced" {
		t.Fatalf("disconnected events %v", reasons)
	}
	// Both pids known and different: another running client, which keeps it.
	st := b.store()
	if err := st.ReleaseLease(store.Actor{By: "hook", Session: "s2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcquireLease(store.Actor{By: "hook", Session: "s5", Client: "claude", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.TakeOverLease(store.Actor{By: "hook", Session: "s6", Client: "claude", PID: os.Getpid() + 1}); store.CodeOf(err) != store.CodeLeaseHeld {
		t.Fatalf("takeover across pids: %v", err)
	}
	if _, err := st.TakeOverLease(store.Actor{By: "hook", Session: "s7", Client: "claude", PID: os.Getpid()}); err != nil {
		t.Fatalf("takeover in the same process: %v", err)
	}
}

// preToolUseOut decodes a pre-tool-use output.
func preToolUseOut(t *testing.T, out string) (map[string]any, bool) {
	t.Helper()
	if out == "" {
		return nil, false
	}
	var o struct {
		HookSpecificOutput map[string]any `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &o); err != nil || strings.Count(out, "\n") != 1 {
		t.Fatalf("not one JSON object: %q", out)
	}
	if o.HookSpecificOutput["hookEventName"] != "PreToolUse" {
		t.Fatalf("event %v", o.HookSpecificOutput["hookEventName"])
	}
	if _, ok := o.HookSpecificOutput["permissionDecision"]; ok {
		t.Fatalf("pre-tool-use changed the permission decision: %q", out)
	}
	in, _ := o.HookSpecificOutput["updatedInput"].(map[string]any)
	return in, true
}

// TestPreToolUseBrief: Claude's Agent calls pass through pre-tool-use, which puts each card's
// brief into its call's prompt, starts the card, and records the call, two spawns in one message
// included. The agents map to their cards through those records once their meta files name the
// calls, with no SubagentStart wait and no second brief.
func TestPreToolUseBrief(t *testing.T) {
	b := newBoard(t)
	b.add(store.NewTask{Title: "One"})
	b.add(store.NewTask{Title: "Two"})
	parent := filepath.Join(b.root, "transcripts", "orch.jsonl")
	subagents := filepath.Join(b.root, "transcripts", "orch", "subagents")
	os.MkdirAll(subagents, 0o755)
	opts := func(o *Options) {
		o.Brief = briefOf
		o.Label = func(c *store.Card, model, client string) string {
			return "k" + strconv.Itoa(c.ID) + "-derived-" + model
		}
	}
	pre := func(id string, input map[string]any) string {
		t.Helper()
		return b.run("PreToolUse", "claude", map[string]any{"session_id": "orch", "transcript_path": parent, "cwd": b.root,
			"hook_event_name": "PreToolUse", "tool_name": "Agent", "tool_input": input, "tool_use_id": id}, opts)
	}
	// Two spawns in one message: one named, one with only the board's prompt.
	outA := pre("toolu_A", map[string]any{"description": "[haiku] One", "name": "k1-one-haiku", "model": "haiku",
		"prompt": "You work card k1. Your brief is in context; if missing, run `brief 1`.", "isolation": "worktree", "run_in_background": true})
	outB := pre("toolu_B", map[string]any{"description": "[sonnet] Two", "prompt": "You work card k2. Your brief is in context."})
	inA, ok := preToolUseOut(t, outA)
	if !ok || inA["prompt"] != "You work card k1. Your brief is in context; if missing, run `brief 1`.\n\n"+briefIntro+"Card k1: One (ready)\n" ||
		inA["name"] != "k1-one-haiku" || inA["isolation"] != "worktree" || inA["run_in_background"] != true || inA["model"] != "haiku" || inA["description"] != "[haiku] One" {
		t.Fatalf("call A: %q", outA)
	}
	inB, ok := preToolUseOut(t, outB)
	if !ok || inB["prompt"] != "You work card k2. Your brief is in context.\n\n"+briefIntro+"Card k2: Two (ready)\n" || inB["name"] != nil {
		t.Fatalf("call B: %q", outB)
	}
	for id, want := range map[int][2]string{1: {"k1-one-haiku", "haiku"}, 2: {"k2-derived-sonnet", "sonnet"}} {
		if v, _ := b.store().Get(id); v.Lane != store.InFlight || v.Card.Agent.Label != want[0] || v.Card.Agent.Model != want[1] || v.Card.Agent.Client != "claude" {
			t.Fatalf("k%d: %s %+v", id, v.Lane, v.Card.Agent)
		}
	}
	if s, ok := (&hook{st: b.store()}).stash("toolu_B"); !ok || s.Card != 2 || s.Label != "k2-derived-sonnet" || s.Session != "orch" {
		t.Fatalf("stash %+v", s)
	}

	// Both agents start before their meta files exist (Claude Code 2.1.289): no wait, no injection.
	write := func(lines ...string) {
		var b strings.Builder
		for _, l := range lines {
			b.WriteString(l + "\n")
		}
		os.WriteFile(parent, []byte(b.String()), 0o644)
	}
	call := func(id string, in map[string]any) string {
		line, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": id, "name": "Agent", "input": in}}}})
		return string(line)
	}
	write(call("toolu_A", inA), call("toolu_B", inB))
	noLabelWait(t, func() {
		for _, agent := range []string{"x1", "x2"} {
			if out := b.run("SubagentStart", "claude", map[string]any{"session_id": "orch", "transcript_path": parent, "cwd": b.root,
				"agent_id": agent, "agent_type": "general-purpose"}, opts); out != "" {
				t.Fatalf("SubagentStart injected a second brief: %q", out)
			}
		}
	})
	// Their meta files arrive; the first tool call of each maps it through the record.
	os.WriteFile(filepath.Join(subagents, "agent-x1.meta.json"), []byte(`{"name":"k1-one-haiku","toolUseId":"toolu_A"}`), 0o644)
	os.WriteFile(filepath.Join(subagents, "agent-x2.meta.json"), []byte(`{"description":"[sonnet] Two","toolUseId":"toolu_B"}`), 0o644)
	b.now = t0.Add(5 * time.Second)
	for agent, want := range map[string]int{"x1": 1, "x2": 2} {
		b.run("PostToolUse", "claude", map[string]any{"session_id": "orch", "transcript_path": parent, "cwd": b.root,
			"agent_id": agent, "tool_name": "Bash"}, opts)
		if a := b.agent("claude:" + agent); a == nil || a.Card != want {
			t.Fatalf("%s mapped to %+v", agent, a)
		}
	}
	if log := b.errorsLog(); log != "" {
		t.Fatalf("hook errors: %s", log)
	}

	// Calls for no card, other tools, Codex, and a subagent's own spawns print nothing.
	if out := pre("toolu_C", map[string]any{"name": "helper-haiku", "prompt": "Look around."}); out != "" {
		t.Fatalf("helper call: %q", out)
	}
	if _, ok := (&hook{st: b.store()}).stash("toolu_C"); ok {
		t.Fatal("a call for no card was recorded")
	}
	for _, mod := range []map[string]any{{"tool_name": "Bash"}, {"agent_id": "x1"}} {
		payload := map[string]any{"session_id": "orch", "cwd": b.root, "tool_name": "Agent", "tool_use_id": "toolu_D",
			"tool_input": map[string]any{"name": "k1-one-haiku", "prompt": "p"}}
		for k, v := range mod {
			payload[k] = v
		}
		if out := b.run("PreToolUse", "claude", payload, opts); out != "" {
			t.Fatalf("%v printed %q", mod, out)
		}
	}
	if out := b.run("PreToolUse", "codex", map[string]any{"session_id": "orch", "cwd": b.root, "tool_name": "Agent",
		"tool_input": map[string]any{"name": "k1-one-haiku", "prompt": "p"}}, opts); out != "" {
		t.Fatalf("codex printed %q", out)
	}
}

// TestProbePreToolUse replays the probe's Claude PreToolUse payload: every field of the call
// survives, and only the prompt gains the brief.
func TestProbePreToolUse(t *testing.T) {
	t.Setenv("AGENT_KANBAN_ROOT", "")
	base := t.TempDir()
	vars := probeVars(base)
	b := newBoardAt(t, vars["PROJECT"])
	b.add(store.NewTask{Title: "Probe the hooks"})
	payload := fixture(t, "probe/claude-pre-tool-use-agent.json", vars)
	opts := func(o *Options) { o.Brief = briefOf }
	if out := b.run("PreToolUse", "claude", payload, opts); out != "" {
		t.Fatalf("the probe's own call (probe-haiku) is for no card: %q", out)
	}
	input := payload["tool_input"].(map[string]any)
	input["name"] = "k1-probe-the-hooks-haiku"
	in, ok := preToolUseOut(t, b.run("PreToolUse", "claude", payload, opts))
	if !ok || in["description"] != "[haiku] probe" || in["model"] != "haiku" || in["run_in_background"] != false ||
		in["name"] != "k1-probe-the-hooks-haiku" || !strings.HasPrefix(in["prompt"].(string), input["prompt"].(string)+"\n\n"+briefIntro+"Card k1:") {
		t.Fatalf("updatedInput %v", in)
	}
}

// TestLabelBackfill is the parallel smoke's first agent: its SubagentStart came before the second
// call's PreToolUse, while its own call was not yet claimed, so it mapped by timing with no label.
// Its first tool call, once the meta file is there, records the label inside the 30 s throttle.
func TestLabelBackfill(t *testing.T) {
	b := newBoard(t)
	b.add(store.NewTask{Title: "One"})
	parent := filepath.Join(b.root, "transcripts", "orch.jsonl")
	subagents := filepath.Join(b.root, "transcripts", "orch", "subagents")
	os.MkdirAll(subagents, 0o755)
	opts := func(o *Options) { o.Brief = briefOf }
	b.run("PreToolUse", "claude", map[string]any{"session_id": "orch", "cwd": b.root, "tool_name": "Agent", "tool_use_id": "toolu_A",
		"tool_input": map[string]any{"name": "k1-one-haiku", "model": "haiku", "prompt": "You work card k1."}}, opts)
	b.run("SubagentStart", "claude", map[string]any{"session_id": "orch", "transcript_path": parent, "cwd": b.root,
		"agent_id": "x1", "agent_type": "general-purpose"}, opts)
	if a := b.agent("claude:x1"); a == nil || a.Card != 1 || a.Label != "" {
		t.Fatalf("at start %+v", a)
	}
	os.WriteFile(filepath.Join(subagents, "agent-x1.meta.json"), []byte(`{"name":"k1-one-haiku","model":"haiku","toolUseId":"toolu_A"}`), 0o644)
	b.now = t0.Add(5 * time.Second)
	b.run("PostToolUse", "claude", map[string]any{"session_id": "orch", "transcript_path": parent, "cwd": b.root,
		"agent_id": "x1", "tool_name": "Bash"}, opts)
	if a := b.agent("claude:x1"); a == nil || a.Card != 1 || a.Label != "k1-one-haiku" || a.Model != "haiku" {
		t.Fatalf("after its first tool call %+v", a)
	}
	if n := len(b.events("agent.started")); n != 1 {
		t.Fatalf("%d agent.started events for one agent on one card", n)
	}
}
