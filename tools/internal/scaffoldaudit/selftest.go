package scaffoldaudit

// The audit's own harness: negative and positive controls, runnable anywhere the binary is.
//
//	scaffold-audit selftest                    # this binary, in-process
//	scaffold-audit selftest --audit "<cmd>"    # any implementation, as a subprocess; repeatable
//
// Builds a minimal scaffold that passes, then breaks one requirement at a time and asserts the
// audit reports the expected code. A harness that has only ever reported PASS may be incapable
// of reporting anything else; this is the test that says otherwise. It also asserts the
// opposite: legitimate content the skill itself tells agents to write must still PASS, because
// an audit that rejects correct scaffolds gets edited to agree, and then proves nothing.
//
// The suite is implementation-agnostic: an implementation takes `--root <dir> --quiet` and
// prints `FAIL <CODE> ...` lines and a `SCAFFOLD: PASS|FAIL` verdict. The contract, not any
// one implementation, is the specification.

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"

	"github.com/DangerDay/agent-skills/tools/internal/knowledge"
	"github.com/DangerDay/agent-skills/tools/internal/landing"
	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

const statusFile = "docs/STATUS.md"

const fixtureClaude = `# Fixture

Run python tools/verify.py before claiming completion.

## Safety defaults (do not remove)

- **SD1 - human work.** Do not revert, reset, or discard human work.
- **SD2 - secrets.** Do not read or echo secrets into context, logs, or commits.
- **SD3 - irreversible actions.** No deploys, sends or purchases without explicit approval.

## Run and ship

Not applicable: a local fixture that is never built, packaged, or released.

## Operating model

- Work queue: docs/BACKLOG.md. Queue each item there with its done-when check.
- Done means landed: verified, then committed on main and pushed as authorized.
  Committing: authorized. Pushing: not authorized.
  One landing owner serializes Git writes.

## Security posture

- **Tier:** none - local fixture with no network, no secrets, no personal data; decided by the fixture author, 2026-08-14.
`

const fixtureStatus = `# Status - Fixture

## Current verified state (mutable - rewrite in place, never append)

Phase: milestone 0. Done means the harness distinguishes a regression from the baseline.

### Phase 0 baseline

3 tests pass, 1 pre-existing failure in test_legacy.

### Verified facts

- Fact: The harness separates a new regression from the pre-existing failure.
  Evidence: ` + "`python tools/verify.py`" + `
  Result: RESULT: PASS, exit 0, 1 known failure skipped
  Verified: 2026-08-14

### Landmines - do not undo

- test_legacy is skipped by marker, not deleted: it documents the pre-migration schema.

### Parked

### Blind spots - what the harness cannot see

- Rendering and layout. The harness asserts on text output only.

## Corrections log (append-only)

- Believed: the harness only ever exits 0 or 1.
  Actually: it exits 3 when a prerequisite is missing.
  Found by: ` + "`python tools/verify.py --dry-run`" + `
  Date: 2026-08-14
`

const fixtureManifest = `{
  "harness_command": "python tools/verify.py",
  "harness_entrypoint": "tools/verify.py",
  "runbooks": [".claude/commands/verify.md", "docs/runbooks/landing.md"],
  "landing": {"branch":"main"},
  "security": { "tier": "none" },
  "hook": { "event": "PostToolUse", "script": ".claude/hooks/verify-on-edit.ps1" }
}
`

const fixtureSettings = `{
  "hooks": {
    "PostToolUse": [
      { "matcher": "Edit|Write",
        "hooks": [ { "type": "command",
                     "command": "powershell -File .claude/hooks/verify-on-edit.ps1" } ] }
    ]
  }
}
`

var fixtureFiles = []struct{ rel, text string }{
	{"CLAUDE.md", fixtureClaude},
	{statusFile, fixtureStatus},
	{".claude/scaffold.json", fixtureManifest},
	{".claude/settings.json", fixtureSettings},
	{".claude/commands/verify.md", "# Verify\n\nFresh shell, repo root:\n\n    python tools/verify.py\n"},
	{".claude/hooks/verify-on-edit.ps1", "if ($changed) { python tools/verify.py }\n"},
	{".claude/agents/thing-expert.md", "---\nname: thing-expert\ndescription: Verify the fixture domain.\n---\n\n## Reporting contract\n\n" +
		"- **Did NOT do/check:** required, and \"nothing\" has to be defended.\n"},
	{LandingPath, FillLanding(".claude/scaffold-audit/scaffold-audit")},
	{"tools/verify.py", "print('RESULT: PASS')\n"},
	{".gitignore", "node_modules/\n.claude/worktrees/\n.worktrees/\n.scratch/\n"},
}

// -- mutations ------------------------------------------------------------------

type mutation func(root string) error

func buildFixture(root string) error {
	for _, f := range fixtureFiles {
		if err := write(f.rel, f.text)(root); err != nil {
			return err
		}
	}
	return nil
}

func fixturePath(root, rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }

// edit rewrites rel through fn and refuses a mutation that changed nothing: a case that does
// not mutate the fixture is a case that tests nothing.
func edit(root, rel string, fn func(string) (string, error)) error {
	path := fixturePath(root, rel)
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(raw)
	updated, err := fn(text)
	if err != nil {
		return err
	}
	if updated == text {
		return fmt.Errorf("mutation for %s changed nothing", rel)
	}
	return os.WriteFile(path, []byte(updated), 0o644)
}

func dropLine(rel, needle string) mutation {
	return func(root string) error {
		return edit(root, rel, func(t string) (string, error) {
			var kept []string
			for _, line := range strings.SplitAfter(t, "\n") {
				if !strings.Contains(line, needle) {
					kept = append(kept, line)
				}
			}
			return strings.Join(kept, ""), nil
		})
	}
}

// sub replaces the FIRST match of pattern (RE2 syntax) with repl, which may use ${1}.
func sub(rel, pattern, repl string) mutation {
	re := regexp.MustCompile(pattern)
	return func(root string) error {
		return edit(root, rel, func(t string) (string, error) {
			loc := re.FindStringSubmatchIndex(t)
			if loc == nil {
				return t, nil
			}
			var expanded []byte
			expanded = re.ExpandString(expanded, repl, t, loc)
			return t[:loc[0]] + string(expanded) + t[loc[1]:], nil
		})
	}
}

func appendTo(rel, extra string) mutation {
	return func(root string) error {
		return edit(root, rel, func(t string) (string, error) { return t + extra, nil })
	}
}

func unlink(rel string) mutation {
	return func(root string) error { return os.Remove(fixturePath(root, rel)) }
}

func truncate(rel string) mutation {
	return func(root string) error {
		return edit(root, rel, func(string) (string, error) { return "", nil })
	}
}

func write(rel, text string) mutation {
	return func(root string) error {
		path := fixturePath(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, []byte(text), 0o644)
	}
}

// writeUTF16 saves as PowerShell ISE or Notepad's "Unicode" would: BOM plus UTF-16LE.
func writeUTF16(rel, text string) mutation {
	return func(root string) error {
		var buf bytes.Buffer
		buf.Write([]byte{0xFF, 0xFE})
		for _, u := range utf16.Encode([]rune(text)) {
			var b [2]byte
			binary.LittleEndian.PutUint16(b[:], u)
			buf.Write(b[:])
		}
		return os.WriteFile(fixturePath(root, rel), buf.Bytes(), 0o644)
	}
}

// moveSectionAfterCorrections cuts a `### <heading>` block out of Current verified state and
// re-inserts it directly under the corrections log heading, so it sits outside Current
// verified state whatever else the fixture gains later.
func moveSectionAfterCorrections(headingPrefix string) mutation {
	return func(root string) error {
		return edit(root, statusFile, func(t string) (string, error) {
			lines := strings.SplitAfter(t, "\n")
			start := -1
			for i, l := range lines {
				if strings.HasPrefix(l, "### "+headingPrefix) {
					start = i
					break
				}
			}
			if start < 0 {
				return "", fmt.Errorf("fixture has no ### %s section", headingPrefix)
			}
			end := len(lines)
			for i := start + 1; i < len(lines); i++ {
				if strings.HasPrefix(lines[i], "### ") || strings.HasPrefix(lines[i], "## ") {
					end = i
					break
				}
			}
			block := strings.Join(lines[start:end], "")
			rest := append(append([]string{}, lines[:start]...), lines[end:]...)
			corr := -1
			for i, l := range rest {
				if strings.HasPrefix(l, "## Corrections log") {
					corr = i
					break
				}
			}
			if corr < 0 {
				return "", fmt.Errorf("fixture has no corrections log heading")
			}
			insertAt := corr + 1
			if insertAt < len(rest) && strings.TrimSpace(rest[insertAt]) == "" {
				insertAt++
			}
			out := strings.Join(rest[:insertAt], "") + block + "\n" + strings.Join(rest[insertAt:], "")
			return out, nil
		})
	}
}

func both(ms ...mutation) mutation {
	return func(root string) error {
		for _, m := range ms {
			if err := m(root); err != nil {
				return err
			}
		}
		return nil
	}
}

