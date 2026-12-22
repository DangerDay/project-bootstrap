package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// The testdata payloads were recorded with AGENT_KANBAN_HOOK_DEBUG=1 during the end-to-end run
// on Windows (Claude Code 2.1.288, codex-cli 0.158.0), with local paths replaced by the
// placeholders below and long tool input and output cut down.

// fixture loads a recorded payload, filling in the placeholders.
func fixture(t *testing.T, name string, vars map[string]string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for k, v := range m {
		if s, ok := v.(string); ok {
			m[k] = fill(s, vars)
		}
	}
	return m
}

// fill replaces placeholders; a value that held one is a path, so its separators are made native.
func fill(s string, vars map[string]string) string {
	out := s
	for k, v := range vars {
		out = strings.ReplaceAll(out, "{{"+k+"}}", filepath.ToSlash(v))
	}
	if out == s {
		return s
	}
	return filepath.FromSlash(strings.ReplaceAll(out, `\`, "/"))
}

// writeFixture copies a testdata file into place, filling placeholders as JSON-escaped paths.
func writeFixture(t *testing.T, name, dst string, vars map[string]string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for k, v := range vars {
		esc, _ := json.Marshal(v)
		text = strings.ReplaceAll(text, "{{"+k+"}}", strings.Trim(string(esc), `"`))
	}
	os.MkdirAll(filepath.Dir(dst), 0o755)
	if err := os.WriteFile(dst, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// startAs adds tasks up to id and starts the last one for session with label.
func (b *board) startAs(id int, title, label, client, session string) {
	b.t.Helper()
	st := b.store()
	for {
		v, err := st.Add(store.Actor{By: "cli"}, store.NewTask{Title: title, Goal: "g", DoneWhen: []string{"d"}})
		if err != nil {
			b.t.Fatal(err)
		}
		if v.Card.ID == id {
			break
		}
	}
	if _, err := st.Start(store.Actor{By: "cli", Session: session, Client: client}, id,
		store.AgentRef{Label: label, Model: "m", Client: client}, ""); err != nil {
		b.t.Fatal(err)
	}
}

// TestReplayClaude replays one Claude Code orchestrator run: session start, a worktree subagent
// whose meta file appears just after SubagentStart, its tool calls, its stop, and session end.
func TestReplayClaude(t *testing.T) {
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
	b.startAs(3, "Make version print greet-cli", "k3-make-version-print-greet-haiku", "claude", session)

	b.hook("SessionStart", "claude", fixture(t, "claude-session-start.json", vars))
	if ls, _ := b.store().Lease(); !ls.HeldBy(session) || ls.Client != "claude" || b.ups != 1 {
		t.Fatalf("lease %+v ups %d", ls, b.ups)
	}

	// Claude wrote the meta file 24 ms after the hook fired in one run and 339 to 359 ms in others;
	// the start hook waits for it.
	meta := filepath.Join(vars["CLAUDE_PROJECTS"], session, "subagents", "agent-ad38b2c54bf40f475.meta.json")
	go func() {
		time.Sleep(360 * time.Millisecond)
		writeFixture(t, "claude-agent.meta.json", meta, vars)
	}()
	b.now = t0.Add(time.Second)
	b.hook("SubagentStart", "claude", fixture(t, "claude-subagent-start.json", vars))
	a := b.agent("claude:ad38b2c54bf40f475")
	if a == nil || a.Card != 3 || a.Label != "k3-make-version-print-greet-haiku" || a.Model != "haiku" || a.AgentType != "claude" || a.Session != session {
		t.Fatalf("agent at start %+v", a)
	}
	// SubagentStart's cwd is the agent's worktree: its branch goes on the card.
	if v, _ := b.store().Get(3); v.Card.Branch == nil || *v.Card.Branch != "worktree-agent-ad38b2c54bf40f475" {
		t.Fatalf("branch %v", v.Card.Branch)
	}

	tool := fixture(t, "claude-post-tool-use.json", vars)
	b.now = t0.Add(5 * time.Second)
	b.hook("PostToolUse", "claude", tool)
	b.now = t0.Add(40 * time.Second)
	b.hook("PostToolUse", "claude", tool)
	if acts := b.events("agent.activity"); len(acts) != 1 || acts[0].Card != 3 || !strings.Contains(string(acts[0].Data), `"tool":"Read"`) {
		t.Fatalf("activity %+v", acts)
	}
	b.hook("PostToolUse", "claude", fixture(t, "claude-post-tool-use-main.json", vars))

	b.now = t0.Add(50 * time.Second)
	b.hook("SubagentStop", "claude", fixture(t, "claude-subagent-stop.json", vars))
	if a := b.agent("claude:ad38b2c54bf40f475"); a.Stopped == nil || a.Card != 3 {
		t.Fatalf("agent at stop %+v", a)
	}
	b.hook("SessionEnd", "claude", fixture(t, "claude-session-end.json", vars))
	if ls, _ := b.store().Lease(); ls.Connected {
		t.Fatalf("lease after SessionEnd %+v", ls)
	}
	if _, err := os.Stat(filepath.Join(root, ".agent-kanban", "runtime", "hook-errors.log")); err == nil {
		data, _ := os.ReadFile(filepath.Join(root, ".agent-kanban", "runtime", "hook-errors.log"))
		t.Fatalf("hook errors: %s", data)
	}
}

// TestReplayCodex replays one Codex orchestrator run. Codex payloads carry no task_name; the
// label is the last segment of agent_path in the child rollout's session_meta (D5).
func TestReplayCodex(t *testing.T) {
	t.Setenv("AGENT_KANBAN_ROOT", "")
	base := t.TempDir()
	root := filepath.Join(base, "proj")
	b := newBoardAt(t, root)
	sessions := filepath.Join(base, "codex-sessions")
	vars := map[string]string{"PROJECT": root, "CODEX_SESSIONS": sessions}
	const session = "01a0feea-d697-7c90-a466-c5c219efb0cb"
	const child = "01a0feeb-8e1a-7a51-9b4b-2896c213cd30"
	writeFixture(t, "codex-child-rollout.jsonl", filepath.Join(sessions, "rollout-2026-10-02T18-20-45-"+child+".jsonl"), vars)
	// A second codex card started at the same moment would make the timing rule ambiguous, so
	// only the label can map the agent.
	b.startAs(3, "Decoy", "k3_decoy_gpt_6_luna", "codex", session)
	b.startAs(4, "Add a shout flag", "k4_add_a_shout_flag_gpt_6_luna", "codex", session)

	b.hook("SessionStart", "codex", fixture(t, "codex-session-start.json", vars))
	if ls, _ := b.store().Lease(); !ls.HeldBy(session) || ls.Client != "codex" {
		t.Fatalf("lease %+v", ls)
	}
	b.hook("PostToolUse", "codex", fixture(t, "codex-post-tool-use-main.json", vars))
	if n := len(b.store().PeekLive().Agents); n != 0 {
		t.Fatalf("main-session tool call made %d agents", n)
	}

	b.now = t0.Add(time.Second)
	b.hook("SubagentStart", "codex", fixture(t, "codex-subagent-start.json", vars))
	a := b.agent("codex:" + child)
	if a == nil || a.Card != 4 || a.Label != "k4_add_a_shout_flag_gpt_6_luna" || a.Model != "gpt-6-luna" || a.AgentType != "default" || a.Session != session {
		t.Fatalf("agent at start %+v", a)
	}
	b.now = t0.Add(40 * time.Second)
	b.hook("PostToolUse", "codex", fixture(t, "codex-post-tool-use.json", vars))
	if acts := b.events("agent.activity"); len(acts) != 1 || acts[0].Card != 4 {
		t.Fatalf("activity %+v", acts)
	}
	b.now = t0.Add(80 * time.Second)
	b.hook("SubagentStop", "codex", fixture(t, "codex-subagent-stop.json", vars))
	if a := b.agent("codex:" + child); a.Stopped == nil || a.Card != 4 {
		t.Fatalf("agent at stop %+v", a)
	}
	b.now = t0.Add(5 * time.Minute)
	b.hook("Stop", "codex", fixture(t, "codex-stop.json", vars))
	var l store.Lease
	b.store().ReadRuntime("orchestrator.json", &l)
	if l.Heartbeat != "2026-10-02T14:05:00.000Z" {
		t.Fatalf("heartbeat %s", l.Heartbeat)
	}
	// Codex sends SessionEnd too; it releases the lease like Claude's.
	b.hook("SessionEnd", "codex", fixture(t, "codex-session-end.json", vars))
	if ls, _ := b.store().Lease(); ls.Connected {
		t.Fatalf("lease after SessionEnd %+v", ls)
	}
}

func TestCodexRolloutLookup(t *testing.T) {
	dir := t.TempDir()
	const child = "01a0feeb-8e1a-7a51-9b4b-2896c213cd30"
	vars := map[string]string{"PROJECT": dir}
	childPath := filepath.Join(dir, "rollout-2026-10-02T18-20-45-"+child+".jsonl")
	writeFixture(t, "codex-child-rollout.jsonl", childPath, vars)
	parent := filepath.Join(dir, "rollout-2026-10-02T18-19-58-01a0feea-d697-7c90-a466-c5c219efb0cb.jsonl")
	os.WriteFile(parent, []byte(`{"type":"session_meta","payload":{"id":"01a0feea-d697-7c90-a466-c5c219efb0cb","source":"exec"}}`+"\n"), 0o644)

	if got := rolloutLabel(childPath, child); got != "k4_add_a_shout_flag_gpt_6_luna" {
		t.Fatalf("child rollout label %q", got)
	}
	if got := rolloutLabel(childPath, "someone-else"); got != "" {
		t.Fatalf("another agent's rollout gave %q", got)
	}
	if got := rolloutLabel(parent, child); got != "" {
		t.Fatalf("parent rollout gave %q", got)
	}
	// Only the parent's rollout in the payload: the child's is found beside it by its thread id.
	h := &hook{client: "codex", payload: map[string]any{"transcript_path": parent}}
	if got := h.codexLabel(child); got != "k4_add_a_shout_flag_gpt_6_luna" {
		t.Fatalf("lookup beside the parent gave %q", got)
	}
	// The older shape keeps agent_path only under source.subagent.thread_spawn.
	old := filepath.Join(dir, "old.jsonl")
	os.WriteFile(old, []byte(`{"type":"session_meta","payload":{"id":"c1","source":{"subagent":{"thread_spawn":{"agent_path":"/root/k7_x/","agent_nickname":"Ada"}}}}}`+"\n"), 0o644)
	if got := rolloutLabel(old, "c1"); got != "k7_x" {
		t.Fatalf("thread_spawn label %q", got)
	}
	nick := filepath.Join(dir, "nick.jsonl")
	os.WriteFile(nick, []byte(`{"type":"session_meta","payload":{"id":"c2","agent_nickname":"Sagan"}}`+"\n"), 0o644)
	if got := rolloutLabel(nick, "c2"); got != "Sagan" {
		t.Fatalf("nickname label %q", got)
	}
	if got := (&hook{client: "codex", payload: map[string]any{"transcript_path": parent}}).codexLabel("../evil*"); got != "" {
		t.Fatalf("unsafe id gave %q", got)
	}
}
