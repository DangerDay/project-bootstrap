package hooks

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// hookOut runs one event and returns the additionalContext it injected, "" for none.
func (b *board) hookOut(event, client string, payload map[string]any) string {
	b.t.Helper()
	raw, _ := json.Marshal(payload)
	var out bytes.Buffer
	Run(Options{Event: event, Client: client, Stdin: bytes.NewReader(raw), Stdout: &out, Cwd: b.root,
		Now: func() time.Time { return b.now }, Getenv: b.env.get, Environ: b.env.list,
		Pending: func(*store.Store, store.Actor) (string, error) { return "", nil }})
	if out.Len() == 0 {
		return ""
	}
	var v struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		b.t.Fatalf("hook output %q: %v", out.String(), err)
	}
	return v.HookSpecificOutput.AdditionalContext
}

// Each way a card leaves In flight (land, the git poller's land, requeue, drop, wait-on-me) gives
// the Claude orchestrator one note to stop that card's agent, in its next hook context and only
// once. Codex agents, subagents, other sessions, and Codex sessions get none.
func TestStopNotes(t *testing.T) {
	b := newBoard(t)
	cli := store.Actor{By: "cli", Session: "orch", Client: "claude"}
	main := map[string]any{"session_id": "orch", "cwd": b.root, "tool_name": "Bash"}
	landed := b.task("Land me", "k1-land-me-sonnet", "claude")
	requeued := b.task("Requeue me", "k2-requeue-me-sonnet", "claude")
	dropped := b.task("Drop me", "k3-drop-me-sonnet", "claude")
	waiting := b.task("Wait", "k4-wait-sonnet", "claude")
	merged := b.task("Merged", "k5-merged-sonnet", "claude")
	codex := b.task("Codex one", "k6_codex_one_gpt", "codex")
	st := b.store()
	br := "agent/k5"
	if _, err := st.Edit(cli, merged, store.Patch{Branch: &br}, nil, ""); err != nil {
		t.Fatal(err)
	}
	// The first look starts the session's cursor at the end: what happened before is not raised.
	if got := b.hookOut("PostToolUse", "claude", main); got != "" {
		t.Fatalf("first look said %q", got)
	}

	for _, err := range []error{
		errOf(st.Land(cli, landed, "abcdef1")),
		errOf(st.Requeue(cli, requeued)),
		errOf(st.Drop(cli, dropped)),
		errOf(st.WaitOnMe(cli, waiting, "which name?")),
		errOf(st.LandMerged(store.Actor{By: "git"}, merged, br, "1234567")),
		errOf(st.Land(cli, codex, "abcdef2")),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	// A subagent's tool call, another session, and a Codex session hear nothing, and leave the
	// orchestrator's notes for it.
	if got := b.hookOut("PostToolUse", "claude", map[string]any{"session_id": "orch", "agent_id": "a1", "cwd": b.root, "tool_name": "Bash"}); got != "" {
		t.Fatalf("subagent got %q", got)
	}
	if got := b.hookOut("PostToolUse", "claude", map[string]any{"session_id": "other", "cwd": b.root, "tool_name": "Bash"}); got != "" {
		t.Fatalf("another session got %q", got)
	}
	if got := b.hookOut("PostToolUse", "codex", main); got != "" {
		t.Fatalf("a codex session got %q", got)
	}

	got := b.hookOut("PostToolUse", "claude", main)
	want := strings.Join([]string{
		"k1 landed: stop its agent k1-land-me-sonnet if it's idle (TaskStop with that name).",
		"k2 requeued: stop its agent k2-requeue-me-sonnet if it's idle (TaskStop with that name).",
		"k3 dropped: stop its agent k3-drop-me-sonnet if it's idle (TaskStop with that name).",
		"k4 is waiting on you: stop its agent k4-wait-sonnet if it's idle (TaskStop with that name).",
		"k5 landed: stop its agent k5-merged-sonnet if it's idle (TaskStop with that name).",
	}, "\n")
	if got != want {
		t.Fatalf("notes:\n%s\nwant:\n%s", got, want)
	}
	// Once only.
	if got := b.hookOut("PostToolUse", "claude", main); got != "" {
		t.Fatalf("second look repeated %q", got)
	}

	// The next prompt carries a note too, after the board's pending line.
	again := b.task("Another", "k7-another-sonnet", "claude")
	if _, err := st.Requeue(cli, again); err != nil {
		t.Fatal(err)
	}
	if got := b.hookOut("UserPromptSubmit", "claude", map[string]any{"session_id": "orch", "cwd": b.root, "prompt": "hi"}); got !=
		"k7 requeued: stop its agent k7-another-sonnet if it's idle (TaskStop with that name)." {
		t.Fatalf("prompt-submit got %q", got)
	}
	if got := b.hookOut("UserPromptSubmit", "claude", map[string]any{"session_id": "orch", "cwd": b.root, "prompt": "hi"}); got != "" {
		t.Fatalf("prompt-submit repeated %q", got)
	}
	// A card that leaves another lane, or never had an agent, gives no note.
	plain := b.task("Plain", "", "claude")
	if _, err := st.Drop(cli, plain); err != nil {
		t.Fatal(err)
	}
	if got := b.hookOut("PostToolUse", "claude", main); got != "" {
		t.Fatalf("a ready card's drop gave %q", got)
	}
}

func errOf(_ *store.View, err error) error { return err }

func TestWithNotes(t *testing.T) {
	for _, c := range [][3]string{
		{"summary\n", "", "summary\n"},
		{"summary\n", "k1 landed: ...", "summary\nk1 landed: ..."},
		{"", "k1 landed: ...", "k1 landed: ..."},
		{"", "", ""},
	} {
		if got := withNotes(c[0], c[1]); got != c[2] {
			t.Errorf("withNotes(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}
