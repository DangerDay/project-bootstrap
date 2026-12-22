package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/chat"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// intervals are the server's timers. Tests shrink them through Options.iv.
type intervals struct {
	tail      time.Duration // event log poll (contract section 6.1: 250 ms)
	keepalive time.Duration // SSE ": ping" (section 6.3: 15 s)
	checks    time.Duration // lease expiry and staleness (section 11: 30 s)
	git       time.Duration // git poller while cards are In flight
	leftovers time.Duration // leftover worktree count for the header
	grace     time.Duration // a fresh worktree is not a leftover yet
	branches  time.Duration // bound on one branch graph refresh's own git calls together
	idleTick  time.Duration // how often the idle exit is checked
	seen      time.Duration // how often the orchestrator's watch cursor is read
}

func defaultIntervals() intervals {
	return intervals{
		tail:      250 * time.Millisecond,
		keepalive: 15 * time.Second,
		checks:    30 * time.Second,
		git:       10 * time.Second,
		leftovers: 60 * time.Second,
		grace:     10 * time.Minute,
		branches:  time.Second,
		idleTick:  10 * time.Second,
		seen:      time.Second,
	}
}

// serverFile is runtime/server.json (contract section 1.4).
type serverFile struct {
	Schema   int    `json:"schema"`
	PID      int    `json:"pid"`
	Instance string `json:"instance"`
	Port     int    `json:"port"`
	Token    string `json:"token"`
	URL      string `json:"url"`
	Started  string `json:"started"`
	Version  string `json:"version"`
}

const serverFileName = "server.json"

type server struct {
	st      *store.Store
	opts    Options
	runner  ChatRunner
	now     func() time.Time
	log     *slog.Logger
	version string
	idle    time.Duration
	iv      intervals
	// modelOf finds the model an orchestrator session runs; tests replace it.
	modelOf func(client, session string) string

	token    string
	instance string // a random id per start: a pid can be reused, this cannot
	port     int
	pid      int
	url      string

	// ctx is cancelled when the server stops; chat turns and pollers derive from it.
	ctx    context.Context
	cancel context.CancelFunc
	quit   chan struct{} // closed when the server starts stopping
	stop   chan string   // a reason to stop: shutdown request or idle
	bg     sync.WaitGroup

	tabs       tabSet       // the connected tabs (tabs.go)
	lastActive atomic.Int64 // unix nanoseconds of the last API request or tab change

	hub *hub

	chatMu sync.Mutex
	chats  map[int]*cardChat
	turns  sync.WaitGroup

	trackMu   sync.Mutex
	gitState  map[int]*gitCard
	leftovers leftoverState
	branches  branchState // the Status panel's branch graph (branches.go)
	findKey   string      // what branch discovery last looked at (branchfind.go)

	branchCalls atomic.Int64  // git processes the branch graph ran, for tests and measurement
	commitURL   string        // origin's commit link template, "" when unknown
	seen        seenState     // the lease holder's watch cursor
	kick        chan struct{} // recompute leftovers soon
}

