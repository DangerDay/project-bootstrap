// Package cli is agent-kanban's command line (CONTRACT.md sections 4, 7, 8 and 9): argument
// parsing, compact text output, the server auto-start, the brief, watch, and the hook entry
// point. Every board read and write goes through the store; the server is reached only for its
// health check and shutdown.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// Version is what --version prints and the server reports.
const Version = "agent-kanban 1.0.0"

// ServeOptions are the serve command's settings for the server.
type ServeOptions struct {
	// Port is --port; PortSet says it was given (0 then means any free port). Without it the
	// server picks the project's own stable port (CONTRACT.md section 5.1).
	Port    int
	PortSet bool
	Open    bool
	Version string
	// Ready is called once the server listens, with its URL (no token).
	Ready func(url string)
}

// ServeFunc runs the board server in the foreground until ctx ends or it shuts down.
type ServeFunc func(ctx context.Context, st *store.Store, opts ServeOptions) error

// Env is what one run touches outside the store. Zero fields use the real process.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Cwd is the working folder; "" uses the process's.
	Cwd string
	// Now is the clock for the store and for output; nil uses time.Now.
	Now func() time.Time
	// GOOS picks the brief's launcher hint; "" uses runtime.GOOS.
	GOOS string
	// Serve is the server the serve command runs.
	Serve ServeFunc
	// Spawn starts `agent-kanban serve --dir root` (with --open when open) detached; nil uses
	// this executable.
	Spawn func(root string, open bool) error
	// OpenBrowser opens url in the default browser; nil uses the platform's opener.
	OpenBrowser func(url string) error
	// UpWait bounds how long up waits for the server to answer; 0 means 3 s.
	UpWait time.Duration
}

// command is one subcommand.
type command struct {
	flags flagSpec
	// start: the command makes sure a server runs (CONTRACT.md section 4).
	start bool
	run   func(r *runner, p *parsed) error
}

var commands map[string]*command

func init() {
	v, b := true, false
	commands = map[string]*command{
		"init":       {flags: flagSpec{"template": v}, run: cmdInit},
		"up":         {flags: flagSpec{"no-open": b, "open": b, "print-url": b}, run: cmdUp},
		"down":       {run: cmdDown},
		"serve":      {flags: flagSpec{"port": v, "open": b, "detach": b}, run: cmdServe},
		"list":       {flags: flagSpec{"lane": v, "all": b, "summary": b, "client": v}, start: true, run: cmdList},
		"show":       {start: true, run: cmdShow},
		"add":        {flags: taskFlags(flagSpec{"draft": b, "top": b}), start: true, run: cmdAdd},
		"edit":       {flags: taskFlags(flagSpec{"ask": v, "branch": v, "clear": v, "question": v, "option": v, "consequence": v, "recommend": v}), start: true, run: cmdEdit},
		"ready":      {start: true, run: cmdReady},
		"delete":     {start: true, run: cmdDelete},
		"decide":     {flags: flagSpec{"question": v, "option": v, "consequence": v, "recommend": v, "title": v, "why": v}, start: true, run: cmdDecide},
		"brief":      {flags: flagSpec{"model": v, "client": v, "dispatch": b}, start: true, run: cmdBrief},
		"start":      {flags: flagSpec{"agent": v, "model": v, "branch": v, "client": v}, start: true, run: cmdStart},
		"note":       {flags: flagSpec{"verify": v}, start: true, run: cmdNote},
		"phase":      {start: true, run: cmdPhase},
		"land":       {flags: flagSpec{"commit": v, "recorded-in": v}, start: true, run: cmdLand},
		"requeue":    {start: true, run: cmdRequeue},
		"drop":       {start: true, run: cmdDrop},
		"reviewed":   {flags: flagSpec{"all": b}, start: true, run: cmdReviewed},
		"wait-on-me": {flags: flagSpec{"reason": v, "option": v, "consequence": v, "recommend": v}, start: true, run: cmdWaitOnMe},
		"watch":      {flags: flagSpec{"once": b, "for": v}, start: true, run: cmdWatch},
		"hook":       {flags: flagSpec{"client": v}, run: cmdHook},
		"statusline": {run: cmdStatusline},
		"check":      {run: cmdCheck},
	}
}

func taskFlags(extra flagSpec) flagSpec {
	spec := flagSpec{"title": true, "why": true, "goal": true, "done-when": true, "constraint": true,
		"source": true, "scope": true, "start-here": true, "waits-on": true}
	for k, v := range extra {
		spec[k] = v
	}
	return spec
}

// runner is one invocation.
type runner struct {
	env      Env
	out      io.Writer
	errw     io.Writer
	cmd      string
	json     bool
	dir      string
	noServer bool
	actor    store.Actor
	now      func() time.Time
	server   *serverState // set by the auto-start
}

