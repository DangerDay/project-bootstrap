package cli

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// TestOrchestratorActivity: the lease holder's main-session hooks record its state for the Status
// panel: working after a prompt (a new turn: no tool yet) or a tool call (with tool and target, at
// most every 10 s), idle when its turn ends; an orchestrator.activity event with each write.
// Another session's hooks record nothing.
func TestOrchestratorActivity(t *testing.T) {
	p := newProject(t)
	t.Setenv("AGENT_KANBAN_NO_SERVER", "1")
	t0 := p.now
	hook := func(event, session string, extra map[string]any) {
		t.Helper()
		m := map[string]any{"session_id": session, "cwd": p.root, "hook_event_name": event, "prompt": "go"}
		for k, v := range extra {
			m[k] = v
		}
		data, _ := json.Marshal(m)
		if out, errOut, code := p.runIn(string(data), "hook", event, "--client", "claude"); errOut != "" || code != 0 {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", event, code, out, errOut)
		}
	}
	state := func() *store.OrchestratorActivity { return p.store().PeekLive().Orchestrator }
	events := func() int {
		evs, _ := p.store().ReadEvents(0)
		n := 0
		for _, ev := range evs {
			if ev.Type == "orchestrator.activity" {
				n++
			}
		}
		return n
	}

	hook("UserPromptSubmit", "orch", nil)
	if o := state(); o == nil || o.State != "working" || o.Session != "orch" || o.Client != "claude" || o.LastTool != "" ||
		o.Since != "2026-10-02T14:00:00.000Z" || events() != 1 {
		t.Fatalf("after the prompt: %+v, %d events", o, events())
	}
	// The turn's first tool call shows at once; later ones at most every 10 s.
	edit := map[string]any{"tool_name": "Edit", "tool_input": map[string]any{"file_path": filepath.Join(p.root, "src", "cli.js")}}
	p.now = t0.Add(2 * time.Second)
	hook("PostToolUse", "orch", edit)
	if o := state(); o.LastTool != "Edit" || o.LastTarget != "src/cli.js" || o.Since != "2026-10-02T14:00:00.000Z" || events() != 2 {
		t.Fatalf("after the first tool call: %+v, %d events", o, events())
	}
	p.now = t0.Add(6 * time.Second)
	hook("PostToolUse", "orch", map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "npm test"}})
	if o := state(); o.LastTool != "Edit" || events() != 2 {
		t.Fatalf("wrote inside 10 s: %+v", o)
	}
	p.now = t0.Add(22 * time.Second)
	hook("PostToolUse", "orch", map[string]any{"tool_name": "Agent", "tool_input": map[string]any{"name": "k3-add-x-sonnet", "prompt": "You work card k3."}})
	if o := state(); o.LastTool != "Agent" || o.LastTarget != "k3-add-x-sonnet" {
		t.Fatalf("after a spawn: %+v", o)
	}
	p.now = t0.Add(30 * time.Second)
	hook("Stop", "orch", nil)
	if o := state(); o.State != "idle" || o.Since != "2026-10-02T14:00:30.000Z" || o.LastTarget != "k3-add-x-sonnet" || events() != 4 {
		t.Fatalf("after the turn: %+v, %d events", o, events())
	}
	hook("Stop", "orch", nil)
	if events() != 4 {
		t.Fatal("an idle stop wrote again")
	}
	// Another session is not the orchestrator.
	hook("UserPromptSubmit", "rival", nil)
	if o := state(); o.Session != "orch" || o.State != "idle" {
		t.Fatalf("a rival's prompt: %+v", o)
	}
}
