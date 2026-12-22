package codexaudit

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/knowledge"
	"github.com/DangerDay/agent-skills/tools/internal/landing"
	"github.com/DangerDay/agent-skills/tools/internal/scaffoldaudit"
	"github.com/DangerDay/agent-skills/tools/internal/secretscan"
	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

const controlSafety = "\n## Safety defaults\n- SD1: Preserve human work and unrelated dirty changes.\n- SD2: Do not read or echo secrets into context, logs, or commits.\n- SD3: Respect the user's authorization for destructive, paid, or external actions.\n"

const controlRunShip = "\n## Run and ship\nNot applicable: a local fixture that is never built, packaged, or released.\n"

const controlBacklogLine = "- Work queue: docs/BACKLOG.md. Queue each item there with its done-when check.\n"

const controlBoardLine = "- Work queue: agent-kanban (`.agent-kanban/agent-kanban`). Reconcile In flight at session start.\n"

const controlOperating = "\n## Operating model\n" + controlBacklogLine + "- Done means landed.\n  Committing: authorized. Pushing: not authorized.\n"

const controlTierLine = "- Tier: none - isolated local fixture with no network or sensitive data; decided by fixture author."

const controlInstructions = "Run `python tools/verify.py` before claiming completion.\n" + controlSafety + controlRunShip + controlOperating + "\n## Security posture\n" + controlTierLine + "\n"

// Codex writers use .worktrees/; its app keeps worktrees outside the project, so the Claude
// Code folder .claude/worktrees/ is not required here.
const controlGitignore = ".worktrees/\n.scratch/\n"

// control is one selftest case: files written over the baseline, files removed from it, and
// the failure codes and SKIP lines the audit must report (none: it must pass).
type control struct {
	name       string
	files      map[string]string
	codes      []string
	removeBase bool
	remove     []string
	skips      []string                // SKIP lines that must appear, by prefix
	absent     []string                // failure codes that must not appear
	lines      []string                // failure lines that must appear, as patterns of their start
	repo       bool                    // the fixture is a git repository (scaffoldaudit.GitRepoFixture)
	stage      *scaffoldaudit.ExecCase // staged into the repository after the files are written
}

// fillInControl applies one shared template control to the baseline, as the Claude selftest
// applies it to its own fixture.
func fillInControl(tc scaffoldaudit.FillInCase) control {
	c := control{name: tc.Name, files: map[string]string{}}
	manifest := controlFiles()[manifestPath]
	listed := `"` + scaffoldaudit.LandingPath + `"`
	switch {
	case tc.DropLanding:
		c.files[manifestPath] = strings.Replace(manifest, ","+listed, "", 1)
		c.remove = []string{scaffoldaudit.LandingPath}
	case tc.UnlistLanding:
		c.files[manifestPath] = strings.Replace(manifest, ","+listed, "", 1)
	case tc.RemoveLanding:
		c.remove = []string{scaffoldaudit.LandingPath}
	case tc.RunbookPath != "":
		c.files[manifestPath] = strings.Replace(manifest, listed, `"`+tc.RunbookPath+`"`, 1)
		c.remove = []string{scaffoldaudit.LandingPath}
		c.files[tc.RunbookPath] = tc.Runbook
	case tc.Runbook != "":
		c.files[scaffoldaudit.LandingPath] = tc.Runbook
	}
	landingField := `"landing":` + scaffoldaudit.FixtureLandingObject + `,`
	switch {
	case tc.NoLanding:
		c.files[manifestPath] = strings.Replace(manifestOf(c.files), landingField, "", 1)
	case tc.Landing != "":
		c.files[manifestPath] = strings.Replace(manifestOf(c.files), landingField, `"landing":`+tc.Landing+`,`, 1)
	}
	instructions := controlInstructions
	if tc.Auth != "" {
		instructions = strings.Replace(instructions, scaffoldaudit.FixtureAuth, tc.Auth, 1)
	}
	if tc.Tier != "" {
		instructions = strings.Replace(instructions, controlTierLine, tc.Tier, 1)
	}
	if tc.RunShip != "" {
		instructions = strings.Replace(instructions, controlRunShip, "\n"+tc.RunShip, 1)
	}
	if tc.Operating != "" {
		instructions = strings.Replace(instructions, controlOperating, "\n"+tc.Operating, 1)
	}
	if instructions != controlInstructions {
		c.files[instructionsPath] = instructions
	}
	if tc.Status != "" {
		c.files[defaultStatusPath] = tc.Status
	}
	code := tc.Code
	if tc.CodexCode != "" {
		code = tc.CodexCode
	}
	if code != "" {
		c.codes = []string{strings.Replace(code, "CLAUDE_", "INSTRUCTIONS_", 1)}
	}
	if tc.Absent != "" {
		c.absent = []string{strings.Replace(tc.Absent, "CLAUDE_", "INSTRUCTIONS_", 1)}
	}
	return c
}

