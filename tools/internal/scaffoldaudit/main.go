// scaffold-audit - deterministic audit of an agent scaffold, as a dependency-free binary.
//
// It implements claude/project-bootstrap/references/scaffold-contract.md, which is the
// specification. Built for every platform into project-bootstrap/audit/bin/ by tools/build.sh;
// the launchers next to that folder pick the right one. Nothing needs installing to run it.
//
//	scaffold-audit            # audit the repo containing this binary's .claude/ folder
//	scaffold-audit --root .   # audit an explicit root
//	scaffold-audit selftest   # prove this binary against the contract's negative and positive controls
//
// Exit codes: 0 PASS, 1 FAIL, 2 usage error. Output is ASCII only so it survives any console
// codepage. Built with CGO_ENABLED=0 and vendored parsers; no runtime dependencies.
package scaffoldaudit

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/DangerDay/agent-skills/tools/internal/audittext"
	"github.com/DangerDay/agent-skills/tools/internal/knowledge"
	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

const (
	contractRef          = "the project-bootstrap skill's references/scaffold-contract.md"
	manifestPath         = ".claude/scaffold.json"
	settingsPath         = ".claude/settings.json"
	claudePath           = "CLAUDE.md"
	agentsDir            = ".claude/agents"
	defaultStatus        = "docs/STATUS.md"
	safetyMinText        = 20 // non-space chars of rule text required after the ID
	omissionToken        = "Did NOT do/check"
	groupHeadingMaxWords = 5
)

var safetyIDs = []struct{ id, gist string }{
	{"SD1", "do not revert/reset/discard human work or touch unrelated dirty changes"},
	{"SD2", "do not read or echo secrets into context, logs, or commits"},
	{"SD3", "no destructive, paid, or externally-visible actions without explicit approval"},
}

var groups = []string{
	"manifest",
	"claude-safety-defaults",
	"run-and-ship",
	"operating-model",
	"gitignore",
	"status-current-state",
	"status-baseline",
	"status-blind-spots",
	"status-corrections-log",
	"status-fact-evidence",
	"hook",
	"security",
	"specialists",
	"knowledge",
	"required-files",
	"work-queue",
}

// Chronological-log markers. Scanned outside fenced code blocks and outside the corrections
// log, which is the one section allowed to be historical. Phrase markers are also skipped
// inside Landmines and Blind spots: "a hook registered in this session does not fire until
// restart" is present-tense mechanics the hooks reference tells agents to record there.
// Headings are checked everywhere.
var sessionLogPatterns = []struct {
	re           *regexp.Regexp
	what         string
	headingsOnly bool
}{
	{regexp.MustCompile(`(?i)\bsession end\b`), "session-end note", true},
	{regexp.MustCompile(`(?i)\bend of session\b`), "session-end note", true},
	{regexp.MustCompile(`(?i)\b(last|this|previous) session\b`), "session narrative", true},
	// In prose, require a work-session narrative rather than rejecting current
	// product facts about authentication sessions, database sessions, or logout.
	{regexp.MustCompile(`(?i)\b(last|this|previous) session[,:]?\s+(we|i|the agent|codex|claude)\b`), "session narrative", false},
	{regexp.MustCompile(`(?i)\b(we|i|the agent|codex|claude)\s+[^.!?\n]*\b(last|this|previous) session\b`), "session narrative", false},
	{regexp.MustCompile(`(?i)^\s*([-*+]\s+)?(session end|end of session)\s*[:-]`), "session-end note", false},
	{regexp.MustCompile(`(?i)\bwhere to pick up\b`), "session handoff note", false},
	{regexp.MustCompile(`(?i)\bdrift sweep\b`), "drift-sweep history", false},
	{regexp.MustCompile(`(?i)\bprevious milestone\b`), "milestone history", false},
	{regexp.MustCompile(`(?i)\bcorrected this pass\b`), "sweep history", false},
}

var (
	sessionLogHeadings = regexp.MustCompile(`(?i)^(log|logs|changelog|change log|history|timeline|journal|progress|progress log|session log|sessions)$`)
	isoDate            = regexp.MustCompile(`\b20\d\d-\d\d-\d\d\b`)
	phraseExempt       = regexp.MustCompile(`(?i)^(landmines|blind\s+spots)\b`)
	// Comment lines in a hook script do not run anything. Covers PowerShell/shell/Python `#`,
	// `<# #>` blocks, JS `//`, and batch `REM`/`::`.
	commentLine    = regexp.MustCompile(`(?i)^\s*(#|//|::|rem\b)`)
	blockComment   = regexp.MustCompile(`(?s)<#.*?#>`)
	psContinuation = regexp.MustCompile("`\\s*\r?\n")

	// CommonMark allows up to three spaces before a heading marker and `+` as a bullet.
	headingRe   = regexp.MustCompile(`^ {0,3}(#{1,6})\s+(.*?)\s*$`)
	fenceRe     = regexp.MustCompile("^\\s*(```|~~~)")
	bulletKeyRe = regexp.MustCompile(`^[-*+]\s+\*{0,2}([A-Za-z0-9 ]+?)\*{0,2}:\s*(.*)$`)
	indentKeyRe = regexp.MustCompile(`^\s+\*{0,2}([A-Za-z0-9 ]+?)\*{0,2}:\s*(.*)$`)
	backticked  = regexp.MustCompile("`([^`]+)`")

	bulletLine       = regexp.MustCompile(`^\s*[-*+]\s`)
	safetyIDToken    = regexp.MustCompile(`\bSD[1-3]\b`)
	safetyNoise      = regexp.MustCompile(`[\s*:_-]`)
	leadingNonAlpha  = regexp.MustCompile(`^[^A-Za-z]+`)
	sentencePunct    = regexp.MustCompile(`[.:;,!?]`)
	htmlComment      = regexp.MustCompile(`(?s)<!--.*?-->`)
	commentOnlyLine  = regexp.MustCompile(`^\s*<!--.*-->\s*$`)
	bulletMarker     = regexp.MustCompile(`^\s*[-*+]\s+`)
	orderedMarker    = regexp.MustCompile(`^\s*[0-9]{1,9}[.)]\s+`)
	thematicBreak    = regexp.MustCompile(`^\s*(?:-(?:[ \t]*-){2,}|\*(?:[ \t]*\*){2,}|_(?:[ \t]*_){2,})\s*$`)
	placeholderOnly  = regexp.MustCompile(`(?i)^(?:[\s*_.,:;!?()\[\]/+\x60-]*(?:<[^<>]*>|todo|tbd|fixme|xxx|n/a|not\s+applicable|\.\.\.|\x{2026}))+[\s*_.,:;!?()\[\]/+\x60-]*$`)
	omissionTokenRe  = regexp.MustCompile(`(?i)did\s+NOT\s+do\s*/\s*check`)
	mutableWord      = regexp.MustCompile(`(?i)\bmutable\b`)
	notMutable       = regexp.MustCompile(`(?i)\b(non-?|im|not )mutable\b`)
	appendOnlyWord   = regexp.MustCompile(`(?i)\bappend-only\b`)
	notAppendOnly    = regexp.MustCompile(`(?i)\b(not|never|non-?)\s*append-only\b`)
	stopGuard        = regexp.MustCompile(`\bstop_hook_active\b`)
	ctlChar          = regexp.MustCompile("[\\x00-\\x08\\x0b-\\x1f\\x7f]")
	dotSlashPrefix   = regexp.MustCompile(`(^|\s)\./`)
	whitespaceRun    = regexp.MustCompile(`\s+`)
	currentStateHead = regexp.MustCompile(`(?i)^current\s+verified\s+state\b`)
	correctionsHead  = regexp.MustCompile(`(?i)^corrections\s+log\b`)
	safetyHead       = regexp.MustCompile(`(?i)^safety\s+defaults\b`)
	baselineHead     = regexp.MustCompile(`(?i)^phase\s+0\s+baseline\b`)
	factsHead        = regexp.MustCompile(`(?i)^verified\s+facts\b`)
	runShipHead      = regexp.MustCompile(`(?i)^run\s+(and|&)\s+ship\b`)
	operatingHead    = regexp.MustCompile(`(?i)^operating\s+model\b`)
	// The template's labels, in its case, so prose such as "before committing:" is not an answer.
	authLabel       = regexp.MustCompile(`\b(Committing|Pushing):`)
	authValue       = regexp.MustCompile(`(?i)^\s*(not\s+)?authori[sz]ed\b`)
	authPlaceholder = regexp.MustCompile(`(?i)^\s*authori[sz]ed\s*/\s*not\s+authori[sz]ed\b`)
	workQueueLabel  = regexp.MustCompile(`(?i)\bwork\s+queue:(.*)$`)
)

// Agent paths the root .gitignore must ignore. Codex writers use by-hand worktrees under
// .worktrees/ (its app keeps its own under $CODEX_HOME, outside the project); Claude Code's
// isolation: "worktree" adds .claude/worktrees/.
var (
	sharedAgentPaths = []string{".worktrees/", ".scratch/"}
	claudeAgentPaths = []string{".claude/worktrees/", ".worktrees/", ".scratch/"}
)

// The security tiers a scaffold can declare. The decision is the point: a manifest without one
// fails, and each tier above none obliges something checkable.
var securityTiers = map[string]bool{"none": true, "light": true, "full": true}

