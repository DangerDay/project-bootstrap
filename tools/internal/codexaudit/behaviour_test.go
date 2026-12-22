package codexaudit

import (
	"bytes"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

// These tests pin behaviour that was cross-checked line for line against the Python
// implementation this package replaced, beyond the cases its own test suite covered.

func failuresOf(t *testing.T, s *scaffold) []string {
	t.Helper()
	return Audit(s.root)
}

func TestNonStringManifestPathsUsePythonRepr(t *testing.T) {
	s := newScaffold(t)
	s.manifest["harness_entrypoint"] = json.Number("42")
	s.manifest["runbooks"] = []interface{}{nil, "", "docs/runbooks/verify.md", map[string]interface{}{"k": "v"}}
	s.manifest["status_file"] = nil
	s.writeManifest()
	got := failuresOf(t, s)
	want := []string{
		"FAIL MANIFEST_FIELD: harness_entrypoint must be a nonempty string",
		"FAIL PATH_INVALID: None",
		"FAIL PATH_INVALID: ''",
		"FAIL PATH_INVALID: {'k': 'v'}",
		"FAIL PATH_INVALID: None",
	}
	for _, line := range want {
		if !containsLine(got, line) {
			t.Errorf("missing %q in %q", line, got)
		}
	}
	if !hasFailure(got, "STATUS_SECTION") {
		t.Errorf("a null status_file must leave every status section missing, got %q", got)
	}
}

func TestMissingFieldsAndEscapes(t *testing.T) {
	s := newScaffold(t)
	s.manifest = map[string]interface{}{"harness_command": "  ", "runbooks": "docs/runbooks/verify.md"}
	s.writeManifest()
	got := failuresOf(t, s)
	want := []string{
		"FAIL MANIFEST_FIELD: harness_command must be a nonempty string",
		"FAIL MANIFEST_FIELD: harness_entrypoint must be a nonempty string",
		"FAIL MANIFEST_FIELD: runbooks must be a nonempty list",
	}
	if len(got) < 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("expected the first failures %q, got %q", want, got)
	}
	if hasFailure(got, "RUNBOOK_NO_HARNESS") || hasFailure(got, "INSTRUCTIONS_NO_HARNESS") {
		t.Errorf("harness checks must be skipped without a command, got %q", got)
	}
}

func TestStatusNormalizesNewlinesAndIgnoresFencedTemplates(t *testing.T) {
	s := newScaffold(t)
	crlf := strings.ReplaceAll(validStatus, "\n", "\r\n")
	s.write("docs/STATUS.md", crlf)
	assertPasses(t, s.root)

	fenced := "# Status\n```markdown\n" + validStatus + "```\n## Corrections log\n"
	s.write("docs/STATUS.md", fenced)
	got := failuresOf(t, s)
	if !containsLine(got, "FAIL STATUS_SECTION: Current verified state") {
		t.Fatalf("fenced headings must not satisfy the audit, got %q", got)
	}
}