// Fixture rewired for a harness that lives behind a package script: the entrypoint is a
// manifest file the hook never names, so the hook has to carry the command itself.
var npmHarness = both(
	sub("CLAUDE.md", `python tools/verify\.py`, "npm run verify"),
	sub(".claude/scaffold.json", `"harness_command": "python tools/verify\.py"`, `"harness_command": "npm run verify"`),
	sub(".claude/scaffold.json", `"harness_entrypoint": "tools/verify\.py"`, `"harness_entrypoint": "package.json"`),
	sub(".claude/hooks/verify-on-edit.ps1", `python tools/verify\.py`, "npm run verify"),
	sub(".claude/commands/verify.md", `python tools/verify\.py`, "npm run verify"),
	write("package.json", `{"scripts": {"verify": "node verify.js"}}`+"\n"),
)

var stopHook = both(
	sub(".claude/scaffold.json", `"event": "PostToolUse"`, `"event": "Stop"`),
	sub(".claude/settings.json", `"PostToolUse": \[\n\s*\{ "matcher": "Edit\|Write",`, "\"Stop\": [\n      {"),
)

// Fixture raised to security tier full with every obligation met: the posture in CLAUDE.md,
// the surface as facts in STATUS.md, a runbook carrying the command, and a specialist.
var fullSecurity = both(
	sub(".claude/scaffold.json", `"security": \{ "tier": "none" \}`,
		`"security": { "tier": "full", "command": ".claude/scaffold-audit/scaffold-audit secrets", "runbook": ".claude/commands/security-review.md" }`),
	sub("CLAUDE.md", `- \*\*Tier:\*\* none - local fixture[^\n]*`,
		"- **Tier:** full - internet-facing fixture handling customer email.\n- **Exposure:** public internet."),
	sub(statusFile, `(### Landmines - do not undo\n)`,
		"### Security surface\n\n- Fact: The app listens on :8080.\n  Evidence: `rg -n listen src`\n  Result: src/server.js:12\n\n${1}"),
	write(".claude/commands/security-review.md",
		"# Security review\n\nFrom the repo root:\n\n    .claude/scaffold-audit/scaffold-audit secrets\n\nPASS means no secret shapes in the tree.\n"),
	write(".claude/agents/security-reviewer.md",
		"---\nname: security-reviewer\ndescription: Review the fixture security surface.\n---\n\n- **Did NOT do/check:** required.\n"),
)

// declareQueue writes the manifest's work_queue field; the baseline fixture has none, which is
// the legitimate shape of every scaffold older than the field.
func declareQueue(queue string) mutation {
	return sub(".claude/scaffold.json", `"security":`, `"work_queue": `+queue+`,`+"\n  "+`"security":`)
}

// boardLine is the Work queue item orchestration.md gives a board project, opening lines.
const boardLine = "- Work queue: agent-kanban (`.agent-kanban/agent-kanban`). Its summary is in context at session\n" +
	"  start: run no `list` (no hooks: `list --summary`); reconcile In flight."

var backlogLine = `- Work queue: docs/BACKLOG\.md\.[^\n]*`

// boardQueue declares the agent-kanban queue and writes its Work queue line, as bootstrap does.
var boardQueue = both(declareQueue(`"agent-kanban"`), sub("CLAUDE.md", backlogLine, boardLine))

const validBoard = `{"schema": 1, "lanes": {"in_flight": []}}`

func writeFiles(files map[string]string) mutation {
	return func(root string) error {
		for rel, text := range files {
			if err := write(rel, text)(root); err != nil {
				return err
			}
		}
		return nil
	}
}

// The board contract controls are shared with the Codex audit, so both binaries prove the
// same contract: each runs with the manifest declaring the agent-kanban work queue.
func init() {
	for _, bc := range worktrees.BoardCases() {
		m := both(boardQueue, writeFiles(bc.Files))
		if bc.Code == "" {
			passes = append(passes, passCase{"agent-kanban queue: " + bc.Name, m})
		} else {
			cases = append(cases, failCase{"agent-kanban queue: " + bc.Name, m, bc.Code})
		}
	}
}

type passCase struct {
	name string
	m    mutation
}

type failCase struct {
	name     string
	m        mutation
	expected string
}

// absentCodes maps a fail case's name to a code the audit must not also report, where the
// expected code already names the fault and a second one would report it twice.
var absentCodes = map[string]string{}

