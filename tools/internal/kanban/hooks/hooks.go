// Package hooks ingests client hook events (CONTRACT.md section 8): `agent-kanban hook <event>`
// reads the payload on stdin, maps subagents to cards, starts a card when its agent spawns and
// gives that agent the card's brief, records the agent's activity and final VERIFY line, keeps
// the orchestrator lease, and gives the orchestrator the board summary and board changes. It
// never fails and never holds a tool call up: everything is best effort under a 1 s lock timeout
// and a 3 s overall deadline. It prints nothing, except the one JSON object of the events that
// add to a model's context (session-start, prompt-submit, Codex's subagent-start) or rewrite a
// Claude Agent call (pre-tool-use), and only when it finished within its deadline.
package hooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// Options are one hook invocation's inputs. Zero fields use the real process.
type Options struct {
	// Event is the hook event as given, such as SubagentStart or subagent-start.
	Event string
	// Client is --client; "" detects it from the environment.
	Client string
	// Stdin carries the payload; nil uses os.Stdin. A terminal reads as empty.
	Stdin io.Reader
	// Cwd is where the board is resolved from when the payload has no cwd; "" uses the
	// process's.
	Cwd string
	// Now is the clock; nil uses time.Now.
	Now func() time.Time
	// Getenv reads the environment; nil uses os.Getenv.
	Getenv func(string) string
	// Environ lists the environment for client detection; nil uses os.Environ.
	Environ func() []string
	// Up does what `agent-kanban up` does, silently and without waiting for the server: start
	// it and open the page when no tab is connected. session-start calls it on startup and
	// resume; nil skips it.
	Up func(st *store.Store)
	// Deadline bounds the whole hook; 0 means 3 s.
	Deadline time.Duration
	// Stdout receives the injection JSON; nil uses os.Stdout.
	Stdout io.Writer
	// Summary is the board summary session-start injects for session a of client; nil injects
	// nothing.
	Summary func(st *store.Store, a store.Actor, client string) (string, error)
	// Pending is what prompt-submit injects: session a's actionable watch items since its
	// cursor as one line, advancing the cursor; "" when there are none. nil injects nothing.
	Pending func(st *store.Store, a store.Actor) (string, error)
	// Brief is the text an agent spawned for card id gets in its context, which subagent-start
	// injects: its brief, or why it must stop. nil injects nothing.
	Brief func(sn *store.Snapshot, id int) string
	// Label is the spawn label the dispatch gives card c for model and client (CONTRACT.md
	// section 9.1), for an agent spawned without one. nil leaves such agents unlabelled.
	Label func(c *store.Card, model, client string) string
	// Address is the board page's address while its server runs, "" while it does not.
	// session-start and prompt-submit show it to the user (section 8, the address notice). nil
	// shows nothing.
	Address func(st *store.Store) string
}

// stdinWait bounds the wait for the payload; a variable so tests can shorten it.
var stdinWait = 2 * time.Second

// Limits (CONTRACT.md section 8).
const (
	stdinMax       = 1 << 20
	overall        = 3 * time.Second
	lockTimeout    = time.Second
	activityEvery  = 10 * time.Second
	heartbeatEvery = 60 * time.Second
	mapWindow      = 120 * time.Second
	agentWindow    = 10 * time.Minute
	errorsLogMax   = 64 << 10
	rawLogMax      = 1 << 20
	metaMax        = 256 << 10
)

// Run handles one hook event. It returns nothing: hooks exit 0 whatever happens.
func Run(o Options) {
	defer func() { recover() }()
	start := time.Now()
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Getenv("AGENT_KANBAN_ROLE") == "card-agent" || strings.EqualFold(strings.TrimSpace(o.Getenv("AGENT_KANBAN_HOOKS")), "off") {
		return
	}
	deadline := o.Deadline
	if deadline <= 0 {
		deadline = overall
	}
	raw := readStdin(o.Stdin, stdinMax, stdinWait)
	done := make(chan struct{})
	var out string
	go func() {
		defer close(done)
		defer func() { recover() }()
		out = handle(o, raw)
	}()
	left := deadline - time.Since(start)
	if left <= 0 {
		return
	}
	select {
	case <-done:
		// Only a hook that finished in time prints, so a late one never reaches the model.
		if out != "" {
			w := o.Stdout
			if w == nil {
				w = os.Stdout
			}
			io.WriteString(w, out)
		}
	case <-time.After(left):
	}
}

// readStdin reads at most max bytes within wait. A terminal is treated as empty input.
func readStdin(r io.Reader, max int64, wait time.Duration) []byte {
	if r == nil {
		r = os.Stdin
	}
	if f, ok := r.(*os.File); ok {
		if info, err := f.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return nil
		}
	}
	got := make(chan []byte, 1)
	go func() {
		data, _ := io.ReadAll(io.LimitReader(r, max))
		got <- data
	}()
	select {
	case data := <-got:
		return data
	case <-time.After(wait):
		return nil
	}
}