// manifestOf is the manifest a control writes, the baseline's when it writes none.
func manifestOf(files map[string]string) string {
	if m, ok := files[manifestPath]; ok {
		return m
	}
	return controlFiles()[manifestPath]
}

func controlFiles() map[string]string {
	return map[string]string{
		scaffoldaudit.LandingPath:          scaffoldaudit.FillLanding(".codex/scaffold-audit/scaffold-audit"),
		".gitignore":                       controlGitignore,
		".codex/scaffold.json":             `{"harness_command":"python tools/verify.py","harness_entrypoint":"tools/verify.py","runbooks":["docs/runbooks/verify.md","docs/runbooks/landing.md"],"landing":` + scaffoldaudit.FixtureLandingObject + `,"security":{"tier":"none"}}`,
		"AGENTS.md":                        controlInstructions,
		"tools/verify.py":                  "print('RESULT: PASS')\n",
		"docs/runbooks/verify.md":          "From root run `python tools/verify.py`.\n",
		"docs/STATUS.md":                   validStatus,
		".codex/agents/domain-expert.toml": validAgent,
	}
}

func runSelftest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("scaffold-audit selftest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.String("root", "", "ignored: selftest always uses isolated temporary fixtures")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return 2
	}
	tmp, err := os.MkdirTemp("", "scaffold-audit-selftest-")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	defer os.RemoveAll(tmp)
	controls := []control{{name: "baseline fixture"}}
	for _, tc := range instructionDiscoveryCases() {
		c := control{name: tc.name, files: tc.files, removeBase: tc.removeBase}
		if tc.code != "" {
			c.codes = []string{tc.code}
		}
		controls = append(controls, c)
	}
	for _, tc := range statusVisibilityCases() {
		c := control{name: tc.name, files: map[string]string{"docs/STATUS.md": tc.content}}
		if tc.code != "" {
			c.codes = []string{tc.code}
		}
		controls = append(controls, c)
	}
	for _, tc := range agentReportingCases() {
		c := control{name: tc.name, files: map[string]string{".codex/agents/domain-expert.toml": tc.content}}
		if tc.code != "" {
			c.codes = []string{tc.code}
		}
		controls = append(controls, c)
	}
	for _, tc := range harnessBoundaryCases() {
		// Preserve security posture so each negative control targets command matching.
		instructions := strings.Replace(controlInstructions, "Run `python tools/verify.py` before claiming completion.", tc.content, 1)
		c := control{name: tc.name, files: map[string]string{"AGENTS.md": instructions, "docs/runbooks/verify.md": tc.content}}
		if tc.code != "" {
			c.codes = []string{"INSTRUCTIONS_NO_HARNESS", "RUNBOOK_NO_HARNESS"}
		}
		controls = append(controls, c)
	}
	// Template controls are shared with the Claude audit.
	for _, tc := range scaffoldaudit.FillInCases(".codex/scaffold-audit/scaffold-audit") {
		controls = append(controls, fillInControl(tc))
	}
	fullManifest := `{"harness_command":"python tools/verify.py","harness_entrypoint":"tools/verify.py","runbooks":["docs/runbooks/verify.md","docs/runbooks/landing.md"],"landing":` + scaffoldaudit.FixtureLandingObject + `,"security":{"tier":"full","command":"scaffold-audit secrets","runbook":"docs/runbooks/security-review.md"}}`
	fullStatus := strings.Replace(validStatus, "### Blind spots", "### Security surface\n- Fact: Local server accepts untrusted requests.\n  Evidence: `rg -n listen src`\n  Result: src/server.js:12.\n### Blind spots", 1)
	full := map[string]string{
		".codex/scaffold.json":                 fullManifest,
		"AGENTS.md":                            strings.Replace(controlInstructions, "Tier: none", "Tier: full", 1),
		"docs/STATUS.md":                       fullStatus,
		"docs/runbooks/security-review.md":     "Run `scaffold-audit secrets` from root.",
		".codex/agents/security-reviewer.toml": strings.ReplaceAll(validAgent, "domain-expert", "security-reviewer"),
	}
	controls = append(controls, control{name: "full security", files: full})
	aliasedReviewer := map[string]string{}
	for path, content := range full {
		if path == ".codex/agents/security-reviewer.toml" {
			path = ".codex/agents/auth-reviewer.toml"
		}
		aliasedReviewer[path] = content
	}
	controls = append(controls, control{name: "security reviewer has a different filename", files: aliasedReviewer})
	formatted := map[string]string{}
	for path, content := range full {
		formatted[path] = content
	}
	formatted["AGENTS.md"] = strings.Replace(full["AGENTS.md"], "## Security posture", "  ## Security   posture (agreed scope)", 1)
	formatted["docs/STATUS.md"] = strings.Replace(fullStatus, "### Security surface", "  ### Security   surface (local test server)", 1)
	controls = append(controls, control{name: "security headings allow normal Markdown formatting", files: formatted})
	for _, tc := range harnessBoundaryCases() {
		files := map[string]string{}
		for path, content := range full {
			files[path] = content
		}
		files["docs/runbooks/security-review.md"] = strings.ReplaceAll(tc.content, "python tools/verify.py", "scaffold-audit secrets")
		var codes []string
		if tc.code != "" {
			codes = []string{"SECURITY_RUNBOOK_NO_COMMAND"}
		}
		controls = append(controls, control{name: "security command: " + tc.name, files: files, codes: codes})
	}
	for _, tc := range []struct{ name, path, content, code string }{
		{"missing security decision", ".codex/scaffold.json", strings.Replace(fullManifest, `"tier":"full"`, `"tier":"unknown"`, 1), "MANIFEST_FIELD"},
		{"missing security posture", "AGENTS.md", "Run `python tools/verify.py`.", "SECURITY_POSTURE_MISSING"},
		{"mismatched security tier", "AGENTS.md", controlInstructions, "SECURITY_TIER_MISMATCH"},
		{"missing security surface", "docs/STATUS.md", validStatus, "SECURITY_SURFACE_MISSING"},
		{"empty security surface", "docs/STATUS.md", strings.Replace(validStatus, "### Blind spots", "### Security surface\n\n### Blind spots", 1), "SECURITY_SURFACE_EMPTY"},
		{"wrong security command", "docs/runbooks/security-review.md", "Run `scaffold-audit secrets-backup`.", "SECURITY_RUNBOOK_NO_COMMAND"},
		{"security filename without security identity", ".codex/agents/security-reviewer.toml", strings.ReplaceAll(validAgent, "domain-expert", "other-domain-expert"), "SECURITY_SPECIALIST_MISSING"},
		{"security result cannot restate evidence", "docs/STATUS.md", strings.Replace(fullStatus, "Result: src/server.js:12.", "Result: rg -n listen src", 1), "STATUS_FACT_EVIDENCE_NOT_COMMAND"},
	} {
		files := map[string]string{}
		for k, v := range full {
			files[k] = v
		}
		files[tc.path] = tc.content
		controls = append(controls, control{name: tc.name, files: files, codes: []string{tc.code}})
	}
	controls = append(controls,
		control{name: "none requires a reason", files: map[string]string{"AGENTS.md": "Run `python tools/verify.py`.\n## Security posture\nTier: none\n"}, codes: []string{"SECURITY_NO_REASON"}},
	)
	missingReviewer := map[string]string{}
	for k, v := range full {
		if k != ".codex/agents/security-reviewer.toml" {
			missingReviewer[k] = v
		}
	}
	controls = append(controls, control{name: "full requires security reviewer", files: missingReviewer, codes: []string{"SECURITY_SPECIALIST_MISSING"}})
	light := map[string]string{}
	for k, v := range missingReviewer {
		light[k] = strings.ReplaceAll(v, "full", "light")
	}
	controls = append(controls, control{name: "light without security reviewer", files: light})
	// The baseline manifest has no work_queue: the legitimate shape of every scaffold older
	// than the field, which keeps passing with no queue file checked.
	queueManifest := func(queue string) string {
		return strings.Replace(controlFiles()[manifestPath], `"security"`, `"work_queue":`+queue+`,"security"`, 1)
	}
	controls = append(controls,
		control{name: "backlog work queue declared, with its file", files: map[string]string{manifestPath: queueManifest(`"backlog"`), worktrees.BacklogFile: "# Backlog\n\n## In flight\n\n## Ready\n\n## Blocked\n"}},
		control{name: "undeclared work queue leaves a stray board unchecked", files: map[string]string{worktrees.BoardFile: "not the board contract"}},
		control{name: "work queue is not a known queue", files: map[string]string{manifestPath: queueManifest(`"kanban"`)}, codes: []string{"MANIFEST_FIELD"}},
		control{name: "work queue is not a string", files: map[string]string{manifestPath: queueManifest(`true`)}, codes: []string{"MANIFEST_FIELD"}},
		control{name: "work queue is null", files: map[string]string{manifestPath: queueManifest(`null`)}, codes: []string{"MANIFEST_FIELD"}},
		control{name: "backlog work queue declared without docs/BACKLOG.md", files: map[string]string{manifestPath: queueManifest(`"backlog"`)}, codes: []string{worktrees.CodeQueueMissing}},
		control{name: "backlog work queue path is a folder", files: map[string]string{manifestPath: queueManifest(`"backlog"`), worktrees.BacklogFile + "/README.md": "not the backlog\n"}, codes: []string{worktrees.CodeQueueMissing}},
	)
	boardInstructions := strings.Replace(controlInstructions, controlBacklogLine, controlBoardLine, 1)
	validBoard := `{"schema": 1, "lanes": {"in_flight": []}}`
	controls = append(controls,
		control{name: "agent-kanban work queue line on a board project", files: map[string]string{manifestPath: queueManifest(`"agent-kanban"`), "AGENTS.md": boardInstructions, worktrees.BoardFile: validBoard}},
		control{name: "override carries the operating model", files: map[string]string{"AGENTS.md": strings.Replace(controlInstructions, controlOperating, "", 1), "AGENTS.override.md": controlInstructions}},
		control{name: "gitignore paths anchored, without trailing slashes, with CRLF", files: map[string]string{".gitignore": "# agents\r\n/.worktrees\r\n.scratch\r\n"}},
		control{name: "override missing operating model", files: map[string]string{"AGENTS.override.md": strings.Replace(controlInstructions, controlOperating, "", 1)}, codes: []string{"INSTRUCTIONS_OPERATING_MODEL_MISSING"}},
		control{name: "operating model keeps the authorization placeholders", files: map[string]string{"AGENTS.md": strings.Replace(controlInstructions, "Committing: authorized. Pushing: not authorized.", "Committing: <authorized / not authorized>. Pushing: <authorized / not authorized>.", 1)}, codes: []string{"INSTRUCTIONS_OPERATING_MODEL_AUTHORIZATION"}},
		control{name: "operating model names the backlog on a board project", files: map[string]string{manifestPath: queueManifest(`"agent-kanban"`), worktrees.BoardFile: validBoard}, codes: []string{"INSTRUCTIONS_OPERATING_MODEL_WORK_QUEUE"}},
		control{name: "operating model names the board when work_queue is absent", files: map[string]string{"AGENTS.md": boardInstructions}, codes: []string{"INSTRUCTIONS_OPERATING_MODEL_WORK_QUEUE"}},
		control{name: "gitignore missing", remove: []string{".gitignore"}, codes: []string{"GITIGNORE_AGENT_PATHS"}},
		control{name: "gitignore lacks the worktree folder", files: map[string]string{".gitignore": ".scratch/\n"}, codes: []string{"GITIGNORE_AGENT_PATHS"}},
		control{name: "gitignore lacks the scratch folder", files: map[string]string{".gitignore": ".worktrees/\n"}, codes: []string{"GITIGNORE_AGENT_PATHS"}},
		control{name: "gitignore negates an agent path", files: map[string]string{".gitignore": controlGitignore + "!.scratch/\n"}, codes: []string{"GITIGNORE_AGENT_PATHS"}},
	)
	// The board contract controls are shared with the Claude audit, so both prove the same contract.
	for _, bc := range worktrees.BoardCases() {
		files := map[string]string{manifestPath: queueManifest(`"agent-kanban"`), "AGENTS.md": boardInstructions}
		for path, content := range bc.Files {
			files[path] = content
		}
		c := control{name: "agent-kanban queue: " + bc.Name, files: files}
		if bc.Code != "" {
			c.codes = []string{bc.Code}
		}
		controls = append(controls, c)
	}
	// The knowledge-file controls are shared with the Claude audit. Each runs with
	// knowledge_dir declared and the specialist wired to a valid file.
	knowledgeManifest := strings.Replace(controlFiles()[manifestPath], `"security"`, `"knowledge_dir":"docs/agents","security"`, 1)
	withKnowledge := func(extra map[string]string) map[string]string {
		files := map[string]string{
			manifestPath:                       knowledgeManifest,
			".codex/agents/domain-expert.toml": wiredAgent,
			"docs/agents/domain-expert.md":     knowledge.ValidFile(),
		}
		for path, content := range extra {
			files[path] = content
		}
		return files
	}
	for _, kc := range knowledge.Cases("domain-expert") {
		c := control{name: kc.Name, files: withKnowledge(kc.Files), remove: kc.Remove}
		if kc.Code != "" {
			c.codes = []string{kc.Code}
		}
		controls = append(controls, c)
	}
	knowledgeAt := func(dir string) string {
		return strings.Replace(controlFiles()[manifestPath], `"security"`, `"knowledge_dir":`+dir+`,"security"`, 1)
	}
	controls = append(controls,
		control{name: "knowledge: specialist with its knowledge file", files: withKnowledge(nil)},
		control{name: "knowledge: undeclared knowledge files are unchecked", files: map[string]string{"docs/agents/domain-expert.md": "# not checked\n"}},
		control{name: "knowledge: folder written with ./ and a trailing slash", files: withKnowledge(map[string]string{manifestPath: knowledgeAt(`"./docs/agents/"`)})},
		control{name: "knowledge: instructions name the file with backslashes", files: withKnowledge(map[string]string{
			".codex/agents/domain-expert.toml": strings.Replace(wiredAgent, "docs/agents/domain-expert.md", `docs\\agents\\domain-expert.md`, 1)})},
		control{name: "knowledge: declared folder with no specialists", files: withKnowledge(nil), remove: []string{".codex/agents/domain-expert.toml"}},
		control{name: "knowledge: knowledge_dir is not a string", files: withKnowledge(map[string]string{manifestPath: knowledgeAt(`["docs/agents"]`)}), codes: []string{"MANIFEST_FIELD"}},
		control{name: "knowledge: knowledge_dir escapes the project", files: withKnowledge(map[string]string{manifestPath: knowledgeAt(`"../agents"`)}), codes: []string{"PATH_INVALID"}},
		control{name: "knowledge: knowledge_dir is absolute", files: withKnowledge(map[string]string{manifestPath: knowledgeAt(`"/docs/agents"`)}), codes: []string{"PATH_INVALID"}},
		control{name: "knowledge: declared folder is missing", files: withKnowledge(map[string]string{manifestPath: knowledgeAt(`"docs/missing"`)}), codes: []string{knowledge.CodeMissing}},
		control{name: "knowledge: specialist without a knowledge file", files: withKnowledge(map[string]string{
			".codex/agents/other-expert.toml": strings.ReplaceAll(wiredAgent, "domain-expert", "other-expert")}), codes: []string{knowledge.CodeMissing}},
		control{name: "knowledge: instructions do not name the file", files: withKnowledge(map[string]string{
			".codex/agents/domain-expert.toml": strings.Replace(wiredAgent, "Before any work, read your knowledge file, docs/agents/domain-expert.md.\n", "", 1)}), codes: []string{knowledge.CodeNotWired}},
		control{name: "knowledge: file named only in a comment", files: withKnowledge(map[string]string{
			".codex/agents/domain-expert.toml": strings.Replace(wiredAgent, "Before any work, read your knowledge file, docs/agents/domain-expert.md.", "<!-- Before any work, read your knowledge file, docs/agents/domain-expert.md. -->", 1)}), codes: []string{knowledge.CodeNotWired}},
		control{name: "knowledge: no Learned field", files: withKnowledge(map[string]string{
			".codex/agents/domain-expert.toml": strings.Replace(wiredAgent, "Learned:", "Lessons", 1)}), codes: []string{knowledge.CodeNotWired}},
		control{name: "knowledge: Learned only in the description", files: withKnowledge(map[string]string{
			".codex/agents/domain-expert.toml": strings.Replace(strings.Replace(wiredAgent, "Learned:", "Lessons", 1), "Verify domain invariants.", "Learned: example only.", 1)}), codes: []string{knowledge.CodeNotWired}},
	)
	// Native-file controls the Go tests also cover; the shipped selftest proves them too.
	controls = append(controls,
		control{name: "manifest is not a JSON object", files: map[string]string{manifestPath: "[]"}, codes: []string{"MANIFEST_INVALID"}, skips: []string{"SKIP every other check:"}},
		control{name: "harness entrypoint is empty", files: map[string]string{"tools/verify.py": " \n"}, codes: []string{"FILE_EMPTY"}},
		control{name: "harness entrypoint with a UTF-8 BOM", files: map[string]string{"tools/verify.py": "\xEF\xBB\xBFprint('RESULT: PASS')\n"}},
		control{name: "specialist is not valid TOML", files: map[string]string{".codex/agents/domain-expert.toml": "invalid = ["}, codes: []string{"AGENT_TOML"}},
		control{name: "specialist lacks required fields", files: map[string]string{".codex/agents/domain-expert.toml": `name = "missing-fields"`}, codes: []string{"AGENT_FIELD"}},
		control{name: "two specialists share a name", files: map[string]string{".codex/agents/another.toml": validAgent}, codes: []string{"AGENT_DUPLICATE"}},
		control{name: "two specialists with distinct names", files: map[string]string{".codex/agents/other-expert.toml": strings.ReplaceAll(validAgent, "domain-expert", "other-expert")}},
		control{name: "status subsection outside Current verified state", files: map[string]string{"docs/STATUS.md": strings.Replace(strings.Replace(validStatus, baselineSection, "", 1), correctionsHeading, correctionsHeading+baselineSection, 1)}, codes: []string{"STATUS_MISPLACED"}},
		control{name: "status subsections in another order", files: map[string]string{"docs/STATUS.md": strings.Replace(strings.Replace(validStatus, blindSpotsSection, "", 1), baselineSection, blindSpotsSection+baselineSection, 1)}},
		control{name: "fact without evidence", files: map[string]string{"docs/STATUS.md": strings.Replace(validStatus, "  Evidence:", "  Notes:", 1)}, codes: []string{"STATUS_FACT"}},
	)
	// The shared document checks wait only on the file each half reads. An unrelated
	// earlier failure must not hide a broken Safety section or STATUS history, and a half
	// that cannot run says so in a SKIP line.
	noSafety := strings.Replace(controlInstructions, controlSafety, "", 1)
	omissionsAgent := strings.Replace(validAgent, omissionMarker, "Skipped:", 1)
	unreviewed := map[string]string{}
	for path, content := range missingReviewer {
		unreviewed[path] = content
	}
	unreviewed["AGENTS.md"] = strings.Replace(noSafety, "Tier: none", "Tier: full", 1)
	controls = append(controls,
		control{name: "missing security reviewer does not hide a missing Safety section", files: unreviewed, codes: []string{"SECURITY_SPECIALIST_MISSING", "INSTRUCTIONS_SAFETY_SECTION"}},
		control{name: "agent omissions failure does not hide a missing Safety section", files: map[string]string{".codex/agents/domain-expert.toml": omissionsAgent, "AGENTS.md": noSafety}, codes: []string{"AGENT_OMISSIONS", "INSTRUCTIONS_SAFETY_SECTION"}},
		control{name: "harness failure in the instructions does not hide a missing Safety section", files: map[string]string{"AGENTS.md": strings.Replace(noSafety, "Run `python tools/verify.py` before claiming completion.", "Run the checks.", 1)}, codes: []string{"INSTRUCTIONS_NO_HARNESS", "INSTRUCTIONS_SAFETY_SECTION"}},
		control{name: "agent omissions failure does not hide a broken status history", files: map[string]string{".codex/agents/domain-expert.toml": omissionsAgent, "docs/STATUS.md": strings.Replace(validStatus, "## Current verified state (mutable)", "## Current verified state", 1)}, codes: []string{"AGENT_OMISSIONS", "STATUS_CURRENT_STATE_MUTABLE"}},
		control{name: "missing instructions name the skipped instruction checks", removeBase: true, codes: []string{"FILE_MISSING"}, skips: []string{"SKIP Safety defaults, Run and ship, Operating model, landing runbook:"}},
		control{name: "status failing its own checks names the skipped status checks", files: map[string]string{"AGENTS.md": noSafety, "docs/STATUS.md": strings.Replace(validStatus, "### Blind spots\n", "", 1)}, codes: []string{"STATUS_SECTION", "INSTRUCTIONS_SAFETY_SECTION"}, skips: []string{"SKIP STATUS current state"}},
	)
	// The gitignore check asks git in a repository; a .gitignore alone is read as text.
	// The committed launcher and POSIX binaries keep their executable bit (shared with Claude).
	if scaffoldaudit.GitAvailable() {
		for _, ec := range scaffoldaudit.ExecCases(".codex/scaffold-audit", "codex") {
			ec := ec
			c := control{name: ec.Name, stage: &ec}
			if ec.Code != "" {
				c.codes = []string{ec.Code}
			}
			controls = append(controls, c)
		}
	}
	excluded := control{name: "gitignore: agent paths ignored only through .git/info/exclude", repo: true,
		files: map[string]string{".gitignore": "node_modules/\n", ".git/info/exclude": controlGitignore}}
	if !scaffoldaudit.GitAvailable() {
		excluded.name += " (no git: .gitignore alone)"
		excluded.codes = []string{"GITIGNORE_AGENT_PATHS"}
	}
	controls = append(controls, excluded,
		control{name: "gitignore: agent paths as trailing wildcards", files: map[string]string{".gitignore": "/.worktrees/**\n.scratch/*\n"}},
		control{name: "gitignore: repository ignoring the agent paths in .gitignore", repo: true},
		control{name: "gitignore: repository missing the scratch folder", repo: true, files: map[string]string{".gitignore": ".worktrees/\n"}, codes: []string{"GITIGNORE_AGENT_PATHS"}},
		control{name: "gitignore: repository negating an agent path", repo: true, files: map[string]string{".gitignore": controlGitignore + "!/.worktrees/\n"}, codes: []string{"GITIGNORE_AGENT_PATHS"}},
		control{name: "gitignore: a wildcard on a near-miss path", files: map[string]string{".gitignore": ".worktree/*\n.scratch/\n"}, codes: []string{"GITIGNORE_AGENT_PATHS"}},
		control{name: "runbooks holding no path report it once", files: map[string]string{manifestPath: strings.Replace(controlFiles()[manifestPath], `["docs/runbooks/verify.md","docs/runbooks/landing.md"]`, `[1,null]`, 1)},
			codes: []string{"PATH_INVALID"}, absent: []string{"LANDING_RUNBOOK_MISSING"}},
		// Failures from the shared checks carry their line, as the Claude report does.
		control{name: "shared failures name their line", files: map[string]string{
			scaffoldaudit.LandingPath: scaffoldaudit.FillLanding("<audit>"),
			"AGENTS.md":               strings.Replace(controlInstructions, scaffoldaudit.FixtureAuth, "Committing: authorized. Pushing: maybe.", 1)},
			codes: []string{"RUNBOOK_PLACEHOLDER", "INSTRUCTIONS_OPERATING_MODEL_AUTHORIZATION"},
			lines: []string{`FAIL RUNBOOK_PLACEHOLDER: docs/runbooks/landing\.md:\d+: `, `FAIL INSTRUCTIONS_OPERATING_MODEL_AUTHORIZATION: AGENTS\.md:\d+: `}},
	)
	failed := 0
	for i, c := range controls {
		root := filepath.Join(tmp, fmt.Sprint(i))
		files := controlFiles()
		for path, content := range c.files {
			files[path] = content
		}
		for _, path := range c.remove {
			delete(files, path)
		}
		if c.removeBase {
			delete(files, instructionsPath)
		}
		if c.repo {
			if err := scaffoldaudit.GitRepoFixture(root); err != nil {
				fmt.Fprintln(stderr, err)
				return 2
			}
		}
		for path, content := range files {
			name := filepath.Join(root, filepath.FromSlash(path))
			if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
				fmt.Fprintln(stderr, err)
				return 2
			}
			if err := os.WriteFile(name, []byte(content), 0644); err != nil {
				fmt.Fprintln(stderr, err)
				return 2
			}
		}
		if c.stage != nil {
			if err := scaffoldaudit.StageExecCase(root, *c.stage); err != nil {
				fmt.Fprintln(stderr, err)
				return 2
			}
		}
		got, skipped := Report(root)
		pass := len(got) == 0 && len(skipped) == 0
		if len(c.codes) > 0 {
			pass = true
			for _, code := range c.codes {
				if !strings.Contains(strings.Join(got, "\n"), "FAIL "+code+":") {
					pass = false
				}
			}
		}
		for _, prefix := range c.skips {
			if !strings.Contains("\n"+strings.Join(skipped, "\n"), "\n"+prefix) {
				pass = false
			}
		}
		for _, code := range c.absent {
			if strings.Contains(strings.Join(got, "\n"), "FAIL "+code+":") {
				pass = false
			}
		}
		for _, pattern := range c.lines {
			if !regexp.MustCompile(`(?m)^` + pattern).MatchString(strings.Join(got, "\n")) {
				pass = false
			}
		}
		if pass {
			fmt.Fprintf(stdout, "ok   %s\n", c.name)
		} else {
			failed++
			fmt.Fprintf(stdout, "FAIL %s: %v %v\n", c.name, got, skipped)
		}
	}
	fmt.Fprintf(stdout, "%d scaffold cases, %d failed\n", len(controls), failed)
	failed += scaffoldaudit.DocumentSelftest(stdout)
	failed += secretscan.Selftest(stdout)
	failed += worktrees.Selftest(stdout)
	failed += knowledge.Selftest(stdout)
	failed += landing.Selftest(stdout, codexProject)
	if failed > 0 {
		fmt.Fprintln(stdout, "SELFTEST: FAIL")
		return 1
	}
	fmt.Fprintln(stdout, "SELFTEST: PASS")
	return 0
}