// Legitimate content that must still PASS.
var passes = []passCase{
	{"security reviewer identity differs from filename", both(fullSecurity,
		unlink(".claude/agents/security-reviewer.md"),
		write(".claude/agents/auth-reviewer.md", "---\nname: security-reviewer\ndescription: Review authorization boundaries.\n---\nDid NOT do/check: report omissions.\n"))},
	{"security reviewer has a custom native name", both(fullSecurity,
		sub(".claude/agents/security-reviewer.md", "name: security-reviewer", "name: application-security-expert"))},
	{"loose-list fact fields", sub(statusFile, "  Evidence: `python tools/verify.py`\\n  Result:", "\n    Evidence: `python tools/verify.py`\n    Result:")},
	{"loose-list security fact fields", both(fullSecurity, sub(statusFile, "  Evidence: `rg -n listen src`\\n  Result:", "\n    Evidence: `rg -n listen src`\n    Result:"))},
	{"authentication session fact", sub(statusFile, `- Fact: [^\n]+`, "- Fact: Logout revokes this session without affecting other authenticated sessions.")},
	{"session end product behavior", sub(statusFile, `- Fact: [^\n]+`, "- Fact: Authentication cookies expire at the end of session lifetime.")},
	{"evidence command with working directory context", sub(statusFile, "Evidence: `python tools/verify.py`", "Evidence: `python tools/verify.py` (from the project root)")},
	{"evidence command with introductory context", sub(statusFile, "Evidence: `python tools/verify.py`", "Evidence: From the project root, run `python tools/verify.py`.")},
	{"runbook command after comment", write(".claude/commands/verify.md", "<!-- old instructions --> Run `python tools/verify.py`.\n")},
	{"runbook command in fence with literal comment", write(".claude/commands/verify.md", "```sh\necho '<!--'\npython tools/verify.py\n```\n")},
	{"runbook command in tilde fence", write(".claude/commands/verify.md", "~~~sh\npython tools/verify.py\n~~~\n")},
	{"runbook command after inline literal comment", write(".claude/commands/verify.md", "Use `echo '<!--'` then `python tools/verify.py`.\n")},
	{"security command in fence", both(fullSecurity, write(".claude/commands/security-review.md", "```sh\n.claude/scaffold-audit/scaffold-audit secrets\n```\n"))},
	{"security headings allow normal Markdown formatting", both(fullSecurity,
		sub("CLAUDE.md", `## Security posture`, "  ## Security   posture (agreed scope)"),
		sub(statusFile, `### Security surface`, "  ### Security   surface (local test server)"))},
	{"no unnecessary specialists", unlink(".claude/agents/thing-expert.md")},
	{"verification without a hook", sub(".claude/scaffold.json", `,\n  "hook": [^\n]+`, "")},
	{"status after fenced example with comment", write(statusFile, "~~~markdown\n<!-- example\n~~~\n"+fixtureStatus)},
	{"status after longer fence closure", write(statusFile, "```markdown\nexample\n`````\n"+fixtureStatus)},
	{"landmine describing session mechanics",
		sub(statusFile, `(### Landmines - do not undo\n\n)`,
			"${1}- Hook registration loads at session start; a hook added in this session does "+
				"not fire until the human restarts. Keep the restart step in the runbook.\n")},
	{"sub-headings grouping verified facts",
		sub(statusFile, `### Verified facts\n`, "### Verified facts\n\n#### Harness\n")},
	{"fact with an indented continuation bullet",
		sub(statusFile, `  Verified: 2026-08-14\n`, "  Verified: 2026-08-14\n  - also holds on CI\n")},
	{"dated Phase 0 baseline heading",
		sub(statusFile, `### Phase 0 baseline`, "### Phase 0 baseline (2026-08-14, commit abc123)")},
	{"chronological words in prose, not headings",
		sub(statusFile, `(### Parked\n\n)`, "${1}- The history import is parked; the timeline view goes with it.\n")},
	{"harness behind a package script", npmHarness},
	{"Stop hook carrying the re-entry guard",
		both(stopHook, appendTo(".claude/hooks/verify-on-edit.ps1", "if ($input.stop_hook_active) { exit 0 }\n"))},
	{"hook command using an environment-variable path",
		sub(".claude/settings.json", `powershell -File \.claude/hooks/verify-on-edit\.ps1`,
			`powershell -File \"$$CLAUDE_PROJECT_DIR/.claude/hooks/verify-on-edit.ps1\"`)},
	{"second specialist that also reports omissions",
		write(".claude/agents/other-expert.md", "---\nname: other-expert\ndescription: Verify a distinct domain.\n---\n\n- **Did NOT do/check:** required.\n")},
	{"specialist with folded description and optional settings",
		write(".claude/agents/thing-expert.md", "---\nname: 'thing-expert'\ndescription: >-\n  Review domain behavior\n  and its invariants.\ntools: [Read, Glob]\nmodel: inherit\nexperimental:\n  cacheTtl: 1h\n---\nDid NOT do/check: report omissions.\n")},
	{"specialist with literal description and BOM",
		write(".claude/agents/thing-expert.md", "\ufeff---\r\nname: thing-expert\r\ndescription: |\r\n  Review the domain.\r\n---\r\nDid NOT do/check: report omissions.\r\n")},
	{"valid specialist with an uppercase extension",
		write(".claude/agents/REVIEWER.MD", "---\nname: reviewer\ndescription: Review the module.\n---\nDid NOT do/check: report omissions.\n")},
	{"corrections log entry mentioning a previous session",
		appendTo(statusFile, "- Believed: the previous session left the tree clean.\n"+
			"  Actually: two generated files were untracked.\n"+
			"  Found by: `git status --porcelain`\n  Date: 2026-08-15\n")},
	{"decoy Blind spots heading before current state",
		sub(statusFile, `## Current verified state`,
			"## Overview\n\n### Blind spots (of this document)\n\nSee below.\n\n## Current verified state")},
	{"heading with doubled space",
		sub(statusFile, `### Blind spots -`, "### Blind  spots -")},
	{"UTF-16 hook script",
		writeUTF16(".claude/hooks/verify-on-edit.ps1", "if ($changed) { python tools/verify.py }\n")},
	{"hook command split over PowerShell continuation lines",
		both(npmHarness, write(".claude/hooks/verify-on-edit.ps1", "if ($changed) {\n  npm `\n    run `\n    verify\n}\n"))},
	{"HTML comment beside real blind-spot content",
		sub(statusFile, `- Rendering and layout\.`, "<!-- keep current -->\n- Rendering and layout.")},
	{"HTML comment line inside Verified facts",
		sub(statusFile, `### Verified facts\n\n`, "### Verified facts\n\n<!-- one block per fact -->\n")},
	{"plus-sign bullets throughout",
		both(write("CLAUDE.md", strings.ReplaceAll(fixtureClaude, "- **SD", "+ **SD")),
			write(statusFile, strings.Replace(fixtureStatus, "- Fact:", "+ Fact:", 1)))},
	{"bold safety label with a colon",
		sub("CLAUDE.md", `- \*\*SD2 - secrets\.\*\* Do not read or echo secrets into context, logs, or commits\.`,
			"- **SD2:** Never read or echo secrets into context, logs, or commits.")},
	{"settings command with mixed slashes",
		sub(".claude/settings.json", `\.claude/hooks/verify-on-edit\.ps1`, `.claude\\hooks/verify-on-edit.ps1`)},
	{"runbook states the command as a sentence",
		sub(".claude/commands/verify.md", `    python tools/verify\.py`, "Then run python tools/verify.py.")},
	{"runbook writes the command with a ./ prefix",
		sub(".claude/commands/verify.md", `python tools/verify\.py`, "python ./tools/verify.py")},
	{"heading indented by two spaces",
		sub(statusFile, `## Current verified state`, "  ## Current verified state")},
	{"non-.md notes file among the specialists",
		write(".claude/agents/README.txt", "Specialists live here.\n")},
	{"security tier full with every obligation met", fullSecurity},
	{"security tier light without a specialist",
		both(fullSecurity,
			sub(".claude/scaffold.json", `"tier": "full"`, `"tier": "light"`),
			sub("CLAUDE.md", `\*\*Tier:\*\* full`, "**Tier:** light"),
			unlink(".claude/agents/security-reviewer.md"))},
	{"posture tier written without bold",
		sub("CLAUDE.md", `- \*\*Tier:\*\* none`, "- Tier: none")},
	{"run and ship points to a runbook",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "See [the ship runbook](docs/runbooks/ship.md).")},
	{"run and ship written as bullets",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`,
			"- Day to day: `npm start`, then open http://127.0.0.1:4310.\n- Release: `npm run dist`, owned by the desktop specialist; output in dist/.\n- Never ship: secrets, user data, personal files.")},
	{"run and ship heading with an ampersand and a suffix",
		sub("CLAUDE.md", `## Run and ship`, "  ## Run &  ship (desktop app)")},
	{"run and ship not applicable with a short reason",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "Not applicable: library, no releases.")},
	{"run and ship not applicable with the reason on the next line",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "Not applicable.\nThis is a library with no releases.")},
	{"run and ship is one short real command",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "Run: `make`.")},
	{"run and ship mentions TODO inside real content",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "- Release: `npm run dist`; the TODO list lives in docs/BACKLOG.md.")},
	{"run and ship is an ordered command",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "1. `make`\n2) `make install`")},
	{"run and ship is an inline code command",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "`make`")},
	{"run and ship has a separator and real content",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "---\nRun: `make`.")},
	{"run and ship has a reason after a formatted placeholder",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "1. `N/A`: library, no releases.")},
	{"blind spots answered with a defended none",
		sub(statusFile, `- Rendering and layout[^\n]*`, "- None known: output is plain text and the harness diffs all of it.")},
	{"backlog work queue declared, with its file",
		both(declareQueue(`"backlog"`), write("docs/BACKLOG.md", "# Backlog\n\n## In flight\n\n## Ready\n\n## Blocked\n"))},
	{"undeclared work queue leaves a stray board unchecked",
		write(".agent-kanban/board.json", "not the board contract")},
	{"operating model with Committing and Pushing on two lines",
		sub("CLAUDE.md", authLine, "Committing: authorized.\n  Pushing: not authorized.")},
	{"operating model with bold answer labels",
		sub("CLAUDE.md", authLine, "**Committing:** authorized. **Pushing**: not authorized.")},
	{"operating model answers with qualifiers and emphasis",
		sub("CLAUDE.md", authLine, "Committing: **Authorized** (local only, by path). Pushing: _NOT authorized_ - ask first.")},
	{"operating model answers in British spelling",
		sub("CLAUDE.md", authLine, "Committing: authorised. Pushing: not authorised.")},
	{"operating model answers as bullets",
		sub("CLAUDE.md", authLine, "\n- Committing: not authorized\n- Pushing: not authorized")},
	{"operating model mentions committing in prose",
		sub("CLAUDE.md", `(One landing owner)`, "When committing is authorized, ${1}")},
	{"operating model heading with a suffix and spacing",
		sub("CLAUDE.md", `## Operating model`, "  ## Operating   model (main session only)")},
	{"operating model work queue line wraps",
		sub("CLAUDE.md", `- Work queue: docs/BACKLOG\.md\.`, "- **Work queue:**\n  `docs/BACKLOG.md`.")},
	{"operating model names the backlog with backslashes",
		sub("CLAUDE.md", `docs/BACKLOG\.md\.`, "`docs\\BACKLOG.md`.")},
	{"operating model with the agent-kanban work queue line",
		both(boardQueue, write(".agent-kanban/board.json", validBoard))},
	{"gitignore paths without trailing slashes",
		write(".gitignore", ".claude/worktrees\n.worktrees\n.scratch\n")},
	{"gitignore paths anchored at the root",
		write(".gitignore", "/.claude/worktrees/\n/.worktrees\n/.scratch/\n")},
	{"gitignore paths at any depth, with comments and CRLF",
		write(".gitignore", "# agents\r\n**/.claude/worktrees/\r\n  .worktrees/  \r\n\r\n**/.scratch\r\n")},
	{"gitignore path negated then restored",
		write(".gitignore", ".claude/worktrees/\n.worktrees/\n!.worktrees/\n.worktrees/\n.scratch/\n")},
	{"gitignore with a UTF-8 BOM",
		write(".gitignore", "\ufeff.claude/worktrees/\n.worktrees/\n.scratch/\n")},
}

// authLine is the fixture's one-line Git authorization answer.
const authLine = `Committing: authorized\. Pushing: not authorized\.`

