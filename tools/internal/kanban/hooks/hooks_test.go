package hooks

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

var t0 = time.Date(2026, 10, 2, 14, 0, 0, 0, time.UTC)

// env is a fake environment.
type env map[string]string

func (e env) get(k string) string { return e[k] }

func (e env) list() []string {
	var out []string
	for k, v := range e {
		out = append(out, k+"="+v)
	}
	return out
}

// board is a scratch project with a board.
type board struct {
	t    *testing.T
	root string
	now  time.Time
	env  env
	ups  int32
}

func newBoard(t *testing.T) *board {
	t.Helper()
	t.Setenv("AGENT_KANBAN_ROOT", "")
	root := filepath.Join(t.TempDir(), "proj")
	return newBoardAt(t, root)
}

func newBoardAt(t *testing.T, root string) *board {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Init(root, store.InitOptions{Now: func() time.Time { return t0 }}); err != nil {
		t.Fatal(err)
	}
	return &board{t: t, root: root, now: t0, env: env{}}
}

func (b *board) store() *store.Store {
	b.t.Helper()
	st, err := store.Open(b.root)
	if err != nil {
		b.t.Fatal(err)
	}
	st.Now = func() time.Time { return b.now }
	return st
}

// hook runs one event with a payload (a map, a string, or nil).
func (b *board) hook(event, client string, payload any) {
	b.t.Helper()
	var raw []byte
	switch p := payload.(type) {
	case nil:
	case string:
		raw = []byte(p)
	default:
		raw, _ = json.Marshal(p)
	}
	Run(Options{Event: event, Client: client, Stdin: bytes.NewReader(raw), Cwd: b.root, Deadline: time.Minute,
		Now: func() time.Time { return b.now }, Getenv: b.env.get, Environ: b.env.list,
		Up: func(*store.Store) { atomic.AddInt32(&b.ups, 1) }})
}

// task adds a ready task and, with a label, starts it as session orch.
func (b *board) task(title, label, client string) int {
	b.t.Helper()
	st := b.store()
	v, err := st.Add(store.Actor{By: "cli"}, store.NewTask{Title: title, Goal: "g", DoneWhen: []string{"d"}})
	if err != nil {
		b.t.Fatal(err)
	}
	if label != "" {
		if _, err := st.Start(store.Actor{By: "cli", Session: "orch", Client: client}, v.Card.ID,
			store.AgentRef{Label: label, Model: "sonnet", Client: client}, ""); err != nil {
			b.t.Fatal(err)
		}
	}
	return v.Card.ID
}

