package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// clearIdentity removes every session and server variable the real environment may carry (these
// tests run inside Claude Code), so each test sets exactly the identity it needs.
func clearIdentity(t *testing.T) {
	t.Helper()
	for _, k := range []string{"AGENT_KANBAN_SESSION", "AGENT_KANBAN_CLIENT", "AGENT_KANBAN_PID",
		"CLAUDE_CODE_SESSION_ID", "CLAUDE_PID", "CODEX_THREAD_ID", "AGENT_KANBAN_ROOT",
		"AGENT_KANBAN_NO_SERVER", "AGENT_KANBAN_ROLE", "AGENT_KANBAN_HOOKS", "AGENT_KANBAN_HOOK_DEBUG",
		"CLAUDECODE", "CLAUDE_PROJECT_DIR"} {
		t.Setenv(k, "")
	}
}

// project is a scratch project folder with a board, driven through Main.
type project struct {
	t      *testing.T
	root   string
	now    time.Time
	goos   string
	mu     sync.Mutex
	spawns []string
	opens  int // spawns asked to open the page themselves (serve --open)
	opened []string
	spawn  func(root string) error // replaces the recording spawn when set
}

var fixedNow = time.Date(2026, 10, 2, 14, 0, 0, 0, time.UTC)

func newProject(t *testing.T) *project {
	t.Helper()
	clearIdentity(t)
	root := filepath.Join(t.TempDir(), "myproject")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	p := &project{t: t, root: root, now: fixedNow, goos: "linux"}
	if _, _, code := p.run("init"); code != 0 {
		t.Fatalf("init failed: %d", code)
	}
	return p
}

func (p *project) env(stdin string) Env {
	return Env{
		Stdin: strings.NewReader(stdin),
		Cwd:   p.root,
		Now:   func() time.Time { return p.now },
		GOOS:  p.goos,
		Spawn: func(root string, open bool) error {
			p.mu.Lock()
			if open {
				p.opens++
			}
			p.spawns = append(p.spawns, root)
			f := p.spawn
			p.mu.Unlock()
			if f != nil {
				return f(root)
			}
			return nil
		},
		OpenBrowser: func(url string) error {
			p.mu.Lock()
			p.opened = append(p.opened, url)
			p.mu.Unlock()
			return nil
		},
		UpWait: 500 * time.Millisecond,
	}
}

// run runs one command line and returns stdout, stderr, and the exit code.
func (p *project) run(args ...string) (string, string, int) {
	return p.runIn("", args...)
}

func (p *project) runIn(stdin string, args ...string) (string, string, int) {
	p.t.Helper()
	var out, errw bytes.Buffer
	env := p.env(stdin)
	env.Stdout, env.Stderr = &out, &errw
	code := Main(args, env)
	return out.String(), errw.String(), code
}

// must runs a command that has to succeed and returns its stdout.
func (p *project) must(args ...string) string {
	p.t.Helper()
	out, errOut, code := p.run(args...)
	if code != 0 {
		p.t.Fatalf("%v: exit %d, stderr %q", args, code, errOut)
	}
	return out
}

// expect runs a command and checks its exit code.
func (p *project) expect(code int, args ...string) (string, string) {
	p.t.Helper()
	out, errOut, got := p.run(args...)
	if got != code {
		p.t.Fatalf("%v: exit %d, want %d; stdout %q stderr %q", args, got, code, out, errOut)
	}
	return out, errOut
}

func (p *project) store() *store.Store {
	p.t.Helper()
	st, err := store.Open(p.root)
	if err != nil {
		p.t.Fatal(err)
	}
	st.Now = func() time.Time { return p.now }
	return st
}

func (p *project) spawned() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.spawns)
}

func (p *project) openedURLs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{}, p.opened...)
}

// as sets the session identity for the commands that follow.
func as(t *testing.T, session string) {
	t.Helper()
	t.Setenv("AGENT_KANBAN_SESSION", session)
	t.Setenv("AGENT_KANBAN_CLIENT", "claude")
}

// fakeServer answers /api/health and /api/shutdown like the board server.
type fakeServer struct {
	srv   *httptest.Server
	token string
	mu    sync.Mutex
	tabs  int
	down  bool
	calls int
}

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{token: strings.Repeat("ab", 32)}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("X-Agent-Kanban-Token") != f.token {
			http.Error(w, `{"error":{"code":"unauthorized"}}`, http.StatusUnauthorized)
			return
		}
		f.calls++
		if f.down {
			http.Error(w, "gone", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/api/health":
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "pid": 1, "port": f.port(), "version": Version, "tabs": f.tabs})
		case "/api/shutdown":
			f.down = true
			w.WriteHeader(http.StatusAccepted)
			w.Write([]byte("{}"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeServer) port() int {
	u := f.srv.Listener.Addr().String()
	n, _ := strconv.Atoi(u[strings.LastIndex(u, ":")+1:])
	return n
}

// announce writes server.json for this fake, as a running server does.
func (f *fakeServer) announce(t *testing.T, st *store.Store) {
	t.Helper()
	info := serverInfo{Schema: 1, PID: 1, Port: f.port(), Token: f.token,
		URL: "http://127.0.0.1:" + strconv.Itoa(f.port()) + "/", Version: Version}
	if err := st.WriteRuntime("server.json", info); err != nil {
		t.Fatal(err)
	}
}
