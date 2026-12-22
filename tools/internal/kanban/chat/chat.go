// Package chat runs one turn of a card-shaping conversation through a headless
// Claude Code or Codex agent and streams the reply back (CONTRACT sections 5.3
// and 10, design section 7). It owns spawning, parsing each client's JSON
// stream, and card-patch extraction. It does not touch the board: the server
// builds the Request from the store and applies the Result's Patch.
package chat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Client names a supported headless agent.
type Client string

const (
	Claude Client = "claude"
	Codex  Client = "codex"
)

// Errors a caller may want to tell apart.
var (
	// ErrClientMissing: the client binary is not installed or not on PATH.
	ErrClientMissing = errors.New("client not installed")
	// ErrSessionLost: the client no longer has the stored session. Retry with
	// an empty SessionID (and a fresh Context) to start over.
	ErrSessionLost = errors.New("client has no such session")
)

// AgentError is a failure reported by the client itself or its exit status.
type AgentError struct {
	Client  Client
	Message string
}

func (e *AgentError) Error() string { return string(e.Client) + ": " + e.Message }

// Request is one turn.
type Request struct {
	CardID int
	// Message is the user's text. With Context set, the runner wraps it with
	// the board summary and card state; without, it is sent as is.
	Message string
	Context *Context
	Client  Client
	// Model is a concrete model name for the client ("sonnet", "gpt-6-luna").
	// Empty uses the client's default. Resolve "orchestrator" and "fast"
	// (FastModel) before calling.
	Model string
	// Effort is an optional reasoning effort, passed through ("low", "high").
	Effort string
	// Root is the project root: the client's working directory and the place
	// .agent-kanban/runtime/ lives.
	Root string
	// SessionID is the stored resumable id; empty on the first turn.
	SessionID string
	// Prior is what the client last reported for SessionID (Result.Totals of
	// the previous turn); zero on the first turn. Both clients report a
	// resumed session's running totals rather than the turn's own, so the
	// runner subtracts Prior to get the turn's cost.
	Prior Totals
	// Mode is ModeShape (shape the card) or ModeReview (review what landed:
	// its own prompt, no card-patch, a send-back block instead). A session
	// belongs to one mode; the caller starts a new one when the mode changes.
	Mode string
}

// Usage is what the client reported, field names normalized. Claude reports
// input without cache, Codex reports input including cached.
type Usage struct {
	InputTokens         int64 `json:"input_tokens"`
	CachedInputTokens   int64 `json:"cached_input_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	ReasoningTokens     int64 `json:"reasoning_tokens"`
}

// Totals is a session's running usage as its client reports it at the end of
// a turn. claude 2.1 (modelUsage, total_cost_usd) and codex 0.158
// (turn.completed) both report the whole session so far on a resumed turn.
type Totals struct {
	Usage Usage    `json:"usage"`
	USD   *float64 `json:"usd"`
}

// Result is the outcome of a finished turn.
type Result struct {
	// Text is the reply with every card-patch block (and in review mode every
	// send-back block) removed.
	Text string
	// Patch is the validated last card-patch block, or nil when there was none.
	// Always nil in review mode.
	Patch *Patch
	// SendBack is a review mode reply's send-back note, one line; "" for none.
	SendBack  string
	SessionID string
	// Usage is this turn's own usage: the client's report minus Request.Prior.
	Usage Usage
	// Tokens is the total to add to the card's cost: Claude input + cache
	// read + cache write + output, Codex input + output.
	Tokens int64
	// USD is the turn's cost estimate, nil when the client reports none (Codex).
	USD *float64
	// Totals is the client's own running report; pass it as the next turn's
	// Request.Prior.
	Totals Totals
	// Model is the model the client says it used, when reported.
	Model string
	// WrappedUp is set when the turn hit Runner.MaxTurns and the reply came
	// from the runner's one extra call with tools off.
	WrappedUp bool
}

// DefaultMaxTurns caps a Claude card agent turn's model calls. The prompt asks
// for at most two file reads, which takes three calls; the cap leaves room and
// stops broad exploration.
const DefaultMaxTurns = 6

// Runner spawns clients. The zero value looks for "claude" and "codex" on PATH.
type Runner struct {
	ClaudeBin string
	CodexBin  string
	// Env is added to the child's environment (KEY=value).
	Env []string
	// CodexUserConfig loads the user's ~/.codex/config.toml (MCP servers, hooks).
	// Off by default: a read-only card agent does not need them and they cost
	// about 70k tokens per turn.
	CodexUserConfig bool
	// MaxTurns caps a Claude turn's model calls (claude --max-turns): 0 uses
	// DefaultMaxTurns, below 0 sets no cap. A turn that hits the cap is resumed
	// once with tools off and told to reply from what it has, so it still ends
	// with a reply and its card-patch. Codex has no such flag; its limit is the
	// prompt's.
	MaxTurns int
	// RawOut, when set, receives a copy of the client's raw stdout (for
	// recording fixtures and debugging).
	RawOut io.Writer
}

func (r *Runner) bin(c Client) string {
	switch c {
	case Claude:
		if r.ClaudeBin != "" {
			return r.ClaudeBin
		}
		return "claude"
	case Codex:
		if r.CodexBin != "" {
			return r.CodexBin
		}
		return "codex"
	}
	return ""
}

// Available reports whether the client's binary can be found.
func (r *Runner) Available(c Client) bool {
	b := r.bin(c)
	if b == "" {
		return false
	}
	_, err := exec.LookPath(b)
	return err == nil
}

var safeArg = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]*$`)