func (b *board) events(typ string) []store.Event {
	b.t.Helper()
	evs, err := b.store().ReadEvents(0)
	if err != nil {
		b.t.Fatal(err)
	}
	var out []store.Event
	for _, ev := range evs {
		if typ == "" || ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func (b *board) agent(key string) *store.LiveAgent { return b.store().PeekLive().Agents[key] }

// meta writes a Claude subagent meta file and returns the session transcript path.
func (b *board) meta(session, agentID string, fields map[string]any) string {
	b.t.Helper()
	dir := filepath.Join(b.root, "transcripts", session, "subagents")
	os.MkdirAll(dir, 0o755)
	data, _ := json.Marshal(fields)
	if err := os.WriteFile(filepath.Join(dir, "agent-"+agentID+".meta.json"), data, 0o644); err != nil {
		b.t.Fatal(err)
	}
	return filepath.Join(b.root, "transcripts", session+".jsonl")
}

func TestNormalizeAndDetect(t *testing.T) {
	for _, e := range []string{"SubagentStart", "subagent-start", "subagent_start", " SUBAGENT-START "} {
		if NormalizeEvent(e) != "subagentstart" {
			t.Errorf("%q normalizes to %q", e, NormalizeEvent(e))
		}
	}
	none := env{}
	if c := DetectClient("Codex", none.get, nil); c != "codex" {
		t.Errorf("flag: %s", c)
	}
	if c := DetectClient("", env{"CLAUDECODE": "1"}.get, nil); c != "claude" {
		t.Errorf("CLAUDECODE: %s", c)
	}
	if c := DetectClient("", env{"CLAUDE_PROJECT_DIR": "/p"}.get, []string{"CODEX_HOME=/c"}); c != "claude" {
		t.Errorf("CLAUDE_PROJECT_DIR: %s", c)
	}
	if c := DetectClient("", none.get, []string{"PATH=/bin", "CODEX_HOME=/c"}); c != "codex" {
		t.Errorf("CODEX_: %s", c)
	}
	if c := DetectClient("vim", none.get, []string{"PATH=/bin"}); c != "unknown" {
		t.Errorf("nothing: %s", c)
	}
}

func TestClaudeSubagentLifecycle(t *testing.T) {
	b := newBoard(t)
	id := b.task("Fix login", "k1-fix-login-sonnet", "claude")
	tp := b.meta("orch", "a1", map[string]any{"name": "k1-fix-login-sonnet", "model": "sonnet",
		"agentType": "general-purpose", "description": "[sonnet] fix login"})
	base := map[string]any{"session_id": "orch", "prompt_id": "p", "transcript_path": tp, "cwd": b.root,
		"scratchpad_dir": "/x", "permission_mode": "default", "effort": map[string]any{"level": "high"}}
	with := func(extra map[string]any) map[string]any {
		m := map[string]any{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	b.now = t0.Add(10 * time.Second)
	b.hook("SubagentStart", "claude", with(map[string]any{"hook_event_name": "SubagentStart", "agent_id": "a1", "agent_type": "general-purpose"}))
	a := b.agent("claude:a1")
	if a == nil || a.Card != id || a.Label != "k1-fix-login-sonnet" || a.Model != "sonnet" || a.AgentType != "general-purpose" || a.Session != "orch" {
		t.Fatalf("agent %+v", a)
	}
	started := b.events("agent.started")
	if len(started) != 1 || started[0].Card != id || !bytes.Contains(started[0].Data, []byte(`"view"`)) {
		t.Fatalf("agent.started %+v", started)
	}
	v, _ := b.store().Get(id)
	if len(v.Live.Agents) != 1 || v.Live.Agents[0].Key != "claude:a1" {
		t.Fatalf("card agents %+v", v.Live.Agents)
	}

	// Tool calls: at most one activity update per agent per 10 s, with the tool and its target.
	tool := with(map[string]any{"hook_event_name": "PostToolUse", "agent_id": "a1", "agent_type": "general-purpose",
		"tool_name": "Bash", "tool_input": map[string]any{"command": "cd src && go test ./... -count=1"}, "tool_response": "ok"})
	b.now = t0.Add(15 * time.Second)
	b.hook("PostToolUse", "claude", tool)
	if n := len(b.events("agent.activity")); n != 0 {
		t.Fatalf("%d activity events inside 10 s of the start", n)
	}
	b.now = t0.Add(21 * time.Second)
	b.hook("post-tool-use", "claude", tool)
	acts := b.events("agent.activity")
	if len(acts) != 1 || acts[0].Card != id || !strings.Contains(string(acts[0].Data), `"tool":"Bash"`) || !strings.Contains(string(acts[0].Data), `"target":"go test"`) {
		t.Fatalf("activity %+v", acts)
	}
	b.now = t0.Add(28 * time.Second)
	b.hook("post_tool_use", "claude", tool)
	if n := len(b.events("agent.activity")); n != 1 {
		t.Fatalf("%d activity events, want 1", n)
	}
	if got := b.agent("claude:a1"); got.LastSeen != "2026-10-02T14:00:21.000Z" || got.LastTool != "Bash" || got.LastTarget != "go test" {
		t.Fatalf("agent %+v", got)
	}

	b.now = t0.Add(90 * time.Second)
	b.hook("SubagentStop", "claude", with(map[string]any{"hook_event_name": "SubagentStop", "agent_id": "a1",
		"agent_type": "general-purpose", "last_assistant_message": "done"}))
	a = b.agent("claude:a1")
	if a.Stopped == nil || *a.Stopped != "2026-10-02T14:01:30.000Z" {
		t.Fatalf("stopped %+v", a)
	}
	if stops := b.events("agent.stopped"); len(stops) != 1 || stops[0].Card != id {
		t.Fatalf("agent.stopped %+v", stops)
	}
}

func TestClaudeMetaBesideAgentTranscript(t *testing.T) {
	b := newBoard(t)
	id := b.task("Docs", "k1-docs-haiku", "claude")
	dir := filepath.Join(b.root, "elsewhere")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "agent-z9.meta.json"), []byte(`{"name":"k1-docs-haiku","model":"haiku","agentType":"Explore"}`), 0o644)
	b.hook("SubagentStart", "claude", map[string]any{"session_id": "orch", "cwd": b.root, "agent_id": "z9",
		"agent_transcript_path": filepath.Join(dir, "agent-z9.jsonl"), "transcript_path": filepath.Join(b.root, "nope.jsonl")})
	if a := b.agent("claude:z9"); a == nil || a.Card != id || a.Model != "haiku" || a.AgentType != "Explore" {
		t.Fatalf("agent %+v", a)
	}
}

func TestMapAgentRules(t *testing.T) {
	b := newBoard(t)
	k1 := b.task("One", "free-form-label", "claude")
	b.now = t0.Add(5 * time.Minute)
	k2 := b.task("Two", "k2-two-sonnet", "claude")
	k3 := b.task("Three", "", "")
	sn, _ := b.store().Snapshot()
	l := b.store().PeekLive()
	now := b.now.Add(30 * time.Second)
	for _, c := range []struct {
		name, client, label string
		want                int
	}{
		{"k prefix, any lane", "claude", "k3_three_sonnet", k3},
		{"k prefix, case-insensitive", "claude", "K2-two-sonnet", k2},
		{"missing card falls through to the label", "claude", "k99-ghost", k2},
		{"label equals an in flight agent label", "claude", "free-form-label", k1},
		{"the one recent card of this client", "claude", "", k2},
		{"no recent card for this client", "codex", "", 0},
	} {
		if got := mapAgent(sn, l, c.client, c.label, "claude:x", now); got != c.want {
			t.Errorf("%s: got k%d, want k%d", c.name, got, c.want)
		}
	}
	// Two recent cards make rule 3 ambiguous; a card whose agent is already mapped is taken.
	b.task("Four", "k4-four-sonnet", "claude")
	sn, _ = b.store().Snapshot()
	if got := mapAgent(sn, l, "claude", "", "claude:x", now); got != 0 {
		t.Errorf("ambiguous: got k%d", got)
	}
	l.Agents["claude:other"] = &store.LiveAgent{Card: 4, Started: stamp(b.now)}
	if got := mapAgent(sn, l, "claude", "", "claude:x", now); got != k2 {
		t.Errorf("with k4 taken: got k%d, want k%d", got, k2)
	}
	// The agent's own entry never counts as the card's other agent.
	if got := mapAgent(sn, l, "claude", "", "claude:other", now); got != 0 {
		t.Errorf("own entry: got k%d", got)
	}
	// Past 120 s nothing maps by timing.
	if got := mapAgent(sn, l, "claude", "", "claude:x", now.Add(2*time.Minute)); got != 0 {
		t.Errorf("late: got k%d", got)
	}
}

func TestMappingRetriedUntilLabelled(t *testing.T) {
	b := newBoard(t)
	b.task("One", "k1-one-sonnet", "claude")
	b.task("Two", "k2-two-sonnet", "claude")
	tp := filepath.Join(b.root, "transcripts", "orch.jsonl")
	payload := map[string]any{"session_id": "orch", "transcript_path": tp, "cwd": b.root, "agent_id": "q1"}
	b.hook("SubagentStart", "claude", payload)
	if a := b.agent("claude:q1"); a == nil || a.Card != 0 {
		t.Fatalf("unlabelled agent with two candidates: %+v", a)
	}
	if bv, _ := b.store().Snapshot(); bv.BoardView().UnmappedAgents != 1 {
		t.Fatal("not counted as unmapped")
	}
	// Still unmapped and nothing new: a tool call inside 10 s writes nothing.
	payload["tool_name"] = "Read"
	b.now = t0.Add(5 * time.Second)
	before := len(b.events(""))
	b.hook("PostToolUse", "claude", payload)
	if a := b.agent("claude:q1"); a.Card != 0 || len(b.events("")) != before {
		t.Fatalf("unmapped tool call wrote: %+v", a)
	}
	// Unmapped agents skip the 10 s throttle: the next tool call maps it once the label exists.
	b.meta("orch", "q1", map[string]any{"name": "k2-two-sonnet", "model": "sonnet"})
	b.now = t0.Add(8 * time.Second)
	b.hook("PostToolUse", "claude", payload)
	if a := b.agent("claude:q1"); a.Card != 2 || a.Label != "k2-two-sonnet" {
		t.Fatalf("after retry: %+v", a)
	}
	if n := len(b.events("agent.activity")); n != 0 {
		t.Fatalf("%d activity events inside 10 s", n)
	}
	if evs := b.events("agent.started"); len(evs) != 2 || evs[1].Card != 2 {
		t.Fatalf("mapping did not announce the agent on its card: %+v", evs)
	}
	// A tool call from an agent no SubagentStart announced creates it.
	b.meta("orch", "q2", map[string]any{"name": "k1-one-sonnet"})
	b.hook("PostToolUse", "claude", map[string]any{"session_id": "orch", "transcript_path": tp, "cwd": b.root, "agent_id": "q2", "tool_name": "Edit"})
	if a := b.agent("claude:q2"); a == nil || a.Card != 1 {
		t.Fatalf("unannounced agent %+v", a)
	}
	if n := len(b.events("agent.started")); n != 3 {
		t.Fatalf("%d agent.started events, want 3", n)
	}
}

func TestCodexShapes(t *testing.T) {
	b := newBoard(t)
	b.task("Fix login", "k1_fix_login_gpt_5_5", "codex")
	b.hook("subagent-start", "codex", map[string]any{"session_id": "s1", "child_thread_id": "c9",
		"task_name": "k1_fix_login_gpt_5_5", "model": "gpt-5.5", "role": "worker", "cwd": b.root,
		"something_new": map[string]any{"nested": []any{1, "x"}}, "turn_id": 7})
	if a := b.agent("codex:c9"); a == nil || a.Card != 1 || a.Model != "gpt-5.5" || a.AgentType != "worker" || a.Session != "s1" {
		t.Fatalf("codex agent %+v", a)
	}
	// Only thread ids: the child's thread is the agent when it differs from the session.
	b.hook("SubagentStart", "codex", map[string]any{"conversation_id": "s1", "thread_id": "c10", "agent_name": "k1_helper", "cwd": b.root})
	if a := b.agent("codex:c10"); a == nil || a.Card != 1 || a.Label != "k1_helper" || a.Session != "s1" {
		t.Fatalf("thread-only agent %+v", a)
	}
	b.now = t0.Add(time.Minute)
	b.hook("PostToolUse", "codex", map[string]any{"thread_id": "s1", "subagent_id": "c9", "tool": "shell", "cwd": b.root})
	acts := b.events("agent.activity")
	if len(acts) != 1 || !strings.Contains(string(acts[0].Data), `"tool":"shell"`) {
		t.Fatalf("codex activity %+v", acts)
	}
	b.hook("SubagentStop", "codex", map[string]any{"session_id": "s1", "agent_id": "c9", "cwd": b.root})
	if a := b.agent("codex:c9"); a.Stopped == nil {
		t.Fatal("codex agent not stopped")
	}
	// A tool call with nothing but the main thread is the main session: no agent appears.
	b.hook("PostToolUse", "codex", map[string]any{"thread_id": "s1", "tool_name": "shell", "cwd": b.root})
	if n := len(b.store().PeekLive().Agents); n != 2 {
		t.Fatalf("%d agents", n)
	}
}

func TestSessionLease(t *testing.T) {
	b := newBoard(t)
	b.hook("SessionStart", "claude", map[string]any{"session_id": "s1", "source": "startup", "cwd": b.root})
	ls, _ := b.store().Lease()
	if !ls.HeldBy("s1") || ls.Client != "claude" || b.ups != 1 {
		t.Fatalf("lease %+v ups %d", ls, b.ups)
	}
	// A second session still brings the board up, but the lease stays put and nothing is logged.
	b.hook("session-start", "claude", map[string]any{"session_id": "s2", "cwd": b.root})
	if ls, _ := b.store().Lease(); !ls.HeldBy("s1") || b.ups != 2 {
		t.Fatalf("lease %+v ups %d", ls, b.ups)
	}
	if _, err := os.Stat(filepath.Join(b.root, ".agent-kanban", "runtime", "hook-errors.log")); err == nil {
		t.Fatal("a held lease was logged as a failure")
	}
	heartbeat := func() string {
		var l store.Lease
		b.store().ReadRuntime("orchestrator.json", &l)
		return l.Heartbeat
	}
	// Main-session tool calls heartbeat at most once a minute; Stop heartbeats.
	main := map[string]any{"session_id": "s1", "cwd": b.root, "tool_name": "Bash"}
	b.now = t0.Add(45 * time.Second)
	b.hook("PostToolUse", "claude", main)
	if heartbeat() != "2026-10-02T14:00:00.000Z" {
		t.Fatalf("heartbeat moved inside a minute: %s", heartbeat())
	}
	b.now = t0.Add(61 * time.Second)
	b.hook("PostToolUse", "claude", main)
	if heartbeat() != "2026-10-02T14:01:01.000Z" {
		t.Fatalf("heartbeat %s", heartbeat())
	}
	b.now = t0.Add(5 * time.Minute)
	b.hook("Stop", "claude", map[string]any{"session_id": "s1", "cwd": b.root})
	if heartbeat() != "2026-10-02T14:05:00.000Z" {
		t.Fatalf("stop heartbeat %s", heartbeat())
	}
	b.hook("SessionEnd", "claude", map[string]any{"session_id": "s2", "cwd": b.root})
	if ls, _ := b.store().Lease(); !ls.HeldBy("s1") {
		t.Fatal("another session released the lease")
	}
	b.hook("SessionEnd", "claude", map[string]any{"session_id": "s1", "cwd": b.root, "reason": "exit"})
	if ls, _ := b.store().Lease(); ls.Connected {
		t.Fatalf("lease still held: %+v", ls)
	}
	// AGENT_KANBAN_SESSION names the session for hooks and the CLI alike.
	b.env["AGENT_KANBAN_SESSION"] = "pinned"
	b.hook("SessionStart", "claude", map[string]any{"session_id": "s3", "cwd": b.root})
	if ls, _ := b.store().Lease(); !ls.HeldBy("pinned") {
		t.Fatalf("lease %+v", ls)
	}
}

// gitWorktree lays out a main checkout and a linked worktree the way git does.
func gitWorktree(t *testing.T, base, branchRef string) (main, wt string) {
	t.Helper()
	main, wt = filepath.Join(base, "main"), filepath.Join(base, "wt")
	gitdir := filepath.Join(main, ".git", "worktrees", "wt")
	os.MkdirAll(gitdir, 0o755)
	os.MkdirAll(filepath.Join(wt, "pkg"), 0o755)
	os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("../..\n"), 0o644)
	os.WriteFile(filepath.Join(gitdir, "HEAD"), []byte(branchRef+"\n"), 0o644)
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.ToSlash(gitdir)+"\n"), 0o644)
	return main, wt
}

