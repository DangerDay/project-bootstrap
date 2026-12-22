package hooks

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// What an agent is doing right now (CONTRACT.md section 8, post-tool-use) and what it used
// (subagent-stop): the page's Now panel reads both, and no model call produces either.

// targetMax caps a tool target.
const targetMax = 80

// fileTools name the input key holding the file a tool works on.
var fileTools = map[string]string{"Read": "file_path", "Edit": "file_path", "MultiEdit": "file_path",
	"Write": "file_path", "NotebookEdit": "notebook_path", "LS": "path"}

// shellTools take a command line.
var shellTools = map[string]bool{"Bash": true, "PowerShell": true, "shell": true, "local_shell": true, "exec_command": true}

// toolTarget is a short, safe line for what tool works on: a file relative to its repository or
// worktree root, a command's first word and first non-flag argument ("npm test", never the whole
// command), a search pattern, a fetched URL's host. "" when there is none, when it would be an
// absolute path outside the project, or when it looks like a secret.
func (h *hook) toolTarget(tool string, input any) string {
	in, _ := input.(map[string]any)
	str := func(k string) string { s, _ := in[k].(string); return s }
	roots := h.pathRoots()
	var t string
	switch {
	case fileTools[tool] != "":
		t, _ = relPath(str(fileTools[tool]), roots)
	case tool == "apply_patch":
		t = patchTarget(firstNonEmpty(str("command"), str("input"), str("patch")), roots)
	case shellTools[tool]:
		cmd := str("command")
		if parts, ok := in["command"].([]any); ok {
			words := make([]string, 0, len(parts))
			for _, p := range parts {
				if s, ok := p.(string); ok {
					words = append(words, s)
				}
			}
			cmd = strings.Join(words, " ")
		}
		t = shellTarget(cmd, roots, 0)
	case tool == "Grep" || tool == "Glob":
		t = str("pattern")
	case tool == "Agent" || tool == "Task":
		t = str("name") // the spawn label
	case tool == "collaborationspawn_agent" || tool == "spawn_agent":
		t = str("task_name")
	case tool == "WebFetch":
		if u, err := url.Parse(str("url")); err == nil {
			t = u.Host
		}
	}
	t = store.OneLine(t)
	if _, secret := store.SecretIn(t); secret {
		return ""
	}
	if utf8.RuneCountInString(t) > targetMax {
		t = string([]rune(t)[:targetMax])
	}
	return t
}

// Orchestrator states the hooks record; "offline" is derived from the lease by readers.
const (
	orchWorking = "working"
	orchIdle    = "idle"
)

// orchestrator records the orchestrator session's state for the Status panel (CONTRACT.md section
// 8): working after its prompt (tool cleared: a new turn) or a tool call (with the tool and its
// target, as for agents), idle when its turn ends. Only the lease holder's main session counts. It
// writes on a change of state or session, and while working at most every 10 s; nothing else
// takes the lock. An orchestrator.activity event goes with each write.
func (h *hook) orchestrator(state, tool string, input any) {
	a := h.actor()
	if a.Session == "" || h.agentID() != "" {
		return
	}
	if ls, err := h.st.Lease(); err != nil || !ls.HeldBy(a.Session) {
		return
	}
	newTurn := state == orchWorking && tool == ""
	// Skip an idle repeated, and a working write inside 10 s, unless it is the turn's first tool
	// call (the turn has no tool yet), which the panel shows at once.
	if o := h.st.PeekLive().Orchestrator; o != nil && o.Session == a.Session && o.State == state &&
		(state == orchIdle || (!newTurn && h.recent(o.LastAt) && o.LastTool != "")) {
		return
	}
	target := ""
	if tool != "" {
		target = h.toolTarget(tool, input)
	}
	client := h.client
	if client != "codex" {
		client = "claude"
	}
	err := h.st.UpdateLive(a, func(l *store.Live, emit store.EmitFunc) error {
		now := stamp(h.now)
		o := l.Orchestrator
		if o == nil || o.Session != a.Session || o.State != state {
			o = &store.OrchestratorActivity{Since: now, LastTool: lastOf(o, true), LastTarget: lastOf(o, false)}
		}
		o.State, o.Client, o.Session, o.LastAt = state, client, a.Session, now
		if tool != "" || newTurn {
			o.LastTool, o.LastTarget = tool, target
		}
		l.Orchestrator = o
		emit("orchestrator.activity", 0, map[string]any{"state": o.State, "client": o.Client, "tool": o.LastTool,
			"target": o.LastTarget, "since": o.Since, "at": now})
		return nil
	})
	if err != nil {
		h.logError(err)
	}
}