func (req *Request) validate() error {
	if req.Client != Claude && req.Client != Codex {
		return fmt.Errorf("unknown client %q (want claude or codex)", req.Client)
	}
	if strings.TrimSpace(req.Message) == "" {
		return errors.New("empty message")
	}
	if req.Root == "" {
		return errors.New("no project root")
	}
	for name, v := range map[string]string{"model": req.Model, "effort": req.Effort, "session id": req.SessionID} {
		if v != "" && !safeArg.MatchString(v) {
			return fmt.Errorf("bad %s %q", name, v)
		}
	}
	if req.Mode != ModeShape && req.Mode != ModeReview {
		return fmt.Errorf("unknown mode %q", req.Mode)
	}
	return nil
}

// Run performs one turn. onDelta, when not nil, receives the visible reply as
// it arrives, already stripped of card-patch blocks; the final Result.Text is
// authoritative (Claude's is the last message only, not the narration before
// tool calls). Cancelling ctx kills the client's whole process tree and
// returns ctx's error. The Result is never nil; on error it carries what was
// learned (session id, partial usage).
func (r *Runner) Run(ctx context.Context, req Request, onDelta func(string)) (*Result, error) {
	res := &Result{SessionID: req.SessionID}
	if err := req.validate(); err != nil {
		return res, err
	}
	bin := r.bin(req.Client)
	path, err := exec.LookPath(bin)
	if err != nil {
		return res, fmt.Errorf("%w: %s", ErrClientMissing, bin)
	}
	runtimeDir := filepath.Join(req.Root, ".agent-kanban", "runtime")
	digest := ProjectDigest(req.Root)
	systemFile, mcpFile, err := writeModeFiles(runtimeDir, digest, req.Mode)
	if err != nil {
		return res, err
	}

	first := req.SessionID == ""
	var prompt string
	switch {
	case req.Context == nil:
		prompt = req.Message
	case first:
		prompt = FirstMessage(*req.Context, req.Message)
	default:
		prompt = FollowUp(*req.Context, req.Message)
	}

	var args []string
	if req.Client == Claude {
		args = claudeArgs(req, systemFile, mcpFile, r.maxTurns(), claudeTools)
	} else {
		args = codexArgs(r, req)
		if first {
			// Codex has no system prompt flag. The instructions and the digest ride
			// at the head of the first message, the same bytes for every card, and
			// stay in the resumed thread's history.
			prompt = codexPreambleFor(req.Mode, digest) + prompt
		}
	}

	s := &sink{onDelta: onDelta, client: req.Client}
	stderr, perr, waitErr, err := r.invoke(ctx, path, args, prompt, req, s)
	if err != nil {
		return res, fmt.Errorf("start %s: %w", bin, err)
	}
	if req.Client == Claude && s.maxTurns && s.sessionID != "" && ctx.Err() == nil {
		// The cap stopped the turn mid-exploration, which leaves no reply. Resume
		// once with tools off: the agent answers from what it has read.
		wrap := req
		wrap.SessionID = s.sessionID
		s.resetResult()
		wrapUp := wrapUpMessage
		if req.Mode == ModeReview {
			wrapUp = wrapUpReview
		}
		stderr, perr, waitErr, err = r.invoke(ctx, path, claudeArgs(wrap, systemFile, mcpFile, 1, ""), wrapUp, req, s)
		if err != nil {
			return res, fmt.Errorf("start %s: %w", bin, err)
		}
		res.WrappedUp = true
	}
	s.flush()

	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if s.sessionID != "" {
		res.SessionID = s.sessionID
	}
	res.Model = s.model
	res.Totals = Totals{Usage: s.usage, USD: s.usd}
	prior := req.Prior
	if first || res.SessionID != req.SessionID {
		prior = Totals{}
	}
	res.Usage, res.USD = turnShare(res.Totals, prior)
	res.Tokens = tokensOf(req.Client, res.Usage)

	if s.failed || !s.done {
		errText := strings.TrimSpace(s.errMsg)
		if errText == "" {
			errText = strings.TrimSpace(stderr)
		}
		if errText == "" {
			switch {
			case perr != nil:
				errText = "bad output: " + perr.Error()
			case waitErr != nil:
				errText = waitErr.Error()
			default:
				errText = "ended without a result"
			}
		}
		if !first && lostSession(errText+" "+stderr) {
			return res, fmt.Errorf("%w: %s", ErrSessionLost, firstLine(errText))
		}
		return res, &AgentError{Client: req.Client, Message: firstLines(errText, 3)}
	}

	res.Text, res.Patch = ExtractPatch(s.finalText())
	if req.Mode == ModeReview {
		// Review never changes the card: a card-patch block is dropped unread.
		res.Patch = nil
		res.Text, res.SendBack = ExtractSendBack(res.Text)
	}
	return res, nil
}

