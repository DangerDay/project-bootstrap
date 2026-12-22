package knowledge

import (
	"regexp"
	"strings"
)

// Owns returns the paths a knowledge file's Owns: line names, as the report reads them.
func Owns(text string) []string { return parse(text).owns }

// PathSpec is the git pathspec the report uses for an owned entry.
func PathSpec(p string) string { return pathspec(p) }

var reviewedLine = regexp.MustCompile(`(?i)^[ \t]*(?:\*\*|__)?reviewed(?:\*\*|__)?[ \t]*:`)

// SetReviewed returns text with "Reviewed: <date> at `<sha7>`" on the line right after its title
// (the first level-1 heading), replacing an existing Reviewed: line, which the report reads as
// the file being checked against the code at that commit. The file's line endings are kept.
func SetReviewed(text, date, sha7 string) string {
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	line := "Reviewed: " + date + " at `" + sha7 + "`"
	for i, l := range lines {
		if reviewedLine.MatchString(l) {
			lines[i] = line
			return strings.Join(lines, eol)
		}
	}
	title := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimLeft(l, " "), "# ") {
			title = i
			break
		}
	}
	out := append(append(append([]string{}, lines[:title+1]...), line), lines[title+1:]...)
	return strings.Join(out, eol)
}
