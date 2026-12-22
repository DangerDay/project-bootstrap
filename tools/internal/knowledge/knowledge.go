// Package knowledge is what both scaffold audits know about specialists' knowledge files:
// the structure they check (Check, CheckFile) and the freshness report that
// `scaffold-audit knowledge` prints (Run). The specification is the Specialist knowledge
// section of claude/project-bootstrap/references/scaffold-contract.md and its codex/ twin.
package knowledge

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/BurntSushi/toml"
	"github.com/DangerDay/agent-skills/tools/internal/audittext"
	"go.yaml.in/yaml/v3"
)

// Limits on a knowledge file. Every dispatch of its specialist reads it, so its size is a
// cost paid on every task in the area.
const (
	MaxLines         = 150
	MaxBytes         = 12000
	DefaultMaxBehind = 10
	learnedToken     = "Learned:"
)

// Failure codes, shared by both audits.
const (
	CodeMissing  = "KNOWLEDGE_MISSING"
	CodeNotWired = "KNOWLEDGE_NOT_WIRED"
	CodeOwns     = "KNOWLEDGE_OWNS"
	CodeSection  = "KNOWLEDGE_SECTION"
	CodeEmpty    = "KNOWLEDGE_EMPTY"
	CodeTooLong  = "KNOWLEDGE_TOO_LONG"
)

var requiredSections = []string{"Map", "Invariants", "Landmines", "Verify"}

// Failure is one structural failure; each audit renders it in its own format.
type Failure struct {
	Code    string
	Path    string
	Line    int
	Message string
}

// Specialist is one native specialist definition, as its audit already validated it.
type Specialist struct {
	Name string // native name
	Path string // repo-relative definition file
	Text string // the instructions the agent sees, with comments and fenced examples removed
}

