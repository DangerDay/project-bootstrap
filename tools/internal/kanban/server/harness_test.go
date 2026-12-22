package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/chat"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

func fastIntervals() *intervals {
	return &intervals{
		tail:      20 * time.Millisecond,
		keepalive: 100 * time.Millisecond,
		checks:    50 * time.Millisecond,
		git:       50 * time.Millisecond,
		leftovers: 200 * time.Millisecond,
		grace:     10 * time.Minute,
		branches:  time.Second,
		idleTick:  10 * time.Millisecond,
		seen:      20 * time.Millisecond,
	}
}

// fakeRunner stands in for the chat runner so tests start no real client.
type fakeRunner struct {
	mu    sync.Mutex
	calls []chat.Request
	fn    func(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error)
}

func (f *fakeRunner) Run(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	fn := f.fn
	f.mu.Unlock()
	if fn == nil {
		return reply("ok", "s-1"), nil
	}
	return fn(ctx, req, onDelta)
}

func (f *fakeRunner) requests() []chat.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]chat.Request{}, f.calls...)
}

func (f *fakeRunner) set(fn func(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error)) {
	f.mu.Lock()
	f.fn = fn
	f.mu.Unlock()
}

// reply is a finished turn the way the real runner reports one: patch blocks extracted.
func reply(text, session string) *chat.Result {
	clean, p := chat.ExtractPatch(text)
	return &chat.Result{Text: clean, Patch: p, SessionID: session, Tokens: 1200, Model: "test-model"}
}

type harness struct {
	t      *testing.T
	st     *store.Store
	info   Info
	base   string
	runner *fakeRunner
	srv    *server
	cancel context.CancelFunc
	done   chan error
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, _, err := store.Init(t.TempDir(), store.InitOptions{})
	if err != nil {
		t.Fatalf("init board: %v", err)
	}
	return st
}

// serve runs Serve on a free port with fast timers and a fake runner, and stops it at cleanup.
func serve(t *testing.T, st *store.Store, mod func(*Options)) *harness {
	t.Helper()
	if st == nil {
		st = newStore(t)
	}
	h := &harness{t: t, st: st, runner: &fakeRunner{}, done: make(chan error, 1)}
	ready := make(chan Info, 1)
	opts := Options{
		AnyPort:     true,
		IdleTimeout: -1,
		Runner:      h.runner,
		Version:     "agent-kanban test",
		Ready:       func(i Info) { ready <- i },
		iv:          fastIntervals(),
		modelOf:     func(client, session string) string { return "model-of-" + session },
		onServer:    func(s *server) { h.srv = s },
	}
	if mod != nil {
		mod(&opts)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() { h.done <- Serve(ctx, st, opts) }()
	select {
	case h.info = <-ready:
	case err := <-h.done:
		cancel()
		t.Fatalf("serve exited early: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("server did not start")
	}
	h.base = strings.TrimSuffix(h.info.URL, "/")
	t.Cleanup(func() {
		cancel()
		select {
		case <-h.done:
		case <-time.After(10 * time.Second):
			t.Error("server did not stop")
		}
	})
	return h
}

// wait blocks until Serve returns.
func (h *harness) wait(d time.Duration) error {
	h.t.Helper()
	select {
	case err := <-h.done:
		h.done <- err
		return err
	case <-time.After(d):
		h.t.Fatal("server still running")
		return nil
	}
}

type resp struct {
	status int
	header http.Header
	body   []byte
}

func (r resp) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.body, &m); err != nil {
		t.Fatalf("response is not JSON (%d): %s", r.status, r.body)
	}
	return m
}

func (r resp) code(t *testing.T) string {
	t.Helper()
	e, _ := r.json(t)["error"].(map[string]any)
	if e == nil {
		return ""
	}
	s, _ := e["code"].(string)
	return s
}

// call sends an authorized JSON request. mod can change the request before it goes out.
func (h *harness) call(method, path string, body any, mod ...func(*http.Request)) resp {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rd = strings.NewReader(b)
		case []byte:
			rd = bytes.NewReader(b)
		default:
			data, err := json.Marshal(body)
			if err != nil {
				h.t.Fatal(err)
			}
			rd = bytes.NewReader(data)
		}
	}
	req, err := http.NewRequest(method, h.base+path, rd)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set(tokenHeader, h.info.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, m := range mod {
		m(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{status: res.StatusCode, header: res.Header, body: data}
}

func (h *harness) want(r resp, status int) resp {
	h.t.Helper()
	if r.status != status {
		h.t.Fatalf("want %d, got %d: %s", status, r.status, r.body)
	}
	return r
}

// sseFrame is one parsed event-stream message.
type sseFrame struct {
	id    string
	event string
	data  string
}

type stream struct {
	t      *testing.T
	frames chan sseFrame
	close  func()
}

// open connects to the event stream; query is appended to the URL.
func (h *harness) open(query string, hdr map[string]string) *stream {
	h.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", h.base+"/api/events?token="+h.info.Token+query, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		h.t.Fatalf("open stream: %v", err)
	}
	if res.StatusCode != 200 {
		cancel()
		h.t.Fatalf("open stream: status %d", res.StatusCode)
	}
	s := &stream{t: h.t, frames: make(chan sseFrame, 1024)}
	var once sync.Once
	s.close = func() {
		once.Do(func() {
			cancel()
			res.Body.Close()
		})
	}
	h.t.Cleanup(s.close)
	go func() {
		defer close(s.frames)
		br := bufio.NewReader(res.Body)
		var f sseFrame
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			switch {
			case line == "":
				if f.event != "" || f.data != "" {
					s.frames <- f
				}
				f = sseFrame{}
			case strings.HasPrefix(line, ":"):
				s.frames <- sseFrame{event: "comment", data: strings.TrimSpace(line[1:])}
			case strings.HasPrefix(line, "id: "):
				f.id = line[4:]
			case strings.HasPrefix(line, "event: "):
				f.event = line[7:]
			case strings.HasPrefix(line, "data: "):
				f.data = line[6:]
			}
		}
	}()
	return s
}

// next waits for the first frame matching pred.
func (s *stream) next(pred func(sseFrame) bool, what string) sseFrame {
	s.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				s.t.Fatalf("stream closed waiting for %s", what)
			}
			if pred(f) {
				return f
			}
		case <-deadline:
			s.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func isEvent(typ string) func(sseFrame) bool {
	return func(f sseFrame) bool { return f.event == typ }
}

// eventually polls cond until it holds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func dataOf(t *testing.T, f sseFrame) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(f.data), &m); err != nil {
		t.Fatalf("frame data is not JSON: %s", f.data)
	}
	return m
}

var cli = store.Actor{By: "cli"}

func addTask(t *testing.T, st *store.Store, title string, draft bool) int {
	t.Helper()
	in := store.NewTask{Title: title, Draft: draft}
	if !draft {
		in.Goal, in.DoneWhen = "goal of "+title, []string{"check " + title}
	}
	v, err := st.Add(cli, in)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	return v.Card.ID
}

func startTask(t *testing.T, st *store.Store, id int, branch string) {
	t.Helper()
	if _, err := st.Start(cli, id, store.AgentRef{Label: "work", Model: "sonnet"}, branch); err != nil {
		t.Fatalf("start: %v", err)
	}
}
