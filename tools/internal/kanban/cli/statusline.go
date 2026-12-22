package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

const (
	// statuslineWait bounds the board's part of a status line: reading the JSON's usage into the
	// board and the board's line. The user's own command is never cut short.
	statuslineWait = 300 * time.Millisecond
	// statuslineStdinMax bounds the statusLine JSON read; statuslineStdinWait bounds waiting for it.
	statuslineStdinMax  = 4 << 20
	statuslineStdinWait = 2 * time.Second
)

// cmdStatuslineRaw is `statusline [--then <command>]` (CONTRACT.md section 4.2), for Claude Code's
// statusLine setting, which runs it with the session's JSON on stdin. It keeps the plan usage that
// JSON carries (rate_limits) for the Status panel, and prints the board's line: its address and
// lane counts. With --then it first runs that command through the platform shell with the same
// stdin bytes, passes its stdout, stderr, and exit code through, and adds the board's line as a
// row below. It never breaks the status line: with no board, or on any error, the board's part is
// simply skipped, and that part is bounded to about 300 ms.
func cmdStatuslineRaw(r *runner, args []string) int {
	then := ""
	for i, a := range args {
		if a == "--then" {
			then = strings.Join(args[i+1:], " ")
			break
		}
		if v, ok := strings.CutPrefix(a, "--then="); ok {
			then = strings.Join(append([]string{v}, args[i+1:]...), " ")
			break
		}
	}
	stdin := readAllBounded(r.env.Stdin, statuslineStdinMax, statuslineStdinWait)

	part := make(chan string, 1)
	go func() {
		defer func() {
			if recover() != nil {
				part <- ""
			}
		}()
		part <- r.statuslineBoard(stdin, then != "")
	}()
	if then == "" {
		select {
		case line := <-part:
			if line != "" {
				fmt.Fprintln(r.out, line)
			}
		case <-time.After(statuslineWait):
		}
		return 0
	}
	out := &lastByteWriter{w: r.out}
	code := runThrough(then, stdin, out, r.errw, r.env.GOOS)
	select {
	case line := <-part:
		if line != "" {
			if out.n > 0 && out.last != '\n' {
				fmt.Fprintln(r.out)
			}
			fmt.Fprintln(r.out, line)
		}
	case <-time.After(statuslineWait):
	}
	return code
}

// lastByteWriter passes writes through and remembers the last byte, so the board's row starts on
// a line of its own after a command whose output has no final newline.
type lastByteWriter struct {
	w    io.Writer
	n    int64
	last byte
}

func (l *lastByteWriter) Write(p []byte) (int, error) {
	n, err := l.w.Write(p)
	if n > 0 {
		l.n += int64(n)
		l.last = p[n-1]
	}
	return n, err
}

// readAllBounded reads r to its end, at most max bytes, waiting at most wait; a terminal reads as
// empty, since nothing will ever close it.
func readAllBounded(r io.Reader, max int64, wait time.Duration) []byte {
	if f, ok := r.(*os.File); ok {
		if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			return nil
		}
	}
	got := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(r, max))
		got <- b
	}()
	select {
	case b := <-got:
		return b
	case <-time.After(wait):
		return nil
	}
}

// runThrough runs command through the platform shell with stdin's bytes and passes its stdout and
// stderr through as they come, returning its exit code. Claude Code runs status line commands in
// Git Bash on Windows, so sh comes first there too; cmd only when no sh or bash is on PATH.
func runThrough(command string, stdin []byte, stdout, stderr io.Writer, goos string) int {
	shell, flag := "/bin/sh", "-c"
	if goos == "windows" || runtime.GOOS == "windows" {
		shell, flag = "cmd", "/C"
		for _, sh := range []string{"sh", "bash"} {
			if p, err := exec.LookPath(sh); err == nil {
				shell, flag = p, "-c"
				break
			}
		}
	}
	cmd := exec.Command(shell, flag, command)
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return exit.ExitCode()
		}
		return 127
	}
	return 0
}

// statuslineJSON is the part of Claude Code's statusLine input the board reads.
type statuslineJSON struct {
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	Workspace struct {
		ProjectDir string `json:"project_dir"`
		CurrentDir string `json:"current_dir"`
	} `json:"workspace"`
	RateLimits map[string]any `json:"rate_limits"`
}

