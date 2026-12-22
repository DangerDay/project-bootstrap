package landing

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	authFill = "<authorized / not authorized>"
	hookFill = "<installed and observed / not installed: instruction-only>"
)

// renderChoices are the answers a rendering fills in; "" leaves a fill-in as it is.
type renderChoices struct {
	committing, pushing string // "authorized" or "not authorized"
	queue               string // backlog or agent-kanban
	hook                string // "installed and observed" or "not installed: instruction-only"
}

// renderOperating fills the Operating model template: the launcher, the two authorization
// answers, the hook state, the board's Work queue item, and, without commit authorization,
// the no-commit Writers item in place of the Writers and landing owner items.
func renderOperating(p Project, c renderChoices) string {
	text := strings.ReplaceAll(p.OperatingTemplate, "<audit>", p.Launcher)
	if c.committing != "" {
		text = strings.Replace(text, "Committing: "+authFill, "Committing: "+c.committing, 1)
	}
	if c.pushing != "" {
		text = strings.Replace(text, "Pushing: "+authFill, "Pushing: "+c.pushing, 1)
	}
	lines := strings.Split(text, "\n")
	h := -1
	for i, l := range lines {
		if operatingHeading.MatchString(l) {
			h = i
			break
		}
	}
	replace := map[string][]string{}
	drop := map[string]bool{}
	if c.queue == "agent-kanban" && strings.TrimSpace(p.BoardQueueTemplate) != "" {
		replace["work queue: docs/backlog.md."] = templateLines(p, p.BoardQueueTemplate)
	}
	if c.committing == "not authorized" && strings.TrimSpace(p.NoCommitTemplate) != "" {
		replace["writers each get"] = templateLines(p, p.NoCommitTemplate)
		drop["one landing owner"] = true
		// The no-commit item covers Learned: lines itself, so the Specialists item loses its
		// sentence handing them to the landing owner (operating-templates.md says to drop it).
		text = dropLearnedSentence(strings.Join(lines, "\n"))
		lines = strings.Split(text, "\n")
	}
	items := operatingItems(lines, h)
	for k := len(items) - 1; k >= 0; k-- {
		it := items[k]
		key := itemKey(it.text)
		switch {
		case drop[key]:
			lines = append(append([]string{}, lines[:it.start]...), lines[it.end:]...)
		case replace[key] != nil:
			lines = append(append(append([]string{}, lines[:it.start]...), replace[key]...), lines[it.end:]...)
		}
	}
	text = strings.Join(lines, "\n")
	if c.hook != "" {
		text = strings.ReplaceAll(text, hookFill, c.hook)
	}
	return text
}

// learnedSentence is the Specialists item's sentence that hands Learned: lines to the landing
// owner, in any template version and however it wraps.
var learnedSentence = regexp.MustCompile("[ \\t]*\\n?[ \\t]*Pass the `Learned:`[^.]*\\.")

// dropLearnedSentence removes that sentence, for the no-commit rendering.
func dropLearnedSentence(s string) string { return learnedSentence.ReplaceAllString(s, "") }

// templateLines is a one-item template block as lines, launcher filled, no trailing blank.
func templateLines(p Project, block string) []string {
	block = strings.TrimRight(strings.ReplaceAll(block, "<audit>", p.Launcher), "\n")
	return strings.Split(block, "\n")
}

// sharedAuditLine opens a landing runbook both clients share: each reads `<audit>` as its own
// launcher, and the audit accepts this definition in place of a filled one.
const sharedAuditLine = "With `<audit>` = `.claude/scaffold-audit/scaffold-audit` (Claude Code) or `.codex/scaffold-audit/scaffold-audit` (Codex):"

// renderLanding fills the landing runbook template; an in-place project's land line uses
// --in-place. shared (both clients' manifests exist) keeps `<audit>` and defines it on the
// first line instead, so the runbook reads right for either client.
func renderLanding(p Project, inPlace, shared bool) string {
	text := p.LandingTemplate
	if shared {
		// The legend goes under the H1, so the runbook still opens with its title.
		if title, rest, ok := strings.Cut(text, "\n"); ok && strings.HasPrefix(title, "# ") {
			text = title + "\n\n" + sharedAuditLine + "\n" + rest
		} else {
			text = sharedAuditLine + "\n\n" + text
		}
	} else {
		text = strings.ReplaceAll(text, "<audit>", p.Launcher)
	}
	if inPlace {
		text = strings.ReplaceAll(text, `land <branch> --task "<task>"`, `land --in-place --task "<task>" --paths <task paths>`)
	}
	return text
}

