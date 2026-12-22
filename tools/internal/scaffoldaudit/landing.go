package scaffoldaudit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/audittext"
	"github.com/DangerDay/agent-skills/tools/internal/landing"
)

// authAnswer is one Committing: or Pushing: answer in an Operating model.
type authAnswer struct {
	label, path string
	line        int    // 1-based
	value       string // the text after the label, wrapped continuation lines included
	valid       bool   // starts with "authorized" or "not authorized" and is not the placeholder
	authorized  bool
}

// operatingBody is an Operating model section's body: its raw lines, and the same lines with
// emphasis marks removed, from body.start. Comments and fenced examples are already blanked.
func operatingBody(lines []string, heads []heading, k int) (body span, raw, text []string) {
	body = bodyRange(lines, heads, k)
	raw = lines[body.start:body.end]
	for _, line := range raw {
		text = append(text, emphasisMarks.ReplaceAllString(line, ""))
	}
	return body, raw, text
}

// wrapped is value followed by the indented continuation lines after line i that open no new
// list item, so an item a writer re-wrapped reads as one line.
func wrapped(raw, text []string, i int, value string) string {
	for j := i + 1; j < len(text); j++ {
		r := raw[j]
		if strings.TrimSpace(r) == "" || (r[0] != ' ' && r[0] != '\t') || bulletLine.MatchString(r) {
			break
		}
		value += " " + text[j]
	}
	return value
}

// authAnswers reads every Committing: and Pushing: answer in one Operating model body.
func authAnswers(path string, body span, raw, text []string) []authAnswer {
	var out []authAnswer
	for i, line := range text {
		for _, m := range authLabel.FindAllStringSubmatchIndex(line, -1) {
			value := wrapped(raw, text, i, line[m[1]:])
			v := authValue.FindStringSubmatch(value)
			valid := v != nil && !authPlaceholder.MatchString(value)
			out = append(out, authAnswer{line[m[2]:m[3]], path, body.start + i + 1, value, valid, valid && v[1] == ""})
		}
	}
	return out
}

// operatingFacts is what the landing checks read from every loaded Operating model, once.
type operatingFacts struct {
	answers []authAnswer
}

func (a *audit) operatingFacts() *operatingFacts {
	if a.operating != nil {
		return a.operating
	}
	a.operating = &operatingFacts{}
	secs, _, _ := a.instructionSections(operatingHead)
	for _, s := range secs {
		body, raw, text := operatingBody(s.lines, s.heads, s.k)
		a.operating.answers = append(a.operating.answers, authAnswers(s.path, body, raw, text)...)
	}
	return a.operating
}

// authorization reports where the first answer for label that authorizes is, and whether one
// did; denied is true when every valid answer is "not authorized". A placeholder or no answer
// at all is neither; the authorization check reports those.
func (a *audit) authorization(label string) (path string, line int, authorized, denied bool) {
	for _, ans := range a.operatingFacts().answers {
		if ans.label != label || !ans.valid {
			continue
		}
		if ans.authorized {
			return ans.path, ans.line, true, false
		}
		denied = true
	}
	return "", 0, false, denied
}

// isLandingRunbook: a manifest runbook path whose file name is landing.md, any case.
func isLandingRunbook(rel string) bool {
	rel = strings.ReplaceAll(rel, "\\", "/")
	return strings.EqualFold(rel[strings.LastIndex(rel, "/")+1:], "landing.md")
}

// checkLandingConfig: the manifest's landing object, read by the parser the landing commands
// use, so the audit and `land` never disagree. Where committing is authorized it is required;
// wherever it is present it must be valid. It returns the worktrees mode the runbook check
// needs, "" when there is no valid object.
func (a *audit) checkLandingConfig(g, manifest, client string, man map[string]interface{}) string {
	if man == nil {
		return ""
	}
	path, line, committing, _ := a.authorization("Committing")
	l, code, detail := landing.CheckManifestLanding(man, manifest, client)
	switch code {
	case "":
	case "CONFIG_MISSING":
		if committing {
			a.fail(g, "LANDING_CONFIG_MISSING", path, line,
				fmt.Sprintf("Committing: is authorized, but %s - add the landing object the manifest section of the scaffold contract shows (at least \"branch\")", detail))
		}
		return ""
	default:
		a.fail(g, "LANDING_CONFIG_INVALID", manifest, 0, strings.TrimPrefix(detail, manifest+": "))
		return ""
	}
	if l.Worktrees == "isolation" && committing {
		_, _, pushing, _ := a.authorization("Pushing")
		if !pushing {
			a.fail(g, "LANDING_ISOLATION_INVALID", manifest, 0,
				"landing.worktrees is isolation, whose worktrees branch from origin's default branch, but Pushing: is not authorized, so main runs ahead of origin - use \"new\"")
		} else if def := originDefault(a.root); def != "" && def != l.Branch {
			a.fail(g, "LANDING_ISOLATION_INVALID", manifest, 0,
				fmt.Sprintf("landing.worktrees is isolation, whose worktrees branch from origin's default branch %s, but landing.branch is %s - use \"new\"", def, l.Branch))
		}
	}
	return l.Worktrees
}

