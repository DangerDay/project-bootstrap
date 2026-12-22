package scaffoldaudit

import "strings"

// Controls for CLAUDE.md's @path imports. Claude-only: Codex loads AGENTS.md natively and has
// no imports, and the shared document suite copies CLAUDE.md over AGENTS.md.

// importAgents is the common shape: CLAUDE.md imports AGENTS.md, which holds every section.
var importAgents = both(
	write("AGENTS.md", fixtureClaude),
	write("CLAUDE.md", "@AGENTS.md\n\n## Claude Code\n\nUse plan mode for changes under src/billing/.\n"),
)

// importChain imports the fixture's sections through n hops: CLAUDE.md, docs/hop1.md, ...
// Each target is relative to the file importing it.
func importChain(n int) mutation {
	ms := []mutation{write("CLAUDE.md", "@docs/hop1.md\n")}
	for i := 1; i < n; i++ {
		ms = append(ms, write("docs/hop"+itoa(i)+".md", "@hop"+itoa(i+1)+".md\n"))
	}
	ms = append(ms, write("docs/hop"+itoa(n)+".md", fixtureClaude))
	return both(ms...)
}

func itoa(i int) string { return string(rune('0' + i)) }

func importOnly(claude string) mutation {
	return both(write("AGENTS.md", fixtureClaude), write("CLAUDE.md", claude))
}

var importPasses = []passCase{
	{"imports: sections only in an imported AGENTS.md", importAgents},
	{"imports: AGENTS.md imported below Claude-specific text",
		importOnly("# Project\n\nClaude Code reads the shared rules below.\n\n@AGENTS.md\n")},
	{"imports: chain of four hops, each relative to its importer", importChain(4)},
	{"imports: path with an escaped space",
		both(write("Design Docs/rules.md", fixtureClaude), write("CLAUDE.md", `- Shared rules @Design\ Docs/rules.md`+"\n"))},
	{"imports: duplicate sections in both files", both(write("AGENTS.md", fixtureClaude), appendTo("CLAUDE.md", "\n@AGENTS.md\n"))},
	{"imports: a cycle back to CLAUDE.md ends",
		both(write("AGENTS.md", fixtureClaude+"\n@CLAUDE.md\n"), write("CLAUDE.md", "@AGENTS.md\n"))},
	{"imports: missing target and mentions are ignored", appendTo("CLAUDE.md", "\n@docs/missing.md, ask @stuart, mail a@b.example\n")},
	{"imports: home import is skipped", appendTo("CLAUDE.md", "\n- Personal: @~/.claude/my-project-instructions.md\n")},
	{"imports: a folder target is ignored", both(write("docs/notes/keep.md", "x\n"), appendTo("CLAUDE.md", "\n@docs/notes\n"))},
	// docs/x.md is reached first at hop 4 (CLAUDE.md, a1, a2, a3), where its imports stop,
	// then at hop 1, from where its import of the sections is two hops deep.
	{"imports: a file reached first through a long chain is followed from its shorter path", both(
		write("CLAUDE.md", "@docs/a1.md\n@docs/x.md\n"),
		write("docs/a1.md", "@a2.md\n"), write("docs/a2.md", "@a3.md\n"), write("docs/a3.md", "@x.md\n"),
		write("docs/x.md", "@y.md\n"), write("docs/y.md", fixtureClaude))},
}

var importCases = []failCase{
	{"imports: sections past the fourth hop are not loaded", importChain(5), "CLAUDE_SAFETY_SECTION"},
	{"imports: import inside a fenced block is not followed",
		importOnly("```markdown\n@AGENTS.md\n```\n"), "CLAUDE_SAFETY_SECTION"},
	{"imports: import inside inline code is not followed",
		importOnly("Shared rules live in `@AGENTS.md`.\n"), "CLAUDE_SAFETY_SECTION"},
	{"imports: import inside double-backtick code is not followed",
		importOnly("Shared rules live in ``@AGENTS.md``.\n"), "CLAUDE_SAFETY_SECTION"},
	{"imports: import inside an HTML comment is not followed",
		importOnly("<!-- @AGENTS.md -->\n"), "CLAUDE_SAFETY_SECTION"},
	{"imports: quoted path is not an import",
		importOnly("\"@AGENTS.md\"\n@\"AGENTS.md\"\n"), "CLAUDE_SAFETY_SECTION"},
	{"imports: import glued to a word is not an import",
		importOnly("see:@AGENTS.md\n"), "CLAUDE_SAFETY_SECTION"},
	{"imports: a cycle without the sections ends and fails",
		both(write("AGENTS.md", "@CLAUDE.md\n"), write("CLAUDE.md", "@AGENTS.md\n")), "CLAUDE_SAFETY_SECTION"},
	{"imports: missing target", write("CLAUDE.md", "@AGENTS.md\n"), "CLAUDE_SAFETY_SECTION"},
	{"imports: import outside the project root is not followed",
		both(write("../outside-agents.md", fixtureClaude), write("CLAUDE.md", "@../outside-agents.md\n")), "CLAUDE_SAFETY_SECTION"},
	{"imports: home import is not followed", write("CLAUDE.md", "@~/AGENTS.md\n"), "CLAUDE_SAFETY_SECTION"},
	{"imports: harness command only past the fourth hop", importChain(5), "INSTRUCTIONS_NO_HARNESS"},
	{"imports: broken rule in the imported file",
		both(importAgents, write("AGENTS.md", strings.Replace(fixtureClaude, "- **SD2 - secrets.** Do not read or echo secrets into context, logs, or commits.\n", "", 1))),
		"CLAUDE_SAFETY_DEFAULT"},
	{"imports: stale duplicate in CLAUDE.md is checked too",
		importOnly("@AGENTS.md\n\n## Operating model\n\n- Work queue: docs/BACKLOG.md.\n  Committing: <authorized / not authorized>. Pushing: <authorized / not authorized>.\n"),
		"CLAUDE_OPERATING_MODEL_AUTHORIZATION"},
	{"imports: imported run and ship is empty",
		both(importAgents, write("AGENTS.md", strings.Replace(fixtureClaude, "Not applicable: a local fixture that is never built, packaged, or released.\n", "TODO\n", 1))),
		"CLAUDE_RUN_AND_SHIP_EMPTY"},
	{"imports: imported posture disagrees with the manifest",
		both(importAgents, write("AGENTS.md", strings.Replace(fixtureClaude, "**Tier:** none", "**Tier:** full", 1))),
		"SECURITY_TIER_MISMATCH"},
}