// One broken requirement each, and the code the audit must name.
var cases = []failCase{
	{"security filename without security identity", both(fullSecurity,
		sub(".claude/agents/security-reviewer.md", "name: security-reviewer", "name: domain-reviewer")), "SECURITY_SPECIALIST_MISSING"},
	{"specialist omission only in list-nested fence", write(".claude/agents/thing-expert.md", "---\nname: thing-expert\ndescription: Verify domain invariants.\n---\n- Report template:\n\n    ```text\n    Did NOT do/check:\n    ```\n"), "SPECIALIST_NO_OMISSIONS"},
	{"session diary in a fact", sub(statusFile, `- Fact: [^\n]+`, "- Fact: This session we fixed three bugs."), "STATUS_SESSION_LOG"},
	{"session diary with trailing time", sub(statusFile, `- Fact: [^\n]+`, "- Fact: We fixed three bugs this session."), "STATUS_SESSION_LOG"},
	{"session end note in prose", appendTo(statusFile, "\n## Notes\n\nSession end: fixed three bugs.\n"), "STATUS_SESSION_LOG"},
	{"instructions command only in comment", sub("CLAUDE.md", `Run python tools/verify\.py[^\n]*`, "<!-- Run python tools/verify.py -->"), "INSTRUCTIONS_NO_HARNESS"},
	{"runbook command only in comment", write(".claude/commands/verify.md", "<!-- python tools/verify.py -->"), "RUNBOOK_NO_HARNESS"},
	{"runbook command in commented fence", write(".claude/commands/verify.md", "<!--\n```sh\npython tools/verify.py\n```\n-->"), "RUNBOOK_NO_HARNESS"},
	{"runbook command in unclosed comment", write(".claude/commands/verify.md", "<!-- python tools/verify.py"), "RUNBOOK_NO_HARNESS"},
	{"runbook comment cannot join command fragments", write(".claude/commands/verify.md", "python tools/<!-- removed -->verify.py"), "RUNBOOK_NO_HARNESS"},
	{"security command only in comment", both(fullSecurity, write(".claude/commands/security-review.md", "<!-- .claude/scaffold-audit/scaffold-audit secrets -->")), "SECURITY_RUNBOOK_NO_COMMAND"},
	{"specialist missing frontmatter", write(".claude/agents/thing-expert.md", "Did NOT do/check: no identity.\n"), "SPECIALIST_FRONTMATTER"},
	{"specialist unclosed frontmatter", write(".claude/agents/thing-expert.md", "---\nname: thing-expert\ndescription: Review domain.\nDid NOT do/check: no closing delimiter.\n"), "SPECIALIST_FRONTMATTER"},
	{"specialist malformed YAML", write(".claude/agents/thing-expert.md", "---\nname: [unclosed\n---\nDid NOT do/check: omissions.\n"), "SPECIALIST_FRONTMATTER"},
	{"specialist duplicate YAML key", write(".claude/agents/thing-expert.md", "---\nname: first\nname: second\ndescription: Review.\n---\nDid NOT do/check: omissions.\n"), "SPECIALIST_FRONTMATTER"},
	{"specialist missing description", dropLine(".claude/agents/thing-expert.md", "description:"), "SPECIALIST_FIELD"},
	{"specialist nonstring name", sub(".claude/agents/thing-expert.md", "name: thing-expert", "name: [thing-expert]"), "SPECIALIST_FIELD"},
	{"specialist blank description", sub(".claude/agents/thing-expert.md", "description: Verify the fixture domain.", "description: ''"), "SPECIALIST_FIELD"},
	{"specialist reserved name separator", sub(".claude/agents/thing-expert.md", "name: thing-expert", "name: plugin:thing-expert"), "SPECIALIST_FIELD"},
	{"specialist duplicate native name", write(".claude/agents/duplicate.md", "---\nname: thing-expert\ndescription: Different filename, same native identity.\n---\nDid NOT do/check: omissions.\n"), "SPECIALIST_DUPLICATE"},
	{"specialist omissions only in frontmatter", write(".claude/agents/thing-expert.md", "---\nname: thing-expert\ndescription: 'Did NOT do/check: example only.'\n---\nReview the domain.\n"), "SPECIALIST_NO_OMISSIONS"},
	{"specialist omissions only in comment", sub(".claude/agents/thing-expert.md", "- \\*\\*Did NOT do/check:[^\\n]+", "<!-- Did NOT do/check: hidden example -->"), "SPECIALIST_NO_OMISSIONS"},
	{"specialist omissions only in fenced example", sub(".claude/agents/thing-expert.md", "- \\*\\*Did NOT do/check:[^\\n]+", "~~~markdown\nDid NOT do/check: example only.\n~~~"), "SPECIALIST_NO_OMISSIONS"},
	{"security result cannot restate evidence", both(fullSecurity,
		sub(statusFile, `Result: src/server.js:12`, "Result: rg -n listen src")), "STATUS_FACT_EVIDENCE_NOT_COMMAND"},
	{"instructions lack harness", dropLine("CLAUDE.md", "Run python tools/verify.py"), "INSTRUCTIONS_NO_HARNESS"},
	{"declared hook cannot be null", sub(".claude/scaffold.json", `"hook": [^\n]+`, `"hook": null`), "MANIFEST_FIELD"},
	{"status entirely commented out", write(statusFile, "<!--\n"+fixtureStatus+"-->\n"), "STATUS_CURRENT_STATE_HEADING"},
	{"status in long fence with shorter inner fence", write(statusFile, "````markdown\n```\n"+fixtureStatus+"```\n````\n"), "STATUS_CURRENT_STATE_HEADING"},
	{"status in mismatched fence", write(statusFile, "~~~markdown\n```\n"+fixtureStatus), "STATUS_CURRENT_STATE_HEADING"},
	{"status in unclosed comment", write(statusFile, "<!--\n"+fixtureStatus), "STATUS_CURRENT_STATE_HEADING"},
	{"runbook names backup script", write(".claude/commands/verify.md", "python tools/verify.py.backup"), "RUNBOOK_NO_HARNESS"},
	{"safety default removed", dropLine("CLAUDE.md", "SD2"), "CLAUDE_SAFETY_DEFAULT"},
	{"safety section removed", dropLine("CLAUDE.md", "## Safety defaults"), "CLAUDE_SAFETY_SECTION"},
	{"safety default is a bare label", sub("CLAUDE.md", `\*\*SD2[^\n]*`, "**SD2**"), "CLAUDE_SAFETY_DEFAULT"},
	{"run and ship section removed", dropLine("CLAUDE.md", "## Run and ship"), "CLAUDE_RUN_AND_SHIP_MISSING"},
	{"run and ship only in a comment",
		sub("CLAUDE.md", `## Run and ship\n\n[^\n]*`, "<!--\n## Run and ship\n\nNot applicable.\n-->"), "CLAUDE_RUN_AND_SHIP_MISSING"},
	{"run and ship only in a fenced example",
		sub("CLAUDE.md", `## Run and ship\n\n[^\n]*`, "```markdown\n## Run and ship\n\nNot applicable.\n```"), "CLAUDE_RUN_AND_SHIP_MISSING"},
	{"run and ship below level 2", sub("CLAUDE.md", `## Run and ship`, "### Run and ship"), "CLAUDE_RUN_AND_SHIP_MISSING"},
	{"run and ship empty", sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, ""), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only a placeholder",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "<how the user runs it, how releases are built, what never ships>"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only TODO",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "TODO"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only TBD",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "TBD."), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only FIXME",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "FIXME"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only XXX",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "XXX"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only a lowercase todo bullet",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "- todo"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only a bold TODO bullet",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "- **TODO**"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only N/A",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "N/A"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship says not applicable with no reason",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "Not applicable."), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only an ellipsis",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "..."), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only several placeholder tokens",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "- TODO / TBD\n- <release steps>\n- ..."), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only ordered placeholders",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "1. TODO\n2) TBD"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only inline code placeholders",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "`TODO`\n``TBD``"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only placeholders joined by plus",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "TODO + TBD"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only thematic breaks",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "---\n\n* * *\n\n_ _ _"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"run and ship holds only TODO and a thematic break",
		sub("CLAUDE.md", `Not applicable: a local fixture[^\n]*`, "TODO\n\n---"), "CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"operating model section removed", dropLine("CLAUDE.md", "## Operating model"), "CLAUDE_OPERATING_MODEL_MISSING"},
	{"operating model only in a comment",
		both(sub("CLAUDE.md", `## Operating model\n`, "<!--\n## Operating model\n"), sub("CLAUDE.md", `\n(## Security posture)`, "-->\n\n${1}")),
		"CLAUDE_OPERATING_MODEL_MISSING"},
	{"operating model only in a fenced example",
		both(sub("CLAUDE.md", `## Operating model\n`, "```markdown\n## Operating model\n"), sub("CLAUDE.md", `\n(## Security posture)`, "```\n\n${1}")),
		"CLAUDE_OPERATING_MODEL_MISSING"},
	{"operating model below level 2", sub("CLAUDE.md", `## Operating model`, "### Operating model"), "CLAUDE_OPERATING_MODEL_MISSING"},
	{"operating model keeps the authorization placeholders",
		sub("CLAUDE.md", authLine, "Committing: <authorized / not authorized>. Pushing: <authorized / not authorized>."),
		"CLAUDE_OPERATING_MODEL_AUTHORIZATION"},
	{"operating model keeps the placeholder without brackets",
		sub("CLAUDE.md", authLine, "Committing: authorized / not authorized. Pushing: not authorized."),
		"CLAUDE_OPERATING_MODEL_AUTHORIZATION"},
	{"operating model Committing answer empty",
		sub("CLAUDE.md", authLine, "Committing: . Pushing: not authorized."), "CLAUDE_OPERATING_MODEL_AUTHORIZATION"},
	{"operating model Pushing answer empty at end of line",
		sub("CLAUDE.md", authLine, "Committing: authorized. Pushing:"), "CLAUDE_OPERATING_MODEL_AUTHORIZATION"},
	{"operating model answer is neither",
		sub("CLAUDE.md", authLine, "Committing: unauthorized. Pushing: not authorized."), "CLAUDE_OPERATING_MODEL_AUTHORIZATION"},
	{"operating model has no Pushing answer",
		sub("CLAUDE.md", authLine, "Committing: authorized."), "CLAUDE_OPERATING_MODEL_AUTHORIZATION"},
	{"operating model Committing answer only in a comment",
		sub("CLAUDE.md", authLine, "<!-- Committing: authorized. --> Pushing: not authorized."), "CLAUDE_OPERATING_MODEL_AUTHORIZATION"},
	{"operating model Committing answer outside the section",
		both(sub("CLAUDE.md", authLine, "Pushing: not authorized."),
			sub("CLAUDE.md", `(Not applicable: a local fixture[^\n]*)`, "${1}\nCommitting: authorized.")),
		"CLAUDE_OPERATING_MODEL_AUTHORIZATION"},
	{"operating model has no work queue line", dropLine("CLAUDE.md", "- Work queue:"), "CLAUDE_OPERATING_MODEL_WORK_QUEUE"},
	{"operating model names the backlog on a board project",
		both(declareQueue(`"agent-kanban"`), write(".agent-kanban/board.json", validBoard)), "CLAUDE_OPERATING_MODEL_WORK_QUEUE"},
	{"operating model names the board when work_queue is absent",
		sub("CLAUDE.md", backlogLine, boardLine), "CLAUDE_OPERATING_MODEL_WORK_QUEUE"},
	{"operating model names the board when work_queue is backlog",
		both(declareQueue(`"backlog"`), write("docs/BACKLOG.md", "# Backlog\n"), sub("CLAUDE.md", backlogLine, boardLine)),
		"CLAUDE_OPERATING_MODEL_WORK_QUEUE"},
	{"operating model keeps a stale backlog line beside the board line",
		both(boardQueue, write(".agent-kanban/board.json", validBoard),
			sub("CLAUDE.md", `(- Done means landed)`, "- Work queue: docs/BACKLOG.md, as before.\n${1}")),
		"CLAUDE_OPERATING_MODEL_WORK_QUEUE"},
	{"gitignore missing", unlink(".gitignore"), "GITIGNORE_AGENT_PATHS"},
	{"gitignore lacks the Claude worktree folder", dropLine(".gitignore", ".claude/worktrees/"), "GITIGNORE_AGENT_PATHS"},
	{"gitignore lacks the scratch folder", dropLine(".gitignore", ".scratch/"), "GITIGNORE_AGENT_PATHS"},
	{"gitignore names a path only in a comment",
		sub(".gitignore", `(?m)^\.worktrees/$`, "# .worktrees/"), "GITIGNORE_AGENT_PATHS"},
	{"gitignore negates an agent path", appendTo(".gitignore", "!/.worktrees/\n"), "GITIGNORE_AGENT_PATHS"},
	{"gitignore has a near-miss path", sub(".gitignore", `(?m)^\.worktrees/$`, ".worktree/"), "GITIGNORE_AGENT_PATHS"},
	{"blind spots hold only formatted placeholders",
		sub(statusFile, `- Rendering and layout[^\n]*`, "1. `TBD`\n\n---"), "STATUS_BLIND_SPOTS_EMPTY"},
	{"baseline holds only formatted placeholders",
		sub(statusFile, `3 tests pass, 1 pre-existing failure in test_legacy\.`, "1) `TODO` + TBD\n\n---"), "STATUS_BASELINE_EMPTY"},
	{"blind spots hold only TBD",
		sub(statusFile, `- Rendering and layout[^\n]*`, "- TBD"), "STATUS_BLIND_SPOTS_EMPTY"},
	{"baseline holds only TODO",
		sub(statusFile, `3 tests pass, 1 pre-existing failure in test_legacy\.`, "TODO"), "STATUS_BASELINE_EMPTY"},
	{"current state not marked mutable",
		sub(statusFile, `## Current verified state \([^)]*\)`, "## Current verified state"), "STATUS_CURRENT_STATE_MUTABLE"},
	{"current state heading gone",
		sub(statusFile, `## Current verified state[^\n]*`, "## Where things are at"), "STATUS_CURRENT_STATE_HEADING"},
	{"session-end note appended",
		appendTo(statusFile, "\n## Session end 2026-08-14 - where to pick up\n\nRan out of time.\n"), "STATUS_SESSION_LOG"},
	{"chronological Log section appended", appendTo(statusFile, "\n## Log\n\n- (init) repo set up.\n"), "STATUS_SESSION_LOG"},
	{"dated milestone heading appended",
		appendTo(statusFile, "\n## MILESTONE 0 PASSED - 2026-08-12\n\nThe loop closed.\n"), "STATUS_SESSION_LOG"},
	{"drift-sweep history appended",
		appendTo(statusFile, "\n## Drift sweep\n\nCorrected this pass: three files.\n"), "STATUS_SESSION_LOG"},
	{"session narrative in current-state prose",
		sub(statusFile, `(Phase: milestone 0\.)`, "${1} This session we fixed three bugs and started on the hook."), "STATUS_SESSION_LOG"},
	{"session narrative dressed as a landmine heading",
		sub(statusFile, `### Landmines - do not undo`, "### Landmines - session end 2026-08-14"), "STATUS_SESSION_LOG"},
	{"session narrative as a sub-heading inside Landmines",
		sub(statusFile, `(### Landmines - do not undo\n\n)`, "${1}#### Done this session\n\n- x\n\n"), "STATUS_SESSION_LOG"},
	{"baseline heading removed", sub(statusFile, `### Phase 0 baseline`, "### Where we started"), "STATUS_BASELINE_MISSING"},
	{"baseline emptied",
		sub(statusFile, `3 tests pass, 1 pre-existing failure in test_legacy\.\n`, ""), "STATUS_BASELINE_EMPTY"},
	{"baseline moved outside current state", moveSectionAfterCorrections("Phase 0 baseline"), "STATUS_BASELINE_MISPLACED"},
	{"blind spots heading removed", sub(statusFile, `### Blind spots[^\n]*`, "### Things it might miss"), "STATUS_BLIND_SPOTS_MISSING"},
	{"blind spots emptied", dropLine(statusFile, "Rendering and layout"), "STATUS_BLIND_SPOTS_EMPTY"},
	{"blind spots still holds the template placeholder",
		sub(statusFile, `- Rendering and layout\. The harness asserts on text output only\.`,
			"<!-- fill in -->\n- <what the loop cannot detect>"), "STATUS_BLIND_SPOTS_EMPTY"},
	{"blind spots moved outside current state", moveSectionAfterCorrections("Blind spots"), "STATUS_BLIND_SPOTS_MISPLACED"},
	{"corrections log removed", sub(statusFile, `## Corrections log[^\n]*`, "## Notes"), "STATUS_CORRECTIONS_MISSING"},
	{"corrections log not append-only",
		sub(statusFile, `## Corrections log \(append-only\)`, "## Corrections log"), "STATUS_CORRECTIONS_APPEND_ONLY"},
	{"correction entry missing Found by", dropLine(statusFile, "Found by:"), "STATUS_CORRECTION_ENTRY_SHAPE"},
	{"fact evidence is copied output, not a command",
		sub(statusFile, "Evidence: `python tools/verify\\.py`", "Evidence: RESULT: PASS in the log"), "STATUS_FACT_EVIDENCE_NOT_COMMAND"},
	{"fact evidence duplicates the result",
		sub(statusFile, `Result: RESULT: PASS[^\n]*`, "Result: python tools/verify.py"), "STATUS_FACT_EVIDENCE_NOT_COMMAND"},
	{"fact has no evidence", dropLine(statusFile, "Evidence:"), "STATUS_FACT_SHAPE"},
	{"fact has no result", dropLine(statusFile, "Result:"), "STATUS_FACT_SHAPE"},
	{"prose claim inside Verified facts",
		sub(statusFile, `### Verified facts\n`, "### Verified facts\n\nThe log confirms the marker fires.\n"), "STATUS_FACTS_PROSE"},
	{"claim disguised as a sentence-shaped heading",
		sub(statusFile, `### Verified facts\n`, "### Verified facts\n\n#### The harness works on CI and the deploy is green.\n"), "STATUS_FACTS_PROSE"},
	{"claim disguised as a deeper heading",
		sub(statusFile, `### Verified facts\n`, "### Verified facts\n\n###### Also coverage is 100% and nothing is flaky\n"), "STATUS_FACTS_PROSE"},
	{"verified facts section removed", sub(statusFile, `### Verified facts`, "### Things we know"), "STATUS_FACTS_MISSING"},
	{"verified facts section has no facts",
		sub(statusFile, `(?ms)^- Fact:.*?Verified: 2026-08-14\n`, ""), "STATUS_FACTS_EMPTY"},
	{"verified facts moved outside current state", moveSectionAfterCorrections("Verified facts"), "STATUS_FACTS_MISPLACED"},
	{"STATUS.md missing", unlink(statusFile), "STATUS_MISSING"},
	{"CLAUDE.md missing", unlink("CLAUDE.md"), "CLAUDE_MISSING"},
	{"hook script deleted", unlink(".claude/hooks/verify-on-edit.ps1"), "HOOK_SCRIPT_MISSING"},
	{"hook script empty", truncate(".claude/hooks/verify-on-edit.ps1"), "HOOK_SCRIPT_EMPTY"},
	{"hook not registered in settings", unlink(".claude/settings.json"), "HOOK_NOT_CONFIGURED"},
	{"settings.json unparseable", sub(".claude/settings.json", `^\{`, "{,"), "HOOK_SETTINGS_INVALID"},
	{"registered command points elsewhere", sub(".claude/settings.json", `verify-on-edit\.ps1`, "other.ps1"), "HOOK_NOT_REGISTERED"},
	{"PostToolUse hook has no matcher",
		sub(".claude/settings.json", `"matcher": "Edit\|Write",`, `"matcher": "",`), "HOOK_NO_MATCHER"},
	{"hook never invokes the harness",
		sub(".claude/hooks/verify-on-edit.ps1", `python tools/verify\.py`, "Write-Host ok"), "HOOK_NO_HARNESS"},
	{"package-script hook that drops the command",
		both(npmHarness, sub(".claude/hooks/verify-on-edit.ps1", `npm run verify`, "npm run lint")), "HOOK_NO_HARNESS"},
	{"hook names the command only in a comment",
		both(npmHarness, write(".claude/hooks/verify-on-edit.ps1", "# TODO: wire up npm run verify here\nWrite-Host ok\n")), "HOOK_NO_HARNESS"},
	{"hook names the entrypoint only in a block comment",
		write(".claude/hooks/verify-on-edit.ps1", "<# someday call tools/verify.py #>\nWrite-Host ok\n"), "HOOK_NO_HARNESS"},
	{"hook runs a longer command that merely starts with the harness command",
		both(npmHarness, sub(".claude/hooks/verify-on-edit.ps1", `npm run verify`, "npm run verify:quick")), "HOOK_NO_HARNESS"},
	{"settings hooks is a list, not an object",
		sub(".claude/settings.json", `(?s)"hooks": \{.*\}\s*\}\s*$`, `"hooks": ["x"] }`), "HOOK_SETTINGS_INVALID"},
	{"settings top level is a list", write(".claude/settings.json", "[]\n"), "HOOK_SETTINGS_INVALID"},
	{"matcher is a list, not a string",
		sub(".claude/settings.json", `"matcher": "Edit\|Write"`, `"matcher": ["Edit"]`), "HOOK_NO_MATCHER"},
	{"runbooks is a bare string",
		sub(".claude/scaffold.json", `"runbooks": \[[^\]]*\]`, `"runbooks": ".claude/commands/verify.md"`), "MANIFEST_FIELD"},
	{"Stop hook without re-entry guard", stopHook, "HOOK_NO_REENTRY_GUARD"},
	{"specialist without omissions field", dropLine(".claude/agents/thing-expert.md", "Did NOT do/check"), "SPECIALIST_NO_OMISSIONS"},

	{"runbook missing", unlink(".claude/commands/verify.md"), "FILE_MISSING"},
	{"runbook empty", truncate(".claude/commands/verify.md"), "FILE_EMPTY"},
	{"harness entrypoint missing", unlink("tools/verify.py"), "FILE_MISSING"},
	{"runbook lacks the harness command",
		sub(".claude/commands/verify.md", `python tools/verify\.py`, "make verify"), "RUNBOOK_NO_HARNESS"},
	// A failure message quotes audited content; a non-ASCII heading must not kill the report
	// on a cp1252 console.
	{"non-ASCII session-log heading",
		appendTo(statusFile, "\n## \u2705 MILESTONE 0 PASSED \u2014 2026-08-12\n\nThe loop closed.\n"), "STATUS_SESSION_LOG"},
	{"manifest missing", unlink(".claude/scaffold.json"), "MANIFEST_MISSING"},
	{"manifest unparseable", sub(".claude/scaffold.json", `^\{`, "{,"), "MANIFEST_INVALID"},
	{"manifest field missing", dropLine(".claude/scaffold.json", `"harness_entrypoint"`), "MANIFEST_FIELD"},
	{"runbooks list holds non-strings",
		sub(".claude/scaffold.json", `"runbooks": \[[^\]]*\]`, `"runbooks": [1, null]`), "MANIFEST_FIELD"},
	{"hook event in the wrong case",
		both(sub(".claude/scaffold.json", `"event": "PostToolUse"`, `"event": "posttooluse"`),
			sub(".claude/settings.json", `"PostToolUse"`, `"posttooluse"`)), "MANIFEST_FIELD"},
	{"status_file escaping the project",
		sub(".claude/scaffold.json", `"hook":`, `"status_file": "../outside.md", "hook":`), "MANIFEST_FIELD"},
	{"safety defaults only inside a code fence",
		write("CLAUDE.md", "# Fixture\n\n## Safety defaults (do not remove)\n\n```markdown\n"+
			"- **SD1 - human work.** Do not revert, reset, or discard human work.\n"+
			"- **SD2 - secrets.** Do not read or echo secrets into context, logs, or commits.\n"+
			"- **SD3 - irreversible actions.** No deploys, sends or purchases without explicit approval.\n```\n"),
		"CLAUDE_SAFETY_DEFAULT"},
	{"safety defaults only inside an HTML comment",
		write("CLAUDE.md", "# Fixture\n\n## Safety defaults (do not remove)\n\n<!--\n"+
			"- **SD1 - human work.** Do not revert, reset, or discard human work.\n"+
			"- **SD2 - secrets.** Do not read or echo secrets into context, logs, or commits.\n"+
			"- **SD3 - irreversible actions.** No deploys, sends or purchases without explicit approval.\n-->\n"),
		"CLAUDE_SAFETY_DEFAULT"},
	{"one bullet naming every safety default",
		write("CLAUDE.md", "# Fixture\n\n## Safety defaults (do not remove)\n\n"+
			"- SD1, SD2 and SD3: see docs/safety.md for the full text of each default.\n"),
		"CLAUDE_SAFETY_DEFAULT"},
	{"blind spots body is only a multi-line comment",
		sub(statusFile, `- Rendering and layout\. The harness asserts on text output only\.`,
			"<!--\n- Rendering and layout.\n-->"), "STATUS_BLIND_SPOTS_EMPTY"},
	{"blind spots body is only a bare heading",
		sub(statusFile, `- Rendering and layout\. The harness asserts on text output only\.`, "#### None"),
		"STATUS_BLIND_SPOTS_EMPTY"},
	{"second Verified facts section hiding prose",
		sub(statusFile, `(### Landmines - do not undo\n)`,
			"### Verified facts\n\nThe deploy is green and nothing is flaky.\n\n${1}"), "STATUS_FACTS_PROSE"},
	{"result restates the evidence in another case",
		sub(statusFile, `Result: RESULT: PASS[^\n]*`, "Result: PYTHON tools/verify.py"), "STATUS_FACT_EVIDENCE_NOT_COMMAND"},
	{"current state marked non-mutable",
		sub(statusFile, `\(mutable - rewrite in place, never append\)`, "(non-mutable, append below)"),
		"STATUS_CURRENT_STATE_MUTABLE"},
	{"Stop guard only in a comment",
		both(stopHook, write(".claude/hooks/verify-on-edit.ps1",
			"# TODO: honour stop_hook_active\nif ($changed) { python tools/verify.py }\n")), "HOOK_NO_REENTRY_GUARD"},
	{"Stop guard as part of a longer identifier",
		both(stopHook, appendTo(".claude/hooks/verify-on-edit.ps1", "$not_stop_hook_active_yet = 1\n")),
		"HOOK_NO_REENTRY_GUARD"},
	{"registered command is a backup copy of the hook",
		sub(".claude/settings.json", `verify-on-edit\.ps1`, "verify-on-edit.ps1.bak"), "HOOK_NOT_REGISTERED"},
	{"hook names a longer file containing the entrypoint name",
		sub(".claude/hooks/verify-on-edit.ps1", `python tools/verify\.py`, "python tools/reverify.pyc"), "HOOK_NO_HARNESS"},
	{"specialist with an uppercase extension lacking the field",
		write(".claude/agents/REVIEWER.MD", "# reviewer\n\nReviews things.\n"), "SPECIALIST_NO_OMISSIONS"},
	{"security decision missing from the manifest", dropLine(".claude/scaffold.json", `"security"`), "MANIFEST_FIELD"},
	{"security tier is not a known tier",
		sub(".claude/scaffold.json", `"tier": "none"`, `"tier": "maybe"`), "MANIFEST_FIELD"},
	{"tier light without command or runbook",
		sub(".claude/scaffold.json", `"tier": "none"`, `"tier": "light"`), "MANIFEST_FIELD"},
	{"security posture missing from CLAUDE.md",
		dropLine("CLAUDE.md", "## Security posture"), "SECURITY_POSTURE_MISSING"},
	{"posture has no Tier line", dropLine("CLAUDE.md", "Tier:"), "SECURITY_POSTURE_MISSING"},
	{"posture tier only inside a code fence",
		sub("CLAUDE.md", `- \*\*Tier:\*\* none - local fixture[^\n]*`, "```\n- **Tier:** none - example\n```"),
		"SECURITY_POSTURE_MISSING"},
	{"tier disagrees between manifest and CLAUDE.md",
		both(fullSecurity, sub("CLAUDE.md", `\*\*Tier:\*\* full`, "**Tier:** light")), "SECURITY_TIER_MISMATCH"},
	{"tier none without a reason",
		sub("CLAUDE.md", `- \*\*Tier:\*\* none - local fixture[^\n]*`, "- **Tier:** none"), "SECURITY_NO_REASON"},
	{"tier full without a Security surface",
		both(fullSecurity, sub(statusFile, `### Security surface`, "### Surface notes")), "SECURITY_SURFACE_MISSING"},
	{"Security surface outside current state",
		both(fullSecurity, moveSectionAfterCorrections("Security surface")), "SECURITY_SURFACE_MISSING"},
	{"Security surface without facts",
		both(fullSecurity, sub(statusFile, `(?ms)^- Fact: The app listens.*?Result: src/server\.js:12\n`,
			"The app listens on 8080.\n")), "SECURITY_SURFACE_EMPTY"},
	{"security runbook missing",
		both(fullSecurity, unlink(".claude/commands/security-review.md")), "FILE_MISSING"},
	{"security runbook lacks the command",
		both(fullSecurity, sub(".claude/commands/security-review.md", `scaffold-audit/scaffold-audit secrets`, "scaffold-audit/scaffold-audit")),
		"SECURITY_RUNBOOK_NO_COMMAND"},
	{"tier full without a security specialist",
		both(fullSecurity, unlink(".claude/agents/security-reviewer.md")), "SECURITY_SPECIALIST_MISSING"},
	{"work queue is not a known queue", declareQueue(`"kanban"`), "MANIFEST_FIELD"},
	{"work queue is not a string", declareQueue(`true`), "MANIFEST_FIELD"},
	{"work queue is null", declareQueue(`null`), "MANIFEST_FIELD"},
	{"backlog work queue declared without docs/BACKLOG.md", declareQueue(`"backlog"`), "WORK_QUEUE_MISSING"},
	{"backlog work queue path is a folder",
		both(declareQueue(`"backlog"`), write("docs/BACKLOG.md/README.md", "not the backlog\n")), "WORK_QUEUE_MISSING"},
	{"backlog work queue with only a board",
		both(declareQueue(`"backlog"`), writeFiles(map[string]string{".agent-kanban/board.json": `{"schema": 1, "lanes": {"in_flight": []}}`})), "WORK_QUEUE_MISSING"},
}