// statuslineBoard is the board's part: it finds the board from the JSON's folders, keeps its rate
// limits in runtime/usage.json, and returns the board's line, without the usage part when wrapped
// (the user's own line is there). "" when there is no board or anything goes wrong.
func (r *runner) statuslineBoard(stdin []byte, wrapped bool) string {
	var in statuslineJSON
	if json.Unmarshal(bytes.TrimPrefix(stdin, []byte{0xEF, 0xBB, 0xBF}), &in) != nil {
		return ""
	}
	root := statuslineRoot([]string{in.Workspace.ProjectDir, in.Workspace.CurrentDir, in.Cwd}, r.cwd())
	if root == "" {
		return ""
	}
	st, err := store.Open(root)
	if err != nil {
		return ""
	}
	st.LockTimeout = statuslineWait / 2
	st.Now = r.now
	claude := claudeUsage(in.RateLimits, r.now())
	if claude != nil {
		now := r.now()
		cur := st.ReadUsage().Claude
		if cur == nil || !sameClaude(cur, claude) || stale(cur.At, now) {
			st.UpdateUsage(store.Actor{By: "cli"}, func(u *store.Usage) { u.Claude = claude })
		}
	}
	sn, err := st.Snapshot()
	if err != nil {
		return ""
	}
	addr := boardAddress(st)
	if addr == "" {
		addr = "down"
	}
	out := fmt.Sprintf("kanban %s · %d in flight · %d waiting", addr, len(sn.Board.Lanes.InFlight), len(sn.Board.Lanes.WaitingOnMe))
	if !wrapped {
		if claude == nil {
			claude = st.ReadUsage().Claude
		}
		if claude != nil && claude.FiveHour != nil {
			out += fmt.Sprintf(" · 5h %.0f%%", claude.FiveHour.UsedPercent)
		}
	}
	if sn.Lease.Connected && in.SessionID != "" && sn.Lease.Session != in.SessionID {
		out += " · another session orchestrates"
	}
	return out
}

// boardAddress is the page's address, http://127.0.0.1:<port>, from server.json while the server's
// process runs, else "". It asks the server nothing, so a status line or hook never keeps an idle
// server alive. The page needs no token in the address: a new tab gets one from /api/session.
func boardAddress(st *store.Store) string {
	if info := readServerInfo(st); info != nil && st.Alive(info.PID) {
		return strings.TrimSuffix(info.url(), "/")
	}
	return ""
}

// statuslineRoot is the board for the first of dirs that has one: the session's project folder
// (where its hooks find the board), then its current folder, then the JSON's cwd. fallback is
// used only when the JSON names no folder at all.
func statuslineRoot(dirs []string, fallback string) string {
	named := false
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		named = true
		if root, err := store.Resolve(d); err == nil {
			return root
		}
	}
	if !named && fallback != "" {
		if root, err := store.Resolve(fallback); err == nil {
			return root
		}
	}
	return ""
}

// claudeUsage reads the statusLine's rate_limits: five_hour and seven_day, each optional, each
// {used_percentage, resets_at (epoch seconds)}. nil when neither is there.
func claudeUsage(rl map[string]any, now time.Time) *store.ClaudeUsage {
	window := func(key string) *store.UsageWindow {
		m, ok := rl[key].(map[string]any)
		if !ok {
			return nil
		}
		used, ok := jsonNumber(m["used_percentage"])
		if !ok {
			return nil
		}
		w := &store.UsageWindow{UsedPercent: used}
		if r, ok := jsonNumber(m["resets_at"]); ok && r > 0 {
			w.ResetsAt = time.Unix(int64(r), 0).UTC().Format(time.RFC3339)
		}
		return w
	}
	u := &store.ClaudeUsage{FiveHour: window("five_hour"), SevenDay: window("seven_day"), At: now.UTC().Format(time.RFC3339Nano)}
	if u.FiveHour == nil && u.SevenDay == nil {
		return nil
	}
	return u
}

func sameClaude(a, b *store.ClaudeUsage) bool {
	eq := func(x, y *store.UsageWindow) bool {
		return (x == nil && y == nil) || (x != nil && y != nil && *x == *y)
	}
	return eq(a.FiveHour, b.FiveHour) && eq(a.SevenDay, b.SevenDay)
}

// stale reports usage observed over a minute ago, refreshed even when unchanged so its at stays
// honest.
func stale(at string, now time.Time) bool {
	t, err := time.Parse(time.RFC3339Nano, at)
	return err != nil || now.Sub(t) > time.Minute
}

func jsonNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}

func cmdStatusline(r *runner, p *parsed) error { return nil } // unreachable: Main routes statusline to cmdStatuslineRaw