// NormalizeEvent matches event names case-insensitively with - and _ ignored.
func NormalizeEvent(e string) string {
	e = strings.ToLower(strings.TrimSpace(e))
	e = strings.ReplaceAll(e, "-", "")
	return strings.ReplaceAll(e, "_", "")
}

// DetectClient is --client, else claude when CLAUDECODE or CLAUDE_PROJECT_DIR is set, else
// codex when any CODEX_ variable is set, else unknown.
func DetectClient(flag string, getenv func(string) string, environ []string) string {
	switch c := strings.ToLower(strings.TrimSpace(flag)); c {
	case "claude", "codex":
		return c
	}
	if getenv("CLAUDECODE") != "" || getenv("CLAUDE_PROJECT_DIR") != "" {
		return "claude"
	}
	for _, kv := range environ {
		if strings.HasPrefix(strings.ToUpper(kv), "CODEX_") {
			return "codex"
		}
	}
	return "unknown"
}

// hook is one event being handled.
type hook struct {
	o       Options
	st      *store.Store
	event   string
	client  string
	payload map[string]any
	now     time.Time
	out     string // the injection JSON Run prints
	notice  string // what the user sees (systemMessage), never the model
}

// handle runs one event and returns what Run prints, usually nothing.
func handle(o Options, raw []byte) string {
	payload := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) == nil {
			if m, ok := v.(map[string]any); ok {
				payload = m
			}
		}
	}
	environ := os.Environ
	if o.Environ != nil {
		environ = o.Environ
	}
	h := &hook{o: o, event: NormalizeEvent(o.Event), client: DetectClient(o.Client, o.Getenv, environ()),
		payload: payload, now: o.Now().UTC()}

	cwd := h.str("cwd")
	if cwd == "" {
		cwd = o.Cwd
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	root, err := store.Resolve(cwd)
	if err != nil {
		return ""
	}
	st, err := store.Open(root)
	if err != nil {
		return ""
	}
	st.LockTimeout = lockTimeout
	st.Now = o.Now
	h.st = st
	if o.Getenv("AGENT_KANBAN_HOOK_DEBUG") == "1" {
		h.captureRaw(raw)
	}
	if err := h.dispatch(); err != nil {
		h.logError(err)
	}
	if h.notice != "" {
		h.out = withNotice(h.out, h.notice)
	}
	return h.out
}

func (h *hook) dispatch() error {
	switch h.event {
	case "sessionstart":
		return h.sessionStart(true)
	case "sessionsummary":
		return h.sessionStart(false)
	case "promptsubmit", "userpromptsubmit":
		return h.promptSubmit()
	case "sessionend":
		return h.st.ReleaseLease(h.actor())
	case "subagentstart":
		return h.subagentStart()
	case "subagentstop":
		return h.subagentStop()
	case "pretooluse":
		return h.preToolUse()
	case "posttooluse":
		return h.postToolUse()
	case "stop":
		err := h.st.Heartbeat(h.actor())
		h.orchestrator(orchIdle, "", nil)
		h.codexUsage()
		return err
	}
	return nil
}

// logError keeps one line per failure in runtime/hook-errors.log. A held lease is not a
// failure: a second session's hooks meet it every time.
func (h *hook) logError(err error) {
	switch store.CodeOf(err) {
	case store.CodeLeaseHeld, store.CodeStale:
		return
	}
	h.logLine(err.Error())
}

// logLine appends one line to runtime/hook-errors.log.
func (h *hook) logLine(msg string) {
	line := fmt.Sprintf("%s hook %s (%s): %s", stamp(h.now), h.o.Event, h.client, store.OneLine(msg))
	h.st.AppendRuntime("hook-errors.log", []byte(line), errorsLogMax)
}

// inject sets the event's output: the hookSpecificOutput JSON both clients read as added
// context. hookEventName is the payload's, else the client event the hook command stands for.
func (h *hook) inject(event, text string) {
	if text == "" {
		return
	}
	if e := h.str("hook_event_name"); e != "" {
		event = e
	}
	type output struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	}
	h.output(struct {
		HookSpecificOutput output `json:"hookSpecificOutput"`
	}{output{event, text}})
}