// -- runner ---------------------------------------------------------------------

// implementation runs an audit against a root and returns its exit code and output.
type implementation struct {
	label string
	run   func(root string) (int, string)
}

func inProcess() implementation {
	return implementation{
		label: "this binary, in-process",
		run: func(root string) (int, string) {
			var out, errs bytes.Buffer
			code := run([]string{"--root", root, "--quiet"}, &out, &errs)
			return code, out.String() + errs.String()
		},
	}
}

func subprocess(command []string) implementation {
	return implementation{
		label: strings.Join(command, " "),
		run: func(root string) (int, string) {
			cmd := exec.Command(command[0], append(command[1:], "--root", root, "--quiet")...)
			out, err := cmd.CombinedOutput()
			code := 0
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else if err != nil {
				return -1, err.Error()
			}
			return code, string(out)
		},
	}
}

// splitCommand splits a command string on whitespace, honouring double quotes, so a launcher
// with a space in its path can be passed as one --audit value.
func splitCommand(s string) []string {
	var parts []string
	var cur strings.Builder
	quoted, have := false, false
	for _, r := range s {
		switch {
		case r == '"':
			quoted = !quoted
			have = true
		case !quoted && (r == ' ' || r == '\t'):
			if have {
				parts = append(parts, cur.String())
				cur.Reset()
				have = false
			}
		default:
			cur.WriteRune(r)
			have = true
		}
	}
	if have {
		parts = append(parts, cur.String())
	}
	return parts
}

