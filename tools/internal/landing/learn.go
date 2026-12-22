package landing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/knowledge"
)

// learnedSections maps a --learned section name to the knowledge file heading it appends to.
var learnedSections = map[string]string{
	"map": "Map", "invariants": "Invariants", "landmines": "Landmines", "verify": "Verify", "open": "Open",
}

type learnedEntry struct {
	name, section, text string
}

// parseLearned reads "<name>[/<section>]: <text>"; the section defaults to landmines.
func parseLearned(s string) (learnedEntry, error) {
	head, text, ok := strings.Cut(s, ":")
	text = strings.TrimSpace(text)
	if !ok || text == "" {
		return learnedEntry{}, fmt.Errorf("--learned %q: write it as <name>[/<section>]: <text>", s)
	}
	name, section, hasSection := strings.Cut(strings.TrimSpace(head), "/")
	if !hasSection {
		section = "landmines"
	}
	section = strings.ToLower(strings.TrimSpace(section))
	if _, known := learnedSections[section]; !known {
		return learnedEntry{}, fmt.Errorf("--learned %q: section must be map, invariants, landmines, verify, or open", s)
	}
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, ` /\`) {
		return learnedEntry{}, fmt.Errorf("--learned %q: %q cannot name a knowledge file", s, name)
	}
	return learnedEntry{name, section, strings.Join(strings.Fields(text), " ")}, nil
}

// recordLearned is L9a: each knowledge file gets its new lines in one commit by path. A
// file a human is editing, an unknown name, or a file that would pass the size limit is
// skipped with a NOTE; nothing else is touched.
func (l *lander) recordLearned() {
	l.learnAll(l.opt.learned, true)
}

// learnAll records entries file by file, committing each file by path when commit is set.
// It returns how many lines were added and how many were not.
func (l *lander) learnAll(raw []string, commit bool) (added, skipped int) {
	var order []string
	byName := map[string][]learnedEntry{}
	for _, s := range raw {
		e, err := parseLearned(s)
		if err != nil {
			continue // the argument parser already refused it
		}
		if _, seen := byName[e.name]; !seen {
			order = append(order, e.name)
		}
		byName[e.name] = append(byName[e.name], e)
	}
	for _, name := range order {
		a, s := l.learnFile(name, byName[name], commit)
		added += a
		skipped += s
	}
	return added, skipped
}

// learnFile adds entries to one knowledge file. Without commit (the no-commit Operating
// model) it writes in place, where an uncommitted file is expected; with commit, a file
// someone is editing is skipped and the change is committed by path.
func (l *lander) learnFile(name string, entries []learnedEntry, commit bool) (added, skipped int) {
	skip := func() (int, int) { return 0, len(entries) }
	if l.cfg.knowledgeDir == "" {
		l.o.note("KNOWLEDGE_UNKNOWN", "%s: the manifest declares no knowledge_dir", name)
		l.o.next(actDecide, "route the line to the right specialist or to STATUS")
		return skip()
	}
	rel := path.Join(l.cfg.knowledgeDir, name+".md")
	abs := filepath.Join(l.r.main, filepath.FromSlash(rel))
	original, err := os.ReadFile(abs)
	if err != nil {
		l.o.note("KNOWLEDGE_UNKNOWN", "%s: no knowledge file %s", name, rel)
		l.o.next(actDecide, "route the line to the right specialist or to STATUS")
		return skip()
	}
	if !commit {
		// Nothing to check: in the no-commit model the file may already hold uncommitted lines.
	} else if dirty, err := l.r.status(l.r.main, true, rel); err != nil || len(dirty) > 0 {
		l.o.note("LEARNED_SKIPPED", "%s has uncommitted changes in the main checkout; %d line(s) not added", rel, len(entries))
		l.o.next(actDecide, "a human is editing the file; keep the lines for a later landing or tell the user")
		return skip()
	}
	text := string(original)
	present := 0
	for _, e := range entries {
		next, ok := appendLearned(text, learnedSections[e.section], e.text)
		if !ok {
			l.o.step("learned", "%s already has: %s", rel, e.text)
			present++
			continue
		}
		text = next
		added++
	}
	if added == 0 {
		return 0, present
	}
	lines := strings.Count(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if !strings.HasSuffix(text, "\n") {
		lines++
	}
	if lines > knowledge.MaxLines || len(text) > knowledge.MaxBytes {
		l.o.note("KNOWLEDGE_FULL", "%s would reach %d lines, %d bytes (limit %d lines, %d bytes); %d line(s) not added", rel, lines, len(text), knowledge.MaxLines, knowledge.MaxBytes, added)
		l.o.next(actDecide, "have a cheap agent condense the file, then pass the lines again")
		return 0, added + present
	}
	if err := os.WriteFile(abs, []byte(text), 0o644); err != nil {
		l.o.note("LEARNED_SKIPPED", "%s: %v", rel, err)
		l.o.next(actDecide, "keep the lines for a later landing or tell the user")
		return 0, added + present
	}
	if !commit {
		l.r.recordWritten(rel)
		l.o.step("learned", "%d line(s) added to %s", added, rel)
		return added, present
	}
	subject := name + " knowledge: " + summary(entries[0].text, 60)
	if state, detail := l.commitPaths(subject, trailer(kindKnowledge, name), rel); state != queueCommitted {
		// The edit was this command's own; put the file back as it was.
		os.WriteFile(abs, original, 0o644)
		l.o.note("LEARNED_SKIPPED", "%s: %s", rel, detail)
		l.o.next(actDecide, "keep the lines for a later landing or tell the user")
		return 0, added + present
	}
	return added, present
}

// runLearn is `knowledge learn "<name>[/<section>]: <text>"... [--file PATH] [--commit]`:
// land's L9a on its own. Without --commit it writes the files in place, for the no-commit
// Operating model; with it, each file is committed by path under the lock.
func runLearn(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	var raw []string
	commit := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--commit":
			commit = true
		case a == "--file" || strings.HasPrefix(a, "--file="):
			v := strings.TrimPrefix(a, "--file=")
			if a == "--file" {
				if i+1 >= len(args) {
					return usage(o, "--file needs a path")
				}
				i++
				v = args[i]
			}
			lines, err := readLearnedFile(v)
			if err != nil {
				return usage(o, "--file: "+err.Error())
			}
			raw = append(raw, lines...)
		case strings.HasPrefix(a, "-"):
			return usage(o, "unknown option "+a)
		default:
			raw = append(raw, a)
		}
	}
	if len(raw) == 0 {
		return usage(o, "knowledge learn needs at least one entry")
	}
	for _, e := range raw {
		if _, err := parseLearned(e); err != nil {
			return usage(o, err.Error())
		}
	}
	const subject = "knowledge"
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return o.stop("CONFIG_INVALID", subject, err.Error(), actRepair, "run it from the project, or fix --root")
	}
	cfg, cerr := loadLearnConfig(p, r.main)
	if cerr != nil {
		return o.stop(cerr.code, subject, cerr.detail, actRepair, "fix the manifest or the Operating model's answers with a project-bootstrap targeted repair")
	}
	l := &lander{ctx: ctx, p: p, o: o, r: r, cfg: cfg, opt: landOpts{branch: subject}}
	if commit {
		if !cfg.committing {
			return o.stop("CONFIG_AUTHORIZATION", subject, "Committing: is not authorized, so knowledge learn cannot --commit", actDecide,
				"rerun without --commit; the lines stay uncommitted for the user")
		}
		lock, stale, err := takeLock(r.common, "knowledge learn", cfg.harnessTimeout+lockGrace, time.Now())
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
	added, skipped := l.learnAll(raw, commit)
	o.line(fmt.Sprintf("LEARNED %d added, %d skipped", added, skipped))
	return 0
}

// readLearnedFile reads one entry per line; blank lines and # comments are skipped.
func readLearnedFile(p string) ([]string, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out, nil
}

// loadLearnConfig is loadConfig without the landing object, which knowledge learn does not
// need: only knowledge_dir and the Committing answer matter.
func loadLearnConfig(p Project, root string) (config, *configError) {
	man := p.Manifest
	if man == nil {
		man = readManifest(root, p.ManifestRel)
	}
	if man == nil {
		return config{}, &configError{"CONFIG_MISSING", p.ManifestRel + " is missing or not valid JSON"}
	}
	c := config{harnessTimeout: defaultHarnessTimeout}
	if d, ok := man["knowledge_dir"].(string); ok && strings.TrimSpace(d) != "" {
		c.knowledgeDir = path.Clean(d)
	}
	if p.Authorization != nil {
		c.committing, _, _ = p.Authorization("Committing")
	}
	return c, nil
}

// appendLearned adds "- <entry>" at the end of the section titled title (a level-2 heading,
// any case), creating the section at the end of the file when it has none. It keeps the
// file's line endings. ok is false when the line is already there.
func appendLearned(text, title, entry string) (string, bool) {
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	item := "- " + entry
	for _, ln := range lines {
		if strings.TrimSpace(ln) == item {
			return text, false
		}
	}
	start := -1
	for i, ln := range lines {
		if isH2(ln) && strings.HasPrefix(strings.ToLower(strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(ln), "#"))), strings.ToLower(title)) {
			start = i
			break
		}
	}
	if start < 0 {
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		lines = append(lines, "", "## "+title, "", item, "")
		return strings.Join(lines, eol), true
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if isH2(lines[i]) || isH1(lines[i]) {
			end = i
			break
		}
	}
	at := end
	for at > start+1 && strings.TrimSpace(lines[at-1]) == "" {
		at--
	}
	insert := []string{item}
	if at == start+1 {
		insert = []string{"", item}
	}
	out := append(append(append([]string{}, lines[:at]...), insert...), lines[at:]...)
	if at == end && end < len(lines) && strings.TrimSpace(lines[end]) != "" {
		// Keep one blank line before the next heading.
		out = append(append(append([]string{}, lines[:at]...), append(insert, "")...), lines[at:]...)
	}
	return strings.Join(out, eol), true
}

func isH2(ln string) bool {
	t := strings.TrimLeft(ln, " ")
	return len(ln)-len(t) <= 3 && strings.HasPrefix(t, "## ")
}

func isH1(ln string) bool {
	t := strings.TrimLeft(ln, " ")
	return len(ln)-len(t) <= 3 && strings.HasPrefix(t, "# ")
}

func summary(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-3]) + "..."
}
