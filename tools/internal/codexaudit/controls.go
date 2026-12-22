package codexaudit

import (
	"strconv"
	"strings"
)

const validStatus = `# Status
## Current verified state (mutable)
Bootstrap verification.
### Phase 0 baseline
python tools/verify.py: exit 0, RESULT: PASS.
### Verified facts
- Fact: The verification entrypoint runs.
  Evidence: ` + "`python tools/verify.py`" + `
  Result: RESULT: PASS, exit 0.
### Blind spots
No product behavior exists yet; this only checks the entrypoint.
## Corrections log (append-only)
`

// Pieces of validStatus the selftest moves around.
const (
	baselineSection    = "### Phase 0 baseline\npython tools/verify.py: exit 0, RESULT: PASS.\n"
	blindSpotsSection  = "### Blind spots\nNo product behavior exists yet; this only checks the entrypoint.\n"
	correctionsHeading = "## Corrections log (append-only)\n"
)

const validAgent = `name = "domain-expert"
description = "Verify domain invariants."
developer_instructions = "Run the harness. Did NOT do/check: report any omissions."
`

// wiredAgent is validAgent with its knowledge file named and the Learned field asked for.
const wiredAgent = `name = "domain-expert"
description = "Verify domain invariants."
developer_instructions = """
Before any work, read your knowledge file, docs/agents/domain-expert.md.
Run the harness. Report Learned: what this task taught about the area, or "nothing new".
Did NOT do/check: report any omissions.
"""
`

type regressionCase struct {
	name, content, code string
}

func statusVisibilityCases() []regressionCase {
	return []regressionCase{
		{"loose-list fact fields", strings.ReplaceAll(strings.ReplaceAll(validStatus, "  Evidence:", "\n    Evidence:"), "  Result:", "    Result:"), ""},
		{"four-space fact fields", strings.ReplaceAll(strings.ReplaceAll(validStatus, "  Evidence:", "    Evidence:"), "  Result:", "    Result:"), ""},
		{"authentication session fact", strings.Replace(validStatus, "The verification entrypoint runs.", "Logout revokes this session without affecting other authenticated sessions.", 1), ""},
		{"evidence command with working directory context", strings.Replace(validStatus, "Evidence: `python tools/verify.py`", "Evidence: `python tools/verify.py` (from the project root)", 1), ""},
		{"evidence command with introductory context", strings.Replace(validStatus, "Evidence: `python tools/verify.py`", "Evidence: From the project root, run `python tools/verify.py`.", 1), ""},
		{"HTML comment", "<!--\n" + validStatus + "-->\n", "STATUS_SECTION"},
		{"unclosed HTML comment", "<!--\n" + validStatus, "STATUS_SECTION"},
		{"tilde fence", "~~~markdown\n" + validStatus + "~~~\n", "STATUS_SECTION"},
		{"indented fence", "   ```markdown\n" + validStatus + "   ```\n", "STATUS_SECTION"},
		{"long fence with shorter inner fence", "````markdown\n```\n" + validStatus + "```\n````\n", "STATUS_SECTION"},
		{"mismatched closing fence", "~~~markdown\n```\n" + validStatus, "STATUS_SECTION"},
		{"unclosed fence", "```markdown\n" + validStatus, "STATUS_SECTION"},
		{"comment-only blind spots", strings.Replace(validStatus, "No product behavior exists yet; this only checks the entrypoint.", "<!-- TODO -->", 1), "STATUS_EMPTY"},
		{"real status after example", "~~~markdown\n<!-- example\n~~~\n" + validStatus, ""},
		{"longer closing fence", "```markdown\nexample\n`````\n" + validStatus, ""},
		{"inline comment beside content", strings.Replace(validStatus, "Bootstrap verification.", "Bootstrap <!-- note --> verification.", 1), ""},
		{"inline code containing comment marker", strings.Replace(validStatus, "Bootstrap verification.", "The template uses `<!--` comments.", 1), ""},
		{"comments around real status", "<!-- old template -->\n" + validStatus + "\n<!-- footer -->", ""},
	}
}