// ValidDir reports whether a manifest's knowledge_dir is a nonempty repo-relative path that
// stays inside the project.
func ValidDir(dir string) bool {
	if strings.TrimSpace(dir) == "" || strings.Contains(dir, `\`) || strings.HasPrefix(dir, "/") ||
		strings.HasPrefix(dir, "~") || (len(dir) > 1 && dir[1] == ':') || filepath.IsAbs(dir) {
		return false
	}
	clean := path.Clean(dir)
	return clean != ".." && !strings.HasPrefix(clean, "../")
}

// FileFor is the repo-relative knowledge file of the specialist with this native name.
func FileFor(dir, name string) string { return path.Join(path.Clean(dir), name+".md") }

// nameFits: the native name can be a file name inside the folder.
func nameFits(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}

// Check checks the knowledge folder a manifest declares against the client's specialists.
func Check(root, dir string, specialists []Specialist) []Failure {
	dir = path.Clean(dir)
	if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir))); err != nil || !info.IsDir() {
		return []Failure{{CodeMissing, dir, 0, "the manifest declares knowledge_dir, but the folder does not exist"}}
	}
	files := mdFiles(root, dir)
	var out []Failure
	for _, s := range specialists {
		if !nameFits(s.Name) {
			out = append(out, Failure{CodeMissing, s.Path, 0, "specialist name " + quote(s.Name) + " cannot name a knowledge file"})
			continue
		}
		rel := FileFor(dir, s.Name)
		if !files[s.Name+".md"] {
			out = append(out, Failure{CodeMissing, rel, 0, "specialist " + s.Name + " (" + s.Path +
				") has no knowledge file; write its area's map, invariants, landmines, and check there"})
		} else if text, ok := readText(filepath.Join(root, filepath.FromSlash(rel))); !ok || strings.TrimSpace(text) == "" {
			out = append(out, Failure{CodeMissing, rel, 0, "knowledge file is empty"})
		} else {
			out = append(out, CheckFile(rel, text)...)
		}
		var missing []string
		if !strings.Contains(strings.ReplaceAll(s.Text, `\`, "/"), rel) {
			missing = append(missing, "name its knowledge file ("+rel+")")
		}
		if !strings.Contains(s.Text, learnedToken) {
			missing = append(missing, "ask for a "+learnedToken+" line in its report")
		}
		if len(missing) > 0 {
			out = append(out, Failure{CodeNotWired, s.Path, 0, "the definition must " + strings.Join(missing, " and ") +
				", or the agent never reads its file or adds to it"})
		}
	}
	return out
}

// CheckFile checks one knowledge file's structure.
func CheckFile(rel, text string) []Failure {
	var out []Failure
	d := parse(text)
	if d.lineCount > MaxLines || d.bytes > MaxBytes {
		out = append(out, Failure{CodeTooLong, rel, 0, fmt.Sprintf("%d lines, %d bytes: keep it within %d lines and %d bytes, since every dispatch reads it; cut what the code now says plainly",
			d.lineCount, d.bytes, MaxLines, MaxBytes)})
	}
	switch {
	case d.ownsLine == 0:
		out = append(out, Failure{CodeOwns, rel, 1, "no Owns: line before the first section: list the paths this specialist owns as code spans"})
	case len(d.owns)+len(d.badOwns) == 0:
		out = append(out, Failure{CodeOwns, rel, d.ownsLine, "the Owns: line lists no paths in code spans"})
	}
	for _, bad := range d.badOwns {
		out = append(out, Failure{CodeOwns, rel, d.ownsLine, "owned path " + quote(bad) +
			" must be repo-relative with forward slashes, inside the project"})
	}
	for _, name := range requiredSections {
		if _, ok := d.sections[name]; !ok {
			out = append(out, Failure{CodeSection, rel, 0, "no ## " + name + " section"})
		}
	}
	if s, ok := d.sections["Map"]; ok && !hasContent(d.command[s.start:s.end]) {
		out = append(out, Failure{CodeEmpty, rel, s.start, "## Map is empty: name the area's entry points and key files"})
	}
	if s, ok := d.sections["Verify"]; ok && !hasCommand(d.visible[s.start:s.end], d.command[s.start:s.end]) {
		out = append(out, Failure{CodeEmpty, rel, s.start, "## Verify names no command: give the narrowest check for this area in a code span"})
	}
	return out
}

// -- parsing ----------------------------------------------------------------------

type span struct{ start, end int } // line indexes of a section's body, [start, end)

type document struct {
	lineCount, bytes int
	ownsLine         int      // 1-based; 0 when absent
	owns, badOwns    []string // owned entries, valid and not
	sections         map[string]span
	visible, command []string
}

var (
	headingRe     = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*))?$`)
	closingHashes = regexp.MustCompile(`[ \t]+#+[ \t]*$`)
	ownsRe        = regexp.MustCompile(`(?i)^[ \t]*(?:[-*+][ \t]+)?(?:\*\*|__)?owns(?:\*\*|__)?[ \t]*:(?:\*\*|__)?(.*)$`)
	codeSpanRe    = regexp.MustCompile("`([^`\n]+)`")
	listMarkerRe  = regexp.MustCompile(`^(?:[-*+]|[0-9]{1,9}[.)])[ \t]+`)
	fenceRe       = regexp.MustCompile("^[ \t]*(```|~~~)")
	placeholderRe = regexp.MustCompile(`^<[^>]*>$`)
	lineSuffixRe  = regexp.MustCompile(`:[0-9]+(?:-[0-9]+)?$`)
)

var placeholders = map[string]bool{
	"TODO": true, "TBD": true, "FIXME": true, "XXX": true, "...": true, "…": true,
	"N/A": true, "NA": true, "NONE": true, "NONE YET": true, "NOT APPLICABLE": true,
}

