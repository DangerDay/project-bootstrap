package scaffoldaudit

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/audittext"
)

// Claude Code expands `@path` imports in CLAUDE.md (code.claude.com/docs/en/memory, Import
// additional files): a path resolves from the importing file, imports recurse at most four
// hops, and code spans and fenced code blocks are not parsed. The audit reads what the client
// loads from the repository, so it follows the same imports, with these limits of its own:
// only targets inside the project root are followed (a home or outside import is personal,
// not part of the scaffold), a missing or unreadable target is skipped as the client skips
// it, each file is read once, and HTML comments are not parsed either.
const maxImportHops = 4

var importToken = regexp.MustCompile(`(?:^|\s)@((?:\\ |\S)+)`)

// instructionDoc is one loaded instruction file: its project-relative path, its raw text, and
// its visible lines (comments and fenced examples blanked, line numbers kept).
type instructionDoc struct {
	path  string
	text  string
	lines []string
}

// instructionDocs is the instruction file followed by every in-project file it imports, in the
// order they are reached. Without followImports it is the instruction file alone, as Codex
// loads AGENTS.md. ok is false when the instruction file itself is unreadable.
func (a *audit) instructionDocs() ([]instructionDoc, string, bool) {
	entry := a.instructionsFile
	if entry == "" {
		entry = claudePath
	}
	var docs []instructionDoc
	// Each file is loaded once, but its imports are followed again when a shorter chain
	// reaches it, so the hop limit counts the shortest chain, whichever is reached first.
	hopsTo := map[string]int{}
	visibleOf := map[string]string{}
	var load func(rel string, hops int) bool
	load = func(rel string, hops int) bool {
		key := a.importKey(rel)
		if seenAt, seen := hopsTo[key]; seen && seenAt <= hops {
			return true
		}
		if _, loaded := visibleOf[key]; !loaded {
			text, ok := a.read(rel)
			if !ok {
				return false
			}
			visibleOf[key] = audittext.VisibleMarkdown(text)
			docs = append(docs, instructionDoc{rel, text, splitLines(visibleOf[key])})
		}
		hopsTo[key] = hops
		visible := visibleOf[key]
		if !a.followImports || hops >= maxImportHops {
			return true
		}
		for _, target := range importTargets(visible) {
			if next, inside := a.resolveImport(rel, target); inside {
				if info, err := os.Stat(a.abs(next)); err == nil && !info.IsDir() {
					load(next, hops+1)
				}
			}
		}
		return true
	}
	if !load(entry, 0) {
		return nil, entry, false
	}
	return docs, entry, true
}

// importTargets lists the `@path` tokens outside inline code. Comments and fences are already
// blanked. A backslash escapes a space; a quoted path is not an import.
func importTargets(visible string) []string {
	var out []string
	for _, line := range splitLines(visible) {
		for _, m := range importToken.FindAllStringSubmatch(stripCodeSpans(line), -1) {
			target := strings.ReplaceAll(m[1], `\ `, " ")
			if strings.HasPrefix(target, `"`) || strings.HasPrefix(target, "'") {
				continue
			}
			out = append(out, target)
		}
	}
	return out
}

// stripCodeSpans blanks inline code: a run of backticks up to the next run of the same length.
func stripCodeSpans(line string) string {
	b := []byte(line)
	for i := 0; i < len(b); {
		if b[i] != '`' {
			i++
			continue
		}
		n := 0
		for i+n < len(b) && b[i+n] == '`' {
			n++
		}
		closeAt := -1
		for j := i + n; j < len(b); {
			if b[j] != '`' {
				j++
				continue
			}
			m := 0
			for j+m < len(b) && b[j+m] == '`' {
				m++
			}
			if m == n {
				closeAt = j
				break
			}
			j += m
		}
		if closeAt < 0 {
			i += n
			continue
		}
		for k := i; k < closeAt+n; k++ {
			b[k] = ' '
		}
		i = closeAt + n
	}
	return string(b)
}

// resolveImport turns an import target into a project-relative path, resolved from the
// importing file. Home (`~`) imports, absolute paths outside the root, paths that climb out
// of it, and in-project links whose real target lies outside are not followed.
func (a *audit) resolveImport(from, target string) (string, bool) {
	if strings.HasPrefix(target, "~") {
		return "", false
	}
	target = filepath.ToSlash(target)
	var rel string
	if filepath.IsAbs(filepath.FromSlash(target)) || (len(target) > 1 && target[1] == ':') {
		r, err := filepath.Rel(a.root, filepath.FromSlash(target))
		if err != nil {
			return "", false
		}
		rel = filepath.ToSlash(r)
	} else {
		rel = path.Join(path.Dir(from), target)
	}
	if !insideRoot(rel) {
		return "", false
	}
	if real, err := filepath.EvalSymlinks(a.abs(rel)); err == nil {
		root, err := filepath.EvalSymlinks(a.root)
		if err != nil {
			return "", false
		}
		r, err := filepath.Rel(root, real)
		if err != nil || !insideRoot(filepath.ToSlash(r)) {
			return "", false
		}
	}
	return rel, true
}

// importKey identifies a file once however it is reached, so an import cycle ends.
func (a *audit) importKey(rel string) string {
	if a.contents != nil {
		return rel
	}
	if real, err := filepath.EvalSymlinks(a.abs(rel)); err == nil {
		return real
	}
	return filepath.Clean(a.abs(rel))
}

// instructionSection is one loaded file's copy of a level-2 section.
type instructionSection struct {
	instructionDoc
	heads []heading
	k     int
}

// instructionSections finds the first level-2 heading matching pattern in each loaded file.
// Every copy is checked, so a stale duplicate cannot hide behind a good one.
func (a *audit) instructionSections(pattern *regexp.Regexp) ([]instructionSection, string, bool) {
	docs, entry, ok := a.instructionDocs()
	if !ok {
		return nil, entry, false
	}
	var out []instructionSection
	for _, d := range docs {
		heads := headings(d.lines)
		if k := findHeading(heads, 2, pattern); k >= 0 {
			out = append(out, instructionSection{d, heads, k})
		}
	}
	return out, entry, true
}