func agentReportingCases() []regressionCase {
	var cases []regressionCase
	for _, tc := range []regressionCase{
		{"reporting rule in prose", "Did NOT do/check: report omissions.", ""},
		{"reporting rule after example", "```md\nExample only.\n```\nDid NOT do/check: report omissions.", ""},
		{"reporting rule only in comment", "<!-- Did NOT do/check: example only. -->", "AGENT_OMISSIONS"},
		{"reporting rule only in fenced example", "~~~md\nDid NOT do/check: example only.\n~~~", "AGENT_OMISSIONS"},
		{"reporting rule only in list-nested fence", "Example only:\n\n- Report template:\n\n    ```text\n    Did NOT do/check:\n    ```\n", "AGENT_OMISSIONS"},
		{"reporting rule after list-nested fence", "- Report template:\n\n    ```text\n    Example only.\n    ```\n\nDid NOT do/check: report omissions.", ""},
		{"reporting rule after outdented list fence", "- ```text\n  Example only.\n\nDid NOT do/check: report omissions.", ""},
	} {
		body := "name = \"domain-expert\"\ndescription = \"Verify domain invariants.\"\ndeveloper_instructions = " + strconv.Quote(tc.content) + "\n"
		cases = append(cases, regressionCase{tc.name, body, tc.code})
	}
	return cases
}

func harnessBoundaryCases() []regressionCase {
	return []regressionCase{
		{"command only in HTML comment", "<!-- Run python tools/verify.py -->", "RUNBOOK_NO_HARNESS"},
		{"command in multiline HTML comment", "Old instructions:\n<!--\n```sh\npython tools/verify.py\n```\n-->\n", "RUNBOOK_NO_HARNESS"},
		{"command in unclosed HTML comment", "<!--\npython tools/verify.py", "RUNBOOK_NO_HARNESS"},
		{"comment cannot join command fragments", "python tools/<!-- removed -->verify.py", "RUNBOOK_NO_HARNESS"},
		{"visible command after comment", "<!-- old instructions --> Run `python tools/verify.py`.", ""},
		{"tilde fenced command", "~~~sh\npython tools/verify.py\n~~~", ""},
		{"comment marker inside fenced code", "```sh\necho '<!-- literal -->'\npython tools/verify.py\n```", ""},
		{"comment marker inside inline code", "Use `echo '<!--'` then `python tools/verify.py`.", ""},
		{"comment marker inside indented code", "    echo '<!--'\n    python tools/verify.py\n", ""},
		{"comment marker inside list-nested fence", "- Commands:\n\n    ```sh\n    echo '<!--'\n    python tools/verify.py\n    ```\n", ""},
		{"backup script", "Run `python tools/verify.py.backup`.", "RUNBOOK_NO_HARNESS"},
		{"longer extension", "Run `python tools/verify.pyc`.", "RUNBOOK_NO_HARNESS"},
		{"command prefix", "Run `notpython tools/verify.py`.", "RUNBOOK_NO_HARNESS"},
		{"path prefix", "Run `/elsewhere/python tools/verify.py`.", "RUNBOOK_NO_HARNESS"},
		{"task suffix", "Run `python tools/verify.py:quick`.", "RUNBOOK_NO_HARNESS"},
		{"inline code", "Run `python tools/verify.py`.", ""},
		{"fenced command", "```sh\npython tools/verify.py\n```", ""},
		{"sentence punctuation", "Run python tools/verify.py.", ""},
		{"shell conjunction", "python tools/verify.py && echo done", ""},
		{"later exact command", "Ignore python tools/verify.py.backup; run `python tools/verify.py`.", ""},
		{"quoted command", "Run \"python tools/verify.py\".", ""},
	}
}
