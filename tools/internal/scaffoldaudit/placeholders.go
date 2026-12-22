package scaffoldaudit

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/audittext"
)

// Fill-in placeholders the bootstrap templates leave for the writer to replace: the
// Operating model and landing runbook in operating-templates.md. Only these tokens fail. The
// command variables those templates keep on purpose (<worktree>, <worktree path>, <branch>,
// <task>, <id>, <sha>, <file>, <gist>, docs/agents/<name>.md, <short-task>-<model>) and any
// other <...> a project writes are left alone. The authorization answers' placeholder is
// CLAUDE_OPERATING_MODEL_AUTHORIZATION's, so it is not repeated here.
var templateFillIns = []struct {
	re    *regexp.Regexp
	token string
}{
	{regexp.MustCompile(`(?i)<\s*audit\s*>`), auditToken},
	// No current template writes the next three; a runbook from an older template may still
	// hold them, and a half-migrated one is caught by them.
	{regexp.MustCompile(`(?i)<\s*harness\s+command\s*>`), "<harness command>"},
	{regexp.MustCompile(`(?i)<\s*pushing\s+answer\s*>`), "<pushing answer>"},
	// The push step's answer holds a command of its own, so its closing alternative counts.
	{regexp.MustCompile(`(?i)/\s*not\s+authori[sz]ed:\s*skip\s*>`), "<... / not authorized: skip>"},
	// Wherever it stands: `--main <main branch>`, `origin/<main branch>`, `<main branch>...<branch>`.
	{regexp.MustCompile(`(?i)<\s*main\s+branch\s*>`), "<main branch>"},
	// The template wraps this one, and a writer may re-wrap it anywhere, so either end of it
	// counts on its own: the opening `<installed` (or `<not installed` with the first half
	// deleted) and the closing `instruction-only>`.
	{regexp.MustCompile(`(?i)<\s*(?:not\s+)?installed\b|\binstruction-only\s*>`), "<installed and observed / not installed: instruction-only>"},
	{regexp.MustCompile(`(?i)<\s*area\s*>`), "<area>"},
	// <name> is a fill-in only where it opens the Specialists list.
	{regexp.MustCompile(`(?i)\bSpecialists:\s*<\s*name\s*>`), "Specialists: <name>"},
}

// A file both clients load cannot pick one launcher, so it may keep <audit> as a variable
// once it says what it stands for: "`<audit>` = `.claude/scaffold-audit/scaffold-audit`".
const auditToken = "<audit>"

var auditDefined = regexp.MustCompile("(?i)<\\s*audit\\s*>`?\\s*(?:=|:|is|means|stands\\s+for)\\s*(?:the\\s+)?`?(?:\\./)?\\.(?:claude|codex)[/\\\\]scaffold-audit")

// The security Tier line's fill-ins (security-review.md and verified-context.md).
var tierFillIn = regexp.MustCompile(`(?i)<\s*(?:reason|human|date|tier|event)\s*>`)

// placeholderToken is any <...> token, as hasContent treats one.
var placeholderToken = regexp.MustCompile(`<[^<>]*>`)

// fillInsOn returns the template fill-ins left on one line, emphasis marks ignored. A
// defined <audit> is a variable, not a fill-in.
func fillInsOn(line string, auditIsDefined bool) []string {
	line = emphasisMarks.ReplaceAllString(line, "")
	var found []string
	for _, f := range templateFillIns {
		if f.token == auditToken && auditIsDefined {
			continue
		}
		if f.re.MatchString(line) {
			found = append(found, f.token)
		}
	}
	return found
}

// checkOperatingFillIns fails each line of the Operating model that still holds a template
// fill-in. text is the section body with comments and fences blanked, from body.start;
// doc is the whole file's visible lines, where <audit> may be defined.
func (a *audit) checkOperatingFillIns(g, path string, doc, text []string, start int) {
	defined := auditDefined.MatchString(emphasisMarks.ReplaceAllString(strings.Join(doc, "\n"), ""))
	for i, line := range text {
		if found := fillInsOn(line, defined); len(found) > 0 {
			a.fail(g, "CLAUDE_OPERATING_MODEL_PLACEHOLDER", path, start+i+1,
				fmt.Sprintf("Operating model still holds the template's %s - replace it with this project's value, or drop the item if it does not apply",
					strings.Join(found, ", ")))
		}
	}
}

// checkRunbookFillIns fails each line of a runbook that still holds a template fill-in.
// HTML comments do not count; code does, since runbooks put their commands in it.
func (a *audit) checkRunbookFillIns(g, path, text string) {
	visible := audittext.CommandMarkdown(text)
	defined := auditDefined.MatchString(emphasisMarks.ReplaceAllString(visible, ""))
	for i, line := range splitLines(visible) {
		if found := fillInsOn(line, defined); len(found) > 0 {
			a.fail(g, "RUNBOOK_PLACEHOLDER", path, i+1,
				fmt.Sprintf("runbook still holds the template's %s - replace it with this project's value (operating-templates.md says which)",
					strings.Join(found, ", ")))
		}
	}
}

// The STATUS and Run and ship templates' fill-in lines, normalized: a project line equal to
// one was never filled. Every <...> in these two templates is a fill-in, so any template line
// holding one counts; a project line that keeps a command variable is no longer equal to one.
var (
	statusTemplateLines  = fillInLines(StatusTemplate)
	runShipTemplateLines = fillInLines(RunShipTemplate)
)

func fillInLines(template string) map[string]bool {
	set := map[string]bool{}
	for _, line := range splitLines(audittext.VisibleMarkdown(template)) {
		if placeholderToken.MatchString(line) {
			set[templateLineKey(line)] = true
		}
	}
	return set
}

// templateLineKey compares lines with emphasis marks dropped and whitespace collapsed.
func templateLineKey(line string) string {
	return strings.Join(strings.Fields(emphasisMarks.ReplaceAllString(line, "")), " ")
}

// leftTemplateLines returns the indexes of lines that are still one of template's fill-in
// lines, skipping any inside skip.
func leftTemplateLines(lines []string, template map[string]bool, skip []span) []int {
	var left []int
	for i, line := range lines {
		if !inAny(skip, i) && template[templateLineKey(line)] {
			left = append(left, i)
		}
	}
	return left
}

// RunbookPlaceholderFailures is checkRunbookFillIns for an adapter that has already read
// the runbook through its own path safeguards.
func RunbookPlaceholderFailures(path, text string) []string {
	a := &audit{}
	a.checkRunbookFillIns("required-files", path, text)
	return portableFailures(a.failures)
}