type result struct {
	ok     bool
	name   string
	detail string
}

func runSuite(impl implementation, stdout io.Writer) int {
	positive := append(append([]passCase{}, passes...), importPasses...)
	negative := append(append([]failCase{}, cases...), importCases...)
	return runControls(impl, positive, negative, stdout)
}

func runControls(impl implementation, positive []passCase, negative []failCase, stdout io.Writer) int {
	tmp, err := os.MkdirTemp("", "scaffold-selftest-")
	if err != nil {
		fmt.Fprintf(stdout, "selftest: cannot create temp dir: %s\n", err)
		return 1
	}
	defer os.RemoveAll(tmp)

	var results []result
	clean := filepath.Join(tmp, "clean")
	if err := buildFixture(clean); err != nil {
		fmt.Fprintf(stdout, "selftest: cannot build fixture: %s\n", err)
		return 1
	}
	code, out := impl.run(clean)
	if code == 0 && strings.Contains(out, "SCAFFOLD: PASS") {
		results = append(results, result{true, "baseline fixture passes", ""})
	} else {
		results = append(results, result{false, "baseline fixture passes",
			fmt.Sprintf("expected PASS, got exit %d:\n%s", code, strings.TrimSpace(out))})
	}

	for i, c := range positive {
		root := filepath.Join(tmp, fmt.Sprintf("pass%02d", i))
		if err := buildFixture(root); err == nil {
			err = c.m(root)
		}
		if err != nil {
			results = append(results, result{false, c.name, "fixture error: " + err.Error()})
			continue
		}
		code, out := impl.run(root)
		if code == 0 && strings.Contains(out, "SCAFFOLD: PASS") {
			results = append(results, result{true, c.name, "still PASS"})
		} else {
			results = append(results, result{false, c.name,
				fmt.Sprintf("expected PASS, got exit %d:\n%s", code, strings.TrimSpace(out))})
		}
	}

	for i, c := range negative {
		root := filepath.Join(tmp, fmt.Sprintf("case%02d", i))
		if err := buildFixture(root); err == nil {
			err = c.m(root)
		}
		if err != nil {
			results = append(results, result{false, c.name, "fixture error: " + err.Error()})
			continue
		}
		code, out := impl.run(root)
		reports := func(code string) bool {
			return regexp.MustCompile(`(?m)^FAIL ` + regexp.QuoteMeta(code) + `(?: |:)`).MatchString(out)
		}
		named := reports(c.expected)
		if absent := absentCodes[c.name]; code == 1 && named && absent != "" && reports(absent) {
			results = append(results, result{false, c.name,
				fmt.Sprintf("expected FAIL %s without FAIL %s, got:\n%s", c.expected, absent, strings.TrimSpace(out))})
		} else if code == 1 && named {
			results = append(results, result{true, c.name, c.expected})
		} else {
			results = append(results, result{false, c.name,
				fmt.Sprintf("expected FAIL %s, got exit %d:\n%s", c.expected, code, strings.TrimSpace(out))})
		}
	}

	failed := 0
	for _, r := range results {
		mark := "ok  "
		if !r.ok {
			mark = "FAIL"
			failed++
		}
		fmt.Fprintf(stdout, "%s %-46s %s\n", mark, r.name, r.detail)
	}
	fmt.Fprintf(stdout, "%d cases (%d positive, %d negative), %d failed\n",
		len(results), 1+len(positive), len(negative), failed)
	if failed > 0 {
		fmt.Fprintln(stdout, "SELFTEST: FAIL")
		return 1
	}
	fmt.Fprintln(stdout, "SELFTEST: PASS")
	return 0
}

