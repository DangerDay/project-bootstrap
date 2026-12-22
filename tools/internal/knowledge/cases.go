package knowledge

import (
	"strings"
)

// Case is a structural control both audits run against their own fixture. The fixture
// declares knowledge_dir "docs/agents" and wires one specialist to its knowledge file,
// written from ValidFile; a case writes Files over it and removes Remove. Code is the
// failure it must report, or "" for content that must still pass.
type Case struct {
	Name   string
	Files  map[string]string
	Remove []string
	Code   string
}

// ValidFile is a knowledge file that passes, for the specialist's fixture.
func ValidFile() string {
	return "# area: the fixture domain\n\nOwns: `tools/`\n\n## Map\n\n- `tools/verify.py`: the harness entrypoint.\n\n" +
		"## Invariants\n\n## Landmines\n\n## Verify\n\n- `python tools/verify.py`: the whole fixture.\n"
}

// Cases are the shared knowledge-file controls for the specialist with this native name.
func Cases(name string) []Case {
	rel := "docs/agents/" + name + ".md"
	valid := ValidFile()
	with := func(old, repl string) map[string]string {
		if !strings.Contains(valid, old) {
			panic("knowledge case edits text the valid file lacks: " + old)
		}
		return map[string]string{rel: strings.Replace(valid, old, repl, 1)}
	}
	lines := func(n int) map[string]string {
		var b strings.Builder
		b.WriteString(valid)
		for i := strings.Count(valid, "\n"); i < n; i++ {
			b.WriteString("- filler fact.\n")
		}
		return map[string]string{rel: b.String()}
	}
	return []Case{
		{Name: "knowledge: bold Owns label and a wrapped list", Files: with("Owns: `tools/`", "**Owns:** `tools/`,\n`docs/`")},
		{Name: "knowledge: glob and dot-slash owned paths", Files: with("Owns: `tools/`", "Owns: `tools/**/*.py`, `./docs/agents/`")},
		{Name: "knowledge: Reviewed line under the title", Files: with("Owns: `tools/`", "Reviewed: 2026-10-15 at `4f2a9c1`\nOwns: `tools/`")},
		{Name: "knowledge: Verify command in a fence", Files: with("- `python tools/verify.py`: the whole fixture.", "```sh\npython tools/verify.py\n```")},
		{Name: "knowledge: section headings with suffixes", Files: with("## Map", "## Map (as of 4f2a9c1)")},
		{Name: "knowledge: Map as a fenced diagram", Files: with("- `tools/verify.py`: the harness entrypoint.", "```text\nverify.py -> stdout\n```")},
		{Name: "knowledge: CRLF line endings and a BOM", Files: map[string]string{rel: string([]byte{0xEF, 0xBB, 0xBF}) + strings.ReplaceAll(valid, "\n", "\r\n")}},
		{Name: "knowledge: exactly 150 lines", Files: lines(MaxLines)},
		{Name: "knowledge: a file no specialist names", Files: map[string]string{"docs/agents/retired.md": "# retired\n"}},

		{Name: "knowledge: file is empty", Files: map[string]string{rel: "  \n"}, Code: CodeMissing},
		{Name: "knowledge: file named in another case", Remove: []string{rel},
			Files: map[string]string{"docs/agents/" + strings.ToUpper(name[:1]) + name[1:] + ".md": valid}, Code: CodeMissing},
		{Name: "knowledge: no Owns line", Files: with("Owns: `tools/`", "Owns tools and docs."), Code: CodeOwns},
		{Name: "knowledge: Owns without code spans", Files: with("Owns: `tools/`", "Owns: tools/"), Code: CodeOwns},
		{Name: "knowledge: owned path escapes the project", Files: with("Owns: `tools/`", "Owns: `tools/`, `../shared/`"), Code: CodeOwns},
		{Name: "knowledge: owned path is absolute", Files: with("Owns: `tools/`", "Owns: `/srv/tools/`"), Code: CodeOwns},
		{Name: "knowledge: owned path with backslashes", Files: with("Owns: `tools/`", "Owns: `tools\\verify.py`"), Code: CodeOwns},
		{Name: "knowledge: Owns only inside the Map", Files: with("Owns: `tools/`\n\n## Map\n", "## Map\n\nOwns: `tools/`\n"), Code: CodeOwns},
		{Name: "knowledge: Owns only in a comment", Files: with("Owns: `tools/`", "<!-- Owns: `tools/` -->"), Code: CodeOwns},
		{Name: "knowledge: no Verify section", Files: with("## Verify\n\n- `python tools/verify.py`: the whole fixture.\n", ""), Code: CodeSection},
		{Name: "knowledge: Map heading below level 2", Files: with("## Map", "### Map"), Code: CodeSection},
		{Name: "knowledge: Mapping is not Map", Files: with("## Map", "## Mapping"), Code: CodeSection},
		{Name: "knowledge: Landmines only in a fenced example", Files: with("## Landmines\n", "```markdown\n## Landmines\n```\n"), Code: CodeSection},
		{Name: "knowledge: Map holds only placeholders", Files: with("- `tools/verify.py`: the harness entrypoint.", "- <entry points>\n- TODO"), Code: CodeEmpty},
		{Name: "knowledge: Verify names no command", Files: with("- `python tools/verify.py`: the whole fixture.", "- Run the harness."), Code: CodeEmpty},
		{Name: "knowledge: Verify command only in a comment", Files: with("- `python tools/verify.py`: the whole fixture.", "<!-- `python tools/verify.py` -->"), Code: CodeEmpty},
		{Name: "knowledge: 151 lines", Files: lines(MaxLines + 1), Code: CodeTooLong},
		{Name: "knowledge: over 12,000 bytes", Files: with("## Landmines\n", "## Landmines\n\n- "+strings.Repeat("long ", MaxBytes/5)+"\n"), Code: CodeTooLong},
	}
}