// Main runs one command line (without the program name) and returns the exit code.
func Main(args []string, env Env) int {
	if env.Stdout == nil {
		env.Stdout = os.Stdout
	}
	if env.Stderr == nil {
		env.Stderr = os.Stderr
	}
	if env.Stdin == nil {
		env.Stdin = os.Stdin
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	if env.GOOS == "" {
		env.GOOS = runtime.GOOS
	}
	r := &runner{env: env, out: env.Stdout, errw: env.Stderr, now: env.Now}

	name, rest := splitCommand(args)
	switch name {
	case "":
		if hasHelp(rest) {
			io.WriteString(r.out, mainHelp)
			return 0
		}
		if hasFlag(rest, "--version") {
			fmt.Fprintln(r.out, Version)
			return 0
		}
		io.WriteString(r.errw, mainHelp)
		return 2
	case "help":
		if len(rest) > 0 && commands[rest[0]] != nil {
			io.WriteString(r.out, commandHelp[rest[0]])
		} else {
			io.WriteString(r.out, mainHelp)
		}
		return 0
	case "version":
		fmt.Fprintln(r.out, Version)
		return 0
	}
	cmd := commands[name]
	if cmd == nil {
		fmt.Fprintf(r.errw, "agent-kanban: unknown command %q; run agent-kanban --help\n", name)
		return 2
	}
	r.cmd = name
	if name == "hook" {
		// Hooks never print and never fail, whatever the flags.
		if hasHelp(rest) {
			io.WriteString(r.out, commandHelp[name])
			return 0
		}
		cmdHookRaw(r, rest)
		return 0
	}
	if name == "statusline" {
		// The status line is the user's: everything after --then is their command, never our flags.
		if len(rest) > 0 && (rest[0] == "--help" || rest[0] == "-h") {
			io.WriteString(r.out, commandHelp[name])
			return 0
		}
		return cmdStatuslineRaw(r, rest)
	}
	p, err := parseArgs(rest, cmd.flags)
	if err != nil {
		r.json = hasFlag(rest, "--json")
		return r.fail(usagef("%s; see agent-kanban %s --help", err.Error(), name))
	}
	if p.has("help") {
		io.WriteString(r.out, commandHelp[name])
		return 0
	}
	r.json = p.has("json")
	r.dir = p.str("dir")
	r.noServer = p.has("no-server") || envTrue(os.Getenv("AGENT_KANBAN_NO_SERVER"))
	r.actor = store.ActorFromEnv("cli")
	if err := cmd.run(r, p); err != nil {
		return r.fail(err)
	}
	return 0
}

// splitCommand finds the command among the arguments: the first word that is not a flag or the
// value of --dir, so `agent-kanban --json list` works too.
func splitCommand(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--dir" {
			i++
			continue
		}
		if a == "--" {
			return "", args
		}
		if !strings.HasPrefix(a, "-") {
			rest := append(append([]string{}, args[:i]...), args[i+1:]...)
			return a, rest
		}
	}
	return "", args
}

func hasHelp(args []string) bool { return hasFlag(args, "--help") || hasFlag(args, "-h") }

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == flag {
			return true
		}
	}
	return false
}

func envTrue(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// fail reports err: one stderr line, or a JSON error on stdout with --json.
func (r *runner) fail(err error) int {
	if q, ok := err.(quietExit); ok {
		return int(q)
	}
	code := store.CodeOf(err)
	msg := store.OneLine(err.Error())
	if r.json {
		type errBody struct {
			Code    string      `json:"code"`
			Message string      `json:"message"`
			Card    *store.View `json:"card,omitempty"`
		}
		body := errBody{Code: code, Message: msg}
		if se, ok := err.(*store.Error); ok {
			body.Card = se.Card
		}
		r.writeJSON(struct {
			Error errBody `json:"error"`
		}{body})
	} else {
		fmt.Fprintf(r.errw, "agent-kanban: %s\n", msg)
	}
	return store.ExitCode(err)
}

func (r *runner) writeJSON(v any) error {
	data, err := store.MarshalIndent(v)
	if err != nil {
		return err
	}
	_, err = r.out.Write(data)
	return err
}

// ok prints {"ok": true} in JSON mode, else nothing.
func (r *runner) ok() error {
	if r.json {
		return r.writeJSON(struct {
			OK bool `json:"ok"`
		}{true})
	}
	return nil
}

func (r *runner) printf(format string, args ...any) { fmt.Fprintf(r.out, format, args...) }

// cwd is the folder commands start from: --dir, else the working folder.
func (r *runner) cwd() string {
	base := r.env.Cwd
	if base == "" {
		base, _ = os.Getwd()
	}
	if r.dir == "" {
		return base
	}
	if filepath.IsAbs(r.dir) {
		return r.dir
	}
	return filepath.Join(base, r.dir)
}

// open finds and opens the live board.
func (r *runner) open() (*store.Store, error) {
	root, err := store.Resolve(r.cwd())
	if err != nil {
		return nil, err
	}
	st, err := store.Open(root)
	if err != nil {
		return nil, err
	}
	st.Now = r.now
	return st, nil
}

// board opens the board for a command: heartbeat the lease if this session holds it, and make
// sure a server runs when the command auto-starts one.
func (r *runner) board() (*store.Store, error) {
	st, err := r.open()
	if err != nil {
		return nil, err
	}
	st.Heartbeat(r.actor)
	if commands[r.cmd] != nil && commands[r.cmd].start && !r.noServer {
		r.server = r.ensureServer(st, true)
	}
	return st, nil
}

// leaseNotice tells an anonymous caller doing orchestrator work that another session holds the
// lease. Anonymous callers are never blocked by it (CONTRACT.md section 4).
func (r *runner) leaseNotice(st *store.Store) {
	if r.actor.Session != "" || r.json {
		return
	}
	if ls, err := st.Lease(); err == nil && ls.Connected {
		fmt.Fprintf(r.errw, "agent-kanban: note: another session (%s, since %s) is the orchestrator\n",
			orUnknown(ls.Client), ls.Since)
	}
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown client"
	}
	return s
}