func runSelftest(args []string, stdout, stderr io.Writer) int {
	var impls []implementation
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--root", "-root":
			i++ // a launcher adds the project root; the self-test builds its own fixtures
		case "--quiet", "-quiet":
		case "--audit", "-audit":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "selftest: --audit needs a command")
				return 2
			}
			i++
			parts := splitCommand(args[i])
			if len(parts) == 0 {
				fmt.Fprintln(stderr, "selftest: --audit needs a command")
				return 2
			}
			impls = append(impls, subprocess(parts))
		case "-h", "--help":
			fmt.Fprintln(stderr, "usage: scaffold-audit selftest [--audit COMMAND]...")
			return 2
		default:
			fmt.Fprintf(stderr, "selftest: unknown argument %q\n", args[i])
			return 2
		}
	}
	if len(impls) == 0 {
		impls = []implementation{inProcess()}
	}
	worst := 0
	for _, impl := range impls {
		fmt.Fprintf(stdout, "== implementation: %s\n", impl.label)
		if code := runSuite(impl, stdout); code > worst {
			worst = code
		}
	}
	// The secrets scan is part of this binary, so it is proven in-process whenever this
	// binary is the subject; --audit points at some other implementation and skips it.
	inProcessOnly := len(args) == 0 || impls[0].label == inProcess().label
	if inProcessOnly {
		fmt.Fprintln(stdout, "== secrets scan controls")
		if runSecretsSuite(stdout) > 0 {
			worst = 1
		}
		fmt.Fprintln(stdout, "== worktree sweep controls")
		if runWorktreesSuite(stdout) > 0 {
			worst = 1
		}
		fmt.Fprintln(stdout, "== knowledge report controls")
		if runKnowledgeSuite(stdout) > 0 {
			worst = 1
		}
		fmt.Fprintln(stdout, "== landing command controls")
		if landing.Selftest(stdout, claudeProject) > 0 {
			worst = 1
		}
	}
	if len(impls) > 1 || inProcessOnly {
		verdict := "PASS"
		if worst != 0 {
			verdict = "FAIL"
		}
		fmt.Fprintf(stdout, "SELFTEST: %s\n", verdict)
	}
	return worst
}

