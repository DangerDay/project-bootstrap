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

// TestToolTarget: what an agent works on, short and safe. Files are relative to the git root they
// lie in (the agent's worktree, a Codex worktree under the main checkout, the project); commands
// keep their first word and first non-flag argument; anything outside the project, or that looks
// like a secret, is blank; nothing is longer than 80 characters.
func TestToolTarget(t *testing.T) {
	b := newBoard(t)
	mkdir := func(p string) { t.Helper(); os.MkdirAll(p, 0o755) }
	mkdir(filepath.Join(b.root, ".git"))
	claudeWT := filepath.Join(b.root, ".claude", "worktrees", "agent-a1")
	codexWT := filepath.Join(b.root, ".worktrees", "k4_shout")
	for _, wt := range []string{claudeWT, codexWT} {
		mkdir(filepath.Join(wt, "src"))
		writeFile(t, filepath.Join(wt, ".git"), "gitdir: elsewhere\n")
	}
	outside := filepath.Join(t.TempDir(), "elsewhere", "notes.txt")
	slash := filepath.ToSlash
	cases := []struct {
		cwd, tool string
		input     any
		want      string
	}{
		{claudeWT, "Read", map[string]any{"file_path": filepath.Join(claudeWT, "src", "cli.js")}, "src/cli.js"},
		{claudeWT, "Edit", map[string]any{"file_path": filepath.Join(b.root, "README.md")}, "README.md"},
		{claudeWT, "Write", map[string]any{"file_path": slash(filepath.Join(claudeWT, "src", "new.js"))}, "src/new.js"},
		{claudeWT, "Write", map[string]any{"file_path": outside}, ""},
		{claudeWT, "Read", map[string]any{"file_path": "src/a.go"}, "src/a.go"},
		{claudeWT, "Read", map[string]any{"file_path": "../../secret.txt"}, ""},
		{claudeWT, "NotebookEdit", map[string]any{"notebook_path": filepath.Join(claudeWT, "nb.ipynb")}, "nb.ipynb"},
		// Codex runs hooks from the main checkout; its patches name files in its own worktree.
		{b.root, "apply_patch", map[string]any{"command": "*** Begin Patch\n*** Update File: " + slash(filepath.Join(codexWT, "src", "cli.js")) + "\n@@\n-a\n+b\n*** End Patch"}, "src/cli.js"},
		{b.root, "apply_patch", map[string]any{"command": "*** Begin Patch\n*** Add File: test/cli.test.js\n+x\n*** End Patch"}, "test/cli.test.js"},
		{b.root, "Bash", map[string]any{"command": "node --test"}, "node"},
		{b.root, "Bash", map[string]any{"command": "npm test -- --watch=false"}, "npm test"},
		{b.root, "Bash", map[string]any{"command": "cd " + slash(codexWT) + " && go test ./... -count=1"}, "go test"},
		{b.root, "Bash", map[string]any{"command": "cd /c/x/y && git commit -m 'Add --shout'"}, "git commit"},
		{b.root, "Bash", map[string]any{"command": "git -C " + slash(b.root) + " status --short"}, "git status"},
		{b.root, "Bash", map[string]any{"command": "git -C " + slash(filepath.Dir(outside)) + " log"}, "git log"},
		{b.root, "Bash", map[string]any{"command": "GOFLAGS=-mod=vendor GOTOOLCHAIN=local go vet ./..."}, "go vet"},
		{b.root, "Bash", map[string]any{"command": `bash -lc "npm run lint"`}, "npm run"},
		{b.root, "Bash", map[string]any{"command": `C:\Go\bin\go.exe build ./cmd/x`}, "go.exe build"},
		{b.root, "Bash", map[string]any{"command": "cat src/a.go | grep -n TODO"}, "cat src/a.go"},
		{b.root, "Bash", map[string]any{"command": []any{"npm", "test"}}, "npm test"},
		{b.root, "PowerShell", map[string]any{"command": `Set-Location C:\proj; npm test`}, "npm test"},
		{b.root, "Grep", map[string]any{"pattern": "func main", "path": "src"}, "func main"},
		{b.root, "Glob", map[string]any{"pattern": "**/*.go"}, "**/*.go"},
		{b.root, "WebFetch", map[string]any{"url": "https://pkg.go.dev/net/http?tab=doc"}, "pkg.go.dev"},
		{b.root, "Agent", map[string]any{"prompt": "do it"}, ""},
		{b.root, "Bash", nil, ""},
		// Secrets never reach the board.
		{b.root, "Bash", map[string]any{"command": "export GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123456789"}, ""},
		{b.root, "Bash", map[string]any{"command": `curl -H "Authorization: Bearer sk-ant-api03-abcdefghijklmnopqrstuvwx" https://x`}, ""},
		{b.root, "Grep", map[string]any{"pattern": "AKIAABCDEFGHIJKLMNOP"}, ""},
		{b.root, "Read", map[string]any{"file_path": "keys/ghp_abcdefghijklmnopqrstuvwxyz0123456789.txt"}, ""},
	}
	for _, c := range cases {
		h := &hook{st: b.store(), payload: map[string]any{"cwd": c.cwd}}
		if got := h.toolTarget(c.tool, c.input); got != c.want {
			t.Errorf("%s %v from %s: got %q, want %q", c.tool, c.input, filepath.Base(c.cwd), got, c.want)
		}
	}
	h := &hook{st: b.store(), payload: map[string]any{"cwd": b.root}}
	if got := h.toolTarget("Grep", map[string]any{"pattern": strings.Repeat("x", 200)}); len(got) != targetMax {
		t.Errorf("long pattern kept %d characters", len(got))
	}
}

