package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

func TestAutoStart(t *testing.T) {
	p := newProject(t)
	// No server.json: the command spawns a server and does not wait for it.
	start := time.Now()
	out := p.must("list")
	if p.spawned() != 1 || !strings.Contains(out, "| server: starting\n") {
		t.Fatalf("spawns %d, list %q", p.spawned(), out)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("auto-start waited for the server")
	}
	if p.spawns[0] != p.root {
		t.Fatalf("spawned for %q", p.spawns[0])
	}

	// A healthy server: nothing spawned, header says up.
	f := newFakeServer(t)
	f.announce(t, p.store())
	out = p.must("list")
	if p.spawned() != 1 || !strings.Contains(out, "| server: up\n") {
		t.Fatalf("spawns %d, list %q", p.spawned(), out)
	}
	p.must("add", "--title", "x", "--draft")
	if p.spawned() != 1 || f.calls < 2 {
		t.Fatalf("spawns %d, health calls %d", p.spawned(), f.calls)
	}

	// A stale server.json (nothing answers): spawn again.
	f.mu.Lock()
	f.down = true
	f.mu.Unlock()
	p.must("show", "1")
	if p.spawned() != 2 {
		t.Fatalf("spawns %d after the server went away", p.spawned())
	}
	// A wrong token is not our server.
	f.mu.Lock()
	f.down, f.token = false, strings.Repeat("cd", 32)
	f.mu.Unlock()
	p.must("show", "1")
	if p.spawned() != 3 {
		t.Fatalf("spawns %d with a wrong token", p.spawned())
	}

	// Opting out, and the commands that never start one.
	p.must("list", "--no-server")
	t.Setenv("AGENT_KANBAN_NO_SERVER", "1")
	p.must("show", "1")
	if out := p.must("list"); !strings.Contains(out, "| server: down\n") {
		t.Fatalf("list with AGENT_KANBAN_NO_SERVER: %q", out)
	}
	t.Setenv("AGENT_KANBAN_NO_SERVER", "")
	p.must("check")
	p.must("init")
	p.must("down")
	if p.spawned() != 3 {
		t.Fatalf("spawns %d from commands that must not start a server", p.spawned())
	}

	// A server that holds server.lock but does not answer yet is starting: no second spawn.
	release, err := p.store().LockServer()
	if err != nil {
		t.Fatal(err)
	}
	if out := p.must("list"); !strings.Contains(out, "| server: starting\n") || p.spawned() != 3 {
		t.Fatalf("spawns %d, list %q", p.spawned(), out)
	}
	release()

	// A failed spawn still lets the command work.
	p.spawn = func(string) error { return errors.New("no exec") }
	if out := p.must("list"); !strings.Contains(out, "| server: down\n") {
		t.Fatalf("list after a failed spawn %q", out)
	}
}

func TestUp(t *testing.T) {
	p := newProject(t)
	f := newFakeServer(t)
	// The spawned server announces itself a moment later; up waits for it.
	p.spawn = func(string) error {
		go func() {
			time.Sleep(100 * time.Millisecond)
			f.announce(t, p.store())
		}()
		return nil
	}
	out := p.must("up")
	url := "http://127.0.0.1:" + jsonInt(f.port()) + "/"
	if out != "board: "+url+"\n" {
		t.Fatalf("up printed %q", out)
	}
	if o := p.openedURLs(); len(o) != 1 || o[0] != url+"#token="+f.token {
		t.Fatalf("opened %v", o)
	}
	// A tab is connected: no second browser.
	f.mu.Lock()
	f.tabs = 1
	f.mu.Unlock()
	if out := p.must("up", "--print-url"); out != "board: "+url+"#token="+f.token+"\n" {
		t.Fatalf("up --print-url printed %q", out)
	}
	if len(p.openedURLs()) != 1 || p.spawned() != 1 {
		t.Fatalf("opened %v, spawns %d", p.openedURLs(), p.spawned())
	}
	// --open opens one anyway: the counted tab may be one the user cannot see.
	p.must("up", "--open")
	if o := p.openedURLs(); len(o) != 2 || o[1] != url+"#token="+f.token {
		t.Fatalf("up --open opened %v", o)
	}
	p.expect(2, "up", "--open", "--no-open")
	f.mu.Lock()
	f.tabs = 0
	f.mu.Unlock()
	p.must("up", "--no-open")
	if len(p.openedURLs()) != 2 {
		t.Fatal("--no-open opened a browser")
	}
	if out := p.must("up", "--json", "--no-open"); !strings.Contains(out, `"url": "`+url+`"`) {
		t.Fatalf("up --json %q", out)
	}

	// down stops it.
	if out := p.must("down"); out != "stopped\n" {
		t.Fatalf("down printed %q", out)
	}
	if out := p.must("down"); out != "not running\n" {
		t.Fatalf("second down printed %q", out)
	}

	// A server that never comes up: exit 1 after the wait.
	q := newProject(t)
	_, errOut := q.expect(1, "up")
	if !strings.Contains(errOut, "the server did not answer within") {
		t.Fatalf("up stderr %q", errOut)
	}
	q.expect(2, "up", "now")
}