// wrapUpMessage is the message of the one extra call after a turn hits the cap.
const wrapUpMessage = "You reached this turn's limit on tool calls, and tools are now off. Reply now from the digest and what you have already read. If any field changes, end with the card-patch block. Do not say you will read more."

// wrapUpReview is wrapUpMessage for a review turn.
const wrapUpReview = "You reached this turn's limit on tool calls, and tools are now off. Reply now from the report and what you have already read. If the user wants changes, end with the send-back block. Do not say you will read more."

// invoke runs the client once and feeds its stdout to s. err is set only when
// the process could not start.
func (r *Runner) invoke(ctx context.Context, path string, args []string, prompt string, req Request, s *sink) (stderr string, perr, waitErr, err error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = req.Root
	cmd.Env = append(append(os.Environ(), "AGENT_KANBAN_ROLE=card-agent"), claudeEnv(req)...)
	cmd.Env = append(cmd.Env, r.Env...)
	cmd.Stdin = strings.NewReader(prompt)
	var errBuf tailBuffer
	cmd.Stderr = &errBuf
	ownProcessGroup(cmd)
	cmd.Cancel = func() error { return killTree(cmd.Process) }
	cmd.WaitDelay = 3 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return "", nil, nil, err
	}
	var out io.Reader = stdout
	if r.RawOut != nil {
		out = io.TeeReader(stdout, r.RawOut)
	}
	if s.client == Claude {
		perr = parseClaude(out, s)
	} else {
		perr = parseCodex(out, s)
	}
	// Drain so the child never blocks on a full pipe, then reap it.
	io.Copy(io.Discard, out)
	waitErr = cmd.Wait()
	return errBuf.String(), perr, waitErr, nil
}

