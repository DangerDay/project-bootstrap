package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// healthTimeout bounds the auto-start health check (CONTRACT.md section 4).
const healthTimeout = 300 * time.Millisecond

// serverInfo is runtime/server.json, written by the running server.
type serverInfo struct {
	Schema  int    `json:"schema"`
	PID     int    `json:"pid"`
	Port    int    `json:"port"`
	Token   string `json:"token"`
	URL     string `json:"url"`
	Started string `json:"started"`
	Version string `json:"version"`
}

func (i *serverInfo) url() string {
	if i.URL != "" {
		return i.URL
	}
	return fmt.Sprintf("http://127.0.0.1:%d/", i.Port)
}

// tokenURL is the page URL with the access token in the fragment, which never reaches a server.
func (i *serverInfo) tokenURL() string { return i.url() + "#token=" + i.Token }

// health is GET /api/health.
type health struct {
	OK      bool   `json:"ok"`
	PID     int    `json:"pid"`
	Port    int    `json:"port"`
	Version string `json:"version"`
	Tabs    int    `json:"tabs"`
}

// serverState is what the auto-start found and did.
type serverState struct {
	info    *serverInfo
	health  *health
	spawned bool // this command started a server
	locked  bool // a server holds server.lock but did not answer: it is starting
}

func (s *serverState) up() bool { return s != nil && s.health != nil }

// status is the list header's server field.
func (s *serverState) status() string {
	switch {
	case s.up():
		return "up"
	case s != nil && (s.spawned || s.locked):
		return "starting"
	}
	return "down"
}

func readServerInfo(st *store.Store) *serverInfo {
	var info serverInfo
	if err := st.ReadRuntime("server.json", &info); err != nil || info.Port <= 0 || info.Token == "" {
		return nil
	}
	return &info
}

// checkHealth calls GET /api/health; nil when the server does not answer in time.
func checkHealth(info *serverInfo, timeout time.Duration) *health {
	if info == nil {
		return nil
	}
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/health", info.Port), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("X-Agent-Kanban-Token", info.Token)
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var h health
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&h) != nil || !h.OK {
		return nil
	}
	return &h
}

// checkServer reads server.json and asks the server for its health, starting nothing.
func (r *runner) checkServer(st *store.Store) *serverState {
	info := readServerInfo(st)
	return &serverState{info: info, health: checkHealth(info, healthTimeout)}
}

// ensureServer makes sure a server runs: when the health check fails and no server holds
// server.lock, it spawns `agent-kanban serve` detached and does not wait for it.
func (r *runner) ensureServer(st *store.Store, spawn bool) *serverState {
	s := r.checkServer(st)
	if s.up() || !spawn {
		return s
	}
	release, err := st.LockServer()
	if err != nil {
		s.locked = true
		return s
	}
	release()
	if r.spawnServer(st.Root(), false) == nil {
		s.spawned = true
	}
	return s
}

// self is how this program starts itself: its executable, and the arguments that go before the
// command (tests start the test binary with a -test.run selector).
var self = func() (string, []string, error) {
	exe, err := os.Executable()
	return exe, nil, err
}

// spawnServer starts `agent-kanban serve --dir root --detach`, which starts the server detached
// and exits at once (cmdServe); with open, the server opens the page itself once it listens.
func (r *runner) spawnServer(root string, open bool) error {
	if r.env.Spawn != nil {
		return r.env.Spawn(root, open)
	}
	exe, pre, err := self()
	if err != nil {
		return err
	}
	args := append(pre, "serve", "--dir", root, "--detach")
	if open {
		args = append(args, "--open")
	}
	return startDetached(exe, args, root)
}

// hookUp is what up does, for the session-start hook, which runs sync and so never waits for a
// server. With none running (server.lock is free) it spawns `serve --open` detached: the new
// server opens the page once it listens, and has no tab yet. With one running it asks for the
// tab count (300 ms at most) and opens the page when none is connected.
func (r *runner) hookUp(st *store.Store) {
	if release, err := st.LockServer(); err == nil {
		release()
		r.spawnServer(st.Root(), true)
		return
	}
	if s := r.checkServer(st); s.up() && s.health.Tabs == 0 {
		r.openBrowser(s.info.tokenURL())
	}
}

func (r *runner) openBrowser(url string) error {
	if r.env.OpenBrowser != nil {
		return r.env.OpenBrowser(url)
	}
	name, args := browserCommand(r.env.GOOS, url)
	return startDetached(name, args, "")
}

func browserCommand(goos, url string) (string, []string) {
	switch goos {
	case "windows":
		exe := "rundll32"
		if root := os.Getenv("SystemRoot"); root != "" {
			exe = filepath.Join(root, "System32", "rundll32.exe")
		}
		return exe, []string{"url.dll,FileProtocolHandler", url}
	case "darwin":
		return "open", []string{url}
	}
	return "xdg-open", []string{url}
}