func TestServe(t *testing.T) {
	p := newProject(t)
	var got ServeOptions
	var gotRoot string
	env := p.env("")
	var out strings.Builder
	env.Stdout, env.Stderr = &out, &out
	env.Serve = func(ctx context.Context, st *store.Store, o ServeOptions) error {
		got, gotRoot = o, st.Root()
		o.Ready("http://127.0.0.1:4242/")
		return nil
	}
	if code := Main([]string{"serve", "--port", "4242", "--open"}, env); code != 0 {
		t.Fatalf("serve exit %d: %s", code, out.String())
	}
	if got.Port != 4242 || !got.PortSet || !got.Open || got.Version != Version || gotRoot != p.root {
		t.Fatalf("serve options %+v root %q", got, gotRoot)
	}
	if out.String() != "board: http://127.0.0.1:4242/\n" {
		t.Fatalf("serve printed %q", out.String())
	}
	// No --port: the server picks the project's stable port. --port 0: any free port.
	for args, want := range map[string]ServeOptions{"": {}, "--port 0": {PortSet: true}} {
		out.Reset()
		if code := Main(append([]string{"serve"}, strings.Fields(args)...), env); code != 0 || got.Port != want.Port || got.PortSet != want.PortSet {
			t.Fatalf("serve %s: %d %+v", args, code, got)
		}
	}
	if p.spawned() != 0 {
		t.Fatal("serve auto-started a server")
	}
	env.Serve = func(context.Context, *store.Store, ServeOptions) error {
		return errors.New("another agent-kanban server already runs")
	}
	out.Reset()
	if code := Main([]string{"serve"}, env); code != 1 || !strings.Contains(out.String(), "already runs") {
		t.Fatalf("second serve: %d %q", code, out.String())
	}
	p.expect(2, "serve", "--port", "http")
	p.expect(1, "serve") // this test binary's Env has no server
}

// TestDetachedChild is the child the spawn test starts; it does nothing in a normal run.
func TestDetachedChild(t *testing.T) {
	marker := os.Getenv("AGENT_KANBAN_TEST_MARKER")
	if marker == "" {
		return
	}
	wd, _ := os.Getwd()
	os.WriteFile(marker, []byte(wd), 0o644)
}