// captureRaw appends the payload to runtime/hooks-raw.jsonl for checking client payload shapes.
func (h *hook) captureRaw(raw []byte) {
	payload := json.RawMessage("null")
	var buf bytes.Buffer
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
		if json.Compact(&buf, trimmed) == nil {
			payload = buf.Bytes()
		} else if s, err := json.Marshal(string(trimmed)); err == nil {
			payload = s
		}
	}
	line, err := json.Marshal(struct {
		At      string          `json:"at"`
		Event   string          `json:"event"`
		Client  string          `json:"client"`
		Payload json.RawMessage `json:"payload"`
	}{stamp(h.now), h.o.Event, h.client, payload})
	if err == nil {
		h.st.AppendRuntime("hooks-raw.jsonl", line, rawLogMax)
	}
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// str is the first present payload field among keys, as a trimmed string.
func (h *hook) str(keys ...string) string {
	for _, k := range keys {
		if s := asString(h.payload[k]); s != "" {
			return s
		}
	}
	return ""
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

func (h *hook) subagentEvent() bool { return h.event == "subagentstart" || h.event == "subagentstop" }

// session is the client session: AGENT_KANBAN_SESSION when set (the CLI uses it too, so the two
// agree on who holds the lease), else the payload's.
func (h *hook) session() string {
	if s := strings.TrimSpace(h.o.Getenv("AGENT_KANBAN_SESSION")); s != "" {
		return s
	}
	if h.client == "claude" {
		return h.str("session_id")
	}
	if h.subagentEvent() {
		return h.str("session_id", "parent_thread_id", "conversation_id", "thread_id")
	}
	return h.str("session_id", "thread_id", "conversation_id")
}

// agentID is the subagent's id; "" means the main session.
func (h *hook) agentID() string {
	if h.client == "claude" {
		return h.str("agent_id")
	}
	if id := h.str("agent_id", "subagent_id", "child_thread_id"); id != "" {
		return id
	}
	if h.subagentEvent() {
		if id := h.str("thread_id"); id != "" && id != h.session() {
			return id
		}
	}
	return ""
}

func (h *hook) actor() store.Actor {
	a := store.Actor{By: "hook", Session: h.session()}
	if h.client == "claude" || h.client == "codex" {
		a.Client = h.client
	}
	pid := func(name string) int {
		n, _ := strconv.Atoi(strings.TrimSpace(h.o.Getenv(name)))
		if n < 0 {
			return 0
		}
		return n
	}
	switch {
	case a.Session == "":
	case h.o.Getenv("AGENT_KANBAN_SESSION") == a.Session:
		a.PID = pid("AGENT_KANBAN_PID")
		if c := h.o.Getenv("AGENT_KANBAN_CLIENT"); c != "" {
			a.Client = c
		}
	case h.o.Getenv("CLAUDE_CODE_SESSION_ID") == a.Session:
		a.PID = pid("CLAUDE_PID")
	}
	return a
}

// sessionStart takes the lease when it is free or stale, injects the board summary, and on
// startup or resume brings the board up. It runs as a sync hook, because only a sync hook's
// context reaches the first turn, so nothing here waits: the summary reads files, and Up starts
// the server detached. Startup and resume also show the user the page's address when the server
// runs; a compaction or a clear gets the summary, and the address only when it moved. Another
// session holding the lease is not an error: the summary says so. session-summary is the same
// without bringing the board up, for a config that keeps that in a separate entry.
func (h *hook) sessionStart(up bool) error {
	a := h.actor()
	var err error
	switch {
	case a.Session == "":
	case strings.EqualFold(h.str("source"), "clear"):
		// /clear starts a new session in the same client: it keeps the lease the old one held.
		_, err = h.st.TakeOverLease(a)
	default:
		_, err = h.st.AcquireLease(a)
	}
	held := store.CodeOf(err) == store.CodeLeaseHeld
	if h.o.Summary != nil {
		text, serr := h.o.Summary(h.st, a, h.client)
		h.inject("SessionStart", withNotes(text, h.stopNotes()))
		if err == nil || store.CodeOf(err) == store.CodeLeaseHeld {
			err = serr
		}
	}
	switch strings.ToLower(h.str("source")) {
	case "", "startup", "resume":
		h.showAddress(a, true, held)
		if up && h.o.Up != nil {
			h.o.Up(h.st)
		}
	default:
		h.showAddress(a, false, held)
	}
	return err
}

// promptSubmit injects what changed on the board since the orchestrator last looked: the
// actionable watch items since its cursor, one line, or nothing. Only the orchestrator gets them;
// it takes the lease when it is free or stale, as watch does.
func (h *hook) promptSubmit() error {
	a := h.actor()
	if a.Session == "" || h.agentID() != "" || h.o.Pending == nil {
		return nil
	}
	_, err := h.st.AcquireLease(a)
	h.showAddress(a, false, store.CodeOf(err) == store.CodeLeaseHeld)
	if err != nil {
		return err
	}
	text, err := h.o.Pending(h.st, a)
	h.inject("UserPromptSubmit", withNotes(text, h.stopNotes()))
	h.orchestrator(orchWorking, "", nil)
	return err
}

// mainHeartbeat refreshes the lease from the main session's tool calls, at most once a minute.
func (h *hook) mainHeartbeat() error {
	a := h.actor()
	if a.Session == "" {
		return nil
	}
	var l store.Lease
	if err := h.st.ReadRuntime("orchestrator.json", &l); err != nil || l.Session != a.Session || l.Released != nil {
		return nil
	}
	if hb, err := time.Parse(time.RFC3339Nano, l.Heartbeat); err == nil && h.now.Sub(hb) < heartbeatEvery {
		return nil
	}
	return h.st.Heartbeat(a)
}
