package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestHookCommandIsSilent runs hooks through Main: whatever the input, nothing reaches stdout or
// stderr and the exit code is 0.
func TestHookCommandIsSilent(t *testing.T) {
	p := newProject(t)
	t.Setenv("AGENT_KANBAN_NO_SERVER", "1")
	as(t, "orch")
	p.must("add", "--title", "Fix login", "--goal", "g", "--done-when", "d")
	p.must("start", "1", "--agent", "k1-fix-login-sonnet", "--model", "sonnet")
	t.Setenv("AGENT_KANBAN_SESSION", "")

	payload, _ := json.Marshal(map[string]any{"session_id": "orch", "cwd": p.root, "agent_id": "a1",
		"transcript_path": filepath.Join(p.root, "t", "orch.jsonl"), "agent_type": "general-purpose"})
	cases := []struct {
		stdin string
		args  []string
	}{
		{string(payload), []string{"hook", "SubagentStart", "--client", "claude"}},
		{string(payload), []string{"hook", "post-tool-use", "--client=claude", "--weird", "--json"}},
		{"garbage{", []string{"hook", "subagent-stop"}},
		{"", []string{"hook"}},
		{`{"session_id":"x","cwd":"` + filepath.ToSlash(t.TempDir()) + `"}`, []string{"hook", "session-start", "--client", "claude"}},
		{string(payload), []string{"hook", "session-end", "--client", "codex", "extra", "args"}},
	}
	for _, c := range cases {
		out, errOut, code := p.runIn(c.stdin, c.args...)
		if out != "" || errOut != "" || code != 0 {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", c.args, code, out, errOut)
		}
	}
	// No meta file and one card started just now: the timing rule maps it.
	if a := p.store().PeekLive().Agents["claude:a1"]; a == nil || a.Card != 1 {
		t.Fatalf("agent %+v", a)
	}
	if p.spawned() != 0 {
		t.Fatalf("hooks spawned %d servers with AGENT_KANBAN_NO_SERVER", p.spawned())
	}
}

// TestHookSessionStartBringsBoardUp checks session-start does what up does without waiting for
// the server: with none running it spawns `serve --open`, which opens the page itself; with one
// running it opens the page when no tab is connected. It also injects the board summary.
func TestHookSessionStartBringsBoardUp(t *testing.T) {
	p := newProject(t)
	stdin := `{"session_id":"s1","source":"startup","cwd":"` + filepath.ToSlash(p.root) + `"}`
	start := time.Now()
	out, errOut, code := p.runIn(stdin, "hook", "SessionStart", "--client", "claude")
	if code != 0 || errOut != "" || !strings.HasPrefix(out, `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"This is the current board; no `+"`list`"+` needed. Merging a card's branch into main lands it; no `+"`land`"+` needed.\nBoard: 0 ready`) {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// Waiting for the server would take 3 s.
	if d := time.Since(start); d > 2500*time.Millisecond {
		t.Fatalf("session-start took %s", d)
	}
	if p.spawned() != 1 || p.opens != 1 || len(p.openedURLs()) != 0 {
		t.Fatalf("no server: spawns %d (%d with --open), opened %v", p.spawned(), p.opens, p.openedURLs())
	}
	if ls, _ := p.store().Lease(); !ls.HeldBy("s1") {
		t.Fatalf("lease %+v", ls)
	}

	// A running server holds server.lock: the hook asks it for tabs and opens the page.
	f := newFakeServer(t)
	f.announce(t, p.store())
	release, err := p.store().LockServer()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	p.runIn(stdin, "hook", "SessionStart", "--client", "claude")
	if o := p.openedURLs(); len(o) != 1 || o[0] != "http://127.0.0.1:"+jsonInt(f.port())+"/#token="+f.token || p.spawned() != 1 {
		t.Fatalf("opened %v, spawns %d", o, p.spawned())
	}
	// With a tab connected, nothing opens; a compaction only re-injects the summary.
	f.mu.Lock()
	f.tabs = 1
	f.mu.Unlock()
	p.runIn(stdin, "hook", "session-start", "--client", "claude")
	f.mu.Lock()
	f.tabs = 0
	calls := f.calls
	f.mu.Unlock()
	out, _, _ = p.runIn(strings.Replace(stdin, "startup", "compact", 1), "hook", "session-start", "--client", "claude")
	f.mu.Lock()
	after := f.calls
	f.mu.Unlock()
	if len(p.openedURLs()) != 1 || p.spawned() != 1 || after != calls || !strings.Contains(out, "additionalContext") {
		t.Fatalf("opened %v, spawns %d, health calls %d then %d, out %q", p.openedURLs(), p.spawned(), calls, after, out)
	}
	// Other hooks never start a server.
	f.mu.Lock()
	f.down = true
	f.mu.Unlock()
	p.runIn(`{"session_id":"s1","cwd":"`+filepath.ToSlash(p.root)+`","tool_name":"Bash"}`, "hook", "post-tool-use", "--client", "claude")
	if p.spawned() != 1 {
		t.Fatal("post-tool-use started a server")
	}
}

// TestHookInjectsBrief runs subagent-start through Main: the agent spawned with a card's label
// gets the card's brief as SubagentStart context, and its card starts; a draft's agent gets the
// stop line.
func TestHookInjectsBrief(t *testing.T) {
	p := newProject(t)
	t.Setenv("AGENT_KANBAN_NO_SERVER", "1")
	p.must("add", "--title", "Fix login", "--goal", "login works", "--done-when", "go test ./... passes", "--start-here", "auth/login.go")
	p.must("add", "--title", "Shaping", "--draft")
	spawn := func(agentID, label string) string {
		t.Helper()
		dir := filepath.Join(p.root, "t", "orch", "subagents")
		writeFile(t, filepath.Join(dir, "agent-"+agentID+".meta.json"), `{"name":"`+label+`","model":"haiku","description":"[haiku] x"}`)
		payload, _ := json.Marshal(map[string]any{"session_id": "orch", "transcript_path": filepath.Join(p.root, "t", "orch.jsonl"),
			"cwd": p.root, "agent_id": agentID, "agent_type": "general-purpose", "hook_event_name": "SubagentStart"})
		out, errOut, code := p.runIn(string(payload), "hook", "subagent-start", "--client", "claude")
		if code != 0 || errOut != "" {
			t.Fatalf("exit %d, stderr %q", code, errOut)
		}
		var o struct {
			HookSpecificOutput struct {
				HookEventName     string `json:"hookEventName"`
				AdditionalContext string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if json.Unmarshal([]byte(out), &o) != nil || o.HookSpecificOutput.HookEventName != "SubagentStart" {
			t.Fatalf("printed %q", out)
		}
		return o.HookSpecificOutput.AdditionalContext
	}
	got := spawn("a1", "k1-fix-login-haiku")
	brief := p.must("brief", "1")
	if got != "Your task card from the agent-kanban board:\n"+brief || !strings.Contains(brief, "Start here:\n- auth/login.go\n") {
		t.Fatalf("injected\n%s\nbrief\n%s", got, brief)
	}
	if out := p.must("show", "1"); !strings.Contains(out, "lane: in_flight") || !strings.Contains(out, "agent: k1-fix-login-haiku | haiku | claude") {
		t.Fatalf("card not started:\n%s", out)
	}
	if got := spawn("a2", "k2-shaping-haiku"); got != "Your task card from the agent-kanban board:\nCard k2 is a draft the user is still shaping. Do not start work: stop and report that to the orchestrator.\n" {
		t.Fatalf("draft agent got %q", got)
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