func TestStartDetached(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "child-ran")
	t.Setenv("AGENT_KANBAN_TEST_MARKER", marker)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := startDetached(exe, []string{"-test.run=^TestDetachedChild$"}, dir); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(marker); err == nil && len(data) > 0 {
			got, _ := filepath.EvalSymlinks(string(data))
			want, _ := filepath.EvalSymlinks(dir)
			if !strings.EqualFold(got, want) {
				t.Fatalf("child ran in %q, want %q", got, want)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the detached child never ran")
}

// TestCLIChild runs this package's Main as a child process for TestServerOutlivesItsSpawner, with
// the arguments after -- on the test binary's command line; it does nothing in a normal run.
func TestCLIChild(t *testing.T) {
	if os.Getenv("AGENT_KANBAN_TEST_CLI") == "" {
		return
	}
	self = testSelf
	os.Exit(Main(flag.Args(), Env{Serve: childServe}))
}

func testSelf() (string, []string, error) {
	exe, err := os.Executable()
	return exe, []string{"-test.run=^TestCLIChild$", "--"}, err
}

// childServe stands in for the server: it records its pid and its parent's, then rewrites a beat
// file every 50 ms until the stop file appears (or a minute passes).
func childServe(ctx context.Context, _ *store.Store, _ ServeOptions) error {
	dir := os.Getenv("AGENT_KANBAN_TEST_CLI")
	os.WriteFile(filepath.Join(dir, "server.pids"), []byte(fmt.Sprintf("%d %d", os.Getpid(), os.Getppid())), 0o644)
	for end := time.Now().Add(time.Minute); time.Now().Before(end); {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			return nil
		}
		os.WriteFile(filepath.Join(dir, "beat"), []byte(time.Now().Format(time.RFC3339Nano)), 0o644)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

// TestServerOutlivesItsSpawner: the server the auto-start spawns from a long-running command is
// not that command's child, so killing the command's process tree, which is what Claude Code does
// when it stops the background task running watch, leaves the server running (a
// killed server came back on a new port with a new token, and the open tab was dead).
func TestServerOutlivesItsSpawner(t *testing.T) {
	p := newProject(t)
	dir := t.TempDir()
	exe, pre, err := testSelf()
	if err != nil {
		t.Fatal(err)
	}
	watch := exec.Command(exe, append(pre, "watch", "--for", "60s", "--dir", p.root)...)
	watch.Env = append(os.Environ(), "AGENT_KANBAN_TEST_CLI="+dir)
	if err := watch.Start(); err != nil {
		t.Fatal(err)
	}
	beat := func() string { b, _ := os.ReadFile(filepath.Join(dir, "beat")); return string(b) }
	t.Cleanup(func() {
		watch.Process.Kill()
		watch.Wait()
		// Stop the server and let it finish before the temp folder goes.
		os.WriteFile(filepath.Join(dir, "stop"), nil, 0o644)
		for last, end := beat(), time.Now().Add(5*time.Second); time.Now().Before(end); {
			time.Sleep(200 * time.Millisecond)
			if now := beat(); now == last {
				break
			} else {
				last = now
			}
		}
	})
	var pid, ppid int
	for end := time.Now().Add(30 * time.Second); pid == 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("watch never started the server")
		}
		if b, err := os.ReadFile(filepath.Join(dir, "server.pids")); err == nil {
			fmt.Sscanf(string(b), "%d %d", &pid, &ppid)
		}
	}
	if ppid == watch.Process.Pid {
		t.Fatalf("the server (pid %d) is a child of watch (pid %d)", pid, ppid)
	}
	// Kill watch with its whole tree, as the client does.
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(watch.Process.Pid)).CombinedOutput(); err != nil {
			t.Fatalf("taskkill: %v %s", err, out)
		}
	} else {
		watch.Process.Kill()
	}
	watch.Wait()
	// The server still beats.
	first := beat()
	for end := time.Now().Add(10 * time.Second); beat() == first; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the server died with watch's process tree")
		}
	}
}

func TestBrowserCommand(t *testing.T) {
	u := "http://127.0.0.1:1/#token=ab"
	for goos, want := range map[string]string{"darwin": "open", "linux": "xdg-open", "freebsd": "xdg-open"} {
		if name, args := browserCommand(goos, u); name != want || len(args) != 1 || args[0] != u {
			t.Errorf("%s: %s %v", goos, name, args)
		}
	}
	if name, args := browserCommand("windows", u); !strings.HasSuffix(strings.ToLower(name), "rundll32.exe") && name != "rundll32" ||
		len(args) != 2 || args[1] != u {
		t.Errorf("windows: %s %v", name, args)
	}
}
