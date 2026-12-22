package scaffoldaudit

import (
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// Each fill turns one template (templates.go) into a project's text the way bootstrap does:
// old/new pairs, every old string a fill-in the template holds (TestTemplateFillsMatch).
var (
	statusFills = []string{
		`<Current phase, and what "done" means for it.>`, "Phase: milestone 0. Done means the harness separates a regression from the baseline.",
		"<The exact pre-change check, its exit status, observed verdict, and known failures.>", "`python tools/verify.py`: exit 0, RESULT: PASS, no known failures.",
		"<a specific observed property>", "The harness runs from a fresh shell.",
		"`<the actual rerunnable command>`", "`python tools/verify.py`",
		"<the relevant observed verdict>", "RESULT: PASS, exit 0",
		"<a commit or date, when useful>", "2026-08-14",
		"<What verification cannot detect, and any human-only checks.>", "Rendering and layout; the harness asserts on text output only.",
	}
	runShipFills = []string{
		"<Day to day: how the user runs it, as a command, URL, or app>", "Day to day: `python tools/verify.py` from the repo root; there is no app.",
		"<Builds and releases: the command or process, and the named specialist that owns it>", "Builds and releases: none; the fixture is never packaged.",
		"<Outputs: where artifacts go>", "Outputs: none.",
		"<Recipients: internal only, a client, open source, an app store, or sold; their terms>", "Recipients: internal only.",
		"<Never ship: secrets, user data, personal files, and anything project-specific>", "Never ship: secrets, user data, personal files.",
	}
	operatingFills = []string{
		"Committing: <authorized / not authorized>. Pushing: <authorized / not authorized>.", "Committing: authorized. Pushing: not authorized.",
		"<installed and observed / not installed: instruction-only>", "not installed: instruction-only",
		"<name> (<area>); <name> (<area>)", "thing-expert (the fixture domain)",
		"`<audit> worktrees new", "`.claude/scaffold-audit/scaffold-audit worktrees new",
		"`<audit> check", "`.claude/scaffold-audit/scaffold-audit check",
	}
)

// FillStatus, FillRunShip, and FillOperating fill their templates as bootstrap does,
// leaving the variables the templates keep on purpose.
func FillStatus() string    { return strings.NewReplacer(statusFills...).Replace(StatusTemplate) }
func FillRunShip() string   { return strings.NewReplacer(runShipFills...).Replace(RunShipTemplate) }
func FillOperating() string { return strings.NewReplacer(operatingFills...).Replace(OperatingTemplate) }

// FillLanding fills the landing template's one fill-in, <audit>, with the client's launcher,
// leaving its command variables. Both audits' baseline fixtures use it.
func FillLanding(audit string) string {
	return strings.NewReplacer("<audit>", audit).Replace(LandingTemplate)
}

// replaced is strings.Replace of one occurrence that panics when old is absent, so a control
// built from a template that no longer holds old fails the test run instead of testing nothing.
func replaced(s, old, repl string) string {
	if !strings.Contains(s, old) {
		panic("selftest control: text no longer holds " + strconv.Quote(old))
	}
	return strings.Replace(s, old, repl, 1)
}

// hookWraps is the Operating model with its Session-start hook answer left as the template's
// placeholder, wrapped after each of its words in turn, as an editor re-wrapping it might.
func hookWraps() []string {
	const lead = "  Session-start hook: "
	words := strings.Fields("<installed and observed / not installed: instruction-only>.")
	var out []string
	for i := 1; i < len(words); i++ {
		answer := strings.Join(words[:i], " ") + "\n  " + strings.Join(words[i:], " ")
		out = append(out, replaced(FillOperating(), lead+"not installed: instruction-only.", lead+answer))
	}
	return out
}

// FillInCase is one template control both audits run against their baseline fixture, which
// answers Committing: authorized and lists a filled landing runbook at docs/runbooks/landing.md.
// Code is the failure the audit must name, in Claude's spelling (Codex reads CLAUDE_ as
// INSTRUCTIONS_), or "" for a shape that passes. Each non-empty field changes one thing:
//
//   - Runbook replaces the landing runbook's text; RunbookPath lists and writes it there
//     instead; DropLanding takes it off the manifest and the disk, UnlistLanding off the
//     manifest only, RemoveLanding off the disk only.
//   - Landing replaces the manifest's landing object (FixtureLandingObject) with this JSON;
//     NoLanding removes it.
//   - Auth replaces the Operating model's Committing/Pushing line.
//   - Tier replaces the Security posture's tier none line.
//   - Status replaces the status file; RunShip and Operating replace those sections.
//
// CodexCode is Codex's code where it differs from Code (Codex has no isolation). Absent is a
// code the audit must not also report, where another code already names the fault.
type FillInCase struct {
	Name, Code, CodexCode, Absent             string
	Runbook, RunbookPath                      string
	DropLanding, UnlistLanding, RemoveLanding bool
	Landing                                   string
	NoLanding                                 bool
	Auth, Tier, Status, RunShip, Operating    string
}

// LandingPath is where both baseline fixtures keep their landing runbook.
const LandingPath = "docs/runbooks/landing.md"

// FixtureLandingObject is both baseline manifests' landing object, as compact JSON.
const FixtureLandingObject = `{"branch":"main"}`

// FixtureAuth is both baseline fixtures' Committing/Pushing line; pushingAuth also pushes.
const (
	FixtureAuth = "Committing: authorized. Pushing: not authorized."
	pushingAuth = "Committing: authorized. Pushing: authorized."
)

// legacyLanding is a runbook an older template wrote: git steps that move main and remove the
// worktree by hand, and no landing commands.
func legacyLanding(audit string) string {
	return "# Landing runbook\n\nWork lands on `main`.\n\n## Land a verified branch\n\n" +
		"9. **Fast-forward main.** In the main checkout, `git merge --ff-only <branch>`.\n" +
		"13. **Remove the worktree** and its branch:\n" +
		"    `" + audit + " worktrees --clean --main main --only <worktree>`.\n\n" +
		"## Sweep (session start and before a milestone report)\n\n" +
		"Run `git fetch --prune`, `" + audit + " worktrees --clean --main main`, and\n`" + audit + " knowledge --quiet`.\n"
}

// replacedAll is strings.ReplaceAll that panics when old is absent, as replaced does.
func replacedAll(s, old, repl string) string {
	if !strings.Contains(s, old) {
		panic("selftest control: text no longer holds " + strconv.Quote(old))
	}
	return strings.ReplaceAll(s, old, repl)
}

// FillInCases are the shared controls. audit is the client's launcher path.
func FillInCases(audit string) []FillInCase {
	filled := FillLanding(audit)
	inPlace := replaced(filled, audit+" land <branch>", audit+" land --in-place --paths <task paths>")
	status := FillStatus()
	filledFact := "- Fact: The harness runs from a fresh shell.\n  Evidence: `python tools/verify.py`\n  Result: RESULT: PASS, exit 0\n"
	templateFact := "- Fact: <a specific observed property>\n  Evidence: `<the actual rerunnable command>`\n  Result: <the relevant observed verdict>\n"
	cases := []FillInCase{
		{Name: "landing runbook copied verbatim from the template", Runbook: LandingTemplate, Code: "RUNBOOK_PLACEHOLDER"},
		// An older template's fill-ins still fail in a runbook that kept them, so a half-migrated
		// file is caught.
		{Name: "landing runbook keeps an older template's push answer",
			Runbook: filled + "\nPush as authorized: <`git push origin main` / not authorized: skip>.\n", Code: "RUNBOOK_PLACEHOLDER"},
		{Name: "landing runbook keeps an older template's pushing answer",
			Runbook: filled + "\nPush main as authorized: <pushing answer>.\n", Code: "RUNBOOK_PLACEHOLDER"},
		{Name: "landing runbook keeps an older template's harness command",
			Runbook: filled + "\nTest the merge with `<harness command>`.\n", Code: "RUNBOOK_PLACEHOLDER"},
		{Name: "landing runbook keeps the main branch placeholder",
			Runbook: filled + "\nWork lands on `<main branch>`.\n", Code: "RUNBOOK_PLACEHOLDER"},
		{Name: "landing runbook keeps the main branch placeholder after --main",
			Runbook: filled + "\nSweep: `" + audit + " worktrees --clean --main <main branch>`.\n", Code: "RUNBOOK_PLACEHOLDER"},
		{Name: "landing runbook keeps the audit placeholder in a fence",
			Runbook: filled + "\n```sh\n<audit> worktrees --clean\n```\n", Code: "RUNBOOK_PLACEHOLDER"},
		{Name: "landing runbook filled in, command variables kept", Runbook: filled},
		{Name: "landing runbook shared by both clients defines its audit variable",
			Runbook: "With `<audit>` = `.claude/scaffold-audit/scaffold-audit` (Claude Code) or `.codex/scaffold-audit/scaffold-audit` (Codex):\n\n" + FillLanding("<audit>")},
		// init and migrate write the shared shape with the definition under the H1.
		{Name: "landing runbook shared by both clients defines its audit variable under the title",
			Runbook: replaced(FillLanding("<audit>"), "# Landing runbook\n\n", "# Landing runbook\n\nWith `<audit>` = `.claude/scaffold-audit/scaffold-audit` (Claude Code) or `.codex/scaffold-audit/scaffold-audit` (Codex):\n\n")},
		{Name: "landing runbook defines its audit variable vaguely",
			Runbook: "`<audit>` is the audit.\n\n" + FillLanding("<audit>"), Code: "RUNBOOK_PLACEHOLDER"},
		{Name: "landing runbook placeholder only in a comment", Runbook: filled + "\n<!-- template: Push main as authorized: <pushing answer>. -->\n"},

		{Name: "committing authorized without a landing runbook", DropLanding: true, Code: "LANDING_RUNBOOK_MISSING"},
		{Name: "committing authorized with a qualifier, no landing runbook", DropLanding: true,
			Auth: "Committing: **Authorised** (local only). Pushing: not authorized.", Code: "LANDING_RUNBOOK_MISSING"},
		{Name: "landing runbook on disk but not in the manifest", UnlistLanding: true, Code: "LANDING_RUNBOOK_MISSING"},
		{Name: "runbook named like landing but not landing.md", RunbookPath: "docs/runbooks/prelanding.md", Runbook: filled, Code: "LANDING_RUNBOOK_MISSING"},
		{Name: "listed landing runbook is missing", RemoveLanding: true, Code: "FILE_MISSING"},
		{Name: "listed landing runbook is empty", Runbook: "\n", Code: "FILE_EMPTY"},
		{Name: "no-commit shape without a landing runbook", DropLanding: true,
			Auth: "Committing: not authorized. Pushing: not authorized."},
		{Name: "landing runbook elsewhere, file name in another case", RunbookPath: "docs/ops/LANDING.md", Runbook: filled},

		{Name: "tier line copied from the template", Tier: "- Tier: none - <reason>; decided by <human>, <date>.", Code: "SECURITY_NO_REASON"},
		{Name: "tier line with a reason but no decider",
			Tier: "- Tier: none - local fixture with no network, secrets, or personal data; decided by <human>, <date>.", Code: "SECURITY_NO_REASON"},
		{Name: "tier line keeps the raise trigger's placeholders",
			Tier: "- Tier: none - local fixture with no network or personal data; decided by Sam, 2026-08-14. Raises to <tier> before: <event>.", Code: "SECURITY_NO_REASON"},
		{Name: "tier line filled in", Tier: "- Tier: none - local fixture with no network or personal data; decided by Sam, 2026-08-14."},

		{Name: "STATUS template filled in", Status: status},
		{Name: "STATUS fact evidence keeps a command variable",
			Status: strings.Replace(status, "Evidence: `python tools/verify.py`", "Evidence: `python tools/verify.py --only <area>`", 1)},
		{Name: "STATUS filled but the fact left as the template", Status: strings.Replace(status, filledFact, templateFact, 1), Code: "STATUS_FACT_SHAPE"},
		{Name: "STATUS fact claim is the template's placeholder",
			Status: strings.Replace(status, "Fact: The harness runs from a fresh shell.", "Fact: <a specific observed property>", 1), Code: "STATUS_FACT_SHAPE"},
		{Name: "STATUS fact evidence is the template's placeholder",
			Status: strings.Replace(status, "Evidence: `python tools/verify.py`", "Evidence: `<the actual rerunnable command>`", 1), Code: "STATUS_FACT_EVIDENCE_NOT_COMMAND"},
		{Name: "STATUS fact result is the template's placeholder",
			Status: strings.Replace(status, "Result: RESULT: PASS, exit 0", "Result: <the relevant observed verdict>", 1), Code: "STATUS_FACT_SHAPE"},

		{Name: "Run and ship copied verbatim from the template", RunShip: RunShipTemplate, Code: "CLAUDE_RUN_AND_SHIP_EMPTY"},
		{Name: "Run and ship template filled in", RunShip: FillRunShip()},

		{Name: "Operating model copied verbatim, authorization", Operating: OperatingTemplate, Code: "CLAUDE_OPERATING_MODEL_AUTHORIZATION"},
		{Name: "Operating model copied verbatim, fill-ins", Operating: OperatingTemplate, Code: "CLAUDE_OPERATING_MODEL_PLACEHOLDER"},
		{Name: "Operating model template filled in", Operating: FillOperating()},
		{Name: "Operating model hook answer keeps only the not-installed half",
			Operating: replaced(FillOperating(), "hook: not installed: instruction-only.", "hook: <not installed: instruction-only>."), Code: "CLAUDE_OPERATING_MODEL_PLACEHOLDER"},
		{Name: "Operating model hook answer keeps only the installed half",
			Operating: replaced(FillOperating(), "hook: not installed: instruction-only.", "hook: <installed and observed>."), Code: "CLAUDE_OPERATING_MODEL_PLACEHOLDER"},
		{Name: "Operating model hook answered installed and observed",
			Operating: replaced(FillOperating(), "hook: not installed: instruction-only.", "hook: installed and\n  observed."), Code: ""},

		// A section with one real line is not empty, but the template lines beside it are unanswered.
		{Name: "Run and ship with three template lines left",
			RunShip: replaced(replaced(replaced(FillRunShip(),
				"- Outputs: none.", "- <Outputs: where artifacts go>"),
				"- Recipients: internal only.", "- <Recipients: internal only, a client, open source, an app store, or sold; their terms>"),
				"- Never ship: secrets, user data, personal files.", "- <Never ship: secrets, user data, personal files, and anything project-specific>"),
			Code: "CLAUDE_RUN_AND_SHIP_PLACEHOLDER"},
		{Name: "Run and ship with one template line left, bold and re-spaced",
			RunShip: replaced(FillRunShip(), "- Outputs: none.", "-   **<Outputs:  where artifacts go>**"), Code: "CLAUDE_RUN_AND_SHIP_PLACEHOLDER"},
		{Name: "Run and ship line keeps a command variable",
			RunShip: replaced(FillRunShip(), "- Outputs: none.", "- Outputs: `python tools/verify.py --out <dir>` writes reports to <dir>.")},
		{Name: "Run and ship template line only in a comment",
			RunShip: FillRunShip() + "<!-- - <Outputs: where artifacts go> -->\n"},
		{Name: "STATUS fact keeps the template's Verified line",
			Status: replaced(status, "  Verified: 2026-08-14\n", "  Verified: <a commit or date, when useful>\n"), Code: "STATUS_TEMPLATE_PLACEHOLDER"},
		{Name: "STATUS keeps the template's current phase line",
			Status: replaced(status, statusFills[1], statusFills[0]), Code: "STATUS_TEMPLATE_PLACEHOLDER"},
		{Name: "STATUS fact drops the optional Verified line",
			Status: replaced(status, "  Verified: 2026-08-14\n", "")},

		{Name: "tier line still reads the template's tier", Tier: "- Tier: <tier> - <reason>; decided by <human>, <date>.", Code: "SECURITY_POSTURE_MISSING"},

		// The landing runbook runs land and sweep through an audit launcher, each on one line.
		{Name: "landing runbook is a one-liner", Runbook: "# Landing\n\nLand it.\n", Code: "LANDING_RUNBOOK_INCOMPLETE"},
		{Name: "landing runbook without its sweep line",
			Runbook: replacedAll(filled, audit+" sweep", "the sweep"), Code: "LANDING_RUNBOOK_INCOMPLETE"},
		{Name: "landing runbook runs land without a launcher",
			Runbook: replacedAll(filled, audit+" land", "land"), Code: "LANDING_RUNBOOK_INCOMPLETE"},
		{Name: "landing runbook names the launcher and land on different lines",
			Runbook: replacedAll(filled, audit+" land", audit+"\n    land"), Code: "LANDING_RUNBOOK_INCOMPLETE"},
		{Name: "landing runbook through the Windows launcher with backslashes",
			Runbook: replacedAll(filled, audit, strings.ReplaceAll(audit, "/", `\`)+".cmd")},
		{Name: "landing runbook is a one-liner where committing is not authorized",
			Auth: "Committing: not authorized. Pushing: not authorized.", Runbook: "# Landing\n\nLand it.\n"},
		// land reads Pushing: itself, so the runbook's words about pushing are not checked.
		{Name: "landing runbook filled for a pushing project", Auth: pushingAuth, Runbook: filled},
		{Name: "landing runbook names git push where pushing is not authorized",
			Runbook: filled + "\nNever run `git push` by hand; `land` pushes when authorized.\n"},
		{Name: "landing runbook for a squash project", Landing: `{"branch":"main","squash":true}`, Runbook: filled},

		// An older template's git steps are what migrate rewrites; each is matched within one line.
		{Name: "landing runbook from an older template", Runbook: legacyLanding(audit), Code: "LANDING_RUNBOOK_LEGACY"},
		{Name: "landing runbook from an older template lacks the landing commands", Runbook: legacyLanding(audit), Code: "LANDING_RUNBOOK_INCOMPLETE"},
		{Name: "landing runbook keeps an older fast-forward step",
			Runbook: filled + "\nThen, in the main checkout, `git merge --ff-only <branch>`.\n", Code: "LANDING_RUNBOOK_LEGACY"},
		{Name: "landing runbook keeps an older worktree removal step",
			Runbook: filled + "\nRemove it: `" + audit + " worktrees --clean --main main --only <worktree>`.\n", Code: "LANDING_RUNBOOK_LEGACY"},
		{Name: "landing runbook says never to git merge by hand",
			Runbook: filled + "\nNever run `git merge` by hand; `land` merges.\n"},
		{Name: "landing runbook names worktrees and --only on different lines",
			Runbook: filled + "\nRun `" + audit + " worktrees` read-only.\n--only is for land's own use.\n"},

		// A wrapped answer reads as one line, for the authorization check and the landing check alike.
		{Name: "Operating model wrapped Committing:\\n  authorized.", Auth: "Committing:\n  authorized. Pushing: not authorized."},
		{Name: "Operating model answer wrapped inside not authorized", Auth: "Committing: authorized. Pushing: not\n  authorized."},
		{Name: "Operating model wrapped answer is the placeholder",
			Auth: "Committing:\n  <authorized / not authorized>. Pushing: not authorized.", Code: "CLAUDE_OPERATING_MODEL_AUTHORIZATION"},
		{Name: "Operating model wrapped Committing: authorized still needs a landing runbook", DropLanding: true,
			Auth: "Committing:\n  authorized. Pushing: not authorized.", Code: "LANDING_RUNBOOK_MISSING"},

		// Where writers share the main checkout (landing.worktrees in-place), the landing owner
		// lands with land --in-place.
		{Name: "in-place landing runs land --in-place", Landing: `{"branch":"main","worktrees":"in-place"}`, Runbook: inPlace},
		{Name: "in-place landing without --in-place", Landing: `{"branch":"main","worktrees":"in-place"}`,
			Runbook: filled, Code: "LANDING_RUNBOOK_INCOMPLETE"},
		{Name: "worktree project landing with land --in-place", Runbook: inPlace},

		// The manifest's landing object, read by land's own parser.
		{Name: "committing authorized without a landing object", NoLanding: true, Code: "LANDING_CONFIG_MISSING"},
		{Name: "no-commit shape without a landing object", NoLanding: true, DropLanding: true,
			Auth: "Committing: not authorized. Pushing: not authorized."},
		{Name: "landing object is a string", Landing: `"main"`, Code: "LANDING_CONFIG_INVALID", Absent: "LANDING_CONFIG_MISSING"},
		{Name: "landing object without a branch", Landing: `{"squash":false}`, Code: "LANDING_CONFIG_INVALID"},
		{Name: "landing branch is not a branch name", Landing: `{"branch":"main..next"}`, Code: "LANDING_CONFIG_INVALID"},
		{Name: "landing branch reads as an option", Landing: `{"branch":"-main"}`, Code: "LANDING_CONFIG_INVALID"},
		{Name: "landing squash is a string", Landing: `{"branch":"main","squash":"yes"}`, Code: "LANDING_CONFIG_INVALID"},
		{Name: "landing worktrees is unknown", Landing: `{"branch":"main","worktrees":"shared"}`, Code: "LANDING_CONFIG_INVALID"},
		{Name: "landing shell is unknown", Landing: `{"branch":"main","shell":"bash"}`, Code: "LANDING_CONFIG_INVALID"},
		{Name: "landing harness_timeout is a number", Landing: `{"branch":"main","harness_timeout":60}`, Code: "LANDING_CONFIG_INVALID"},
		{Name: "landing harness_timeout is not a duration", Landing: `{"branch":"main","harness_timeout":"an hour"}`, Code: "LANDING_CONFIG_INVALID"},
		{Name: "invalid landing object where committing is not authorized", Landing: `{"branch":""}`, DropLanding: true,
			Auth: "Committing: not authorized. Pushing: not authorized.", Code: "LANDING_CONFIG_INVALID"},
		{Name: "landing test_db whose drop names no worktree", Landing: `{"branch":"main","test_db":{"env":{"DB":"app_{id}"},"create":"createdb app_{id}","drop":"dropdb app"}}`, Code: "LANDING_CONFIG_INVALID"},
		{Name: "landing test_db every worktree would share", Landing: `{"branch":"main","test_db":{"env":{"DB":"app_test"}}}`, Code: "LANDING_CONFIG_INVALID"},
		{Name: "landing test_db with create and drop", Landing: `{"branch":"main","test_db":{"env":{"DB":"app_{id}"},"create":"createdb app_{id}","drop":"dropdb --if-exists app_{id}"}}`},
		{Name: "landing test_db as a file", Landing: `{"branch":"main","test_db":{"env":{"DATABASE_URL":"file:{dir}/test.db"}}}`},
		{Name: "landing object with every field", Landing: `{"branch":"trunk","squash":true,"worktrees":"new","shell":"sh","harness_timeout":"90m"}`},
		// shell cmd runs only on Windows, so the audit accepts it only there, as land does.
		{Name: "landing shell cmd", Landing: `{"branch":"main","shell":"cmd"}`, Code: cmdShellCode()},
		{Name: "landing object with shell sh and a seconds timeout", Landing: `{"branch":"release/2.x","shell":"sh","harness_timeout":"900s"}`},
		// isolation is Claude Code's, valid only where landings push; Codex rejects it.
		{Name: "landing isolation where pushing is not authorized", Landing: `{"branch":"main","worktrees":"isolation"}`,
			Code: "LANDING_ISOLATION_INVALID", CodexCode: "LANDING_CONFIG_INVALID"},
		{Name: "landing isolation where pushing is authorized", Landing: `{"branch":"main","worktrees":"isolation"}`, Auth: pushingAuth,
			CodexCode: "LANDING_CONFIG_INVALID"},

		{Name: "STATUS fact copied from the template is reported once",
			Status: strings.Replace(status, filledFact, templateFact, 1), Code: "STATUS_FACT_SHAPE", Absent: "STATUS_TEMPLATE_PLACEHOLDER"},
	}
	for i, wrapped := range hookWraps() {
		cases = append(cases, FillInCase{Name: fmt.Sprintf("Operating model hook placeholder wrapped after word %d", i+1),
			Operating: wrapped, Code: "CLAUDE_OPERATING_MODEL_PLACEHOLDER"})
	}
	// The whole STATUS template copied as it stands fails on every section it leaves to fill.
	for _, code := range []string{"STATUS_BASELINE_EMPTY", "STATUS_BLIND_SPOTS_EMPTY", "STATUS_FACT_SHAPE", "STATUS_FACT_EVIDENCE_NOT_COMMAND"} {
		cases = append(cases, FillInCase{Name: "STATUS copied verbatim from the template, " + code, Status: StatusTemplate, Code: code})
	}
	return cases
}

// operatingAfter adds items to the fixture's Operating model, after its last line.
func operatingAfter(items string) mutation {
	return sub("CLAUDE.md", `(  One landing owner serializes Git writes\.\n)`, "${1}"+literal(items))
}

// literal escapes text for use as a sub replacement.
func literal(text string) string { return strings.ReplaceAll(text, "$", "$$") }

// fillInMutation applies one shared control to the Claude fixture.
func fillInMutation(c FillInCase) mutation {
	var ms []mutation
	listed := `"` + LandingPath + `"`
	switch {
	case c.DropLanding:
		ms = append(ms, sub(manifestPath, `, `+listed, ""), unlink(LandingPath))
	case c.UnlistLanding:
		ms = append(ms, sub(manifestPath, `, `+listed, ""))
	case c.RemoveLanding:
		ms = append(ms, unlink(LandingPath))
	case c.RunbookPath != "":
		ms = append(ms, sub(manifestPath, listed, `"`+c.RunbookPath+`"`), unlink(LandingPath), write(c.RunbookPath, c.Runbook))
	case c.Runbook != "":
		ms = append(ms, write(LandingPath, c.Runbook))
	}
	landingField := `\n  "landing": ` + regexp.QuoteMeta(FixtureLandingObject) + `,`
	switch {
	case c.NoLanding:
		ms = append(ms, sub(manifestPath, landingField, ""))
	case c.Landing != "":
		ms = append(ms, sub(manifestPath, landingField, literal("\n  \"landing\": "+c.Landing+",")))
	}
	if c.Auth != "" {
		ms = append(ms, sub("CLAUDE.md", authLine, literal(c.Auth)))
	}
	if c.Tier != "" {
		ms = append(ms, sub("CLAUDE.md", `- \*\*Tier:\*\* none - local fixture[^\n]*`, literal(c.Tier)))
	}
	if c.Status != "" {
		ms = append(ms, write(statusFile, c.Status))
	}
	if c.RunShip != "" {
		ms = append(ms, sub("CLAUDE.md", `## Run and ship\n\n[^\n]*\n`, literal(c.RunShip)))
	}
	if c.Operating != "" {
		ms = append(ms, sub("CLAUDE.md", `(?s)## Operating model\n.*?\n\n(## Security posture)`, literal(c.Operating)+"\n${1}"))
	}
	return both(ms...)
}

func init() {
	for _, c := range FillInCases(".claude/scaffold-audit/scaffold-audit") {
		if c.Code == "" {
			passes = append(passes, passCase{c.Name, fillInMutation(c)})
		} else {
			cases = append(cases, failCase{c.Name, fillInMutation(c), c.Code})
		}
		if c.Absent != "" {
			absentCodes[c.Name] = c.Absent
		}
	}
	passes = append(passes,
		passCase{"operating model filled in from the template", operatingAfter(
			"- Model per task: label each agent (`name` `<short-task>-<model>`, `description` starting `[<model>]`).\n" +
				"- Writers: `git worktree add .worktrees/<task> -b agent/<task> main`. Session-start hook: not\n" +
				"  installed: instruction-only.\n" +
				"- Specialists: ui-expert (desktop UI); data-expert (storage). Each reads docs/agents/<name>.md first.\n" +
				"- At session start a cheap agent runs `.claude/scaffold-audit/scaffold-audit worktrees` read-only.\n" +
				"- `land <id> --commit <sha>` only after a squash.\n")},
		passCase{"operating model shared by both clients defines its audit variable", operatingAfter(
			"- Landing, with `<audit>` = `.claude/scaffold-audit/scaffold-audit` (Claude Code) or\n" +
				"  `.codex/scaffold-audit/scaffold-audit` (Codex): remove the worktree with\n" +
				"  `<audit> worktrees --clean --only <worktree path>`.\n" +
				"- At session start the landing owner runs `<audit> knowledge --quiet`.\n")},
		passCase{"operating model hook answered installed and observed", operatingAfter(
			"- Session-start hook: installed and observed.\n")},
		passCase{"operating model with no specialists yet", operatingAfter(
			"- Specialists: none yet. Create one, with its file, for recurring work in a distinct area.\n")},
		passCase{"operating model placeholder only in a comment", operatingAfter(
			"<!-- template: Specialists: <name> (<area>). Session-start hook: <installed and observed / not installed: instruction-only>. -->\n")},
		passCase{"tier full decided by a named human", both(fullSecurity,
			sub("CLAUDE.md", `(internet-facing fixture handling customer email)\.`, "${1}; decided by Sam, 2026-08-14."))},
	)
	cases = append(cases,
		failCase{"operating model keeps the session-start hook placeholder", operatingAfter(
			"- Session-start hook: <installed and observed / not\n  installed: instruction-only>.\n"), "CLAUDE_OPERATING_MODEL_PLACEHOLDER"},
		failCase{"operating model hook placeholder wrapped after its bracket", operatingAfter(
			"- Session-start hook: <installed\n  and observed / not installed: instruction-only>.\n"), "CLAUDE_OPERATING_MODEL_PLACEHOLDER"},
		failCase{"operating model keeps the specialists placeholder", operatingAfter(
			"- Specialists: <name> (<area>); <name> (<area>). Dispatch work in an area to its specialist;\n" +
				"  each reads docs/agents/<name>.md first.\n"), "CLAUDE_OPERATING_MODEL_PLACEHOLDER"},
		failCase{"operating model keeps a bold specialists name placeholder", operatingAfter(
			"- **Specialists:** <name> (desktop UI).\n"), "CLAUDE_OPERATING_MODEL_PLACEHOLDER"},
		failCase{"operating model keeps the area placeholder", operatingAfter(
			"- Specialists: ui-expert (<area>).\n"), "CLAUDE_OPERATING_MODEL_PLACEHOLDER"},
		failCase{"operating model keeps the audit placeholder", operatingAfter(
			"- At session start a cheap agent runs `<audit> worktrees` and `<audit> knowledge --quiet`.\n"), "CLAUDE_OPERATING_MODEL_PLACEHOLDER"},
		failCase{"tier full keeps the decider placeholders", both(fullSecurity,
			sub("CLAUDE.md", `(internet-facing fixture handling customer email)\.`, "${1}; decided by <human>, <date>.")), "SECURITY_NO_REASON"},
	)
}

// cmdShellCode is what the audit reports for landing.shell cmd on this host: nothing on
// Windows, LANDING_CONFIG_INVALID elsewhere.
func cmdShellCode() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "LANDING_CONFIG_INVALID"
}