// clientManifests are the two clients' manifest paths.
var clientManifests = []string{".claude/scaffold.json", ".codex/scaffold.json"}

// sharedProject reports whether the other client's manifest exists at root, which makes the
// landing runbook a shared one.
func sharedProject(p Project, root string) bool {
	for _, m := range clientManifests {
		if m == p.ManifestRel {
			continue
		}
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(m))); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func answer(yes bool) string {
	if yes {
		return "authorized"
	}
	return "not authorized"
}

// runRender is `render operating-model|landing|status [--committing yes|no] [--pushing
// yes|no] [--queue backlog|agent-kanban] [--hook installed|instruction-only]`: the filled
// template, raw, for the orchestrator to place.
func runRender(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	if len(args) == 0 {
		return usage(o, "render needs operating-model, landing, or status")
	}
	what := args[0]
	var c renderChoices
	flags, err := parseFlags(args[1:], map[string]bool{"--committing": true, "--pushing": true, "--queue": true, "--hook": true}, nil)
	if err != nil {
		return usage(o, err.Error())
	}
	for _, k := range []string{"--committing", "--pushing"} {
		v, set := flags[k]
		if !set {
			continue
		}
		if v != "yes" && v != "no" {
			return usage(o, k+" must be yes or no")
		}
		if k == "--committing" {
			c.committing = answer(v == "yes")
		} else {
			c.pushing = answer(v == "yes")
		}
	}
	// Unset answers come from the project's own Operating model, where it has them.
	if p.Authorization != nil {
		for _, label := range []string{"Committing", "Pushing"} {
			auth, denied, _ := p.Authorization(label)
			if !auth && !denied {
				continue
			}
			if label == "Committing" && c.committing == "" {
				c.committing = answer(auth)
			}
			if label == "Pushing" && c.pushing == "" {
				c.pushing = answer(auth)
			}
		}
	}
	switch q := flags["--queue"]; q {
	case "", "backlog", "agent-kanban":
		c.queue = q
	default:
		return usage(o, "--queue must be backlog or agent-kanban")
	}
	if c.queue == "" {
		if r, err := openRepo(ctx, p.Root); err == nil {
			if q, _ := manifestOf(p, r)["work_queue"].(string); q == "agent-kanban" {
				c.queue = q
			}
		}
	}
	switch flags["--hook"] {
	case "":
	case "installed":
		c.hook = "installed and observed"
	case "instruction-only":
		c.hook = "not installed: instruction-only"
	default:
		return usage(o, "--hook must be installed or instruction-only")
	}
	var text string
	switch what {
	case "operating-model":
		text = renderOperating(p, c)
	case "landing":
		inPlace := false
		if r, err := openRepo(ctx, p.Root); err == nil {
			if land, _ := manifestOf(p, r)["landing"].(map[string]any); land != nil && land["worktrees"] == worktreesInPlace {
				inPlace = true
			}
		}
		text = renderLanding(p, inPlace, sharedRoot(p, ctx))
	case "status":
		text = strings.ReplaceAll(p.StatusTemplate, "<audit>", p.Launcher)
	default:
		return usage(o, "render needs operating-model, landing, or status")
	}
	if strings.TrimSpace(text) == "" {
		return usage(o, "this binary carries no "+what+" template")
	}
	io.WriteString(stdout, text)
	return 0
}

// parseFlags reads --name VALUE (or --name=VALUE) for the names in valued and bare --name
// for those in bare; anything else is an error.
func parseFlags(args []string, valued, bare map[string]bool) (map[string]string, error) {
	got := map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, hasVal := strings.Cut(a, "=")
		switch {
		case valued[name]:
			if !hasVal {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("%s needs a value", name)
				}
				i++
				val = args[i]
			}
			got[name] = val
		case bare[a]:
			got[a] = "yes"
		default:
			return nil, fmt.Errorf("unexpected argument %s", a)
		}
	}
	return got, nil
}

func sharedRoot(p Project, ctx context.Context) bool {
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return false
	}
	return sharedProject(p, r.main)
}