var (
	securityHead        = regexp.MustCompile(`(?i)^security\s+posture\b`)
	securitySurfaceHead = regexp.MustCompile(`(?i)^security\s+surface\b`)
	tierLine            = regexp.MustCompile(`(?i)\btier:\s*(none|light|full)\b(.*)$`)
	tierUnfilled        = regexp.MustCompile(`(?i)\btier:\s*<\s*tier\s*>`)
	emphasisMarks       = regexp.MustCompile(`[*_]`)
)

// Hook events Claude Code fires, exact case. A manifest naming anything else - a case typo,
// say - would register a hook that never runs while both checks below happily agree.
var knownHookEvents = map[string]bool{
	"PreToolUse": true, "PostToolUse": true, "Notification": true, "UserPromptSubmit": true,
	"Stop": true, "SubagentStop": true, "SessionStart": true, "SessionEnd": true,
	"PreCompact": true, "PermissionRequest": true,
}

// Level-3 subsections that Current verified state must carry, non-empty.
type subsection struct {
	group, prefix    string
	pattern          *regexp.Regexp
	label, why, fill string
}

var requiredSubsections = []subsection{
	{
		group: "status-baseline", prefix: "STATUS_BASELINE",
		pattern: baselineHead, label: "Phase 0 baseline",
		why:  "the pre-change baseline verdict is what later checks measure regressions against",
		fill: "record the baseline verdict including its failures",
	},
	{
		group: "status-blind-spots", prefix: "STATUS_BLIND_SPOTS",
		pattern: regexp.MustCompile(`(?i)^blind\s+spots\b`), label: "Blind spots",
		why: "Milestone 0 criterion 4 requires what the loop cannot detect to be written " +
			"down, and this is where it lives",
		fill: `list what the harness cannot see; "none" is a claim you have to defend`,
	},
}

type failure struct {
	group, code, path string
	line              int
	message           string
}

func (f failure) render() string {
	where := f.path
	if where == "" {
		where = "-"
	}
	if f.line > 0 {
		where = fmt.Sprintf("%s:%d", where, f.line)
	}
	// Messages quote audited content, which is not necessarily ASCII; the console codepage
	// may not be either. Never let a report die on an em dash.
	return asciify(fmt.Sprintf("FAIL %s %s - %s", f.code, where, f.message))
}

type heading struct {
	idx, level int
	title      string
}

type span struct{ start, end int }

type field struct {
	line  int
	value string
}

type block struct {
	open   int
	fields map[string]field
}

type stray struct {
	line int
	text string
}

type audit struct {
	instructionsFile string
	// Adapters can supply already validated text without reopening filesystem paths.
	contents map[string]string
	// followImports expands CLAUDE.md's @path imports as Claude Code loads them; Codex has none.
	followImports bool
	root          string
	failures      []failure
	skipped       []string
	notRequested  []string // groups the manifest leaves out on purpose, such as an absent hook
	operating     *operatingFacts
}

// -- plumbing -------------------------------------------------------------------

func (a *audit) fail(group, code, path string, line int, message string) {
	a.failures = append(a.failures, failure{group, code, path, line, message})
}

func (a *audit) abs(rel string) string {
	return filepath.Join(a.root, filepath.FromSlash(rel))
}

// read returns file text and true, or "" and false if unreadable. Tolerates UTF-8 and
// UTF-16 BOMs: PowerShell ISE and Notepad's "Unicode" save UTF-16, and without this a .ps1
// hook reads as NUL-riddled garbage and gets blamed for never naming the harness.
func (a *audit) read(rel string) (string, bool) {
	if a.contents != nil {
		text, ok := a.contents[rel]
		return text, ok
	}
	raw, err := os.ReadFile(a.abs(rel))
	if err != nil {
		return "", false
	}
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		raw = raw[3:]
	}
	if len(raw) >= 2 && ((raw[0] == 0xFF && raw[1] == 0xFE) || (raw[0] == 0xFE && raw[1] == 0xFF)) {
		return decodeUTF16(raw), true
	}
	return strings.ToValidUTF8(string(raw), "�"), true
}

func decodeUTF16(raw []byte) string {
	bigEndian := raw[0] == 0xFE
	raw = raw[2:]
	units := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		if bigEndian {
			units = append(units, uint16(raw[i])<<8|uint16(raw[i+1]))
		} else {
			units = append(units, uint16(raw[i+1])<<8|uint16(raw[i]))
		}
	}
	return string(utf16.Decode(units))
}

func (a *audit) lines(rel string) ([]string, bool) {
	text, ok := a.read(rel)
	if !ok {
		return nil, false
	}
	return splitLines(audittext.VisibleMarkdown(text)), true
}

// splitLines mirrors Python's str.splitlines for the line endings that occur in practice.
func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if text == "" {
		return nil
	}
	text = strings.TrimSuffix(text, "\n")
	return strings.Split(text, "\n")
}

// -- markdown helpers -----------------------------------------------------------

// headings lists every heading outside fenced code blocks.
func headings(lines []string) []heading {
	var out []heading
	fenced := false
	for i, line := range lines {
		if fenceRe.MatchString(line) {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		if m := headingRe.FindStringSubmatch(line); m != nil {
			out = append(out, heading{i, len(m[1]), m[2]})
		}
	}
	return out
}

// bodyRange is the body of heads[idx]: up to the next heading of same-or-higher level.
func bodyRange(lines []string, heads []heading, idx int) span {
	h := heads[idx]
	for j := idx + 1; j < len(heads); j++ {
		if heads[j].level <= h.level {
			return span{h.idx + 1, heads[j].idx}
		}
	}
	return span{h.idx + 1, len(lines)}
}

// findHeading is the index into heads of the first heading at level whose title matches.
func findHeading(heads []heading, level int, pattern *regexp.Regexp) int {
	for k, h := range heads {
		if h.level == level && pattern.MatchString(h.title) {
			return k
		}
	}
	return -1
}

// findSubsection prefers a matching heading whose line lies within the given range. A decoy
// match elsewhere in the file must not hide a compliant one inside Current verified state.
// Returns (-1, false) when there is no match at all.
func findSubsection(heads []heading, level int, pattern *regexp.Regexp, within *span) (int, bool) {
	var matches []int
	for k, h := range heads {
		if h.level == level && pattern.MatchString(h.title) {
			matches = append(matches, k)
		}
	}
	if len(matches) == 0 {
		return -1, false
	}
	if within != nil {
		for _, k := range matches {
			if within.start <= heads[k].idx && heads[k].idx < within.end {
				return k, true
			}
		}
	}
	return matches[0], within == nil
}

// subsectionsWithin lists every heading at level matching pattern whose line lies in the
// range, so a duplicate section cannot hide unaudited content behind the first one.
func subsectionsWithin(heads []heading, level int, pattern *regexp.Regexp, within *span) []int {
	var out []int
	for k, h := range heads {
		if h.level == level && pattern.MatchString(h.title) &&
			(within == nil || (within.start <= h.idx && h.idx < within.end)) {
			out = append(out, k)
		}
	}
	return out
}

// isGroupHeading: a level-4 heading of a few words with no sentence punctuation is structure
// that groups fact blocks. Anything else that looks like a heading is treated as content,
// because `#### The deploy is green and CI passes.` is a claim wearing a hat.
func isGroupHeading(line string) bool {
	m := headingRe.FindStringSubmatch(line)
	if m == nil || len(m[1]) != 4 {
		return false
	}
	title := strings.TrimSpace(m[2])
	return len(strings.Fields(title)) <= groupHeadingMaxWords && !sentencePunct.MatchString(title)
}

// hasContent: something other than whitespace, HTML comments (single- or multi-line), empty
// code fences, bare headings, thematic breaks, <placeholders> left over from the template,
// and lines holding only placeholder tokens (TODO, TBD, FIXME, XXX, N/A or "Not applicable" with no reason,
// "...") - with or without list markers, inline code, emphasis, or punctuation around them.
func hasContent(lines []string) bool {
	body := htmlComment.ReplaceAllString(strings.Join(lines, "\n"), "")
	for _, line := range strings.Split(body, "\n") {
		if fenceRe.MatchString(line) {
			continue
		}
		if headingRe.MatchString(line) || thematicBreak.MatchString(line) {
			continue
		}
		text := strings.TrimSpace(bulletMarker.ReplaceAllString(line, ""))
		text = strings.TrimSpace(orderedMarker.ReplaceAllString(text, ""))
		if thematicBreak.MatchString(text) {
			continue
		}
		text = strings.Trim(text, "*_")
		if text != "" && !placeholderOnly.MatchString(text) {
			return true
		}
	}
	return false
}

// blocks splits a section body into top-level bullet blocks opened by `- <key>:`. Stray is
// column-0 content that is not part of a block. Short level-4 headings group blocks and are
// neither: they close the open block and are skipped. Any other heading is stray content.
func blocks(lines []string, s span, key string) ([]block, []stray) {
	var found []block
	var strays []stray
	current := -1
	fenced := false
	end := s.end
	if end > len(lines) {
		end = len(lines)
	}
	for i := s.start; i < end; i++ {
		line := lines[i]
		if fenceRe.MatchString(line) {
			fenced = !fenced
			continue
		}
		if fenced || strings.TrimSpace(line) == "" || commentOnlyLine.MatchString(line) {
			continue
		}
		if isGroupHeading(line) {
			current = -1
			continue
		}
		if m := bulletKeyRe.FindStringSubmatch(line); m != nil && strings.EqualFold(strings.TrimSpace(m[1]), key) {
			found = append(found, block{i, map[string]field{key: {i, strings.TrimSpace(m[2])}}})
			current = len(found) - 1
			continue
		}
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			if current >= 0 {
				if km := indentKeyRe.FindStringSubmatch(line); km != nil {
					name := strings.TrimSpace(km[1])
					if _, seen := found[current].fields[name]; !seen {
						found[current].fields[name] = field{i, strings.TrimSpace(km[2])}
					}
				}
			} else {
				strays = append(strays, stray{i, strings.TrimSpace(line)})
			}
			continue
		}
		strays = append(strays, stray{i, strings.TrimSpace(line)})
	}
	return found, strays
}

// -- checks ---------------------------------------------------------------------

// checkManifest parses .claude/scaffold.json. Returns nil when there is nothing usable.
func (a *audit) checkManifest() map[string]interface{} {
	g := "manifest"
	text, ok := a.read(manifestPath)
	if !ok {
		a.fail(g, "MANIFEST_MISSING", manifestPath, 0,
			"no scaffold manifest; the audit cannot locate the harness, runbooks or hook "+
				"without it (template in "+contractRef+")")
		return nil
	}
	var parsed interface{}
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		a.fail(g, "MANIFEST_INVALID", manifestPath, 0, "not valid JSON: "+err.Error())
		return nil
	}
	man, isObject := parsed.(map[string]interface{})
	if !isObject {
		a.fail(g, "MANIFEST_INVALID", manifestPath, 0, "top level must be an object")
		return nil
	}
	for _, name := range []string{"harness_command", "harness_entrypoint"} {
		if !nonEmptyString(man[name]) {
			a.fail(g, "MANIFEST_FIELD", manifestPath, 0, name+" must be a non-empty string")
		}
	}
	if rb, isList := man["runbooks"].([]interface{}); !isList || len(rb) == 0 {
		a.fail(g, "MANIFEST_FIELD", manifestPath, 0, "runbooks must be a non-empty list of paths")
	} else {
		for _, r := range rb {
			if !nonEmptyString(r) {
				a.fail(g, "MANIFEST_FIELD", manifestPath, 0,
					"runbooks must contain only non-empty path strings, got "+pyRepr(fmt.Sprint(r)))
				break
			}
		}
	}
	hookValue, hookPresent := man["hook"]
	if hook, isObject := hookValue.(map[string]interface{}); !hookPresent {
		// No hook requested; verification remains required through the runbook.
	} else if !isObject {
		a.fail(g, "MANIFEST_FIELD", manifestPath, 0,
			`hook must be an object: {"event": ..., "script": ...}`)
	} else {
		for _, name := range []string{"event", "script"} {
			if !nonEmptyString(hook[name]) {
				a.fail(g, "MANIFEST_FIELD", manifestPath, 0, "hook."+name+" must be a non-empty string")
			}
		}
		if event, isString := hook["event"].(string); isString && event != "" && !knownHookEvents[event] {
			a.fail(g, "MANIFEST_FIELD", manifestPath, 0,
				fmt.Sprintf("hook.event %s is not a Claude Code hook event (exact case): PostToolUse or Stop for verification", pyRepr(event)))
		}
	}
	sec, secIsObject := man["security"].(map[string]interface{})
	if !secIsObject {
		a.fail(g, "MANIFEST_FIELD", manifestPath, 0,
			`security must be an object: {"tier": "none|light|full", ...} - initial bootstrap requires a settled security decision`)
	} else {
		tier, _ := sec["tier"].(string)
		if !securityTiers[tier] {
			a.fail(g, "MANIFEST_FIELD", manifestPath, 0,
				"security.tier must be none, light, or full, got "+pyRepr(fmt.Sprint(sec["tier"])))
		} else if tier != "none" {
			for _, name := range []string{"command", "runbook"} {
				if !nonEmptyString(sec[name]) {
					a.fail(g, "MANIFEST_FIELD", manifestPath, 0,
						"security."+name+" must be a non-empty string when the tier is "+tier)
				}
			}
			if rb, isString := sec["runbook"].(string); isString && rb != "" && !insideRoot(rb) {
				a.fail(g, "MANIFEST_FIELD", manifestPath, 0,
					"security.runbook must be a repo-relative path inside the project, got "+pyRepr(rb))
			}
		}
	}
	if sf, present := man["status_file"]; present {
		if str, isString := sf.(string); !isString || str == "" || !insideRoot(str) {
			a.fail(g, "MANIFEST_FIELD", manifestPath, 0,
				"status_file must be a repo-relative path inside the project, got "+pyRepr(fmt.Sprint(sf)))
			delete(man, "status_file")
		}
	}
	// Absent means the backlog, unchecked, so scaffolds older than the field keep passing.
	if q, present := man["work_queue"]; present {
		if str, _ := q.(string); str != worktrees.QueueBacklog && str != worktrees.QueueBoard {
			a.fail(g, "MANIFEST_FIELD", manifestPath, 0,
				"work_queue must be backlog or agent-kanban, got "+pyRepr(fmt.Sprint(q)))
			delete(man, "work_queue")
		}
	}
	// Absent means specialists have no knowledge files, unchecked, for the same reason.
	if kd, present := man["knowledge_dir"]; present {
		if str, isString := kd.(string); !isString || !knowledge.ValidDir(str) {
			a.fail(g, "MANIFEST_FIELD", manifestPath, 0,
				"knowledge_dir must be a repo-relative path inside the project, got "+pyRepr(fmt.Sprint(kd)))
			delete(man, "knowledge_dir")
		}
	}
	return man
}

// checkWorkQueue: the queue the manifest declares exists, and a board keeps the minimal
// contract the worktree sweep reads. The audit reads those files itself and never runs the
// board's binary. An undeclared queue is the backlog and is not checked.
func (a *audit) checkWorkQueue(man map[string]interface{}) {
	queue, _ := man["work_queue"].(string)
	if code, path, message := worktrees.CheckQueue(a.root, queue); code != "" {
		a.fail("work-queue", code, path, 0, message)
	}
}

// insideRoot: a relative path that stays under the root once cleaned - no `..`, no drive or
// leading slash. The audit never reads outside the tree it was pointed at.
func insideRoot(rel string) bool {
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") ||
		(len(rel) > 1 && rel[1] == ':') {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	return clean != ".." && !strings.HasPrefix(clean, "../")
}

func (a *audit) checkClaudeSafety() {
	g := "claude-safety-defaults"
	secs, entry, ok := a.instructionSections(safetyHead)
	if !ok {
		a.fail(g, "CLAUDE_MISSING", entry, 0, "file not found")
		return
	}
	if len(secs) == 0 {
		a.fail(g, "CLAUDE_SAFETY_SECTION", entry, 0, `no "## Safety defaults" section`+a.importNote())
		return
	}
	for _, s := range secs {
		a.checkSafetySection(g, s.path, s.lines, s.heads, s.k)
	}
}

// importNote tells a reader of a missing-section failure where the audit looked.
func (a *audit) importNote() string {
	if a.followImports {
		return " in the instructions or any in-project file they @import"
	}
	return ""
}

func (a *audit) checkSafetySection(g, claudePath string, lines []string, heads []heading, k int) {
	body := bodyRange(lines, heads, k)
	// Text inside a code fence or an HTML comment is an example or a note, not a rule in
	// effect; and a bullet that lists several IDs at once carries no rule text for any of them.
	joined := htmlComment.ReplaceAllString(strings.Join(lines[body.start:body.end], "\n"), "")
	var bullets []string
	fenced := false
	for _, line := range strings.Split(joined, "\n") {
		if fenceRe.MatchString(line) {
			fenced = !fenced
			continue
		}
		if !fenced && bulletLine.MatchString(line) && len(safetyIDToken.FindAllString(line, -1)) == 1 {
			bullets = append(bullets, line)
		}
	}
	for _, sd := range safetyIDs {
		idRe := regexp.MustCompile(`\b` + sd.id + `\b(.*)$`)
		hit, found := "", false
		for _, line := range bullets {
			if m := idRe.FindStringSubmatch(line); m != nil {
				hit, found = m[1], true
				break
			}
		}
		if !found {
			a.fail(g, "CLAUDE_SAFETY_DEFAULT", claudePath, heads[k].idx+1,
				fmt.Sprintf("%s missing from Safety defaults - %s", sd.id, sd.gist))
		} else if utf8.RuneCountInString(safetyNoise.ReplaceAllString(hit, "")) < safetyMinText {
			a.fail(g, "CLAUDE_SAFETY_DEFAULT", claudePath, heads[k].idx+1,
				fmt.Sprintf("%s is a bare label with no rule text - %s", sd.id, sd.gist))
		}
	}
}

// checkRunAndShip: the startup instructions say how the user runs the project, how artifacts
// are produced and by whom, where they go, and what must never ship. The section may point to
// a runbook or say "Not applicable" with a reason; an empty or placeholder-only body fails.
// The audit cannot tell whether the process described is the real one.
func (a *audit) checkRunAndShip() {
	g := "run-and-ship"
	secs, entry, ok := a.instructionSections(runShipHead)
	if !ok {
		return // CLAUDE_MISSING is already reported
	}
	if len(secs) == 0 {
		a.fail(g, "CLAUDE_RUN_AND_SHIP_MISSING", entry, 0,
			`no "## Run and ship" section`+a.importNote()+` - record how the project is run and released, and what must never ship, or why that does not apply`)
		return
	}
	for _, s := range secs {
		body := bodyRange(s.lines, s.heads, s.k)
		if !hasContent(s.lines[body.start:body.end]) {
			a.fail(g, "CLAUDE_RUN_AND_SHIP_EMPTY", s.path, s.heads[s.k].idx+1,
				`"## Run and ship" is empty - write the facts, link the runbook that holds them, or say "Not applicable" and why`)
			continue
		}
		// One filled line is content; the template lines left beside it are still unanswered.
		for _, i := range leftTemplateLines(s.lines[body.start:body.end], runShipTemplateLines, nil) {
			a.fail(g, "CLAUDE_RUN_AND_SHIP_PLACEHOLDER", s.path, body.start+i+1,
				fmt.Sprintf("Run and ship still holds the template line %s - answer it for this project, or replace it with \"Not applicable\" and why",
					pyRepr(head(strings.TrimSpace(s.lines[body.start+i]), 60))))
		}
	}
}

// checkOperatingModel: the section orchestration.md has bootstrap write exists, answers both
// Git authorization questions, and names the work queue the manifest declares. queue is
// backlog or agent-kanban, or "" when the manifest's value is invalid (already reported), which
// skips the queue comparison. The rest of the section is instruction-only.
func (a *audit) checkOperatingModel(queue string) {
	g := "operating-model"
	secs, entry, ok := a.instructionSections(operatingHead)
	if !ok {
		return // CLAUDE_MISSING is already reported
	}
	if len(secs) == 0 {
		a.fail(g, "CLAUDE_OPERATING_MODEL_MISSING", entry, 0,
			`no "## Operating model" section`+a.importNote()+` - write it from operating-templates.md's template, with the user's commit and push answers and the project's work queue`)
		return
	}
	for _, s := range secs {
		a.checkOperatingSection(g, queue, s.path, s.lines, s.heads, s.k)
	}
}

func (a *audit) checkOperatingSection(g, queue, path string, lines []string, heads []heading, k int) {
	at := heads[k].idx + 1
	// Emphasis marks are formatting.
	body, raw, text := operatingBody(lines, heads, k)

	answers := map[string]int{}
	for _, ans := range authAnswers(path, body, raw, text) {
		answers[ans.label]++
		if !ans.valid {
			a.fail(g, "CLAUDE_OPERATING_MODEL_AUTHORIZATION", path, ans.line,
				fmt.Sprintf(`%s: answer is %s - start it with "authorized" or "not authorized", as the user decided`,
					ans.label, pyRepr(head(strings.TrimSpace(ans.value), 40))))
		}
	}
	for _, label := range []string{"Committing", "Pushing"} {
		if answers[label] == 0 {
			a.fail(g, "CLAUDE_OPERATING_MODEL_AUTHORIZATION", path, at,
				fmt.Sprintf(`"## Operating model" has no "%s:" answer - record "%s: authorized" or "%s: not authorized" as the user decided`,
					label, label, label))
		}
	}
	a.checkOperatingFillIns(g, path, lines, text, body.start)

	if queue == "" {
		return
	}
	want := worktrees.BacklogFile
	if queue == worktrees.QueueBoard {
		want = worktrees.QueueBoard
	}
	found := false
	for i, line := range text {
		m := workQueueLabel.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		found = true
		value := wrapped(raw, text, i, m[1])
		if !strings.Contains(strings.ToLower(strings.ReplaceAll(value, `\`, "/")), strings.ToLower(want)) {
			a.fail(g, "CLAUDE_OPERATING_MODEL_WORK_QUEUE", path, body.start+i+1,
				fmt.Sprintf("Work queue line does not name %s, but the manifest's work_queue is %s (absent means backlog) - use operating-templates.md's %s line, or fix work_queue",
					want, queue, queue))
		}
	}
	if !found {
		a.fail(g, "CLAUDE_OPERATING_MODEL_WORK_QUEUE", path, at,
			fmt.Sprintf(`"## Operating model" has no "Work queue:" line - the manifest's work_queue is %s, so add operating-templates.md's %s line naming %s`,
				queue, queue, want))
	}
}

// checkGitignore: the root .gitignore ignores each agent path, so worktrees and scratch copies
// never show as untracked or get committed. Where the project root holds .git and git runs,
// git decides (gitIgnored), so .git/info/exclude, a global excludes file, and any pattern form
// count. Otherwise the root .gitignore is read without full gitignore semantics (textIgnored).
func (a *audit) checkGitignore(paths []string) {
	g := "gitignore"
	text, hasFile := a.read(".gitignore")
	ignored, byGit := gitIgnored(a.root, paths)
	if !byGit {
		ignored = textIgnored(text, paths)
	}
	var missing []string
	for _, p := range paths {
		if !ignored[p] {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 && !hasFile {
		a.fail(g, "GITIGNORE_AGENT_PATHS", ".gitignore", 0,
			"no .gitignore at the project root - add one ignoring "+strings.Join(missing, ", ")+
				", so agent worktrees and scratch copies are never committed")
	} else if len(missing) > 0 {
		a.fail(g, "GITIGNORE_AGENT_PATHS", ".gitignore", 0,
			"does not ignore "+strings.Join(missing, ", ")+" - add one line per path, such as "+
				pyRepr(missing[0])+", so agent worktrees and scratch copies are never committed or walked")
	}
}

// gitIgnored asks git which agent paths (each ending in "/") it ignores, probing a file
// inside each. ok is false where git cannot answer for this project: no .git at the root (a
// parent repository's rules are not the project's), no git on PATH, or a git error.
func gitIgnored(root string, paths []string) (ignored map[string]bool, ok bool) {
	if root == "" {
		return nil, false
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); err != nil {
		return nil, false
	}
	args := []string{"-C", root, "check-ignore", "--no-index", "--"}
	for _, p := range paths {
		args = append(args, p+"x")
	}
	out, err := exec.Command("git", args...).Output()
	// Exit 1 means none is ignored; any other failure means git could not say.
	if exit, isExit := err.(*exec.ExitError); err != nil && (!isExit || exit.ExitCode() != 1) {
		return nil, false
	}
	probed := map[string]bool{}
	for _, line := range splitLines(string(out)) {
		probed[strings.TrimSpace(line)] = true
	}
	ignored = map[string]bool{}
	for _, p := range paths {
		ignored[p] = probed[p+"x"]
	}
	return ignored, true
}

// textIgnored reads the root .gitignore without full gitignore semantics: a pattern counts
// when it is the path itself, with or without a leading "/" or "**/" and a trailing "/", "/*",
// or "/**", in exact case; blank and "#" lines are skipped, and a later "!" line for the same
// path un-ignores it. Other wildcards are not expanded.
func textIgnored(text string, paths []string) map[string]bool {
	pattern := func(p string) string {
		p = strings.TrimPrefix(strings.TrimPrefix(p, "**/"), "/")
		return strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(p, "**"), "*"), "/")
	}
	listed := map[string]bool{}
	for _, line := range splitLines(text) {
		p := strings.TrimSpace(line)
		switch {
		case p == "" || strings.HasPrefix(p, "#"):
		case strings.HasPrefix(p, "!"):
			delete(listed, pattern(p[1:]))
		default:
			listed[pattern(p)] = true
		}
	}
	ignored := map[string]bool{}
	for _, p := range paths {
		ignored[p] = listed[pattern(p)]
	}
	return ignored
}

func (a *audit) checkStatus(statusPath string) {
	lines, ok := a.lines(statusPath)
	if !ok {
		a.fail("status-current-state", "STATUS_MISSING", statusPath, 0, "file not found")
		a.skipped = append(a.skipped, "status-baseline", "status-blind-spots",
			"status-corrections-log", "status-fact-evidence")
		return
	}
	heads := headings(lines)
	currentK := findHeading(heads, 2, currentStateHead)
	correctionsK := findHeading(heads, 2, correctionsHead)
	var corrRange, currentRange *span
	if correctionsK >= 0 {
		r := bodyRange(lines, heads, correctionsK)
		corrRange = &r
	}
	if currentK >= 0 {
		r := bodyRange(lines, heads, currentK)
		currentRange = &r
	}

	a.checkCurrentState(statusPath, heads, currentK)
	a.checkSessionLog(statusPath, lines, heads, corrRange)
	var empty []span
	for _, spec := range requiredSubsections {
		if body, isEmpty := a.checkSubsection(spec, statusPath, lines, heads, currentRange); isEmpty {
			empty = append(empty, body)
		}
	}
	a.checkCorrections(statusPath, lines, heads, correctionsK, corrRange)
	judged := a.checkFacts(statusPath, lines, heads, currentRange)
	// A subsection already reported empty, or a fact field checkFact has judged, is not
	// reported again line by line.
	for _, i := range leftTemplateLines(lines, statusTemplateLines, append(empty, judged...)) {
		a.fail("status-current-state", "STATUS_TEMPLATE_PLACEHOLDER", statusPath, i+1,
			fmt.Sprintf("still the template line %s - replace it with this project's observed value, or drop it if it does not apply",
				pyRepr(head(strings.TrimSpace(lines[i]), 60))))
	}
}

func (a *audit) checkCurrentState(path string, heads []heading, currentK int) {
	g := "status-current-state"
	if currentK < 0 {
		a.fail(g, "STATUS_CURRENT_STATE_HEADING", path, 0,
			`no "## Current verified state" section - STATUS.md must have one mutable section describing now`)
	} else if !mutableWord.MatchString(heads[currentK].title) || notMutable.MatchString(heads[currentK].title) {
		a.fail(g, "STATUS_CURRENT_STATE_MUTABLE", path, heads[currentK].idx+1,
			`heading does not mark the section mutable; use "## Current verified state (mutable - rewrite in place, never append)"`)
	}
}

// checkSessionLog: STATUS.md is not a session log - no chronological headings or narrative
// outside the corrections log.
func (a *audit) checkSessionLog(path string, lines []string, heads []heading, corrRange *span) {
	g := "status-current-state"
	baselineLine := -1
	if bk := findHeading(heads, 3, baselineHead); bk >= 0 {
		baselineLine = heads[bk].idx
	}
	headingLines := map[int]string{}
	for _, h := range heads {
		headingLines[h.idx] = h.title
	}
	var exempt []span
	for k, h := range heads {
		if h.level == 3 && phraseExempt.MatchString(h.title) {
			exempt = append(exempt, bodyRange(lines, heads, k))
		}
	}
	fenced := false
	for i, line := range lines {
		if fenceRe.MatchString(line) {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		if corrRange != nil && corrRange.start <= i && i < corrRange.end {
			continue // the corrections log is allowed to be historical
		}
		title, isHeading := headingLines[i]
		if isHeading && a.sessionLogHeading(path, i, title, baselineLine) {
			continue
		}
		if !isHeading && inAny(exempt, i) {
			continue // landmines and blind spots describe mechanics in the present tense
		}
		for _, p := range sessionLogPatterns {
			if p.headingsOnly && !isHeading {
				continue
			}
			if hit := p.re.FindString(line); hit != "" {
				a.fail(g, "STATUS_SESSION_LOG", path, i+1,
					fmt.Sprintf("%s (%s) - STATUS.md describes now, not the history of how it got here",
						p.what, pyRepr(hit)))
				break
			}
		}
	}
}

func inAny(spans []span, i int) bool {
	for _, s := range spans {
		if s.start <= i && i < s.end {
			return true
		}
	}
	return false
}

// sessionLogHeading fails and returns true if the heading at line i is chronological.
func (a *audit) sessionLogHeading(path string, i int, title string, baselineLine int) bool {
	g := "status-current-state"
	bare := strings.TrimSpace(strings.Trim(strings.TrimSpace(title), "#"))
	bare = strings.TrimSpace(leadingNonAlpha.ReplaceAllString(bare, ""))
	if sessionLogHeadings.MatchString(bare) {
		a.fail(g, "STATUS_SESSION_LOG", path, i+1,
			fmt.Sprintf(`chronological section "%s" - STATUS.md is not a session log; rewrite current state, or move a corrected belief to the corrections log`,
				strings.TrimSpace(title)))
		return true
	}
	if i != baselineLine && isoDate.MatchString(title) {
		a.fail(g, "STATUS_SESSION_LOG", path, i+1,
			fmt.Sprintf(`date-stamped heading "%s" - dated headings make STATUS.md chronological; dates belong in a fact's Verified: field or in the corrections log`,
				strings.TrimSpace(title)))
		return true
	}
	return false
}

// checkSubsection: a required level-3 subsection of Current verified state that must not be
// empty. Emits <prefix>_MISSING, _MISPLACED or _EMPTY in the spec's group, and returns the
// body and true when it reported _EMPTY.
func (a *audit) checkSubsection(spec subsection, path string, lines []string, heads []heading, currentRange *span) (span, bool) {
	k, inside := findSubsection(heads, 3, spec.pattern, currentRange)
	if k < 0 {
		a.fail(spec.group, spec.prefix+"_MISSING", path, 0,
			fmt.Sprintf(`no "### %s" subsection - %s`, spec.label, spec.why))
		return span{}, false
	}
	if !inside {
		a.fail(spec.group, spec.prefix+"_MISPLACED", path, heads[k].idx+1,
			spec.label+" is outside the Current verified state section")
	}
	body := bodyRange(lines, heads, k)
	if !hasContent(lines[body.start:body.end]) {
		a.fail(spec.group, spec.prefix+"_EMPTY", path, heads[k].idx+1,
			fmt.Sprintf("%s section is empty or still holds the template placeholder - %s", spec.label, spec.fill))
		return body, true
	}
	return body, false
}

func (a *audit) checkCorrections(path string, lines []string, heads []heading, correctionsK int, corrRange *span) {
	g := "status-corrections-log"
	if correctionsK < 0 {
		a.fail(g, "STATUS_CORRECTIONS_MISSING", path, 0,
			`no "## Corrections log" section - a disproven belief has nowhere to go, so it gets silently overwritten`)
		return
	}
	if !appendOnlyWord.MatchString(heads[correctionsK].title) || notAppendOnly.MatchString(heads[correctionsK].title) {
		a.fail(g, "STATUS_CORRECTIONS_APPEND_ONLY", path, heads[correctionsK].idx+1,
			`heading does not mark the log append-only; use "## Corrections log (append-only)"`)
	}
	entries, _ := blocks(lines, *corrRange, "Believed")
	for _, e := range entries {
		for _, required := range []string{"Actually", "Found by"} {
			f, present := e.fields[required]
			if !present {
				a.fail(g, "STATUS_CORRECTION_ENTRY_SHAPE", path, e.open+1,
					fmt.Sprintf("correction entry is missing %s: - entries are Believed / Actually / Found by / Date", required))
			} else if strings.TrimSpace(f.value) == "" {
				a.fail(g, "STATUS_CORRECTION_ENTRY_SHAPE", path, f.line+1, required+": is empty")
			}
		}
	}
}

func (a *audit) checkFacts(path string, lines []string, heads []heading, currentRange *span) []span {
	g := "status-fact-evidence"
	fk, inside := findSubsection(heads, 3, factsHead, currentRange)
	if fk < 0 {
		a.fail(g, "STATUS_FACTS_MISSING", path, 0, `no "### Verified facts" subsection`)
		return nil
	}
	if !inside {
		a.fail(g, "STATUS_FACTS_MISPLACED", path, heads[fk].idx+1,
			"Verified facts is outside the Current verified state section")
	}
	sections := subsectionsWithin(heads, 3, factsHead, currentRange)
	if !inside {
		sections = []int{fk}
	}
	var facts []block
	for _, k := range sections {
		found, strays := blocks(lines, bodyRange(lines, heads, k), "Fact")
		facts = append(facts, found...)
		for _, s := range strays {
			a.fail(g, "STATUS_FACTS_PROSE", path, s.line+1,
				fmt.Sprintf("free prose in Verified facts (%s...) - every claim here is a Fact/Evidence/Result block, so its evidence is re-runnable",
					pyRepr(head(s.text, 48))))
		}
	}
	if len(facts) == 0 {
		a.fail(g, "STATUS_FACTS_EMPTY", path, heads[fk].idx+1,
			"no verified facts recorded - expected at least the harness verdict")
		return nil
	}
	var judged []span
	for _, f := range facts {
		a.checkFact(path, f)
		for _, name := range []string{"Fact", "Evidence", "Result"} {
			if fl, ok := f.fields[name]; ok {
				judged = append(judged, span{fl.line, fl.line + 1})
			}
		}
	}
	return judged
}

// placeholderValue: a fact field that is empty or holds only template placeholders, as
// hasContent reads a line: `<a specific observed property>`, TODO, "...".
func placeholderValue(value string) bool {
	text := strings.Trim(strings.TrimSpace(value), "*_")
	return text == "" || placeholderOnly.MatchString(text)
}

// checkFact: one Fact block - a claim, backticked Evidence, and a Result that is not the Evidence.
func (a *audit) checkFact(path string, b block) {
	g := "status-fact-evidence"
	if placeholderValue(b.fields["Fact"].value) {
		a.fail(g, "STATUS_FACT_SHAPE", path, b.open+1, "Fact: has no claim, or only the template's placeholder")
	}
	ev, hasEvidence := b.fields["Evidence"]
	if !hasEvidence {
		a.fail(g, "STATUS_FACT_SHAPE", path, b.open+1,
			"fact has no Evidence: - a fact without a re-runnable check is an assertion")
		return
	}
	var spans []string
	for _, m := range backticked.FindAllStringSubmatch(ev.value, -1) {
		if s := strings.TrimSpace(m[1]); !placeholderValue(s) {
			spans = append(spans, s)
		}
	}
	if len(spans) == 0 {
		a.fail(g, "STATUS_FACT_EVIDENCE_NOT_COMMAND", path, ev.line+1,
			fmt.Sprintf("Evidence: carries no backticked command or check (%s) - copied output or the template's placeholder is not evidence a future agent can re-run",
				pyRepr(head(ev.value, 48))))
	}
	res, hasResult := b.fields["Result"]
	switch {
	case !hasResult:
		a.fail(g, "STATUS_FACT_SHAPE", path, b.open+1,
			"fact has no Result: - record the verdict the check produced")
	case placeholderValue(res.value):
		a.fail(g, "STATUS_FACT_SHAPE", path, res.line+1, "Result: is empty or only the template's placeholder")
	case len(spans) > 0 && sameCommand(spans, res.value):
		a.fail(g, "STATUS_FACT_EVIDENCE_NOT_COMMAND", path, ev.line+1,
			"Evidence: and Result: are the same string - Evidence is the check to re-run, Result is what it produced")
	}
}

func (a *audit) checkHook(man map[string]interface{}) {
	hook, isObject := man["hook"].(map[string]interface{})
	script, scriptOK := hook["script"].(string)
	event, eventOK := hook["event"].(string)
	if !isObject || !scriptOK || !eventOK {
		// No manifest leaves nothing to say whether a hook was asked for.
		if _, present := man["hook"]; man != nil && !present {
			a.notRequested = append(a.notRequested, "hook")
		} else {
			a.skipped = append(a.skipped, "hook")
		}
		return
	}
	// Script content first: these hold whether or not the hook is registered, and a
	// registration failure must not hide them.
	a.checkHookScript(man, event, script)
	a.checkHookRegistration(event, script)
}

func (a *audit) checkHookScript(man map[string]interface{}, event, script string) {
	g := "hook"
	scriptText, ok := a.read(script)
	if !ok {
		a.fail(g, "HOOK_SCRIPT_MISSING", script, 0, "hook script declared in the manifest does not exist")
		return
	}
	if strings.TrimSpace(scriptText) == "" {
		a.fail(g, "HOOK_SCRIPT_EMPTY", script, 0, "hook script is empty")
		return
	}
	// The hook verifies something if it names the entrypoint file, or carries the harness
	// command itself - the latter is how `npm run verify` / `make verify` projects look, where
	// the entrypoint is a manifest the hook never mentions by name. Comments do not count.
	code := stripComments(scriptText)
	entrypoint, _ := man["harness_entrypoint"].(string)
	base := strings.ToLower(filepath.Base(filepath.FromSlash(strings.ReplaceAll(entrypoint, "\\", "/"))))
	if entrypoint == "" {
		base = ""
	}
	command, _ := man["harness_command"].(string)
	namesEntrypoint := base != "" && containsToken(strings.ToLower(code), base)
	carriesCommand := containsCommand(code, command)
	if (base != "" || strings.TrimSpace(command) != "") && !(namesEntrypoint || carriesCommand) {
		var lookedFor []string
		if base != "" {
			lookedFor = append(lookedFor, pyRepr(base))
		}
		if strings.TrimSpace(command) != "" {
			lookedFor = append(lookedFor, "the harness command")
		}
		a.fail(g, "HOOK_NO_HARNESS", script, 0,
			fmt.Sprintf("hook script never references the harness (%s), so firing it verifies nothing",
				strings.Join(lookedFor, " or ")))
	}
	if event == "Stop" && !stopGuard.MatchString(code) {
		a.fail(g, "HOOK_NO_REENTRY_GUARD", script, 0,
			"Stop hook has no stop_hook_active guard, so a blocking run can re-trigger itself and not terminate")
	}
}

func (a *audit) checkHookRegistration(event, script string) {
	g := "hook"
	settingsText, ok := a.read(settingsPath)
	if !ok {
		a.fail(g, "HOOK_NOT_CONFIGURED", settingsPath, 0,
			"no project settings.json - the hook is written but nothing runs it")
		return
	}
	var parsed interface{}
	if err := json.Unmarshal([]byte(settingsText), &parsed); err != nil {
		a.fail(g, "HOOK_SETTINGS_INVALID", settingsPath, 0, "not valid JSON, so no hook in it fires: "+err.Error())
		return
	}
	settings, _ := parsed.(map[string]interface{})
	hooks, isObject := settings["hooks"].(map[string]interface{})
	if !isObject {
		a.fail(g, "HOOK_SETTINGS_INVALID", settingsPath, 0,
			`valid JSON but not the hooks shape: expected {"hooks": {"<Event>": [{"matcher": ..., "hooks": [{"command": ...}]}]}}`)
		return
	}
	groupsForEvent, isList := hooks[event].([]interface{})
	if !isList || len(groupsForEvent) == 0 {
		a.fail(g, "HOOK_NOT_REGISTERED", settingsPath, 0, fmt.Sprintf(`no hooks registered for event "%s"`, event))
		return
	}
	entry := registrationFor(groupsForEvent, script)
	if entry == nil {
		a.fail(g, "HOOK_NOT_REGISTERED", settingsPath, 0,
			fmt.Sprintf(`no "%s" hook command references %s`, event, script))
		return
	}
	matcher, isString := entry["matcher"].(string)
	if event == "PostToolUse" && (!isString || strings.TrimSpace(matcher) == "") {
		a.fail(g, "HOOK_NO_MATCHER", settingsPath, 0,
			"PostToolUse hook has no string matcher, so it runs after every tool call - scope it to the edits the harness covers")
	}
}

// registrationFor is the settings.json hook group whose command references script, else nil.
// Tolerates any junk shape: a malformed registration is simply not a match.
func registrationFor(groupsForEvent []interface{}, script string) map[string]interface{} {
	wanted := strings.ToLower(strings.ReplaceAll(script, "\\", "/"))
	for _, raw := range groupsForEvent {
		entry, isObject := raw.(map[string]interface{})
		if !isObject {
			continue
		}
		specs, isList := entry["hooks"].([]interface{})
		if !isList {
			continue
		}
		for _, rawSpec := range specs {
			spec, isObject := rawSpec.(map[string]interface{})
			if !isObject {
				continue
			}
			cmd, isString := spec["command"].(string)
			if !isString {
				continue
			}
			if containsToken(strings.ToLower(strings.ReplaceAll(cmd, "\\", "/")), wanted) {
				return entry
			}
		}
	}
	return nil
}

// -- security ---------------------------------------------------------------------

// checkSecurity enforces the settled security decision by tier. The manifest check has
// already reported a missing or malformed tier; with nothing valid to enforce, the group is
// skipped rather than duplicated.
func (a *audit) checkSecurity(man map[string]interface{}, statusPath string) {
	sec, _ := man["security"].(map[string]interface{})
	tier, _ := sec["tier"].(string)
	if !securityTiers[tier] {
		a.skipped = append(a.skipped, "security")
		return
	}
	a.checkSecurityPosture(tier)
	if tier == "none" {
		return
	}
	a.checkSecuritySurface(statusPath)
	a.checkSecurityRunbook(sec)
	if tier == "full" {
		a.checkSecuritySpecialist()
	}
}

// checkSecurityPosture: CLAUDE.md records the tier, agrees with the manifest, and for none
// says why. Text inside fences or comments does not count.
func (a *audit) checkSecurityPosture(tier string) {
	g := "security"
	secs, entry, ok := a.instructionSections(securityHead)
	if !ok {
		return // CLAUDE_MISSING is already reported
	}
	if len(secs) == 0 {
		a.fail(g, "SECURITY_POSTURE_MISSING", entry, 0,
			`no "## Security posture" section`+a.importNote()+` - the security decision has to be written where agents read it`)
		return
	}
	for _, s := range secs {
		a.checkPostureSection(g, tier, s.path, s.lines, s.heads, s.k)
	}
}

func (a *audit) checkPostureSection(g, tier, claudePath string, lines []string, heads []heading, k int) {
	body := bodyRange(lines, heads, k)
	joined := htmlComment.ReplaceAllString(strings.Join(lines[body.start:body.end], "\n"), "")
	fenced := false
	declared, rest, found, unfilled := "", "", false, false
	for _, line := range strings.Split(joined, "\n") {
		if fenceRe.MatchString(line) {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		plain := emphasisMarks.ReplaceAllString(line, "")
		if m := tierLine.FindStringSubmatch(plain); m != nil {
			declared, rest, found = strings.ToLower(m[1]), m[2], true
			break
		}
		unfilled = unfilled || tierUnfilled.MatchString(plain)
	}
	// A Tier line still reading <tier> records no tier: the decision itself is missing.
	if !found && unfilled {
		a.fail(g, "SECURITY_POSTURE_MISSING", claudePath, heads[k].idx+1,
			"the Tier: line still reads the template's <tier> - name none, light, or full, as decided")
		return
	}
	if !found {
		a.fail(g, "SECURITY_POSTURE_MISSING", claudePath, heads[k].idx+1,
			"Security posture has no Tier: line naming none, light, or full")
		return
	}
	if declared != tier {
		a.fail(g, "SECURITY_TIER_MISMATCH", claudePath, heads[k].idx+1,
			fmt.Sprintf("%s says tier %s but the scaffold manifest says %s - one of them is stale", claudePath, declared, tier))
	}
	// The template's own placeholders are no reason, and no record of who decided.
	if left := tierFillIn.FindAllString(rest, -1); len(left) > 0 {
		a.fail(g, "SECURITY_NO_REASON", claudePath, heads[k].idx+1,
			fmt.Sprintf("the Tier: line still holds the template's %s - write the real reason, who decided it, and when",
				strings.Join(left, ", ")))
	} else if tier == "none" && utf8.RuneCountInString(safetyNoise.ReplaceAllString(placeholderToken.ReplaceAllString(rest, ""), "")) < safetyMinText {
		a.fail(g, "SECURITY_NO_REASON", claudePath, heads[k].idx+1,
			"tier none needs its reason and who decided it on the Tier: line - opting out of security review is a decision with a why")
	}
}

// checkSecuritySurface: the Phase 0 surface lives in STATUS.md as Fact blocks, inside
// Current verified state, so the next agent re-runs the searches rather than trusting a list.
func (a *audit) checkSecuritySurface(statusPath string) {
	g := "security"
	lines, ok := a.lines(statusPath)
	if !ok {
		return // STATUS_MISSING is already reported
	}
	heads := headings(lines)
	var currentRange *span
	if currentK := findHeading(heads, 2, currentStateHead); currentK >= 0 {
		r := bodyRange(lines, heads, currentK)
		currentRange = &r
	}
	k, inside := findSubsection(heads, 3, securitySurfaceHead, currentRange)
	if k < 0 || !inside {
		a.fail(g, "SECURITY_SURFACE_MISSING", statusPath, 0,
			`no "### Security surface" inside Current verified state - the listeners, routes, credential paths, external calls and data stores Phase 0 found belong there as Fact blocks`)
		return
	}
	facts, _ := blocks(lines, bodyRange(lines, heads, k), "Fact")
	if len(facts) == 0 {
		a.fail(g, "SECURITY_SURFACE_EMPTY", statusPath, heads[k].idx+1,
			"Security surface holds no Fact blocks - each surface item needs the search that finds it as Evidence")
		return
	}
	for _, f := range facts {
		a.checkFact(statusPath, f)
	}
}

// checkSecurityRunbook: the review is re-runnable from a fresh shell.
func (a *audit) checkSecurityRunbook(sec map[string]interface{}) {
	g := "security"
	runbook, _ := sec["runbook"].(string)
	command, _ := sec["command"].(string)
	if strings.TrimSpace(runbook) == "" {
		return // MANIFEST_FIELD is already reported
	}
	text, ok := a.read(runbook)
	if !ok {
		a.fail(g, "FILE_MISSING", runbook, 0, "security runbook declared in the manifest does not exist")
		return
	}
	if strings.TrimSpace(text) == "" {
		a.fail(g, "FILE_EMPTY", runbook, 0, "security runbook is empty")
		return
	}
	if strings.TrimSpace(command) != "" && !containsCommand(audittext.CommandMarkdown(text), command) {
		a.fail(g, "SECURITY_RUNBOOK_NO_COMMAND", runbook, 0,
			fmt.Sprintf("security runbook does not contain security.command verbatim (%s) - the review has to be re-runnable from a fresh shell",
				pyRepr(command)))
	}
}

// checkSecuritySpecialist: tier full needs a person-shaped reviewer for the judgement work.
func (a *audit) checkSecuritySpecialist() {
	entries, err := os.ReadDir(a.abs(agentsDir))
	if err == nil {
		for _, e := range entries {
			if strings.HasSuffix(strings.ToLower(e.Name()), ".md") && e.Type().IsRegular() {
				text, _ := a.read(agentsDir + "/" + e.Name())
				fields, _, err := specialistFrontmatter(text)
				name, _ := fields["name"].(string)
				if err == nil && strings.Contains(strings.ToLower(name), "security") {
					return
				}
			}
		}
	}
	a.fail("security", "SECURITY_SPECIALIST_MISSING", agentsDir, 0,
		`tier full requires a specialist whose native name contains "security" in .claude/agents/ - authorization review is judgement work no scanner does`)
}

func (a *audit) checkSpecialists(man map[string]interface{}) {
	g := "specialists"
	entries, err := os.ReadDir(a.abs(agentsDir))
	var names []string
	if err == nil {
		for _, e := range entries {
			if strings.HasSuffix(strings.ToLower(e.Name()), ".md") && e.Type().IsRegular() {
				names = append(names, e.Name())
			}
		}
	}
	sort.Strings(names)
	// No specialist is required unless security tier full calls for one.
	agentNames := map[string]bool{}
	var specialists []knowledge.Specialist
	for _, name := range names {
		rel := agentsDir + "/" + name
		text, _ := a.read(rel)
		before := len(agentNames)
		body := a.checkSpecialistDefinition(rel, text, agentNames)
		visible := audittext.VisibleMarkdown(body)
		if !omissionTokenRe.MatchString(visible) {
			a.fail(g, "SPECIALIST_NO_OMISSIONS", rel, 0,
				fmt.Sprintf(`reporting contract has no "%s:" field - an agent is confident about what it did and silent about what it skipped`, omissionToken))
		}
		fields, _, err := specialistFrontmatter(text)
		if native, isString := fields["name"].(string); err == nil && isString && len(agentNames) > before &&
			strings.TrimSpace(native) != "" && !strings.Contains(native, ":") {
			specialists = append(specialists, knowledge.Specialist{Name: native, Path: rel, Text: visible})
		}
	}
	if dir, declared := man["knowledge_dir"].(string); declared {
		for _, f := range knowledge.Check(a.root, dir, specialists) {
			a.fail("knowledge", f.Code, f.Path, f.Line, f.Message)
		}
	}
}

func (a *audit) checkRequiredFiles(man map[string]interface{}, statusPath string) {
	g := "required-files"
	required := []string{claudePath, statusPath}
	if entrypoint, _ := man["harness_entrypoint"].(string); strings.TrimSpace(entrypoint) != "" {
		required = append(required, strings.TrimSpace(entrypoint))
	}
	var runbooks []string
	worktrees := a.checkLandingConfig("operating-model", manifestPath, "claude", man)
	if declared, isList := man["runbooks"].([]interface{}); isList { // a bare string is not a list
		for _, r := range declared {
			if s, isString := r.(string); isString {
				runbooks = append(runbooks, s)
			}
		}
		a.checkLandingRunbook("operating-model", manifestPath, worktrees, runbooks, nil)
	}
	required = append(required, runbooks...)

	for _, rel := range required {
		text, ok := a.read(rel)
		if !ok {
			a.fail(g, "FILE_MISSING", rel, 0, "required scaffold file does not exist")
		} else if strings.TrimSpace(text) == "" {
			a.fail(g, "FILE_EMPTY", rel, 0, "required scaffold file is empty")
		}
	}
	for _, rel := range runbooks {
		if text, ok := a.read(rel); ok {
			a.checkRunbookFillIns(g, rel, text)
		}
	}

	command, _ := man["harness_command"].(string)
	command = strings.TrimSpace(command)
	if docs, _, ok := a.instructionDocs(); ok && command != "" {
		found := false
		for _, d := range docs {
			found = found || containsCommand(audittext.CommandMarkdown(d.text), command)
		}
		if !found {
			a.fail(g, "INSTRUCTIONS_NO_HARNESS", claudePath, 0, "durable instructions must include the harness command"+a.importNote())
		}
	}
	if command != "" && len(runbooks) > 0 {
		found := false
		for _, r := range runbooks {
			text, _ := a.read(r)
			if containsCommand(audittext.CommandMarkdown(text), command) {
				found = true
				break
			}
		}
		if !found {
			a.fail(g, "RUNBOOK_NO_HARNESS", runbooks[0], 0,
				fmt.Sprintf("no runbook contains the harness command verbatim (%s) - fresh-shell reproducibility depends on it being written down",
					pyRepr(command)))
		}
	}
}

// -- driver ---------------------------------------------------------------------

func (a *audit) run() []failure {
	a.followImports = true
	man := a.checkManifest()
	statusPath := defaultStatus
	if s, isString := man["status_file"].(string); isString && s != "" {
		statusPath = s
	}
	a.checkClaudeSafety()
	a.checkRunAndShip()
	a.checkOperatingModel(OperatingQueue(man))
	a.checkGitignore(claudeAgentPaths)
	a.checkStatus(statusPath)
	a.checkHook(man)
	a.checkSecurity(man, statusPath)
	a.checkSpecialists(man)
	a.checkRequiredFiles(man, statusPath)
	a.checkExecutable("required-files", ".claude/scaffold-audit")
	a.checkWorkQueue(man)
	return a.failures
}

// -- helpers --------------------------------------------------------------------

func nonEmptyString(v interface{}) bool {
	s, isString := v.(string)
	return isString && strings.TrimSpace(s) != ""
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// head returns the first n characters (not bytes) of s.
func head(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// pyRepr renders a string the way the reference implementation's %r does, so messages match.
func pyRepr(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, "\\", "\\\\"), "'", "\\'") + "'"
}

// norm is the whitespace- and case-insensitive form, with both slashes unified, `./`
// path prefixes dropped, and PowerShell backtick line continuations joined.
func norm(text string) string {
	text = psContinuation.ReplaceAllString(text, " ")
	text = strings.ReplaceAll(text, "\\", "/")
	text = dotSlashPrefix.ReplaceAllString(text, "$1")
	return strings.ToLower(strings.TrimSpace(whitespaceRun.ReplaceAllString(text, " ")))
}

// sameCommand: the Result restates the Evidence command (any case, spacing, or backticks)
// instead of reporting what it produced.
func sameCommand(spans []string, result string) bool {
	r := norm(strings.Trim(strings.TrimSpace(result), "`"))
	for _, s := range spans {
		if norm(s) == r {
			return true
		}
	}
	return false
}

// containsToken: needle occurs in hay as a whole token, not as part of a longer word or
// filename (`verify.py` is not found in `reverify.pyc`, `hook.ps1` not in `hook.ps1.bak`).
func containsToken(hay, needle string) bool {
	if needle == "" {
		return false
	}
	for start := 0; start <= len(hay)-len(needle); {
		i := strings.Index(hay[start:], needle)
		if i < 0 {
			return false
		}
		i += start
		before := i == 0 || !isTokenByte(hay[i-1])
		after := i+len(needle) == len(hay) || !isTokenByte(hay[i+len(needle)])
		if before && after {
			return true
		}
		start = i + 1
	}
	return false
}

func isTokenByte(b byte) bool {
	return b >= 0x80 || b == '_' || b == '.' || b == '-' || ('0' <= b && b <= '9') ||
		('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}

// containsCommand: command appears in text as a whole command (normalised), not as a prefix
// of a longer one - `npm run verify` must not be satisfied by `npm run verify:quick`.
func containsCommand(text, command string) bool {
	return audittext.ContainsCommand(norm(text), norm(command))
}

// stripComments drops comment lines and <# #> blocks. What is left is what the script can execute.
func stripComments(text string) string {
	text = blockComment.ReplaceAllString(text, "")
	var kept []string
	for _, line := range splitLines(text) {
		if !commentLine.MatchString(line) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// asciify: printable on any console codepage - em dashes and emoji become '?', and so do
// control characters, so audited content cannot inject terminal escapes into a CI log.
func asciify(text string) string {
	var b strings.Builder
	for _, r := range text {
		if r < 0x80 {
			b.WriteRune(r)
		} else {
			b.WriteByte('?')
		}
	}
	return ctlChar.ReplaceAllString(b.String(), "?")
}

// defaultRoot walks up from the executable looking for the `.claude` folder it lives under
// (`.claude/scaffold-audit/bin/<binary>`), and audits that folder's parent. Falls back to
// the working directory.
func defaultRoot() string {
	cwd, _ := os.Getwd()
	exe, err := os.Executable()
	if err != nil {
		return cwd
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	for dir := filepath.Dir(exe); ; {
		switch filepath.Base(dir) {
		case ".claude":
			return filepath.Dir(dir)
		case "skills":
			// An installed skill (.../skills/project-bootstrap/audit/bin/) is not a project;
			// walking on would land on the user's home directory. Use the working directory.
			return cwd
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return cwd
		}
		dir = parent
	}
}

func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// A subcommand may sit anywhere among the arguments: the launchers prepend --root before
	// whatever the caller typed, so `--root X secrets` has to work as well as `secrets --root X`.

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--root" || a == "-root" || a == "--audit" || a == "-audit" {
			i++
			continue
		}
		switch a {
		case "selftest":
			return runSelftest(append(append([]string{}, args[:i]...), args[i+1:]...), stdout, stderr)
		case "secrets":
			return runSecrets(append(append([]string{}, args[:i]...), args[i+1:]...), stdin, stdout, stderr)
		case "knowledge":
			if i+1 < len(args) && (args[i+1] == "learn" || args[i+1] == "diff" || args[i+1] == "reviewed") {
				return RunLanding("knowledge-"+args[i+1], append(append([]string{}, args[:i]...), args[i+2:]...), defaultRoot(), claudeProject, stdout, stderr)
			}
			return runKnowledge(append(append([]string{}, args[:i]...), args[i+1:]...), stdout, stderr)
		case "capabilities":
			return printCapabilities(stdout)
		case "hooks":
			if i+1 < len(args) && args[i+1] == "install" {
				return RunLanding("hooks-install", append(append([]string{}, args[:i]...), args[i+2:]...), defaultRoot(), claudeProject, stdout, stderr)
			}
		case "land", "scaffold-commit", "sweep", "migrate", "init", "render", "probe", "fresh-clone", "check":
			return RunLanding(a, append(append([]string{}, args[:i]...), args[i+1:]...), defaultRoot(), claudeProject, stdout, stderr)
		case "worktrees":
			if i+1 < len(args) && args[i+1] == "new" {
				return RunLanding("worktrees-new", append(append([]string{}, args[:i]...), args[i+2:]...), defaultRoot(), claudeProject, stdout, stderr)
			}
			return runWorktrees(append(append([]string{}, args[:i]...), args[i+1:]...), stdout, stderr)
		}
	}
	return run(args, stdout, stderr)
}

// run is the audit command. It writes only to the given streams so the self-test can drive
// this same binary in-process.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("scaffold-audit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rootFlag := fs.String("root", "", "project root (default: the repo containing this binary's .claude/ folder)")
	quiet := fs.Bool("quiet", false, "verdict and failures only, no per-check summary")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: scaffold-audit [--root DIR] [--quiet]")
		fmt.Fprintln(stderr, "       scaffold-audit selftest [--audit COMMAND]...")
		fmt.Fprintln(stderr, "       scaffold-audit secrets [--stdin]")
		fmt.Fprintln(stderr, "       scaffold-audit worktrees [--clean] [--quiet] [--min-age 2h] [--main BRANCH] [--only PATH [--discard]] [--exit-zero]")
		fmt.Fprintln(stderr, "       scaffold-audit knowledge [--quiet] [--max-behind 10] [--exit-zero]")
		fmt.Fprintln(stderr, "       scaffold-audit land <branch> [--task T] [--learned \"<name>[/<section>]: <text>\"]... [--learned-file F] [--discard] [--cleanup-only] [--dry-run]")
		fmt.Fprintln(stderr, "       scaffold-audit land --in-place --task T --paths PATH... [--learned ...]")
		fmt.Fprintln(stderr, "       scaffold-audit sweep [--hook] [--quiet] [--exit-zero] [--no-fetch]")
		fmt.Fprintln(stderr, "       scaffold-audit knowledge learn \"<name>[/<section>]: <text>\"... [--file F] [--commit]")
		fmt.Fprintln(stderr, "       scaffold-audit migrate [--dry-run]")
		fmt.Fprintln(stderr, "       scaffold-audit init --committing yes|no --pushing yes|no --branch B [--squash] [--queue backlog|agent-kanban] [--harness CMD] [--worktrees new|isolation|in-place] [--dry-run]")
		fmt.Fprintln(stderr, "       scaffold-audit render operating-model|landing|status [--committing yes|no] [--pushing yes|no] [--queue Q] [--hook installed|instruction-only]")
		fmt.Fprintln(stderr, "       scaffold-audit hooks install --sweep|--check [--dry-run]")
		fmt.Fprintln(stderr, "       scaffold-audit check [<branch>] [--tests PATH...] [--run CMD [--fresh]] [--reset]")
		fmt.Fprintln(stderr, "       scaffold-audit probe hygiene --fail-file PATH [--fail-content TEXT] | probe build-dirty | probe sandbox")
		fmt.Fprintln(stderr, "       scaffold-audit fresh-clone [--working-copy] [--keep]")
		fmt.Fprintln(stderr, "       scaffold-audit knowledge diff NAME [--max-bytes 40000] | knowledge reviewed NAME [--commit]")
		fmt.Fprintln(stderr, "       scaffold-audit worktrees new <task> [--card ID] [--no-fetch]")
		fmt.Fprintln(stderr, "       scaffold-audit scaffold-commit [--exclude PATH]... [--include PATH]... [--push] [--dry-run]")
		fmt.Fprintln(stderr, "Audit an agent scaffold. Emits SCAFFOLD: PASS or precise failures.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "scaffold-audit: unexpected argument %q (put `selftest` first; the audit takes only --root and --quiet)\n", fs.Arg(0))
		fs.Usage()
		return 2
	}
	root := defaultRoot()
	if *rootFlag != "" {
		abs, err := filepath.Abs(*rootFlag)
		if err != nil {
			fmt.Fprintf(stderr, "scaffold-audit: bad root: %s\n", err)
			return 2
		}
		root = abs
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "scaffold-audit: not a directory: %s\n", root)
		return 2
	}

	a := &audit{root: root}
	failures := a.run()

	var out strings.Builder
	fmt.Fprintf(&out, "scaffold-audit: %s\n", root)
	for _, f := range failures {
		out.WriteString(f.render() + "\n")
	}
	byGroup := map[string]int{}
	for _, f := range failures {
		byGroup[f.group]++
	}
	if !*quiet {
		out.WriteString("-- checks --\n")
		for _, g := range groups {
			state := "PASS"
			if n := byGroup[g]; n > 0 {
				state = fmt.Sprintf("FAIL (%d)", n)
			} else if containsString(a.skipped, g) {
				state = "SKIP (blocked by an earlier failure)"
			} else if containsString(a.notRequested, g) {
				state = "SKIP (not requested)"
			}
			fmt.Fprintf(&out, "  %-24s %s\n", g, state)
		}
	}
	code := 0
	if len(failures) > 0 {
		fmt.Fprintf(&out, "SCAFFOLD: FAIL (%d failures in %d checks)\n", len(failures), len(byGroup))
		code = 1
	} else {
		out.WriteString("SCAFFOLD: PASS\n")
	}
	// One write, ASCII, LF: identical bytes on any host.
	io.WriteString(stdout, out.String())
	return code
}