// claudeTools are the card agent's tools. Read follows up on the digest; Glob and Grep find
// where a name the task mentions lives. Their definitions (about 2500 tokens) sit in the prefix
// that back-to-back cards read from cache. This set is what the round 6 measurement ran.
const claudeTools = "Read,Grep,Glob"

// claudeEnv is what a Claude card agent gets on top of the environment, each only when the user
// has not set it themselves:
//   - a five-minute prompt cache. On a subscription Claude Code otherwise writes a one-hour
//     cache, billed at twice the input rate, though a card chat's calls come seconds or minutes
//     apart.
//   - no CLAUDE.md. --setting-sources user still loads the user's own ~/.claude/CLAUDE.md, whose
//     instructions are for working sessions, not for a read-only agent that shapes cards; the
//     digest carries the project's, and card-agent.md the user's writing rules.
func claudeEnv(req Request) []string {
	if req.Client != Claude {
		return nil
	}
	var env []string
	for _, kv := range []string{"CLAUDE_CODE_PROMPT_CACHE_TTL=5m", "CLAUDE_CODE_DISABLE_CLAUDE_MDS=1"} {
		if k, _, _ := strings.Cut(kv, "="); os.Getenv(k) == "" {
			env = append(env, kv)
		}
	}
	return env
}

func (r *Runner) maxTurns() int {
	switch {
	case r.MaxTurns < 0:
		return 0
	case r.MaxTurns == 0:
		return DefaultMaxTurns
	}
	return r.MaxTurns
}

// turnShare is the part of a running report that belongs to this turn. A report
// smaller than the prior one in any field means the client counted the turn on
// its own, so the report is the turn's.
func turnShare(now, prior Totals) (Usage, *float64) {
	d := Usage{
		InputTokens:         now.Usage.InputTokens - prior.Usage.InputTokens,
		CachedInputTokens:   now.Usage.CachedInputTokens - prior.Usage.CachedInputTokens,
		CacheCreationTokens: now.Usage.CacheCreationTokens - prior.Usage.CacheCreationTokens,
		OutputTokens:        now.Usage.OutputTokens - prior.Usage.OutputTokens,
		ReasoningTokens:     now.Usage.ReasoningTokens - prior.Usage.ReasoningTokens,
	}
	restarted := d.InputTokens < 0 || d.CachedInputTokens < 0 || d.CacheCreationTokens < 0 ||
		d.OutputTokens < 0 || d.ReasoningTokens < 0 ||
		(now.USD != nil && prior.USD != nil && *now.USD < *prior.USD)
	if restarted {
		return now.Usage, now.USD
	}
	if now.USD == nil {
		return d, nil
	}
	usd := *now.USD
	if prior.USD != nil {
		usd -= *prior.USD
	}
	return d, &usd
}

// tokensOf is the token count a turn adds to the card's cost.
func tokensOf(c Client, u Usage) int64 {
	if c == Claude {
		return u.InputTokens + u.OutputTokens + u.CachedInputTokens + u.CacheCreationTokens
	}
	return u.InputTokens + u.OutputTokens // Codex input already holds the cached part
}

func lostSession(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "no conversation found") ||
		strings.Contains(s, "session not found") ||
		strings.Contains(s, "no session") ||
		strings.Contains(s, "thread not found") ||
		strings.Contains(s, "no rollout found")
}

func firstLine(s string) string { return firstLines(s, 1) }

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	out := strings.TrimSpace(strings.Join(lines, " | "))
	if len(out) > 400 {
		out = out[:400]
	}
	return out
}

// codexPreamble heads a Codex thread's first message: the card agent prompt,
// then the digest, then a note on file access. It is the same for every card.
func codexPreamble(digest string) string { return codexPreambleFor(ModeShape, digest) }