func parse(text string) document {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	d := document{bytes: len(text), sections: map[string]span{}}
	if text != "" {
		d.lineCount = strings.Count(text, "\n")
		if !strings.HasSuffix(text, "\n") {
			d.lineCount++
		}
	}
	d.visible = strings.Split(audittext.VisibleMarkdown(text), "\n")
	d.command = strings.Split(audittext.CommandMarkdown(text), "\n")
	for len(d.command) < len(d.visible) {
		d.command = append(d.command, "")
	}
	type head struct{ idx, level int }
	var heads []head
	firstSection := len(d.visible)
	for i, line := range d.visible {
		m := headingRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		level := len(m[1])
		heads = append(heads, head{i, level})
		if level == 2 && i < firstSection {
			firstSection = i
		}
		if level != 2 {
			continue
		}
		title := strings.Trim(strings.TrimSpace(closingHashes.ReplaceAllString(m[2], "")), "*_ \t")
		for _, name := range requiredSections {
			if _, seen := d.sections[name]; !seen && sectionTitle(title, name) {
				d.sections[name] = span{i + 1, len(d.visible)}
			}
		}
	}
	for name, s := range d.sections {
		for _, h := range heads {
			if h.idx >= s.start && h.level <= 2 {
				s.end = h.idx
				break
			}
		}
		d.sections[name] = s
	}
	for i := 0; i < firstSection; i++ {
		m := ownsRe.FindStringSubmatch(d.visible[i])
		if m == nil {
			continue
		}
		d.ownsLine = i + 1
		text := m[1]
		// A long list wraps: a following line that starts with a code span or is indented
		// continues it; a blank line or another field ends it.
		for j := i + 1; j < firstSection; j++ {
			next := d.visible[j]
			if strings.TrimSpace(next) == "" || !(strings.HasPrefix(next, "`") || strings.HasPrefix(next, " ") || strings.HasPrefix(next, "\t")) {
				break
			}
			text += " " + next
		}
		for _, m := range codeSpanRe.FindAllStringSubmatch(text, -1) {
			entry := strings.TrimSpace(m[1])
			if ownedEntryValid(entry) {
				d.owns = append(d.owns, strings.TrimPrefix(entry, "./"))
			} else {
				d.badOwns = append(d.badOwns, entry)
			}
		}
		break
	}
	return d
}