// originDefault is the branch refs/remotes/origin/HEAD names in the repository at root, ""
// where root is no repository or git cannot say. Only root's own .git counts, so a fixture
// inside some other checkout reads nothing.
func originDefault(root string) string {
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil || !GitAvailable() {
		return ""
	}
	out, err := exec.Command("git", "-C", root, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "origin/")
}

// A landing runbook runs the landing commands through an audit launcher, each on one line: a
// word ending in scaffold-audit or scaffold-audit.cmd (either slash style), or the <audit>
// variable, then land or sweep. An older template's git steps that moved main and removed
// worktrees by hand are what migrate rewrites.
var (
	landingCommand = regexp.MustCompile(`(?:scaffold-audit(?:\.cmd)?|<\s*audit\s*>)[^\S\n]+(land|sweep)\b([^\n]*)`)
	legacyMerge    = regexp.MustCompile(`\bgit\b[^\n]*\bmerge\b[^\n]*[^\S\n]--ff-only\b`)
	legacyRemoval  = regexp.MustCompile(`\bworktrees\b[^\n]*[^\S\n]--only\b`)
)

// checkLandingRunbook: where committing is authorized, a landing owner commits to main, and
// it works from the landing runbook, so the manifest lists one, and each one listed runs the
// landing commands. A listed one that is missing or empty is already FILE_MISSING or
// FILE_EMPTY. texts holds runbooks an adapter has already read; nil reads them from root.
// With no path in the runbooks list, MANIFEST_FIELD or PATH_INVALID already says so, and a
// missing landing runbook would only repeat it. worktrees is the landing object's mode.
func (a *audit) checkLandingRunbook(g, manifest, worktrees string, runbooks []string, texts map[string]string) {
	if len(runbooks) == 0 {
		return
	}
	path, line, authorized, _ := a.authorization("Committing")
	if !authorized {
		return
	}
	listed := false
	for _, r := range runbooks {
		if !isLandingRunbook(r) {
			continue
		}
		listed = true
		text, ok := texts[r]
		if texts == nil {
			text, ok = a.read(r)
		}
		if ok && strings.TrimSpace(text) != "" {
			a.checkLandingContent(g, r, audittext.CommandMarkdown(text), worktrees == "in-place")
		}
	}
	if !listed {
		a.fail(g, "LANDING_RUNBOOK_MISSING", path, line,
			fmt.Sprintf("Committing: is authorized, but no runbook in %s is named landing.md - write docs/runbooks/landing.md from operating-templates.md's template and list it in runbooks, or record the user's answer as not authorized",
				manifest))
	}
}

// checkLandingContent: text is the runbook with HTML comments removed and code kept. inPlace
// is a project whose writers share the main checkout, which lands with `land --in-place`.
func (a *audit) checkLandingContent(g, path, text string, inPlace bool) {
	land, sweep := false, false
	legacyAt := 0
	for i, l := range splitLines(text) {
		for _, m := range landingCommand.FindAllStringSubmatch(l, -1) {
			if m[1] == "sweep" {
				sweep = true
			} else if !inPlace || strings.Contains(m[2], "--in-place") {
				land = true
			}
		}
		if legacyAt == 0 && (legacyMerge.MatchString(l) || legacyRemoval.MatchString(l)) {
			legacyAt = i + 1
		}
	}
	var missing []string
	if !land {
		if inPlace {
			missing = append(missing, "a `<audit> land --in-place` line (landing.worktrees is in-place)")
		} else {
			missing = append(missing, "a `<audit> land <branch>` line")
		}
	}
	if !sweep {
		missing = append(missing, "a `<audit> sweep` line")
	}
	if len(missing) > 0 {
		a.fail(g, "LANDING_RUNBOOK_INCOMPLETE", path, 0,
			"landing runbook lacks "+strings.Join(missing, " and ")+" - write it from operating-templates.md's template, with this project's launcher for <audit>")
	}
	if legacyAt > 0 {
		a.fail(g, "LANDING_RUNBOOK_LEGACY", path, legacyAt,
			"landing runbook still holds an older template's git steps (`git merge --ff-only`, `worktrees ... --only`) - replace with the template's `land`; `migrate` rewrites it")
	}
}

// LandingRunbookFailures is checkLandingConfig and checkLandingRunbook for the Codex adapter,
// which has read the manifest and runbooks itself: man is the parsed manifest, and texts maps
// each runbook path it read to its text. instructions is the effective root instruction file.
func LandingRunbookFailures(root, instructions, manifest string, man map[string]interface{}, runbooks []string, texts map[string]string) []string {
	if texts == nil {
		texts = map[string]string{}
	}
	a := &audit{root: root, instructionsFile: instructions}
	worktrees := a.checkLandingConfig("operating-model", manifest, "codex", man)
	a.checkLandingRunbook("operating-model", manifest, worktrees, runbooks, texts)
	return portableFailures(a.failures)
}
