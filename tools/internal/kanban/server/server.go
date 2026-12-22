// Package server is agent-kanban's localhost HTTP server (CONTRACT.md sections 5, 6.3, 10 and
// 11): the page and its API, the SSE stream fed from the event log, the git poller and
// staleness checks that keep In flight cards honest, and card chat turns. Every board read and
// write goes through the store; the server holds no board state of its own.
package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/chat"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// DefaultIdleTimeout is how long the server waits with no page connected and no API request
// before it exits (CONTRACT.md section 5.1).
const DefaultIdleTimeout = 30 * time.Minute

// ChatRunner runs one card agent turn. *chat.Runner implements it; tests pass a fake.
type ChatRunner interface {
	Run(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error)
}

// Options configure Serve. The zero value serves on a free port with the defaults.
type Options struct {
	// Port to listen on, on 127.0.0.1 only. 0 uses the project's stable port (contract section
	// 5.1), or any free port with AnyPort.
	Port    int
	AnyPort bool
	// Open opens the default browser at the tokenized URL once the server listens.
	Open bool
	// OpenBrowser opens url; nil uses the platform's default browser. Tests replace it.
	OpenBrowser func(url string) error
	// IdleTimeout is the idle exit delay. 0 means DefaultIdleTimeout; negative never exits.
	IdleTimeout time.Duration
	// Runner runs card agent turns. nil uses a zero chat.Runner (claude and codex on PATH).
	Runner ChatRunner
	// Now is the clock. nil uses time.Now.
	Now func() time.Time
	// Logger receives operational messages. nil discards them.
	Logger *slog.Logger
	// Version is written to server.json and reported by /api/health, for example
	// "agent-kanban 1.0.0".
	Version string
	// Ready, when set, is called once the server listens and server.json is written.
	Ready func(Info)

	// Test overrides: shorter timers, and a stand-in for reading an orchestrator's model.
	iv       *intervals
	modelOf  func(client, session string) string
	onServer func(*server)
}

// Info describes a running server: what server.json holds.
type Info struct {
	PID      int
	Instance string
	Port     int
	Token    string
	URL      string // http://127.0.0.1:<port>/
}

// Serve runs the board server for st until ctx is cancelled, POST /api/shutdown arrives, or
// the idle timeout passes. It takes runtime/server.lock for its whole life (a second server
// fails at once), binds 127.0.0.1 only, writes runtime/server.json once listening, and removes
// it on exit. A clean exit returns nil.
func Serve(ctx context.Context, st *store.Store, opts Options) error {
	s, err := newServer(st, opts)
	if err != nil {
		return err
	}
	if opts.onServer != nil {
		opts.onServer(s)
	}
	return s.run(ctx)
}
