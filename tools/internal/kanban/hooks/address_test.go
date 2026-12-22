package hooks

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// TestAddressNotice: session-start and prompt-submit show the user the page's address as a
// systemMessage beside the injected context: at every startup and resume, otherwise only when the
// session has not seen that address (a server that came up or moved since). A second session is
// told another one orchestrates. Nothing with the server down, and nothing for subagents.
func TestAddressNotice(t *testing.T) {
	b := newBoard(t)
	addr := "http://127.0.0.1:24817"
	fire := func(event, session, source string, extra map[string]any) map[string]any {
		t.Helper()
		p := map[string]any{"session_id": session, "cwd": b.root, "source": source}
		for k, v := range extra {
			p[k] = v
		}
		raw, _ := json.Marshal(p)
		var out bytes.Buffer
		Run(Options{Event: event, Client: "claude", Stdin: bytes.NewReader(raw), Cwd: b.root, Stdout: &out,
			Now: func() time.Time { return b.now }, Getenv: b.env.get, Environ: b.env.list,
			Up:      func(*store.Store) {},
			Summary: func(*store.Store, store.Actor, string) (string, error) { return "summary", nil },
			Pending: func(*store.Store, store.Actor) (string, error) { return "", nil },
			Address: func(*store.Store) string { return addr }})
		if strings.TrimSpace(out.String()) == "" {
			return nil
		}
		var m map[string]any
		if err := json.Unmarshal(out.Bytes(), &m); err != nil {
			t.Fatalf("%s: not JSON: %q", event, out.String())
		}
		return m
	}
	notice := func(m map[string]any) string {
		s, _ := m["systemMessage"].(string)
		return s
	}

	m := fire("SessionStart", "s1", "startup", nil)
	if notice(m) != "agent-kanban board: "+addr {
		t.Fatalf("startup notice: %v", m)
	}
	if ctx, _ := m["hookSpecificOutput"].(map[string]any); ctx == nil || ctx["additionalContext"] != "summary" {
		t.Fatalf("the summary must still be injected: %v", m)
	}
	if m := fire("UserPromptSubmit", "s1", "", nil); m != nil {
		t.Fatalf("an address already shown is not repeated: %v", m)
	}
	if m := fire("SessionStart", "s1", "compact", nil); notice(m) != "" {
		t.Fatalf("a compaction does not repeat it: %v", m)
	}
	if m := fire("SessionStart", "s1", "resume", nil); notice(m) != "agent-kanban board: "+addr {
		t.Fatalf("a resume shows it again: %v", m)
	}

	addr = "http://127.0.0.1:24818"
	if m := fire("UserPromptSubmit", "s1", "", nil); notice(m) != "agent-kanban board moved to "+addr {
		t.Fatalf("moved: %v", m)
	}
	if m := fire("UserPromptSubmit", "s1", "", map[string]any{"agent_id": "a1"}); m != nil {
		t.Fatalf("a subagent's prompt: %v", m)
	}

	m = fire("SessionStart", "s2", "startup", nil)
	if want := "agent-kanban board: " + addr + " (another session orchestrates; this one can read and add cards)"; notice(m) != want {
		t.Fatalf("second session: %q", notice(m))
	}

	addr = ""
	if m := fire("SessionStart", "s3", "startup", nil); notice(m) != "" {
		t.Fatalf("server down: %v", m)
	}
	addr = "http://127.0.0.1:24818"
	if m := fire("UserPromptSubmit", "s3", "", nil); notice(m) != "agent-kanban board: "+addr+" (another session orchestrates; this one can read and add cards)" {
		t.Fatalf("once the server is up, the next prompt shows it: %v", m)
	}
}