func (r *runner) upWait() time.Duration {
	if r.env.UpWait > 0 {
		return r.env.UpWait
	}
	return 3 * time.Second
}

// bringUp is what up does: start the server, wait for it to answer, and open the page when no
// tab is connected, or always with force.
func (r *runner) bringUp(st *store.Store, open, force bool, wait time.Duration) (s *serverState, opened bool, openErr error) {
	s = r.ensureServer(st, true)
	deadline := time.Now().Add(wait)
	for !s.up() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		next := r.checkServer(st)
		next.spawned = s.spawned
		s = next
	}
	if s.up() && (force || open && s.health.Tabs == 0) {
		if openErr = r.openBrowser(s.info.tokenURL()); openErr == nil {
			opened = true
		}
	}
	return s, opened, openErr
}

func cmdUp(r *runner, p *parsed) error {
	if len(p.pos) > 0 {
		return usagef("up takes no arguments; see agent-kanban up --help")
	}
	if p.has("open") && p.has("no-open") {
		return usagef("up takes --open or --no-open, not both")
	}
	st, err := r.open()
	if err != nil {
		return err
	}
	st.Heartbeat(r.actor)
	s, opened, openErr := r.bringUp(st, !p.has("no-open"), p.has("open"), r.upWait())
	if !s.up() {
		return &store.Error{Code: store.CodeInternal, Message: fmt.Sprintf(
			"the server did not answer within %s; run agent-kanban serve to see why", r.upWait())}
	}
	url := s.info.url()
	if p.has("print-url") {
		url = s.info.tokenURL()
	}
	if r.json {
		return r.writeJSON(struct {
			OK     bool   `json:"ok"`
			URL    string `json:"url"`
			Opened bool   `json:"opened"`
			Tabs   int    `json:"tabs"`
		}{true, url, opened, s.health.Tabs})
	}
	if openErr != nil {
		fmt.Fprintf(r.errw, "agent-kanban: could not open a browser (%v); open %s\n", openErr, s.info.tokenURL())
	}
	r.printf("board: %s\n", url)
	return nil
}

func cmdDown(r *runner, p *parsed) error {
	if len(p.pos) > 0 {
		return usagef("down takes no arguments")
	}
	st, err := r.open()
	if err != nil {
		return err
	}
	st.Heartbeat(r.actor)
	stopped := false
	if info := readServerInfo(st); info != nil && shutdown(info) {
		// It exits after answering; give it up to 3 s to be gone.
		stopped = true
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && checkHealth(info, healthTimeout) != nil {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if r.json {
		return r.writeJSON(struct {
			OK      bool `json:"ok"`
			Stopped bool `json:"stopped"`
		}{true, stopped})
	}
	if stopped {
		r.printf("stopped\n")
	} else {
		r.printf("not running\n")
	}
	return nil
}

// shutdown asks the server to exit; false when nothing accepted the request.
func shutdown(info *serverInfo) bool {
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/shutdown", info.Port),
		strings.NewReader("{}"))
	if err != nil {
		return false
	}
	req.Header.Set("X-Agent-Kanban-Token", info.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode/100 == 2
}

func cmdServe(r *runner, p *parsed) error {
	if len(p.pos) > 0 {
		return usagef("serve takes no arguments; see agent-kanban serve --help")
	}
	port, portSet := 0, false
	if v, ok := p.get("port"); ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 65535 {
			return usagef("--port is a port number, got %q", v)
		}
		port, portSet = n, true
	}
	if p.has("detach") {
		return r.serveDetached(p)
	}
	st, err := r.open()
	if err != nil {
		return err
	}
	if r.env.Serve == nil {
		return &store.Error{Code: store.CodeInternal, Message: "this build has no server"}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return r.env.Serve(ctx, st, ServeOptions{Port: port, PortSet: portSet, Open: p.has("open"), Version: Version,
		Ready: func(url string) { r.printf("board: %s\n", url) }})
}

// serveDetached is serve --detach: it starts the server (serve with the same folder, --open, and
// --port) as a detached process and returns at once, printing nothing. The auto-start runs the
// server through it, so the server's parent is a process that has already exited: a process-tree
// kill of whatever ran the command that started it (Claude Code stopping the background task that
// ran watch, or a hook or Bash call cut off at its timeout) cannot reach the server.
func (r *runner) serveDetached(p *parsed) error {
	exe, pre, err := self()
	if err != nil {
		return err
	}
	dir := r.cwd()
	args := append(pre, "serve", "--dir", dir)
	if p.has("open") {
		args = append(args, "--open")
	}
	if v, ok := p.get("port"); ok {
		args = append(args, "--port", v)
	}
	return startDetached(exe, args, dir)
}