// codexPreambleFor is codexPreamble with the mode's prompt.
func codexPreambleFor(mode, digest string) string {
	p := "<card_agent_instructions>\n" + strings.TrimSpace(promptFor(mode)) + "\n</card_agent_instructions>\n\n"
	if digest != "" {
		p += digest + codexFileNote
	}
	return p
}

// codexFileNote: Codex's read-only sandbox blocks file reads on Windows, so the
// digest may be all a Codex card agent can see.
const codexFileNote = "You may have no file access in this session. If a read fails, fill the card from the digest and the message anyway, and ask for at most one file by path, only if a field cannot be filled without it.\n\n"

// SystemPrompt is the Claude card agent's whole system prompt for a project:
// the preamble, the card agent prompt, then the digest.
func SystemPrompt(digest string) string { return systemPromptFor(ModeShape, digest) }

// systemPromptFor is SystemPrompt with the mode's prompt.
func systemPromptFor(mode, digest string) string {
	s := claudePreamble + promptFor(mode)
	if digest != "" {
		s += "\n" + digest
	}
	return s
}

// writeRuntimeFiles puts the system prompt and an empty MCP config under
// runtime/. Each file is rewritten only when it differs, atomically, so a card
// agent starting at the same moment never reads half a prompt.
func writeRuntimeFiles(dir, digest string) (system, mcp string, err error) {
	return writeModeFiles(dir, digest, ModeShape)
}