// The knowledge-file controls are shared with the Codex audit, like the board's. Each runs on
// the fixture with knowledge_dir declared and its specialist wired to a valid file.
const knowledgeAgent = "---\nname: thing-expert\ndescription: Verify the fixture domain.\n---\n\n" +
	"Before any work, read your knowledge file, `docs/agents/thing-expert.md`.\n\n## Reporting contract\n\n" +
	"- **Learned:** what this task taught about the area, or \"nothing new\".\n" +
	"- **Did NOT do/check:** required, and \"nothing\" has to be defended.\n"

var withKnowledge = both(
	sub(".claude/scaffold.json", `"security":`, `"knowledge_dir": "docs/agents",`+"\n  "+`"security":`),
	write(".claude/agents/thing-expert.md", knowledgeAgent),
	write("docs/agents/thing-expert.md", knowledge.ValidFile()),
)

func removeFiles(rels []string) mutation {
	return func(root string) error {
		for _, rel := range rels {
			if err := os.Remove(fixturePath(root, rel)); err != nil {
				return err
			}
		}
		return nil
	}
}

func init() {
	for _, kc := range knowledge.Cases("thing-expert") {
		m := both(withKnowledge, removeFiles(kc.Remove), writeFiles(kc.Files))
		if kc.Code == "" {
			passes = append(passes, passCase{kc.Name, m})
		} else {
			cases = append(cases, failCase{kc.Name, m, kc.Code})
		}
	}
	passes = append(passes,
		passCase{"knowledge: specialist with its knowledge file", withKnowledge},
		passCase{"knowledge: undeclared knowledge files are unchecked", write("docs/agents/thing-expert.md", "# not checked\n")},
		passCase{"knowledge: folder written with ./ and a trailing slash", both(withKnowledge,
			sub(".claude/scaffold.json", `"knowledge_dir": "docs/agents"`, `"knowledge_dir": "./docs/agents/"`))},
		passCase{"knowledge: definition names its file with backslashes", both(withKnowledge,
			sub(".claude/agents/thing-expert.md", "`docs/agents/thing-expert.md`", "`docs\\agents\\thing-expert.md`"))},
		passCase{"knowledge: declared folder with no specialists", both(withKnowledge, unlink(".claude/agents/thing-expert.md"))},
		passCase{"knowledge: security reviewer with its knowledge file", both(fullSecurity, withKnowledge,
			write(".claude/agents/security-reviewer.md", strings.NewReplacer("thing-expert", "security-reviewer").Replace(knowledgeAgent)),
			write("docs/agents/security-reviewer.md", knowledge.ValidFile()))},
	)
	cases = append(cases,
		failCase{"knowledge: knowledge_dir is not a string", both(withKnowledge,
			sub(".claude/scaffold.json", `"knowledge_dir": "docs/agents"`, `"knowledge_dir": ["docs/agents"]`)), "MANIFEST_FIELD"},
		failCase{"knowledge: knowledge_dir escapes the project", both(withKnowledge,
			sub(".claude/scaffold.json", `"knowledge_dir": "docs/agents"`, `"knowledge_dir": "../agents"`)), "MANIFEST_FIELD"},
		failCase{"knowledge: knowledge_dir is absolute", both(withKnowledge,
			sub(".claude/scaffold.json", `"knowledge_dir": "docs/agents"`, `"knowledge_dir": "/docs/agents"`)), "MANIFEST_FIELD"},
		failCase{"knowledge: declared folder is missing", both(withKnowledge,
			sub(".claude/scaffold.json", `"knowledge_dir": "docs/agents"`, `"knowledge_dir": "docs/missing"`)), knowledge.CodeMissing},
		failCase{"knowledge: specialist without a knowledge file", both(withKnowledge,
			write(".claude/agents/other-expert.md", strings.NewReplacer("thing-expert", "other-expert").Replace(knowledgeAgent))), knowledge.CodeMissing},
		failCase{"knowledge: definition does not name its file", both(withKnowledge,
			sub(".claude/agents/thing-expert.md", "Before any work[^\n]*\n", "")), knowledge.CodeNotWired},
		failCase{"knowledge: file named only in a comment", both(withKnowledge,
			sub(".claude/agents/thing-expert.md", "(Before any work[^\n]*)", "<!-- ${1} -->")), knowledge.CodeNotWired},
		failCase{"knowledge: no Learned field", both(withKnowledge,
			sub(".claude/agents/thing-expert.md", `\*\*Learned:\*\*`, "**Lessons**")), knowledge.CodeNotWired},
		failCase{"knowledge: Learned only in frontmatter", both(withKnowledge,
			sub(".claude/agents/thing-expert.md", `\*\*Learned:\*\*`, "**Lessons**"),
			sub(".claude/agents/thing-expert.md", "description: Verify the fixture domain.", "description: 'Learned: example only.'")), knowledge.CodeNotWired},
	)
}

// GitAvailable reports whether git is on PATH, which decides how the gitignore check reads a
// repository: through git, or from the root .gitignore alone.
func GitAvailable() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

// GitRepoFixture makes root a repository: `git init` where git runs, else a bare .git folder,
// which the audit treats as a repository it cannot ask.
func GitRepoFixture(root string) error {
	if !GitAvailable() {
		return os.MkdirAll(filepath.Join(root, ".git"), 0o755)
	}
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		return fmt.Errorf("git init: %v: %s", err, out)
	}
	return nil
}

// The gitignore check through git, and the runbooks list that holds no path. A repository
// that ignores the agent paths only through .git/info/exclude passes where git runs and,
// read from .gitignore alone, fails where it does not.
func init() {
	inRepo := func(ms ...mutation) mutation {
		return both(append([]mutation{func(root string) error { return GitRepoFixture(root) }}, ms...)...)
	}
	excluded := inRepo(write(".gitignore", "node_modules/\n"),
		write(".git/info/exclude", ".claude/worktrees/\n.worktrees/\n.scratch/\n"))
	const excludedName = "gitignore: agent paths ignored only through .git/info/exclude"
	if GitAvailable() {
		passes = append(passes, passCase{excludedName, excluded})
	} else {
		cases = append(cases, failCase{excludedName + " (no git: .gitignore alone)", excluded, "GITIGNORE_AGENT_PATHS"})
	}
	passes = append(passes,
		passCase{"gitignore: agent paths as trailing wildcards", write(".gitignore", "node_modules/\n.claude/worktrees/*\n/.worktrees/**\n.scratch/*\n")},
		passCase{"gitignore: repository ignoring the agent paths in .gitignore", inRepo()},
	)
	cases = append(cases,
		failCase{"gitignore: repository missing the scratch folder", inRepo(dropLine(".gitignore", ".scratch/")), "GITIGNORE_AGENT_PATHS"},
		failCase{"gitignore: repository negating an agent path", inRepo(appendTo(".gitignore", "!/.worktrees/\n")), "GITIGNORE_AGENT_PATHS"},
		failCase{"gitignore: a wildcard on a near-miss path", sub(".gitignore", `(?m)^\.worktrees/$`, ".worktree/*"), "GITIGNORE_AGENT_PATHS"},
		failCase{"runbooks holding no path report it once", sub(manifestPath, `"runbooks": \[[^\]]*\]`, `"runbooks": [1, null]`), "MANIFEST_FIELD"},
	)
	absentCodes["runbooks holding no path report it once"] = "LANDING_RUNBOOK_MISSING"

	// isolation worktrees branch from origin's default branch, so landing.branch must be that
	// branch where git can read refs/remotes/origin/HEAD.
	isolation := both(sub(manifestPath, `"landing": \{"branch":"main"\}`, `"landing": {"branch":"main","worktrees":"isolation"}`),
		sub("CLAUDE.md", authLine, "Committing: authorized. Pushing: authorized."))
	originHead := func(branch string) mutation {
		return inRepo(write(".git/refs/remotes/origin/HEAD", "ref: refs/remotes/origin/"+branch+"\n"))
	}
	// The committed launcher and POSIX binaries keep their executable bit (shared with Codex).
	if GitAvailable() {
		for _, ec := range ExecCases(".claude/scaffold-audit", "scaffold") {
			ec := ec
			m := func(root string) error { return StageExecCase(root, ec) }
			if ec.Code == "" {
				passes = append(passes, passCase{ec.Name, m})
			} else {
				cases = append(cases, failCase{ec.Name, m, ec.Code})
			}
		}
	}
	if GitAvailable() {
		cases = append(cases, failCase{"landing isolation on a branch that is not origin's default", both(isolation, originHead("trunk")), "LANDING_ISOLATION_INVALID"})
		passes = append(passes, passCase{"landing isolation on origin's default branch", both(isolation, originHead("main"))})
	}
	passes = append(passes, passCase{"landing isolation where git cannot read origin's default branch", both(isolation, inRepo())})
}
