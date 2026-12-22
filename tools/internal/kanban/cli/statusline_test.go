package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// needShell skips where --then has no POSIX shell to run in (Windows without Git Bash on PATH).
func needShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		return
	}
	for _, sh := range []string{"sh", "bash"} {
		if _, err := exec.LookPath(sh); err == nil {
			return
		}
	}
	t.Skip("no sh or bash on PATH")
}

func statusJSON(t *testing.T, dir string, extra map[string]any) string {
	t.Helper()
	m := map[string]any{"session_id": "s1", "model": map[string]any{"id": "claude-opus-5-5"}, "workspace": map[string]any{"current_dir": dir}}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// TestStatuslinePassThrough: with --then the user's command gets exactly the bytes Claude Code sent
// and its stdout and exit code come back exactly, CRs, non-ASCII bytes, missing final newline and
// all. With no board, or a JSON that does not parse, that is all; with a board, the board's line
// follows as a row of its own.
func TestStatuslinePassThrough(t *testing.T) {
	needShell(t)
	p := newProject(t)
	for _, in := range []string{
		statusJSON(t, p.root, nil) + "\r\ncaf\xc3\xa9 and no final newline",
		statusJSON(t, t.TempDir(), nil),
		"not json at all\r\n",
		"",
	} {
		out, errOut, code := p.runIn(in, "statusline", "--then", "cat")
		if out != in || errOut != "" || code != 0 {
			t.Fatalf("cat through statusline: exit %d, stdout %q, stderr %q; want %q", code, out, errOut, in)
		}
	}
	out, _, code := p.runIn(statusJSON(t, p.root, nil), "statusline", "--then", `printf 'a\r\nb\303\251'; exit 3`)
	if out != "a\r\nb\xc3\xa9\nkanban down · 0 in flight · 0 waiting\n" || code != 3 {
		t.Fatalf("printf through statusline: exit %d, stdout %q", code, out)
	}
	if out, _, _ := p.runIn(statusJSON(t, p.root, nil), "statusline", "--then", `printf 'x\n'`); out != "x\nkanban down · 0 in flight · 0 waiting\n" {
		t.Fatalf("a line with its newline: %q", out)
	}
	// An unquoted command arrives as several words: they are one command line again.
	if out, _, _ := p.runIn("", "statusline", "--then", "printf", "%s-%s", "x", "y"); out != "x-y" {
		t.Fatalf("joined words: %q", out)
	}
	if out, _, code := p.runIn("", "statusline", "--then=printf", "ok"); out != "ok" || code != 0 {
		t.Fatalf("--then=: %q %d", out, code)
	}
	// No board, no --then: nothing printed, exit 0.
	if out, errOut, code := p.runIn(statusJSON(t, t.TempDir(), nil), "statusline"); out != "" || errOut != "" || code != 0 {
		t.Fatalf("no board: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// TestStatuslineUsage: the board keeps Claude's rate limits from the statusLine JSON in
// runtime/usage.json, announces a change with usage.updated (not a repeat), and without --then
// adds the 5-hour window to the board's line.
func TestStatuslineUsage(t *testing.T) {
	p := newProject(t)
	p.now = time.Now().UTC()
	as(t, "s1") // the status line's own session holds the lease
	p.must("add", "--title", "Fix login", "--goal", "g", "--done-when", "d")
	p.must("start", "1", "--agent", "k1-fix-login-sonnet", "--model", "sonnet")
	limits := map[string]any{"rate_limits": map[string]any{
		"five_hour": map[string]any{"used_percentage": 23.4, "resets_at": 1791580225},
		"seven_day": map[string]any{"used_percentage": 41},
	}}
	out, errOut, code := p.runIn(statusJSON(t, p.root, limits), "statusline")
	if out != "kanban down · 1 in flight · 0 waiting · 5h 23%\n" || errOut != "" || code != 0 {
		t.Fatalf("statusline: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	u := p.store().ReadUsage()
	want := store.ClaudeUsage{FiveHour: &store.UsageWindow{UsedPercent: 23.4, ResetsAt: "2026-10-09T21:10:25Z"},
		SevenDay: &store.UsageWindow{UsedPercent: 41}}
	if u.Claude == nil || *u.Claude.FiveHour != *want.FiveHour || *u.Claude.SevenDay != *want.SevenDay || u.Claude.At == "" || u.Codex != nil {
		t.Fatalf("usage %+v", u.Claude)
	}
	updates := func() int {
		evs, _ := p.store().ReadEvents(0)
		n := 0
		for _, ev := range evs {
			if ev.Type == "usage.updated" {
				n++
			}
		}
		return n
	}
	if n := updates(); n != 1 {
		t.Fatalf("%d usage.updated events", n)
	}
	p.runIn(statusJSON(t, p.root, limits), "statusline")
	if n := updates(); n != 1 {
		t.Fatalf("an unchanged status line announced usage again: %d", n)
	}
	limits["rate_limits"].(map[string]any)["five_hour"].(map[string]any)["used_percentage"] = 30
	p.runIn(statusJSON(t, p.root, limits), "statusline", "--then", "true")
	if n := updates(); n != 2 || p.store().ReadUsage().Claude.FiveHour.UsedPercent != 30 {
		t.Fatalf("a change: %d events, %+v", n, p.store().ReadUsage().Claude.FiveHour)
	}
	// No rate limits in this response (an API key user, or before the first reply): the line uses
	// what the board kept; a window that is not there is left out.
	if out, _, _ := p.runIn(statusJSON(t, p.root, nil), "statusline"); out != "kanban down · 1 in flight · 0 waiting · 5h 30%\n" {
		t.Fatalf("without rate limits: %q", out)
	}
	q := newProject(t)
	if out, _, _ := q.runIn(statusJSON(t, q.root, map[string]any{"rate_limits": map[string]any{"seven_day": map[string]any{"used_percentage": 5}}}), "statusline"); out != "kanban down · 0 in flight · 0 waiting\n" {
		t.Fatalf("seven day only: %q", out)
	}
}

// TestStatuslineAddress: the line shows the page's address while the server's process runs, and
// "down" once it is gone, without asking the server anything. The board is the session's project
// folder's, before its current folder's, and a second session sees that another one orchestrates.
func TestStatuslineAddress(t *testing.T) {
	p := newProject(t)
	p.now = time.Now().UTC()
	st := p.store()
	info := map[string]any{"schema": 1, "pid": os.Getpid(), "port": 24817, "token": "t0k", "url": "http://127.0.0.1:24817/"}
	if err := st.WriteRuntime("server.json", info); err != nil {
		t.Fatal(err)
	}
	if out, _, _ := p.runIn(statusJSON(t, p.root, nil), "statusline"); out != "kanban http://127.0.0.1:24817 · 0 in flight · 0 waiting\n" {
		t.Fatalf("server up: %q", out)
	}
	info["pid"] = 2147483000 // no such process
	if err := st.WriteRuntime("server.json", info); err != nil {
		t.Fatal(err)
	}
	if out, _, _ := p.runIn(statusJSON(t, p.root, nil), "statusline"); out != "kanban down · 0 in flight · 0 waiting\n" {
		t.Fatalf("server gone: %q", out)
	}

	// project_dir wins over current_dir; a project_dir with no board falls through to it.
	q := newProject(t)
	q.now = p.now
	as(t, "s9")
	q.must("add", "--title", "Other", "--goal", "g", "--done-when", "d")
	q.must("start", "1", "--agent", "k1-other-sonnet", "--model", "sonnet")
	both := map[string]any{"workspace": map[string]any{"project_dir": q.root, "current_dir": p.root}}
	if out, _, _ := p.runIn(statusJSON(t, p.root, both), "statusline"); out != "kanban down · 1 in flight · 0 waiting · another session orchestrates\n" {
		t.Fatalf("project_dir first: %q", out)
	}
	none := map[string]any{"workspace": map[string]any{"project_dir": t.TempDir(), "current_dir": p.root}}
	if out, _, _ := p.runIn(statusJSON(t, p.root, none), "statusline"); out != "kanban down · 0 in flight · 0 waiting\n" {
		t.Fatalf("project_dir without a board: %q", out)
	}
	mine := map[string]any{"session_id": "s9", "workspace": map[string]any{"project_dir": q.root}}
	if out, _, _ := p.runIn(statusJSON(t, q.root, mine), "statusline"); out != "kanban down · 1 in flight · 0 waiting\n" {
		t.Fatalf("the orchestrator's own line: %q", out)
	}
}

// TestStatuslineBound: a busy board never holds up the status line: the board's part gives up
// after about 300 ms and the user's command still runs and passes through. Without the bound it
// would wait out the store's 10 s lock timeout, so the checks stay well under that while leaving
// room for a machine busy with every package's tests.
func TestStatuslineBound(t *testing.T) {
	needShell(t)
	p := newProject(t)
	st := p.store()
	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		st.UpdateLive(store.Actor{By: "cli"}, func(*store.Live, store.EmitFunc) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	// Wait for the holder to finish writing, or it races the temp folder's cleanup.
	defer func() { close(release); <-done }()
	start := time.Now()
	out, _, code := p.runIn(statusJSON(t, p.root, nil), "statusline", "--then", "printf ok")
	if took := time.Since(start); out != "ok" || code != 0 || took > 5*time.Second {
		t.Fatalf("with the board locked: %q exit %d in %s", out, code, took)
	}
	start = time.Now()
	if out, _, _ := p.runIn(statusJSON(t, p.root, nil), "statusline"); out != "" || time.Since(start) > 4*time.Second {
		t.Fatalf("line with the board locked: %q in %s", out, time.Since(start))
	}
}