// lastOf carries the last tool (or target) across a state change, so idle still shows what the
// turn ended on.
func lastOf(o *store.OrchestratorActivity, tool bool) string {
	switch {
	case o == nil:
		return ""
	case tool:
		return o.LastTool
	}
	return o.LastTarget
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// pathRoots are the folders a target path may lie in: the git top of the agent's cwd (its
// worktree) and of the board (the project).
func (h *hook) pathRoots() []string {
	var roots []string
	for _, dir := range []string{h.str("cwd"), h.st.Root()} {
		if dir == "" {
			continue
		}
		if top, ok := gitTop(dir); ok {
			roots = append(roots, top)
		} else if abs, err := filepath.Abs(dir); err == nil {
			roots = append(roots, abs)
		}
	}
	return roots
}

// gitTop is the nearest folder at or above dir that holds a .git folder or file.
func gitTop(dir string) (string, bool) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d, true
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", false
		}
		d = parent
	}
}

// within reports whether p is root or inside it.
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

var drivePath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// looksAbs reports a path from any shell: C:\x, C:/x, /x (Git Bash's /c/x included), \\server.
func looksAbs(p string) bool {
	return drivePath.MatchString(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`)
}

// relPath is p relative to the git root it lies in (a worktree's or the project's), with forward
// slashes, when that root is one of roots or inside one; a relative p stays as it is unless it
// climbs out. ok is false for a path outside the project, or one this cannot place.
func relPath(p string, roots []string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", false
	}
	if !looksAbs(p) {
		p = filepath.ToSlash(filepath.Clean(p))
		if p == ".." || strings.HasPrefix(p, "../") {
			return "", false
		}
		return p, true
	}
	if !filepath.IsAbs(filepath.FromSlash(p)) {
		return "", false // /c/x from Git Bash, or a POSIX path on Windows: cannot place it
	}
	abs := filepath.Clean(filepath.FromSlash(p))
	inside := false
	for _, r := range roots {
		if within(r, abs) {
			inside = true
		}
	}
	if !inside {
		return "", false
	}
	base := ""
	if top, ok := gitTop(filepath.Dir(abs)); ok {
		for _, r := range roots {
			if within(r, top) {
				base = top
			}
		}
	}
	if base == "" {
		for _, r := range roots {
			if within(r, abs) && (base == "" || len(r) > len(base)) {
				base = r
			}
		}
	}
	rel, err := filepath.Rel(base, abs)
	if err != nil {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

var patchFile = regexp.MustCompile(`(?m)^\*\*\* (?:Update|Add|Delete) File: (.+)$`)

// patchTarget is the first file a Codex apply_patch names.
func patchTarget(patch string, roots []string) string {
	m := patchFile.FindStringSubmatch(patch)
	if m == nil {
		return ""
	}
	t, _ := relPath(strings.TrimSpace(m[1]), roots)
	return t
}

// navWords only set up a command: in "cd x && npm test" the target is "npm test".
var navWords = map[string]bool{"cd": true, "pushd": true, "set-location": true, "sl": true, "export": true,
	"set": true, "source": true, ".": true, "chdir": true}

// shells run their own command line: "bash -lc 'npm test'" is "npm test".
var shells = map[string]bool{"bash": true, "sh": true, "zsh": true, "pwsh": true, "powershell": true, "cmd": true}

var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// shellTarget is a command line's first word and first non-flag argument, from its first segment
// that does more than move or set the environment. Absolute paths are made relative to roots or
// skipped; a path-like first word keeps only its name.
func shellTarget(cmd string, roots []string, depth int) string {
	segs := shellSegments(cmd)
	for i, words := range segs {
		for len(words) > 0 && assignment.MatchString(words[0]) {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		name := words[0]
		if strings.ContainsAny(name, `/\`) {
			name = name[strings.LastIndexAny(name, `/\`)+1:]
		}
		if navWords[strings.ToLower(name)] && i < len(segs)-1 {
			continue
		}
		low := strings.TrimSuffix(strings.ToLower(name), ".exe")
		if shells[low] && depth == 0 {
			for j := 1; j < len(words); j++ {
				if f := strings.ToLower(words[j]); f == "-c" || f == "-lc" || f == "-command" || f == "/c" || f == "-ic" {
					return shellTarget(strings.Join(words[j+1:], " "), roots, depth+1)
				}
			}
		}
		arg := ""
		for _, w := range words[1:] {
			if strings.HasPrefix(w, "-") {
				continue
			}
			if looksAbs(w) {
				if r, ok := relPath(w, roots); ok && r != "." {
					arg = r
					break
				}
				continue // a path outside the project, or the root itself (git -C <repo> commit)
			}
			arg = w
			break
		}
		return strings.TrimSpace(name + " " + arg)
	}
	return ""
}

// shellSegments splits a command line into the words of each command it chains with &&, ||, ;,
// |, or a newline. Quotes group words; backslashes stay literal (Windows paths).
func shellSegments(cmd string) [][]string {
	var segs [][]string
	var words []string
	var cur strings.Builder
	inWord := false
	var quote rune
	flushWord := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	flushSeg := func() {
		flushWord()
		if len(words) > 0 {
			segs = append(segs, words)
			words = nil
		}
	}
	rs := []rune(cmd)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ' || r == '\t':
			flushWord()
		case r == '\n' || r == ';' || r == '|' || r == '&':
			if (r == '&' || r == '|') && i+1 < len(rs) && rs[i+1] == r {
				i++
			}
			flushSeg()
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	flushSeg()
	return segs
}

// transcriptMax bounds how much of a transcript the token sum reads.
const transcriptMax = 32 << 20

// agentTokens is what the agent's transcript says it used, best effort: Claude's subagent
// transcript (agent_transcript_path), summing each assistant message's usage once; Codex's child
// rollout, its last token_count total. ok is false when there is no readable transcript.
func (h *hook) agentTokens(agentID string) (int64, bool) {
	if h.client == "codex" {
		for _, p := range h.codexRollouts(agentID) {
			if n, ok := codexTokens(p); ok {
				return n, true
			}
		}
		return 0, false
	}
	p := h.str("agent_transcript_path")
	if p == "" {
		return 0, false
	}
	return claudeTokens(p)
}

// codexRollouts are the files that may be the child's rollout, checked by their session_meta id.
func (h *hook) codexRollouts(agentID string) []string {
	var cands []string
	for _, p := range []string{h.str("agent_transcript_path"), h.str("transcript_path")} {
		if p != "" {
			cands = append(cands, p)
		}
	}
	if agentID != "" && safeID.MatchString(agentID) {
		for _, p := range append([]string{}, cands...) {
			if more, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "rollout-*-"+agentID+".jsonl")); len(more) > 0 {
				cands = append(cands, more...)
			}
		}
	}
	var out []string
	for _, p := range cands {
		if rolloutOf(p) == agentID {
			out = append(out, p)
		}
	}
	return out
}

// rolloutOf is the session id a Codex rollout's first line names, "" when it is not a rollout.
func rolloutOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var first struct {
		Type    string `json:"type"`
		Payload struct {
			ID string `json:"id"`
		} `json:"payload"`
	}
	if json.NewDecoder(io.LimitReader(f, rolloutLineMax)).Decode(&first) != nil || first.Type != "session_meta" {
		return ""
	}
	return first.Payload.ID
}

// claudeTokens sums a Claude transcript's usage: input, output, cache creation, and cache read
// tokens of each assistant message once. One message spans several lines (a line per content
// block) with the same id and input counts and a growing output count, so the largest is kept.
func claudeTokens(path string) (int64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() > transcriptMax {
		return 0, false
	}
	type usage struct{ in, out, created, read int64 }
	byID := map[string]usage{}
	var anon int64
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), transcriptMax)
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.Contains(line, []byte(`"usage"`)) {
			continue
		}
		var l struct {
			Type    string `json:"type"`
			Message struct {
				ID    string `json:"id"`
				Usage *struct {
					Input   int64 `json:"input_tokens"`
					Output  int64 `json:"output_tokens"`
					Created int64 `json:"cache_creation_input_tokens"`
					Read    int64 `json:"cache_read_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &l) != nil || l.Type != "assistant" || l.Message.Usage == nil {
			continue
		}
		u := l.Message.Usage
		if l.Message.ID == "" {
			anon += u.Input + u.Output + u.Created + u.Read
			continue
		}
		cur := byID[l.Message.ID]
		cur.in, cur.created, cur.read = u.Input, u.Created, u.Read
		if u.Output > cur.out {
			cur.out = u.Output
		}
		byID[l.Message.ID] = cur
	}
	if sc.Err() != nil {
		return 0, false
	}
	total := anon
	for _, u := range byID {
		total += u.in + u.out + u.created + u.read
	}
	return total, true
}

// codexTokens is a Codex rollout's last token_count total (cumulative for the session), read
// from the file's last MiB, else the whole file within transcriptMax.
func codexTokens(path string) (int64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, false
	}
	for _, window := range []int64{1 << 20, transcriptMax} {
		start := info.Size() - window
		if start < 0 {
			start = 0
		}
		buf := make([]byte, info.Size()-start)
		if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
			return 0, false
		}
		lines := bytes.Split(buf, []byte{'\n'})
		for i := len(lines) - 1; i >= 0; i-- {
			if !bytes.Contains(lines[i], []byte(`"token_count"`)) {
				continue
			}
			var l struct {
				Payload struct {
					Type string `json:"type"`
					Info *struct {
						Total struct {
							Total int64 `json:"total_tokens"`
						} `json:"total_token_usage"`
					} `json:"info"`
				} `json:"payload"`
			}
			if json.Unmarshal(lines[i], &l) == nil && l.Payload.Type == "token_count" && l.Payload.Info != nil {
				return l.Payload.Info.Total.Total, true
			}
		}
		if start == 0 || info.Size() > transcriptMax {
			break
		}
	}
	return 0, false
}