func TestBranchAutoFill(t *testing.T) {
	t.Setenv("AGENT_KANBAN_ROOT", "")
	main, wt := gitWorktree(t, t.TempDir(), "ref: refs/heads/worktree-agent-a1")
	common := filepath.Join(main, ".git")
	// Real branches: one loose ref, one packed.
	os.MkdirAll(filepath.Join(common, "refs", "heads", "feat"), 0o755)
	os.WriteFile(filepath.Join(common, "refs", "heads", "feat", "two"), []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644)
	os.WriteFile(filepath.Join(common, "packed-refs"), []byte("# pack-refs with: peeled fully-peeled sorted\r\n"+
		"89abcdef0123456789abcdef0123456789abcdef refs/heads/feat/packed\r\n^0123456789abcdef0123456789abcdef01234567\r\n"), 0o644)
	b := newBoardAt(t, main)
	k1 := b.task("One", "k1-one-sonnet", "claude")
	k2 := b.task("Two", "k2-two-sonnet", "claude")
	k3 := b.task("Three", "k3-three-sonnet", "claude")
	k4 := b.task("Four", "k4-four-sonnet", "claude")
	for id, br := range map[int]string{k2: "feat/two", k3: "feat/packed", k4: "k4-made-up"} {
		if _, err := b.store().Edit(store.Actor{By: "cli"}, id, store.Patch{Branch: strPtr(br)}, nil, "edit"); err != nil {
			t.Fatal(err)
		}
	}
	cwd := filepath.Join(wt, "pkg")
	b.hook("SubagentStart", "claude", map[string]any{"session_id": "orch", "cwd": main, "agent_id": "m1",
		"agent_transcript_path": filepath.Join(b.root, "none.jsonl")})
	if v, _ := b.store().Get(k1); v.Card.Branch != nil {
		t.Fatalf("main checkout recorded a branch: %v", *v.Card.Branch)
	}
	tp := filepath.Join(b.root, "transcripts", "orch.jsonl")
	for i, label := range []string{"k1-one-sonnet", "k2-two-sonnet", "k3-three-sonnet", "k4-four-sonnet"} {
		id := "a" + strconv.Itoa(i+1)
		b.meta("orch", id, map[string]any{"name": label})
		b.hook("PostToolUse", "claude", map[string]any{"session_id": "orch", "cwd": cwd, "agent_id": id, "transcript_path": tp, "tool_name": "Bash"})
	}
	// No branch: the worktree's is recorded. Real branches stay.
	for id, want := range map[int]string{k1: "worktree-agent-a1", k2: "feat/two", k3: "feat/packed"} {
		if v, _ := b.store().Get(id); v.Card.Branch == nil || *v.Card.Branch != want {
			t.Errorf("k%d branch %v, want %s", id, v.Card.Branch, want)
		}
	}
	// A branch that does not exist in git is replaced by the real one, with a note.
	v, _ := b.store().Get(k4)
	if v.Card.Branch == nil || *v.Card.Branch != "worktree-agent-a1" {
		t.Fatalf("k4 branch %v", v.Card.Branch)
	}
	if v.Live.Note != "branch k4-made-up does not exist in git; recorded the agent's worktree branch worktree-agent-a1" {
		t.Fatalf("k4 note %q", v.Live.Note)
	}
	if notes := b.events("agent.note"); len(notes) != 1 || notes[0].Card != k4 {
		t.Fatalf("notes %+v", notes)
	}

	if w, ok := worktreeBranch(main); ok {
		t.Fatalf("main checkout gave %+v", w)
	}
	_, detached := gitWorktree(t, t.TempDir(), "0123456789abcdef0123456789abcdef01234567")
	if w, ok := worktreeBranch(detached); ok {
		t.Fatalf("detached HEAD gave %+v", w)
	}
	if w, ok := worktreeBranch(cwd); !ok || w.branch != "worktree-agent-a1" || w.common != common {
		t.Fatalf("worktree gave %+v %v", w, ok)
	}
	sub := filepath.Join(t.TempDir(), "sub")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, ".git"), []byte("gitdir: ../elsewhere/modules/sub\n"), 0o644)
	if w, ok := worktreeBranch(sub); ok {
		t.Fatalf("submodule gave %+v", w)
	}
	for br, want := range map[string]bool{"feat/two": true, "feat/packed": true, "feat": false, "nope": false,
		"../x": false, "a b": false, "": false} {
		if got := branchExists(common, br, cwd); got != want {
			t.Errorf("branchExists(%q) = %v", br, got)
		}
	}
}