// sectionTitle: a heading names the section when it starts with the name as a whole word,
// so "Map (as of 4f2a9c1)" counts and "Mapping" does not.
func sectionTitle(title, name string) bool {
	if len(title) < len(name) || !strings.EqualFold(title[:len(name)], name) {
		return false
	}
	if len(title) == len(name) {
		return true
	}
	c := title[len(name)]
	return !(c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z')
}

func ownedEntryValid(p string) bool {
	if p == "" || strings.Contains(p, `\`) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") ||
		(len(p) > 1 && p[1] == ':') {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func plain(line string) string {
	t := strings.TrimSpace(line)
	t = listMarkerRe.ReplaceAllString(t, "")
	return strings.TrimSpace(strings.Trim(t, "*_ \t"))
}

func hasContent(lines []string) bool {
	for _, line := range lines {
		if headingRe.MatchString(line) {
			continue
		}
		t := plain(line)
		if t == "" || placeholderRe.MatchString(t) || placeholders[strings.ToUpper(strings.TrimSuffix(t, "."))] {
			continue
		}
		return true
	}
	return false
}

// hasCommand: a code span in the visible text, or a line of a fenced block (present in the
// command view, blanked in the visible one).
func hasCommand(visible, command []string) bool {
	for i, line := range visible {
		for _, m := range codeSpanRe.FindAllStringSubmatch(line, -1) {
			if strings.TrimSpace(m[1]) != "" {
				return true
			}
		}
		if i < len(command) && strings.TrimSpace(line) == "" && strings.TrimSpace(command[i]) != "" && !fenceRe.MatchString(command[i]) {
			return true
		}
	}
	return false
}

// mapPaths are the repo paths the Map names: code spans holding a `/` and no spaces that
// start with a top-level file or folder of the project, so `origin/main` or `text/plain`
// is not read as a path.
func mapPaths(root string, d document) []string {
	s, ok := d.sections["Map"]
	if !ok {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, line := range d.visible[s.start:s.end] {
		for _, m := range codeSpanRe.FindAllStringSubmatch(line, -1) {
			p := strings.TrimPrefix(strings.TrimSpace(m[1]), "./")
			if i := strings.Index(p, "#"); i >= 0 {
				p = p[:i]
			}
			p = lineSuffixRe.ReplaceAllString(p, "")
			if !strings.Contains(p, "/") || strings.ContainsAny(p, " \t") || strings.Contains(p, "://") ||
				strings.ContainsAny(p[:1], "-$%~<@/") || !ownedEntryValid(p) || seen[p] {
				continue
			}
			// An elided or templated path (`app/schemas/.../<n>.json`, `src/{a,b}.kt`) names
			// a shape, not a file.
			if strings.Contains(p, "...") || strings.ContainsAny(p, "<>{}…") {
				continue
			}
			first := strings.SplitN(p, "/", 2)[0]
			if strings.ContainsAny(first, "*?") {
				continue
			}
			if _, err := os.Lstat(filepath.Join(root, first)); err != nil {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// -- files and names --------------------------------------------------------------------

// mdFiles lists the knowledge folder's `.md` files by exact name, the same on every OS.
func mdFiles(root, dir string) map[string]bool {
	files := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
	if err != nil {
		return files
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".md") && e.Type().IsRegular() {
			files[e.Name()] = true
		}
	}
	return files
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// SpecialistNames are the native names of both clients' project specialists, so a file
// shared by a dual-client project is not reported as orphaned by either. A definition that
// does not parse is skipped here; its own audit reports it.
func SpecialistNames(root string) map[string]bool {
	names := map[string]bool{}
	if entries, err := os.ReadDir(filepath.Join(root, ".claude", "agents")); err == nil {
		for _, e := range entries {
			if !e.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
				continue
			}
			text, _ := readText(filepath.Join(root, ".claude", "agents", e.Name()))
			if name := frontmatterName(text); name != "" {
				names[name] = true
			}
		}
	}
	if entries, err := os.ReadDir(filepath.Join(root, ".codex", "agents")); err == nil {
		for _, e := range entries {
			if !e.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(e.Name()), ".toml") {
				continue
			}
			text, _ := readText(filepath.Join(root, ".codex", "agents", e.Name()))
			var agent map[string]interface{}
			if _, err := toml.Decode(text, &agent); err == nil {
				if name, ok := agent["name"].(string); ok && strings.TrimSpace(name) != "" {
					names[name] = true
				}
			}
		}
	}
	return names
}

func frontmatterName(text string) string {
	lines := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			var fields map[string]interface{}
			if yaml.Unmarshal([]byte(strings.Join(lines[1:i], "\n")), &fields) != nil {
				return ""
			}
			name, _ := fields["name"].(string)
			return strings.TrimSpace(name)
		}
	}
	return ""
}

// readText reads a file as text, tolerating UTF-8 and UTF-16 byte-order marks.
func readText(p string) (string, bool) {
	raw, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	return decode(raw), true
}

func decode(raw []byte) string {
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		raw = raw[3:]
	}
	if len(raw) >= 2 && ((raw[0] == 0xFF && raw[1] == 0xFE) || (raw[0] == 0xFE && raw[1] == 0xFF)) {
		big := raw[0] == 0xFE
		units := make([]uint16, 0, len(raw)/2)
		for i := 2; i+1 < len(raw); i += 2 {
			if big {
				units = append(units, uint16(raw[i])<<8|uint16(raw[i+1]))
			} else {
				units = append(units, uint16(raw[i+1])<<8|uint16(raw[i]))
			}
		}
		return string(utf16.Decode(units))
	}
	return strings.ToValidUTF8(string(raw), "�")
}

func quote(s string) string { return "'" + s + "'" }