// TestTranscriptTokens: the sums from real transcript shapes. Claude writes one line per content
// block, each with the message's usage so far: a message counts once, with its largest output.
// Codex's token_count events are cumulative: the last one is the total.
func TestTranscriptTokens(t *testing.T) {
	if n, ok := claudeTokens(filepath.Join("testdata", "claude-agent-transcript.jsonl")); !ok || n != 95442 {
		t.Errorf("claude: %d %v, want 95442 (2+20554+24430+132 and 2+5267+44984+71)", n, ok)
	}
	if n, ok := codexTokens(filepath.Join("testdata", "codex-child-rollout-tokens.jsonl")); !ok || n != 55416 {
		t.Errorf("codex: %d %v, want 55416", n, ok)
	}
	if _, ok := codexTokens(filepath.Join("testdata", "codex-child-rollout.jsonl")); ok {
		t.Error("codex: a rollout with no token count counted")
	}
	for _, f := range []func(string) (int64, bool){claudeTokens, codexTokens} {
		if _, ok := f(filepath.Join(t.TempDir(), "missing.jsonl")); ok {
			t.Error("a missing transcript counted")
		}
	}
}

// TestSubagentStopTokens: subagent-stop reads the agent's transcript and adds its tokens to the
// card (tokens only, usd stays null) and to the live agent; a second stop adds only the growth;
// an unreadable transcript records nothing.
func TestSubagentStopTokens(t *testing.T) {
	b := newBoard(t)
	id := b.task("Fix login", "k1-fix-login-sonnet", "claude")
	tp := b.meta("orch", "a1", map[string]any{"name": "k1-fix-login-sonnet", "model": "sonnet"})
	agentTP := filepath.Join(filepath.Dir(tp), "orch", "subagents", "agent-a1.jsonl")
	data, err := os.ReadFile(filepath.Join("testdata", "claude-agent-transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, agentTP, string(data))
	stop := map[string]any{"session_id": "orch", "transcript_path": tp, "agent_transcript_path": agentTP, "cwd": b.root,
		"agent_id": "a1", "agent_type": "general-purpose", "hook_event_name": "SubagentStop", "last_assistant_message": "done"}
	b.hook("SubagentStart", "claude", map[string]any{"session_id": "orch", "transcript_path": tp, "cwd": b.root,
		"agent_id": "a1", "agent_type": "general-purpose", "hook_event_name": "SubagentStart"})
	b.now = t0.Add(time.Minute)
	b.hook("SubagentStop", "claude", stop)
	v, _ := b.store().Get(id)
	if a := b.agent("claude:a1"); a == nil || a.Tokens != 95442 || v.Card.Cost.Tokens != 95442 || v.Card.Cost.USD != nil {
		t.Fatalf("agent %+v, card cost %+v", a, v.Card.Cost)
	}
	evs := b.events("agent.stopped")
	if len(evs) != 1 || !strings.Contains(string(evs[0].Data), `"tokens":95442`) {
		t.Fatalf("agent.stopped %+v", evs)
	}
	if v.Live.Agents[0].Tokens != 95442 {
		t.Fatalf("card view agent %+v", v.Live.Agents)
	}
	// Resumed and stopped again: only the growth is added.
	more, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"id": "msg_01CCC",
		"usage": map[string]any{"input_tokens": 1, "output_tokens": 10, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 100}}})
	writeFile(t, agentTP, string(data)+string(more)+"\n")
	b.hook("SubagentStop", "claude", stop)
	if v, _ := b.store().Get(id); b.agent("claude:a1").Tokens != 95553 || v.Card.Cost.Tokens != 95553 {
		t.Fatalf("after a second stop: agent %d, card %d", b.agent("claude:a1").Tokens, v.Card.Cost.Tokens)
	}

	// Codex: the child's rollout, found by its session id.
	c := newBoard(t)
	cid := c.task("Fix login", "k1_fix_login_gpt_6_luna", "codex")
	sessions := filepath.Join(c.root, "sessions")
	child := filepath.Join(sessions, "rollout-2026-10-02T18-20-45-01a0feeb-8e1a-7a51-9b4b-2896c213cd30.jsonl")
	rollout, _ := os.ReadFile(filepath.Join("testdata", "codex-child-rollout-tokens.jsonl"))
	writeFile(t, child, string(rollout))
	c.hook("SubagentStop", "codex", map[string]any{"session_id": "01a0feea-d697-7c90-a466-c5c219efb0cb", "cwd": c.root,
		"agent_id": "01a0feeb-8e1a-7a51-9b4b-2896c213cd30", "agent_type": "default", "hook_event_name": "SubagentStop",
		"transcript_path":        filepath.Join(sessions, "rollout-2026-10-02T18-20-40-01a0feea-d697-7c90-a466-c5c219efb0cb.jsonl"),
		"last_assistant_message": "done"})
	if v, _ := c.store().Get(cid); v.Card.Cost.Tokens != 55416 || c.agent("codex:01a0feeb-8e1a-7a51-9b4b-2896c213cd30").Tokens != 55416 {
		t.Fatalf("codex card cost %+v", v.Card.Cost)
	}
	// The rollout's messages and running total come along: its message is logged, then the
	// report (last_assistant_message) and the stop.
	if a := c.agent("codex:01a0feeb-8e1a-7a51-9b4b-2896c213cd30"); a.RunTokens != 55416 || a.Said != "done" {
		t.Fatalf("codex agent %+v", a)
	}
	log, _ := c.store().ReadActivity(cid)
	byKind := map[string]store.ActivityEntry{}
	for _, e := range log {
		byKind[e.Kind] = e
	}
	if len(log) != 3 || byKind["said"].Text != "VERIFY: pass node --test: 4 passed" || byKind["report"].Text != "done" ||
		byKind["stopped"].Tokens != 55416 {
		t.Fatalf("codex activity %+v", log)
	}

	// No readable transcript: nothing recorded.
	d := newBoard(t)
	did := d.task("Fix login", "k1-fix-login-sonnet", "claude")
	d.hook("SubagentStop", "claude", map[string]any{"session_id": "orch", "cwd": d.root, "agent_id": "z9",
		"agent_transcript_path": filepath.Join(d.root, "missing.jsonl"), "hook_event_name": "SubagentStop"})
	if v, _ := d.store().Get(did); v.Card.Cost.Tokens != 0 {
		t.Fatalf("tokens recorded without a transcript: %+v", v.Card.Cost)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