func strPtr(s string) *string { return &s }

// blockingReader never returns, like a stdin nobody writes to.
type blockingReader struct{}

func (blockingReader) Read([]byte) (int, error) { select {} }

func TestSilentFailures(t *testing.T) {
	b := newBoard(t)
	b.task("One", "k1-one-sonnet", "claude")
	runtime := filepath.Join(b.root, ".agent-kanban", "runtime")
	payload := map[string]any{"session_id": "orch", "cwd": b.root, "agent_id": "x1"}

	// Garbage, empty, and odd payloads do nothing and never panic.
	for _, p := range []any{nil, "", "garbage{", `[1,2]`, `"str"`, map[string]any{"cwd": 42, "agent_id": []any{}}} {
		b.hook("SubagentStart", "claude", p)
	}
	b.hook("NoSuchEvent", "claude", payload)
	if n := len(b.store().PeekLive().Agents); n != 0 {
		t.Fatalf("%d agents from bad input", n)
	}
	// Card agents and switched-off hooks record nothing.
	for k, v := range map[string]string{"AGENT_KANBAN_ROLE": "card-agent", "AGENT_KANBAN_HOOKS": "OFF"} {
		b.env[k] = v
		b.hook("SubagentStart", "claude", payload)
		delete(b.env, k)
	}
	if n := len(b.store().PeekLive().Agents); n != 0 {
		t.Fatalf("%d agents while disabled", n)
	}
	// No board: nothing to record and nowhere to log.
	nowhere := t.TempDir()
	Run(Options{Event: "SessionStart", Client: "claude", Stdin: strings.NewReader(`{"session_id":"s","cwd":"` + filepath.ToSlash(nowhere) + `"}`),
		Getenv: env{}.get, Environ: env{}.list})
	if entries, _ := os.ReadDir(nowhere); len(entries) != 0 {
		t.Fatalf("wrote into a folder with no board: %v", entries)
	}

	// The debug switch keeps raw payloads.
	b.env["AGENT_KANBAN_HOOK_DEBUG"] = "1"
	b.hook("SubagentStart", "codex", `{"thread_id": "t",
  "task_name": "k1_x"}`)
	b.hook("SubagentStart", "codex", "not json")
	delete(b.env, "AGENT_KANBAN_HOOK_DEBUG")
	raw, _ := os.ReadFile(filepath.Join(runtime, "hooks-raw.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"payload":{"thread_id":"t","task_name":"k1_x"}`) ||
		!strings.Contains(lines[0], `"event":"SubagentStart","client":"codex"`) || !strings.Contains(lines[1], `"payload":"not json"`) {
		t.Fatalf("hooks-raw.jsonl:\n%s", raw)
	}

	// A busy board: the hook gives up after the 1 s lock timeout and logs one line. No meta file
	// is coming, so skip the label wait to keep the timing about the lock.
	oldWait := metaWait
	metaWait = 0
	defer func() { metaWait = oldWait }()
	holder := b.store()
	held, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		holder.UpdateLive(store.Actor{By: "server"}, func(*store.Live, store.EmitFunc) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	// Wait for the holder to finish writing, or it races the temp folder's cleanup.
	defer func() { close(release); <-done }()
	b.hook("SubagentStart", "claude", payload)
	logged, _ := os.ReadFile(filepath.Join(runtime, "hook-errors.log"))
	if !strings.Contains(string(logged), "hook SubagentStart (claude): ") || !strings.Contains(string(logged), "waited 1s for") || strings.Count(string(logged), "\n") != 1 {
		t.Fatalf("hook-errors.log: %q", logged)
	}
}

func TestDeadlines(t *testing.T) {
	b := newBoard(t)
	// A slow Up never holds the hook past its deadline.
	start := time.Now()
	Run(Options{Event: "SessionStart", Client: "claude", Stdin: strings.NewReader(`{"session_id":"s","cwd":"` + filepath.ToSlash(b.root) + `"}`),
		Getenv: env{}.get, Environ: env{}.list, Deadline: 300 * time.Millisecond,
		Up: func(*store.Store) { time.Sleep(30 * time.Second) }})
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("Run took %s", d)
	}
	// A stdin nobody writes to reads as empty after the wait.
	old := stdinWait
	stdinWait = 100 * time.Millisecond
	defer func() { stdinWait = old }()
	start = time.Now()
	Run(Options{Event: "SubagentStart", Client: "claude", Stdin: blockingReader{}, Cwd: b.root, Getenv: env{}.get, Environ: env{}.list})
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("Run with a silent stdin took %s", d)
	}
	if got := readStdin(io.LimitReader(strings.NewReader(strings.Repeat("x", 100)), 100), 10, time.Second); len(got) != 10 {
		t.Fatalf("read %d bytes past the cap", len(got))
	}
}