// writeModeFiles is writeRuntimeFiles for a mode: review mode's prompt files
// are card-agent-review.md and card-agent-review-system.md.
func writeModeFiles(dir, digest, mode string) (system, mcp string, err error) {
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	// Second guard if the store has not made runtime/ yet; never overwrites.
	if f, e := os.OpenFile(filepath.Join(dir, ".gitignore"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644); e == nil {
		f.WriteString("*\n")
		f.Close()
	}
	name := "card-agent"
	if mode == ModeReview {
		name = "card-agent-review"
	}
	prompt := filepath.Join(dir, name+".md")
	system = filepath.Join(dir, name+"-system.md")
	mcp = filepath.Join(dir, "card-agent-mcp.json")
	for _, f := range []struct{ path, want string }{{prompt, promptFor(mode)}, {system, systemPromptFor(mode, digest)},
		{mcp, "{\"mcpServers\":{}}\n"}} {
		if have, e := os.ReadFile(f.path); e == nil && string(have) == f.want {
			continue
		}
		if err = writeAtomic(f.path, []byte(f.want)); err != nil {
			return
		}
	}
	return
}

// claudeArgs builds a claude -p command line. tools "" switches every tool off;
// maxTurns 0 sets no cap.
func claudeArgs(req Request, promptFile, mcpFile string, maxTurns int, tools string) []string {
	// No --bare: it ignores the user's login. MCP servers, slash commands and
	// skills are switched off because they cost tens of thousands of tokens
	// per turn and a card agent only reads files. --setting-sources user keeps
	// the user's own settings (login helpers, env) but not the project's: no
	// project hooks, and no automatic CLAUDE.md, which the digest already
	// carries.
	args := []string{
		"-p",
		"--output-format", "stream-json", "--verbose", "--include-partial-messages",
		"--tools", tools,
		"--strict-mcp-config", "--mcp-config", mcpFile,
		"--disable-slash-commands",
		"--setting-sources", "user",
		"--system-prompt-file", promptFile,
	}
	if maxTurns > 0 {
		args = append(args, "--max-turns", strconv.Itoa(maxTurns))
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.Effort != "" {
		args = append(args, "--effort", req.Effort)
	}
	if req.SessionID != "" {
		args = append(args, "--resume", req.SessionID)
	}
	return args
}

func codexArgs(r *Runner, req Request) []string {
	// The prompt comes on stdin ("-"). resume has no -s or -C: the working
	// directory is the process's, and the sandbox is set through config.
	// project_doc_max_bytes=0 stops Codex inlining AGENTS.md on its own; the
	// digest carries it.
	var args []string
	if req.SessionID == "" {
		args = []string{"exec", "--json", "-s", "read-only", "--skip-git-repo-check", "-C", req.Root}
	} else {
		args = []string{"exec", "resume", req.SessionID, "--json", "-c", `sandbox_mode="read-only"`, "--skip-git-repo-check"}
	}
	args = append(args, "-c", "project_doc_max_bytes=0")
	if !r.CodexUserConfig {
		args = append(args, "--ignore-user-config")
	}
	if req.Model != "" {
		args = append(args, "-m", req.Model)
	}
	if req.Effort != "" {
		args = append(args, "-c", `model_reasoning_effort="`+req.Effort+`"`)
	}
	return append(args, "-")
}

// FastModel is the cheap default, what settings.card_agent.model "fast"
// resolves to (CONTRACT section 10). Claude: the "sonnet" alias. Measured on
// card shaping it cost less than haiku and made better cards: its prompt
// prefix is cached across cards and it writes fewer output tokens. Codex:
// gpt-6-luna, which codex-cli 0.158 lists as its fast and affordable model
// (not yet measured live).
// When the local Codex model cache (CODEX_HOME/models_cache.json) is readable
// and no longer lists it, FastModel returns "" so the client's own default runs
// instead of a retired name.
func FastModel(c Client) string {
	switch c {
	case Claude:
		return "sonnet"
	case Codex:
		if codexListsModel(codexFastModel) {
			return codexFastModel
		}
	}
	return ""
}

const codexFastModel = "gpt-6-luna"

func codexListsModel(slug string) bool {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return true
		}
		dir = filepath.Join(home, ".codex")
	}
	data, err := os.ReadFile(filepath.Join(dir, "models_cache.json"))
	if err != nil {
		return true
	}
	var cache struct {
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	if json.Unmarshal(data, &cache) != nil || len(cache.Models) == 0 {
		return true
	}
	for _, m := range cache.Models {
		if m.Slug == slug {
			return true
		}
	}
	return false
}

// sink collects what a parser learns and forwards visible text.
type sink struct {
	onDelta func(string)
	client  Client
	filt    patchFilter

	sessionID string
	model     string
	usage     Usage
	usd       *float64

	acc      strings.Builder // all reply text seen, for the fallback final text
	emitted  bool            // something was already shown
	final    string          // the client's own final message, when it gives one
	done     bool            // a successful completion arrived
	failed   bool            // the client reported failure
	maxTurns bool            // Claude stopped at --max-turns
	errMsg   string
}

// resetResult forgets how the last invocation ended, before the wrap-up call.
func (s *sink) resetResult() {
	s.final, s.done, s.failed, s.maxTurns, s.errMsg = "", false, false, false, ""
}

func (s *sink) emit(t string) {
	if t == "" {
		return
	}
	s.acc.WriteString(t)
	if out := s.filt.Write(t); out != "" {
		s.emitted = true
		if s.onDelta != nil {
			s.onDelta(out)
		}
	}
}

// paragraph starts a new text block: a blank line separates it from earlier text.
func (s *sink) paragraph() {
	if s.emitted {
		s.emit("\n\n")
	}
}

func (s *sink) flush() {
	if out := s.filt.Flush(); out != "" && s.onDelta != nil {
		s.onDelta(out)
	}
}

func (s *sink) finalText() string {
	if strings.TrimSpace(s.final) != "" {
		return s.final
	}
	return s.acc.String()
}

// lineReader yields one JSON line at a time with no length limit.
func eachLine(r io.Reader, fn func([]byte)) error {
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		line, err := br.ReadBytes('\n')
		if t := bytes.TrimSpace(line); len(t) > 0 {
			fn(t)
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

// tailBuffer keeps the last 4 KiB written to it.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = t.b[len(t.b)-4096:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }
