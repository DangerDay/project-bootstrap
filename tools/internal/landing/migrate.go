package landing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/auditclient"
)

// migrate (design 6): moves an already-bootstrapped project onto the landing commands,
// idempotently. It writes files in the main checkout and never commits; scaffold-commit does.

var (
	legacyFastForward = regexp.MustCompile(`\bgit\s+(?:-C\s+\S+\s+)?merge\s+(?:\S+\s+)*?--ff-only\b`)
	legacyRemoval     = regexp.MustCompile(`\bworktrees\b[^\n]*\s--only\b`)
	runbookMainFlag   = regexp.MustCompile("--main[ =]`?([A-Za-z0-9._/-]+)")
	runbookLandsOn    = regexp.MustCompile("(?i)work lands on `?([A-Za-z0-9._/-]+)`?")
	isolationWords    = regexp.MustCompile(`isolation:\s*"worktree"`)
	noWorktreesLine   = regexp.MustCompile(`(?im)^\s*[-*+]\s+no\s+worktrees\b`)
	fillIn            = regexp.MustCompile(`<[^<>\n]+>`)
	operatingHeading  = regexp.MustCompile(`(?i)^ {0,3}##\s+operating\s+model\b`)
	oldHookCommand    = regexp.MustCompile(`(scaffold-audit(?:\.cmd)?\\?"?)\s+worktrees\b.*$`)
	knowledgeHook     = regexp.MustCompile(`scaffold-audit(?:\.cmd)?\\?"?\s+knowledge\b`)
)

// sweepHookArgs is what the session-start hook runs after the launcher.
const sweepHookArgs = "sweep --hook --quiet --exit-zero"

type migration struct {
	l       *lander
	dry     bool
	changes int
	asks    int
	branch  string // the landing branch, once known
}

func runMigrate(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	dry := false
	for _, a := range args {
		if a != "--dry-run" {
			return usage(o, "unexpected argument "+a)
		}
		dry = true
	}
	const subject = "migrate"
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return o.stop("CONFIG_INVALID", subject, err.Error(), actRepair, "run it from the project, or fix --root")
	}
	if !dry {
		lock, stale, err := takeLock(r.common, "migrate", defaultHarnessTimeout+lockGrace, time.Now())
		var locked *errLocked
		if errors.As(err, &locked) {
			return o.stop("LOCKED", subject, locked.Error(), actRetry, "another land or sweep is running; rerun when it ends")
		}
		if err != nil {
			return o.stop("INTERNAL", subject, err.Error(), actTellUser, "report this output")
		}
		defer lock.release()
		if stale != nil {
			o.note("LOCK_STALE", "took over a stale lock (pid %d on %s, started %s)", stale.PID, stale.Host, stale.Start)
		}
	}
	l := &lander{ctx: ctx, p: p, o: o, r: r}
	m := &migration{l: l, dry: dry}
	if !dry {
		var set []string
		if p.ScaffoldPaths != nil {
			set, _ = p.ScaffoldPaths()
		}
		r.recordAbsent(set)
	}
	// The audit copy first: the hook and runbook below call commands an old committed binary
	// lacks.
	m.refreshAudit()
	m.legacyFiles()
	if code, stopped := m.manifest(); stopped {
		return code
	}
	m.runbook()
	m.operatingModel()
	m.hook()
	switch {
	case dry:
		o.line(fmt.Sprintf("DRY-RUN migrate: would make %d change(s); nothing was written", m.changes))
	case m.changes == 0:
		o.line("NOTHING")
	default:
		o.next(actDecide, "review the changes, then dispatch the landing owner for "+p.Launcher+" scaffold-commit")
		o.line(fmt.Sprintf("MIGRATED %d change(s)", m.changes))
	}
	return 0
}

// write replaces a project file, or reports it in a dry run. Content that cleans to what is
// committed and already there is no change: the file is left as it is.
func (m *migration) write(rel string, data []byte, what string) {
	if m.l.r.unchangedWrite(rel, data) {
		return
	}
	m.changes++
	if m.dry {
		m.l.o.step("would", "%s (%s)", what, rel)
		return
	}
	abs := filepath.Join(m.l.r.main, filepath.FromSlash(rel))
	mode := os.FileMode(0o644)
	if info, err := os.Stat(abs); err == nil {
		mode = info.Mode().Perm()
	}
	ownable := m.l.r.ownable(rel)
	if err := os.WriteFile(abs, data, mode); err != nil {
		m.l.o.note("WRITE_FAILED", "%s: %v", rel, err)
		m.l.o.next(actTellUser, "the file could not be written; report this output")
		return
	}
	if ownable {
		m.l.r.recordWritten(rel)
	}
	m.l.o.step("migrate", "%s (%s)", what, rel)
}

func (m *migration) read(rel string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(m.l.r.main, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	return string(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})), true
}

// instructionText is every loaded instruction file's text, joined.
func (m *migration) instructionFiles() []string {
	if m.l.p.Instructions != nil {
		return m.l.p.Instructions()
	}
	if m.l.p.Client == "codex" {
		return []string{"AGENTS.md"}
	}
	return []string{"CLAUDE.md"}
}

func (m *migration) instructionText() string {
	var b strings.Builder
	for _, f := range m.instructionFiles() {
		if t, ok := m.read(f); ok {
			b.WriteString(t + "\n")
		}
	}
	return b.String()
}

// runbookPath is the manifest's landing runbook (a runbooks entry named landing.md).
func runbookPath(man map[string]any) string {
	rb, _ := man["runbooks"].([]any)
	for _, v := range rb {
		s, _ := v.(string)
		s = strings.ReplaceAll(s, `\`, "/")
		if strings.EqualFold(path.Base(s), "landing.md") {
			return s
		}
	}
	return ""
}

// manifest adds the landing object, inferred from the old runbook and the Operating model.
func (m *migration) manifest() (int, bool) {
	o, p := m.l.o, m.l.p
	data, err := os.ReadFile(filepath.Join(m.l.r.main, filepath.FromSlash(p.ManifestRel)))
	if err != nil {
		return o.stop("CONFIG_MISSING", "migrate", p.ManifestRel+" is missing", actRepair, "run a project-bootstrap targeted repair; migrate needs the manifest"), true
	}
	root, err := parseOrdered(data)
	if err != nil || !root.obj {
		return o.stop("CONFIG_INVALID", "migrate", p.ManifestRel+" is not a JSON object", actRepair, "fix the manifest, then rerun"), true
	}
	if root.get("landing") != nil {
		m.branch = root.get("landing").get("branch").str()
		o.step("manifest", "%s already has a landing object", p.ManifestRel)
		return 0, false
	}
	man := readManifest(m.l.r.main, p.ManifestRel)
	runbook, _ := m.read(runbookPath(man))
	branch := ""
	if mm := runbookMainFlag.FindStringSubmatch(runbook); mm != nil {
		branch = mm[1]
	} else if mm := runbookLandsOn.FindStringSubmatch(runbook); mm != nil && !strings.HasPrefix(mm[1], "<") {
		branch = mm[1]
	}
	if branch == "" {
		// A project without a runbook may still name its branch in the old hook's --main.
		if settings, ok := m.read(p.SettingsRel); ok && p.SettingsRel != "" {
			if mm := runbookMainFlag.FindStringSubmatch(settings); mm != nil {
				branch = mm[1]
			}
		}
	}
	branch = strings.Trim(branch, "`.,;\"\\")
	if branch == "" {
		if b := strings.TrimPrefix(m.l.r.line("symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"), "origin/"); b != "" && m.l.r.revParse("refs/heads/"+b) != "" {
			branch = b
			o.note("LANDING_BRANCH_FROM_ORIGIN", "nothing in the project names the branch work lands on; landing.branch is origin's default, %s", b)
			o.next(actDecide, "confirm with the user that work lands on "+b+", or change landing.branch")
		}
	}
	if branch == "" {
		m.asks++
		o.ask("LANDING_BRANCH_UNKNOWN", "neither the old runbook nor git names the branch work lands on")
		o.next(actAskUser, "ask the user which branch work lands on, add it as landing.branch in "+p.ManifestRel+", then rerun migrate")
		return 0, false
	}
	squash := strings.Contains(runbook, "merge --squash")
	wt := worktreesNew
	instructions := m.instructionText()
	switch {
	case noWorktreesLine.MatchString(instructions):
		wt = worktreesInPlace
	case p.Client == "claude" && isolationWords.MatchString(instructions):
		pushing := false
		if p.Authorization != nil {
			pushing, _, _ = p.Authorization("Pushing")
		}
		head := strings.TrimPrefix(m.l.r.line("symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"), "origin/")
		if pushing && m.l.r.hasRemote(remote) && head == branch {
			wt = worktreesIsolation
		} else {
			o.note("ISOLATION_DROPPED", "the Operating model spawns writers with isolation: \"worktree\", which is valid only when pushing is authorized and %s is origin's default branch; landing.worktrees is new", branch)
			o.next(actDecide, "writers now get their worktree from worktrees new; update the Writers item")
		}
	}
	land := &jnode{obj: true}
	m.branch = branch
	land.set("branch", scalar(branch))
	land.set("squash", scalar(squash))
	land.set("worktrees", scalar(wt))
	if h, _ := man["harness_command"].(string); shellFor(h) == "sh" {
		land.set("shell", scalar("sh"))
	}
	root.set("landing", land)
	out := root.encode()
	if bytes.Contains(data, []byte("\r\n")) {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n"))
	}
	m.write(p.ManifestRel, out, fmt.Sprintf("added landing: branch %s, squash %v, worktrees %s", branch, squash, wt))
	return 0, false
}

// shellFor picks the harness shell from the command's first word: a POSIX script needs sh.
func shellFor(command string) string {
	f := strings.Fields(command)
	if len(f) == 0 {
		return ""
	}
	first := strings.ToLower(strings.Trim(f[0], `"'`))
	if first == "sh" || first == "bash" || strings.HasSuffix(first, ".sh") {
		return "sh"
	}
	return ""
}

var (
	legacyItemOnce sync.Once
	legacyItemRes  []*regexp.Regexp
)

var (
	bothClients = regexp.MustCompile(`\(Claude Code: ([^()]*(?:\([^()]*\)[^()]*)*?); Codex: ([^()]*(?:\([^()]*\)[^()]*)*?)\)`)
	oneClient   = regexp.MustCompile(`\s*\((?:Claude Code|Codex):[^()]*(?:\([^()]*\)[^()]*)*\)`)
)

// clientVariants adds, for each item, the renderings bootstrap writes for one client: the
// template says "Where a line gives Claude Code and Codex variants, keep only the current
// client's", so "(Claude Code: X; Codex: Y)" becomes "(Claude Code: X)" or "(Codex: Y)", and
// a one-client parenthetical such as "(Claude Code: or spawn it with ...)" may be dropped.
func clientVariants(items []string) []string {
	out := append([]string{}, items...)
	for _, it := range items {
		if bothClients.MatchString(it) {
			out = append(out, bothClients.ReplaceAllString(it, "(Claude Code: $1)"), bothClients.ReplaceAllString(it, "(Codex: $2)"))
		}
		if oneClient.MatchString(it) {
			out = append(out, collapse(oneClient.ReplaceAllString(it, "")))
		}
	}
	// A no-commit project's Specialists item drops the sentence handing Learned: lines on.
	for _, it := range append([]string{}, out...) {
		if learnedSentence.MatchString(it) {
			out = append(out, collapse(dropLearnedSentence(it)))
		}
	}
	return out
}

// fillInRun is a run of fill-ins joined only by punctuation, such as the list fill-in
// "<name> (<area>); <name> (<area>)": the project replaces the whole run.
var fillInRun = regexp.MustCompile(`<[^<>\n]+>(?:[^A-Za-z0-9<>\n]*<[^<>\n]+>)*[)\]]?`)

// templatePattern matches a template line with each fill-in (or run of them) standing for
// any text.
func templatePattern(line string) *regexp.Regexp {
	parts := fillInRun.Split(line, -1)
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	return regexp.MustCompile(`^` + strings.Join(parts, `.+`) + `$`)
}

func compileAll(lines []string) []*regexp.Regexp {
	var out []*regexp.Regexp
	for _, l := range lines {
		out = append(out, templatePattern(l))
	}
	return out
}

func matchesAny(s string, res []*regexp.Regexp) bool {
	for _, re := range res {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

var wordRe = regexp.MustCompile(`[A-Za-z][A-Za-z0-9_-]*`)

// words are the lowercased words of s longer than one letter.
func words(s string) []string {
	var out []string
	for _, w := range wordRe.FindAllString(strings.ToLower(s), -1) {
		if w = strings.Trim(w, "-_"); len(w) > 1 {
			out = append(out, w)
		}
	}
	return out
}

func addWords(vocab map[string]bool, s string) {
	for _, w := range words(s) {
		vocab[w] = true
	}
}

func (p Project) scaffoldPathsOrNil() []string {
	if p.ScaffoldPaths == nil {
		return nil
	}
	set, _ := p.ScaffoldPaths()
	return set
}

// runbook rewrites a landing runbook that still carries the prose steps.
func (m *migration) runbook() {
	o, p := m.l.o, m.l.p
	man := readManifest(m.l.r.main, p.ManifestRel)
	rel := runbookPath(man)
	if rel == "" {
		m.newRunbook(man)
		return
	}
	text, ok := m.read(rel)
	if !ok {
		return
	}
	if !legacyFastForward.MatchString(text) && !legacyRemoval.MatchString(text) {
		o.step("runbook", "%s already uses the landing commands", rel)
		return
	}
	if strings.TrimSpace(p.LandingTemplate) == "" || legacyFastForward.MatchString(p.LandingTemplate) || legacyRemoval.MatchString(p.LandingTemplate) {
		// No template, or still the prose one: rewriting would change nothing that matters.
		m.asks++
		o.ask("RUNBOOK_TEMPLATE_MISSING", "%s still holds the prose landing steps, and this binary carries no new template", rel)
		o.next(actRepair, "update the project-bootstrap skill, then rerun migrate")
		return
	}
	// A line is the project's own when it holds a word no template version and no fill-in
	// value (branch, harness, launcher, paths) has. Words, not whole lines, so a template
	// rendering re-wrapped after its fill-ins were filled still reads as the template.
	vocab := map[string]bool{}
	for _, l := range legacyLandingLines {
		addWords(vocab, l)
	}
	addWords(vocab, p.LandingTemplate)
	addWords(vocab, p.Launcher+" "+p.ManifestRel)
	for _, k := range []string{"harness_command", "knowledge_dir", "status_file"} {
		if s, ok := man[k].(string); ok {
			addWords(vocab, s)
		}
	}
	if land, _ := man["landing"].(map[string]any); land != nil {
		if s, ok := land["branch"].(string); ok {
			addWords(vocab, s)
		}
	}
	addWords(vocab, defaultBranch(m.l.r)+" "+strings.Join(m.l.p.scaffoldPathsOrNil(), " "))
	var custom []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		c := collapse(line)
		if c == "" || strings.Trim(c, "`~") == "" {
			continue
		}
		for _, w := range words(c) {
			if !vocab[w] {
				custom = append(custom, c)
				break
			}
		}
	}
	next := m.renderRunbook()
	if strings.Contains(text, "\r\n") {
		next = strings.ReplaceAll(next, "\n", "\r\n")
	}
	m.write(rel, []byte(next), "rewrote the landing runbook from the template")
	if len(custom) > 0 {
		m.asks++
		o.indented(custom)
		o.ask("RUNBOOK_CUSTOMIZED", "%d line(s) of the old %s are the project's own, not the template's (listed above)", len(custom), rel)
		o.next(actDecide, "carry each project-specific step into the new runbook or drop it")
	}
}

// defaultRunbook is where bootstrap puts the landing runbook.
const defaultRunbook = "docs/runbooks/landing.md"

// newRunbook writes the landing runbook for a project that commits but lists none, and adds
// it to the manifest's runbooks, which is what the audit's LANDING_RUNBOOK_MISSING asks for.
// A file already at the default path is kept (rewritten only when it holds the prose steps).
func (m *migration) newRunbook(man map[string]any) {
	o, p := m.l.o, m.l.p
	committing := false
	if p.Authorization != nil {
		committing, _, _ = p.Authorization("Committing")
	}
	if !committing {
		return
	}
	tpl := p.LandingTemplate
	if strings.TrimSpace(tpl) == "" || legacyFastForward.MatchString(tpl) || legacyRemoval.MatchString(tpl) {
		m.asks++
		o.ask("RUNBOOK_TEMPLATE_MISSING", "the manifest lists no landing runbook, and this binary carries no new template")
		o.next(actRepair, "update the project-bootstrap skill, then rerun migrate")
		return
	}
	existing, exists := m.read(defaultRunbook)
	if !exists || legacyFastForward.MatchString(existing) || legacyRemoval.MatchString(existing) {
		next := m.renderRunbook()
		if !m.dry {
			os.MkdirAll(filepath.Join(m.l.r.main, filepath.FromSlash(path.Dir(defaultRunbook))), 0o755)
		}
		m.write(defaultRunbook, []byte(next), "wrote the landing runbook from the template")
	}
	data, err := os.ReadFile(filepath.Join(m.l.r.main, filepath.FromSlash(p.ManifestRel)))
	if err != nil {
		return
	}
	root, err := parseOrdered(data)
	if err != nil || !root.obj {
		return
	}
	list := root.get("runbooks")
	if list == nil || !list.arr {
		list = &jnode{arr: true}
		root.set("runbooks", list)
	}
	list.vals = append(list.vals, scalar(defaultRunbook))
	out := root.encode()
	if bytes.Contains(data, []byte("\r\n")) {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n"))
	}
	m.write(p.ManifestRel, out, "listed "+defaultRunbook+" in runbooks")
}

// opItem is one top-level bullet of an Operating model, with its line span.
type opItem struct {
	start, end int // lines [start, end)
	text       string
}

func itemKey(text string) string {
	f := strings.Fields(strings.ToLower(strings.NewReplacer("*", "", "_", "", "`", "").Replace(strings.TrimPrefix(strings.TrimSpace(text), "- "))))
	if len(f) > 3 {
		f = f[:3]
	}
	return strings.Join(f, " ")
}

// operatingItems lists the bullets of the section starting at heading line h.
func operatingItems(lines []string, h int) []opItem {
	var items []opItem
	cur := -1
	for i := h + 1; i < len(lines); i++ {
		l := lines[i]
		if strings.HasPrefix(strings.TrimLeft(l, " "), "#") && len(l)-len(strings.TrimLeft(l, " ")) <= 3 {
			break
		}
		switch {
		case strings.HasPrefix(l, "- ") || strings.HasPrefix(l, "* "):
			items = append(items, opItem{start: i, end: i + 1, text: l})
			cur = len(items) - 1
		case cur >= 0 && (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) && strings.TrimSpace(l) != "":
			items[cur].end = i + 1
			items[cur].text += " " + l
		default:
			cur = -1
		}
	}
	return items
}

// operatingModel replaces Operating model items that still equal an old template item.
func (m *migration) operatingModel() {
	o, p := m.l.o, m.l.p
	if strings.TrimSpace(p.OperatingTemplate) == "" {
		return
	}
	tlines := strings.Split(strings.ReplaceAll(p.OperatingTemplate, "\r\n", "\n"), "\n")
	current := map[string]opItem{}
	currentText := map[string]bool{}
	unchanged := map[string]bool{}
	th := -1
	for i, l := range tlines {
		if operatingHeading.MatchString(l) {
			th = i
			break
		}
	}
	for _, it := range operatingItems(tlines, th) {
		current[itemKey(it.text)] = it
		currentText[collapse(it.text)] = true
	}
	// The board's Work queue item and the no-commit Writers item are separate template
	// blocks; their items join the set under their own lead words.
	for _, block := range []string{p.BoardQueueTemplate, p.NoCommitTemplate} {
		if strings.TrimSpace(block) == "" {
			continue
		}
		at := len(tlines)
		tlines = append(append(tlines, ""), strings.Split(strings.TrimRight(strings.ReplaceAll(block, "\r\n", "\n"), "\n"), "\n")...)
		for _, it := range operatingItems(tlines, at) {
			current[itemKey(it.text)] = it
			currentText[collapse(it.text)] = true
		}
	}
	legacyItemOnce.Do(func() { legacyItemRes = compileAll(clientVariants(legacyOperatingItems)) })
	var currentRes []*regexp.Regexp
	for k, it := range current {
		if matchesAny(collapse(it.text), legacyItemRes) {
			// This item is the same in an old template: migrate has nothing to change in it.
			unchanged[k] = true
		}
		currentRes = append(currentRes, compileAll(clientVariants([]string{collapse(it.text)}))...)
	}
	for _, rel := range m.instructionFiles() {
		text, ok := m.read(rel)
		if !ok {
			continue
		}
		crlf := strings.Contains(text, "\r\n")
		lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		h := -1
		for i, l := range lines {
			if operatingHeading.MatchString(l) {
				h = i
				break
			}
		}
		if h < 0 {
			continue
		}
		items := operatingItems(lines, h)
		changed := false
		// Replace from the bottom so earlier spans stay valid.
		for k := len(items) - 1; k >= 0; k-- {
			it := items[k]
			c := collapse(it.text)
			if currentText[c] || matchesAny(c, currentRes) || unchanged[itemKey(it.text)] || strings.Contains(c, "Committing:") || strings.Contains(c, "Pushing:") {
				continue
			}
			repl, has := current[itemKey(it.text)]
			if !has {
				// No current template item to offer: the project's own item, or one from another
				// template block (the board Work queue line); left as it is.
				continue
			}
			if !matchesAny(c, legacyItemRes) {
				m.asks++
				o.ask("OPERATING_MODEL_CUSTOMIZED", "%s:%d: an Operating model item that matches no template version: %s", rel, it.start+1, summary(c, 80))
				o.next(actDecide, "compare it with operating-templates.md's current Operating model and adapt it by hand")
				continue
			}
			filled, unanswered := m.fillItem(tlines[repl.start:repl.end], c)
			onlyHook := true
			for _, u := range unanswered {
				onlyHook = onlyHook && u == hookFill
			}
			if !onlyHook {
				// A project value migrate cannot carry over (a specialist list): rewriting would
				// put placeholders over real names, so the item is left for the orchestrator.
				m.asks++
				o.ask("OPERATING_MODEL_FILL", "%s:%d: the template changed this item, and its fill-ins %s have no value migrate can carry over: %s", rel, it.start+1, strings.Join(unanswered, " "), summary(c, 80))
				o.next(actDecide, "replace the item with operating-templates.md's current one by hand, filling it in")
				continue
			}
			if len(unanswered) > 0 {
				m.asks++
				o.ask("OPERATING_MODEL_FILL", "%s:%d: the item was replaced by the template's, and its session-start hook answer is a fill-in: %s", rel, it.start+1, summary(collapse(strings.Join(filled, " ")), 80))
				o.next(actDecide, "answer the hook fill-in: installed and observed, or not installed: instruction-only")
			}
			if !m.committing() {
				filled = strings.Split(dropLearnedSentence(strings.Join(filled, "\n")), "\n")
			}
			lines = append(append(append([]string{}, lines[:it.start]...), filled...), lines[it.end:]...)
			changed = true
		}
		if changed {
			out := strings.Join(lines, "\n")
			if crlf {
				out = strings.ReplaceAll(out, "\n", "\r\n")
			}
			m.write(rel, []byte(out), "replaced Operating model items that still matched an old template")
		}
	}
}

// fillItem fills a template item's fill-ins for this project. <audit> is the launcher and
// <main branch> the landing branch; a fill-in inside a code span (such as `<task>`) is a
// command placeholder and stays. Any other fill-in takes the old item's value after the
// same label ("Session-start hook: installed and observed."). ok is false when one cannot
// be answered.
func (m *migration) fillItem(lines []string, old string) (out []string, unanswered []string) {
	out = make([]string, len(lines))
	for i, line := range lines {
		line = strings.ReplaceAll(line, "<audit>", m.l.p.Launcher)
		if m.branch != "" {
			line = strings.ReplaceAll(line, "<main branch>", m.branch)
		}
		var b strings.Builder
		last := 0
		for _, loc := range fillIn.FindAllStringIndex(line, -1) {
			if strings.Count(line[:loc[0]], "`")%2 == 1 {
				continue // inside a code span
			}
			label := strings.TrimSpace(line[strings.LastIndexAny(line[:loc[0]], ".;(")+1 : loc[0]])
			value := ""
			if j := strings.Index(old, label); label != "" && j >= 0 {
				value = old[j+len(label):]
				if k := strings.IndexAny(value, ".;"); k >= 0 {
					value = value[:k]
				}
				value = strings.TrimSpace(value)
			}
			if value == "" || fillIn.MatchString(value) {
				// Unanswerable: the fill-in stays for the orchestrator, and is reported.
				value = line[loc[0]:loc[1]]
				unanswered = append(unanswered, value)
			}
			b.WriteString(line[last:loc[0]])
			b.WriteString(value)
			last = loc[1]
		}
		b.WriteString(line[last:])
		out[i] = b.String()
	}
	return out, unanswered
}

// committing reports the project's Committing answer.
func (m *migration) committing() bool {
	if m.l.p.Authorization == nil {
		return false
	}
	auth, _, _ := m.l.p.Authorization("Committing")
	return auth
}

// hook replaces the session-start worktrees entry with the sweep and drops the knowledge one.
func (m *migration) hook() {
	o, p := m.l.o, m.l.p
	rel := p.SettingsRel
	if rel == "" {
		return
	}
	data, err := os.ReadFile(filepath.Join(m.l.r.main, filepath.FromSlash(rel)))
	if err != nil {
		return
	}
	root, err := parseOrdered(data)
	if err != nil || !root.obj {
		m.asks++
		o.ask("SETTINGS_INVALID", "%s is not a JSON object, so its hook was not migrated", rel)
		o.next(actAskUser, "fix the file, then rerun migrate")
		return
	}
	groups := root.get("hooks").get("SessionStart")
	if groups == nil || !groups.arr {
		return
	}
	changed := false
	for _, g := range groups.vals {
		list := g.get("hooks")
		if list == nil || !list.arr {
			continue
		}
		var kept []*jnode
		for _, h := range list.vals {
			cmd := h.get("command").str()
			switch {
			case knowledgeHook.MatchString(cmd):
				changed = true
				continue
			case oldHookCommand.MatchString(cmd):
				next := oldHookCommand.ReplaceAllString(cmd, "${1} "+sweepHookArgs)
				if p.HookCommand != "" {
					next = p.HookCommand
				}
				h.set("command", scalar(next))
				changed = true
			}
			kept = append(kept, h)
		}
		list.vals = kept
	}
	if !changed {
		return
	}
	out := root.encode()
	if bytes.Contains(data, []byte("\r\n")) {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n"))
	}
	m.write(rel, out, "the session-start hook now runs sweep")
	o.note("HOOK_CHANGED", "the session-start hook entry changed; a client that records hook hashes asks the user to trust it again")
	o.next(actTellUser, "observe the hook fire in a fresh session (its SWEEP: line in context) before calling it automatic")
}

// auditAttributes keeps the audit folder's launchers in their line endings in any checkout.
const auditAttributes = ".gitattributes"

// refreshAudit brings the project's committed audit copy up to the skill's: every launcher
// and every binary already in the project's audit folder whose bytes differ is replaced with
// the bundle's, each bundle binary first checked against its SHA256SUMS. The launcher prefers
// a committed bin/, so an old one would otherwise fail every new subcommand the hook and the
// runbook now call. No platform the project left out is added, but the folder's .gitattributes
// is, so the POSIX launcher checks out with LF line endings, and so is the file naming the
// client. A Codex project's codex-audit-* binaries keep that name, which its CI may call, and
// get the bytes of the scaffold-audit-* binary that replaced them.
func (m *migration) refreshAudit() {
	o, p := m.l.o, m.l.p
	p.AuditDir = auditDirOf(p)
	dst := filepath.Join(m.l.r.main, filepath.FromSlash(p.AuditDir))
	if _, err := os.Stat(dst); err != nil {
		return
	}
	if p.BundleDir == "" {
		m.oldBinaryNote()
		return
	}
	if sameDir(p.BundleDir, dst) {
		o.note("AUDIT_NOT_REFRESHED", "this ran from the project's own audit copy, which cannot refresh itself; for a newer one run migrate from the installed project-bootstrap skill's audit/scaffold-audit with --root and this project")
		return
	}
	sums := map[string]string{}
	if data, err := os.ReadFile(filepath.Join(p.BundleDir, "bin", "SHA256SUMS")); err == nil {
		for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
			if f := strings.Fields(line); len(f) == 2 {
				sums[f[1]] = strings.ToLower(f[0])
			}
		}
	}
	var refreshed []string
	for _, sub := range []string{"", "bin"} {
		entries, err := os.ReadDir(filepath.Join(p.BundleDir, sub))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), legacyCodexBinary) {
				continue
			}
			src := filepath.Join(p.BundleDir, sub, e.Name())
			names := []string{e.Name()}
			if platform, ok := strings.CutPrefix(e.Name(), currentBinary); ok && sub == "bin" {
				names = append(names, legacyCodexBinary+platform)
			}
			for _, name := range names {
				target := filepath.Join(dst, sub, name)
				old, err := os.ReadFile(target)
				if err != nil && !(sub == "" && (name == auditAttributes || name == auditclient.Marker)) {
					continue // the project does not carry this file
				}
				data, err := os.ReadFile(src)
				data = bundleBytes(e.Name(), p.Client, data)
				if sub == "bin" && name == "SHA256SUMS" {
					data = projectSums(data, filepath.Join(dst, sub))
				}
				if err != nil || bytes.Equal(old, data) {
					continue
				}
				rel := path.Join(p.AuditDir, filepath.ToSlash(filepath.Join(sub, name)))
				if m.l.r.unchangedWrite(rel, data) {
					continue // only line endings differ from the committed copy
				}
				if want, listed := sums[e.Name()]; sub == "bin" && listed {
					if got := sha256.Sum256(data); fmt.Sprintf("%x", got) != want {
						m.asks++
						o.ask("BUNDLE_CORRUPT", "%s does not match the skill's SHA256SUMS, so the audit copy was not refreshed", filepath.ToSlash(src))
						o.next(actRepair, "reinstall the project-bootstrap skill, then rerun migrate")
						return
					}
				}
				refreshed = append(refreshed, rel)
				if m.dry {
					continue
				}
				mode := os.FileMode(0o644)
				if executable(rel, p.AuditDir) {
					mode = 0o755
				}
				if err := os.WriteFile(target, data, mode); err != nil {
					m.asks++
					o.note("WRITE_FAILED", "%s: %v", rel, err)
					o.next(actTellUser, "the audit copy could not be refreshed; report this output")
					return
				}
				if mode == 0o755 {
					setExecutable(target) // WriteFile keeps an existing file's mode
				}
				m.l.r.recordWritten(rel)
			}
		}
	}
	if len(refreshed) == 0 {
		return
	}
	m.changes++
	verb := "migrate"
	if m.dry {
		verb = "would"
	}
	o.step(verb, "refreshed %d audit file(s) in %s from the skill", len(refreshed), p.AuditDir)
}

func sameDir(a, b string) bool {
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}

// projectSums lists the skill's checksums under the names the project's bin/ uses: a platform
// it holds only as codex-audit-* is listed as that, one it holds under both names twice.
func projectSums(sums []byte, bin string) []byte {
	var out strings.Builder
	for _, line := range strings.SplitAfter(string(sums), "\n") {
		hash, platform, ok := strings.Cut(line, "  "+currentBinary)
		if !ok {
			out.WriteString(line)
			continue
		}
		file := strings.TrimSpace(platform)
		_, current := os.Stat(filepath.Join(bin, currentBinary+file))
		_, legacy := os.Stat(filepath.Join(bin, legacyCodexBinary+file))
		if legacy != nil || current == nil {
			out.WriteString(line)
		}
		if legacy == nil {
			out.WriteString(hash + "  " + legacyCodexBinary + platform)
		}
	}
	return []byte(out.String())
}

// oldBinaryNote is the fallback when the bundle is unknown: name a committed binary that
// differs from the running one.
func (m *migration) oldBinaryNote() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	dir := auditDirOf(m.l.p) + "/bin/"
	res := m.l.r.read("ls-files", "-z", "--", dir)
	if !res.ok() {
		return
	}
	own, err := os.ReadFile(exe)
	if err != nil {
		return
	}
	ownSum := sha256.Sum256(own)
	// The committed copy for this platform: <name>-<os>-<arch>[.exe].
	suffix := "-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		suffix += ".exe"
	}
	for _, f := range zList(res.stdout) {
		if !strings.HasSuffix(strings.ToLower(path.Base(f)), suffix) {
			continue
		}
		tracked, err := os.ReadFile(filepath.Join(m.l.r.main, filepath.FromSlash(f)))
		if err == nil && sha256.Sum256(tracked) != ownSum {
			m.l.o.note("BIN_COMMITTED_OLD", "%s differs from the running audit binary, and this binary is not inside the skill, so migrate cannot refresh it", f)
			m.l.o.next(actRepair, "rerun migrate through the installed skill's launcher, or copy the skill's audit/bin into "+dir)
		}
	}
}

// renderRunbook is the landing runbook for this project, from the template.
func (m *migration) renderRunbook() string {
	inPlace := false
	if land, _ := readManifest(m.l.r.main, m.l.p.ManifestRel)["landing"].(map[string]any); land != nil && land["worktrees"] == worktreesInPlace {
		inPlace = true
	}
	return renderLanding(m.l.p, inPlace, sharedProject(m.l.p, m.l.r.main))
}

// auditDirOf is the project's audit folder: the adapter's, else the client's usual one.
func auditDirOf(p Project) string {
	switch {
	case p.AuditDir != "":
		return p.AuditDir
	case p.Client == "codex":
		return ".codex/scaffold-audit"
	}
	return ".claude/scaffold-audit"
}

// legacyAuditFiles are audit scripts the project shipped before the binaries, at any depth (a
// subproject such as dashboard/ may carry its own).
var legacyAuditFiles = []string{":(glob)**/.claude/scaffold-audit.py", ":(glob)**/.codex/scaffold-audit.py"}

// legacyFiles notes tracked scripts the binaries replaced; deleting a tracked file is the
// user's call. Only tracked files: an untracked copy is no one's to report.
func (m *migration) legacyFiles() {
	res := m.l.r.read(append([]string{"ls-files", "-z", "--"}, legacyAuditFiles...)...)
	if !res.ok() {
		return
	}
	for _, f := range zList(res.stdout) {
		m.l.o.note("LEGACY_FILE", "%s is the audit script the binaries replaced; nothing runs it now", f)
		m.l.o.next(actTellUser, "the user may delete "+f+" (git rm) once nothing outside the project calls it")
	}
}
