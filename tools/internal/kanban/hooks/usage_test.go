package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// TestCodexUsage: the main Codex session's hooks keep the newest rate limits from its rollout, at
// most once a minute, labelled by window length, with resets as ISO times; a usage.updated event
// announces a change. Subagents' hooks and Claude's never read it.
func TestCodexUsage(t *testing.T) {
	b := newBoard(t)
	data, err := os.ReadFile(filepath.Join("testdata", "codex-session-rollout.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(b.root, "sessions", "rollout-2026-10-02T18-20-40-01a0feea-d697-7c90-a466-c5c219efb0cb.jsonl")
	writeFile(t, rollout, string(data))
	main := map[string]any{"session_id": "01a0feea-d697-7c90-a466-c5c219efb0cb", "turn_id": "t", "cwd": b.root,
		"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "node --test"},
		"transcript_path": rollout}
	usage := func() store.Usage { return b.store().ReadUsage() }
	updates := func() int { return len(b.events("usage.updated")) }

	// Claude's hooks, and a Codex subagent's, leave it alone.
	b.hook("PostToolUse", "claude", main)
	sub := map[string]any{}
	for k, v := range main {
		sub[k] = v
	}
	sub["agent_id"] = "01a0feeb-8e1a-7a51-9b4b-2896c213cd30"
	b.hook("PostToolUse", "codex", sub)
	if u := usage(); u.Codex != nil || u.CodexChecked != "" {
		t.Fatalf("read by the wrong hook: %+v", u)
	}

	b.hook("PostToolUse", "codex", main)
	u := usage()
	want := []store.UsageWindow{
		{Label: "Weekly", UsedPercent: 5, WindowMinutes: 10080, ResetsAt: "2026-10-09T21:10:25Z"},
		{Label: "5h", UsedPercent: 12.5, WindowMinutes: 300, ResetsAt: "2026-10-02T19:20:50Z"},
	}
	if u.Codex == nil || len(u.Codex.Windows) != 2 || u.Codex.Windows[0] != want[0] || u.Codex.Windows[1] != want[1] ||
		u.Codex.PlanType != "plus" || u.Codex.At == "" {
		t.Fatalf("codex usage %+v", u.Codex)
	}
	if n := updates(); n != 1 {
		t.Fatalf("%d usage.updated events", n)
	}

	// Within the minute the rollout is not read again; after it, the newest limits replace these.
	newer := strings.Replace(strings.Split(string(data), "\n")[2], `"used_percent":5.0`, `"used_percent":9.0`, 1)
	writeFile(t, rollout, string(data)+newer+"\n")
	b.now = t0.Add(30 * time.Second)
	b.hook("Stop", "codex", map[string]any{"session_id": main["session_id"], "cwd": b.root, "hook_event_name": "Stop", "transcript_path": rollout})
	if usage().Codex.Windows[0].UsedPercent != 5 {
		t.Fatal("read again inside the minute")
	}
	b.now = t0.Add(61 * time.Second)
	b.hook("Stop", "codex", map[string]any{"session_id": main["session_id"], "cwd": b.root, "hook_event_name": "Stop", "transcript_path": rollout})
	if u := usage(); u.Codex.Windows[0].UsedPercent != 9 || updates() != 2 {
		t.Fatalf("after a minute: %+v, %d events", u.Codex.Windows[0], updates())
	}

	// An unchanged read refreshes nothing visible and announces nothing.
	b.now = t0.Add(130 * time.Second)
	b.hook("PostToolUse", "codex", main)
	if updates() != 2 {
		t.Fatalf("an unchanged read announced usage: %d", updates())
	}
}

// TestCodexRateLimitsShapes: every field is optional and may be a string; a window without a
// used_percent is no window; odd lengths are labelled in minutes.
func TestCodexRateLimitsShapes(t *testing.T) {
	at := time.Date(2026, 10, 2, 18, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		in   any
		want store.UsageWindow
		ok   bool
	}{
		{map[string]any{"used_percent": 3.0, "window_minutes": 60.0, "resets_at": "1791580225"}, store.UsageWindow{Label: "60m", UsedPercent: 3, WindowMinutes: 60, ResetsAt: "2026-10-09T21:10:25Z"}, true},
		{map[string]any{"used_percent": "7.5"}, store.UsageWindow{UsedPercent: 7.5}, true},
		{map[string]any{"window_minutes": 300.0}, store.UsageWindow{}, false},
		{nil, store.UsageWindow{}, false},
		{"weekly", store.UsageWindow{}, false},
	} {
		got, ok := codexWindow(c.in, at)
		if ok != c.ok || got != c.want {
			t.Errorf("codexWindow(%v) = %+v %v, want %+v %v", c.in, got, ok, c.want, c.ok)
		}
	}
	if _, ok := codexRateLimits(filepath.Join("testdata", "codex-child-rollout.jsonl")); ok {
		t.Error("a rollout without rate limits gave some")
	}
}