func newServer(st *store.Store, opts Options) (*server, error) {
	if st == nil {
		return nil, errors.New("server: no store")
	}
	s := &server{
		st:       st,
		opts:     opts,
		runner:   opts.Runner,
		now:      opts.Now,
		log:      opts.Logger,
		version:  opts.Version,
		idle:     opts.IdleTimeout,
		iv:       defaultIntervals(),
		modelOf:  sessionModel,
		pid:      os.Getpid(),
		quit:     make(chan struct{}),
		stop:     make(chan string, 4),
		hub:      newHub(),
		tabs:     tabSet{open: map[*tabStream]struct{}{}, dead: map[string]time.Time{}},
		chats:    map[int]*cardChat{},
		gitState: map[int]*gitCard{},
		kick:     make(chan struct{}, 1),
	}
	if s.runner == nil {
		s.runner = &chat.Runner{}
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if s.version == "" {
		s.version = "agent-kanban"
	}
	if s.idle == 0 {
		s.idle = DefaultIdleTimeout
	}
	if opts.iv != nil {
		s.iv = *opts.iv
	}
	if opts.modelOf != nil {
		s.modelOf = opts.modelOf
	}
	if opts.Port < 0 || opts.Port > 65535 {
		return nil, fmt.Errorf("server: port %d out of range", opts.Port)
	}
	return s, nil
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *server) run(parent context.Context) error {
	release, err := s.st.LockServer()
	if err != nil {
		var running serverFile
		if s.st.ReadRuntime(serverFileName, &running) == nil && running.URL != "" {
			return fmt.Errorf("%w: %s (pid %d)", err, running.URL, running.PID)
		}
		return err
	}
	defer release()

	if s.token, err = newToken(); err != nil {
		return err
	}
	if s.instance, err = newToken(); err != nil {
		return err
	}
	s.instance = s.instance[:16]
	ln, err := s.listen()
	if err != nil {
		return fmt.Errorf("listen on 127.0.0.1:%d: %w", s.opts.Port, err)
	}
	s.port = ln.Addr().(*net.TCPAddr).Port
	s.url = "http://127.0.0.1:" + strconv.Itoa(s.port) + "/"

	s.ctx, s.cancel = context.WithCancel(context.Background())
	defer s.cancel()

	info := serverFile{Schema: 1, PID: s.pid, Instance: s.instance, Port: s.port, Token: s.token, URL: s.url,
		Started: stampMs(s.now()), Version: s.version}
	if err := s.st.WriteRuntime(serverFileName, info); err != nil {
		ln.Close()
		return fmt.Errorf("write runtime/server.json: %w", err)
	}
	defer s.st.RemoveRuntime(serverFileName)

	srv := &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		BaseContext:       func(net.Listener) context.Context { return s.ctx },
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
	}
	s.refreshCommitURL()
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	s.touch()
	s.startBackground()
	s.log.Info("serving", "url", s.url, "root", s.st.Root())
	if s.opts.Ready != nil {
		s.opts.Ready(Info{PID: s.pid, Instance: s.instance, Port: s.port, Token: s.token, URL: s.url})
	}
	if s.opts.Open {
		s.openBrowser()
	}

	var result error
	select {
	case <-parent.Done():
		s.log.Info("stopping", "reason", "context")
	case why := <-s.stop:
		s.log.Info("stopping", "reason", why)
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			result = err
		}
	}

	close(s.quit)
	s.cancel()
	shutCtx, done := context.WithTimeout(context.Background(), 3*time.Second)
	if err := srv.Shutdown(shutCtx); err != nil {
		srv.Close()
	}
	done()
	waitTimeout(&s.turns, 5*time.Second)
	waitTimeout(&s.bg, 5*time.Second)
	return result
}

// requestStop asks run to exit; it never blocks.
func (s *server) requestStop(why string) {
	select {
	case s.stop <- why:
	default:
	}
}

// touch records activity for the idle exit.
func (s *server) touch() { s.lastActive.Store(time.Now().UnixNano()) }

// idleLoop stops the server after the idle timeout with no tab connected and no API request.
func (s *server) idleLoop() {
	if s.idle < 0 {
		return
	}
	tick := s.iv.idleTick
	if tick <= 0 || tick > s.idle/4 {
		tick = s.idle / 4
	}
	if tick < time.Millisecond {
		tick = time.Millisecond
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-t.C:
			if s.liveTabs() > 0 {
				continue
			}
			if time.Since(time.Unix(0, s.lastActive.Load())) >= s.idle {
				s.requestStop("idle")
				return
			}
		}
	}
}

func (s *server) startBackground() {
	for _, fn := range []func(){s.idleLoop, s.tailLoop, s.checkLoop, s.gitLoop, s.leftoverLoop, s.seenLoop} {
		s.bg.Add(1)
		go func(fn func()) {
			defer s.bg.Done()
			fn()
		}(fn)
	}
}

// waitTimeout waits for wg, giving up after d so a stuck goroutine never blocks exit.
func waitTimeout(wg *sync.WaitGroup, d time.Duration) {
	ch := make(chan struct{})
	go func() {
		wg.Wait()
		close(ch)
	}()
	select {
	case <-ch:
	case <-time.After(d):
	}
}

// sleep waits d or until the server stops; false means stop.
func (s *server) sleep(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.quit:
		return false
	case <-t.C:
		return true
	}
}

// actor is who the server acts as for a change.
func actor(by string) store.Actor { return store.Actor{By: by} }

// stampMs is the contract's runtime time format.
func stampMs(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