func TestStatusMisplacedEmptyAndIncompleteFacts(t *testing.T) {
	s := newScaffold(t)
	s.write("docs/STATUS.md", `# Status
## Current verified state
x
### Verified facts
- Fact:
  Evidence: `+"`cmd`"+`
  Result: ok
- Fact: two
  Evidence: cmd
  Result: ok
### Blind spots

## Corrections log
### Phase 0 baseline
late
`)
	got := failuresOf(t, s)
	want := []string{
		"FAIL STATUS_MISPLACED: Phase 0 baseline",
		"FAIL STATUS_FACT: Each fact needs a claim, evidence command, and result",
		"FAIL STATUS_FACT: Each fact needs a claim, evidence command, and result",
		"FAIL STATUS_EMPTY: Blind spots",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestUndecodableFileIsMissing(t *testing.T) {
	s := newScaffold(t)
	s.write("tools/verify.py", "\x80\x81\xfe") // not a BOM, not UTF-8
	if got := failuresOf(t, s); !containsLine(got, "FAIL FILE_MISSING: tools/verify.py") {
		t.Fatalf("invalid UTF-8 must count as missing, got %q", got)
	}
}

func TestAgentsAreVisitedInPathlibOrder(t *testing.T) {
	s := newScaffold(t)
	s.write(".codex/agents/B.toml", `name = "b"`)
	broken := strings.Replace(strings.Replace(validAgent, "domain-expert", "a", 1), omissionMarker, "Skipped:", 1)
	s.write(".codex/agents/a.toml", broken)
	s.write(".codex/agents/c.toml", "x = [")
	got := failuresOf(t, s)
	var order []string
	for _, line := range got {
		for _, prefix := range []string{"FAIL AGENT_OMISSIONS: ", "FAIL AGENT_TOML: "} {
			if strings.HasPrefix(line, prefix) {
				order = append(order, strings.TrimPrefix(line, prefix))
			}
		}
	}
	// pathlib orders case-insensitively on Windows and by code point elsewhere.
	want := []string{agentPath("B.toml"), agentPath("a.toml"), agentPath("c.toml") + ": "}
	if runtime.GOOS == "windows" {
		want = []string{agentPath("a.toml"), agentPath("B.toml"), agentPath("c.toml") + ": "}
	}
	if len(order) != len(want) {
		t.Fatalf("agent failures %q, want prefixes %q", order, want)
	}
	for i := range want {
		if !strings.HasPrefix(order[i], want[i]) {
			t.Fatalf("agent failures %q, want prefixes %q", order, want)
		}
	}
	if !containsLine(got, "FAIL AGENT_FIELD: "+agentPath("B.toml")+": description") {
		t.Errorf("missing field failure for B.toml in %q", got)
	}
}

func TestDuplicateNameOrderFollowsFileOrder(t *testing.T) {
	s := newScaffold(t)
	s.write(".codex/agents/Zed.TOML", `name = "z"`)
	s.write(".codex/agents/dup.toml", validAgent)
	got := failuresOf(t, s)
	dup := indexOfPrefix(got, "FAIL AGENT_DUPLICATE: domain-expert")
	zed := indexOfPrefix(got, "FAIL AGENT_FIELD: "+agentPath("Zed.TOML"))
	if runtime.GOOS == "windows" {
		if dup < 0 || zed < 0 || dup > zed {
			t.Fatalf("on Windows pathlib sorts case-insensitively and matches .TOML; got %q", got)
		}
		return
	}
	if dup < 0 || zed >= 0 {
		t.Fatalf("on POSIX *.toml is case-sensitive so Zed.TOML is ignored; got %q", got)
	}
}

func TestMainUsageErrorsAndHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if got := Main([]string{"extra"}, &stdout, &stderr); got != 2 || !strings.Contains(stderr.String(), "unrecognized arguments: extra") {
		t.Fatalf("positional argument: exit %d, stderr %q", got, stderr.String())
	}
	stderr.Reset()
	if got := Main([]string{"--bogus"}, &stdout, &stderr); got != 2 {
		t.Fatalf("unknown flag: exit %d", got)
	}
	stderr.Reset()
	if got := Main([]string{"-h"}, &stdout, &stderr); got != 0 || !strings.Contains(stderr.String(), "-root") {
		t.Fatalf("help: exit %d, stderr %q", got, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("usage errors must not print a verdict, got %q", stdout.String())
	}
}

func TestPyRepr(t *testing.T) {
	cases := []struct {
		in   interface{}
		want string
	}{
		{nil, "None"},
		{"", "''"},
		{"it's", `"it's"`},
		{"a'b\"c\n\\", `'a\'b"c\n\\'`},
		{"\x01\x7f\t\r", `'\x01\x7f\t\r'`},
		{true, "True"},
		{false, "False"},
		{json.Number("1.5"), "1.5"},
		{[]interface{}{"a", nil, json.Number("2")}, "['a', None, 2]"},
		{map[string]interface{}{"b": "x", "a": []interface{}{}}, "{'a': [], 'b': 'x'}"},
		{int64(7), "7"},
	}
	for _, tc := range cases {
		if got := pyRepr(tc.in); got != tc.want {
			t.Errorf("pyRepr(%#v) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := pyStr([]interface{}{"Did NOT do/check: x"}); got != "['Did NOT do/check: x']" {
		t.Errorf("pyStr(list) = %q", got)
	}
}

func containsLine(lines []string, want string) bool {
	return indexOfPrefix(lines, want) >= 0
}

func indexOfPrefix(lines []string, prefix string) int {
	for i, line := range lines {
		if strings.HasPrefix(line, prefix) {
			return i
		}
	}
	return -1
}

func agentPath(name string) string {
	if runtime.GOOS == "windows" {
		return `.codex\agents\` + name
	}
	return ".codex/agents/" + name
}
