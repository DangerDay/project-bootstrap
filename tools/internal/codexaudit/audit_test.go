package codexaudit

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DangerDay/agent-skills/tools/internal/scaffoldaudit"
)

// scaffold is the valid native Codex scaffold every test starts from: the example in
// references/scaffold-contract.md, reduced to the minimum the audit accepts.
type scaffold struct {
	t        *testing.T
	root     string
	manifest map[string]interface{}
}

func newScaffold(t *testing.T) *scaffold {
	t.Helper()
	s := &scaffold{t: t, root: t.TempDir(), manifest: map[string]interface{}{
		"harness_command":    "python tools/verify.py",
		"harness_entrypoint": "tools/verify.py",
		"runbooks":           []interface{}{"docs/runbooks/verify.md", scaffoldaudit.LandingPath},
		"landing":            map[string]interface{}{"branch": "main"},
		"security":           map[string]interface{}{"tier": "none"},
	}}
	s.writeManifest()
	s.write(scaffoldaudit.LandingPath, scaffoldaudit.FillLanding(".codex/scaffold-audit/scaffold-audit"))
	s.write("AGENTS.md", controlInstructions)
	s.write(".gitignore", controlGitignore)
	s.write("tools/verify.py", "print('RESULT: PASS')\n")
	s.write("docs/runbooks/verify.md", "From the repository root: `python tools/verify.py`.\n")
	s.write("docs/STATUS.md", validStatus)
	s.write(".codex/agents/domain-expert.toml", validAgent)
	return s
}

func (s *scaffold) path(relative string) string {
	return filepath.Join(s.root, filepath.FromSlash(relative))
}

func (s *scaffold) write(relative, text string) {
	s.t.Helper()
	path := s.path(relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *scaffold) writeManifest() {
	s.t.Helper()
	data, err := json.Marshal(s.manifest)
	if err != nil {
		s.t.Fatal(err)
	}
	s.write(".codex/scaffold.json", string(data))
}

func (s *scaffold) readFile(relative string) string {
	s.t.Helper()
	data, err := os.ReadFile(s.path(relative))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(data)
}

func (s *scaffold) remove(relative string) {
	s.t.Helper()
	if err := os.Remove(s.path(relative)); err != nil {
		s.t.Fatal(err)
	}
}

func hasFailure(failures []string, code string) bool {
	for _, failure := range failures {
		if strings.Contains(failure, "FAIL "+code+":") {
			return true
		}
	}
	return false
}

func assertPasses(t *testing.T, root string) {
	t.Helper()
	if failures := Audit(root); len(failures) != 0 {
		t.Fatalf("expected a passing audit, got %q", failures)
	}
}

func TestValidNativeScaffold(t *testing.T) {
	s := newScaffold(t)
	assertPasses(t, s.root)
}

func TestOptionalSpecialists(t *testing.T) {
	s := newScaffold(t)
	s.remove(".codex/agents/domain-expert.toml")
	assertPasses(t, s.root)
}

func TestBrokenContractsReportExpectedFailures(t *testing.T) {
	s := newScaffold(t)
	cases := []struct {
		relative, content, code string
	}{
		{".codex/scaffold.json", "[]", "MANIFEST_INVALID"},
		{"AGENTS.md", "No command here", "INSTRUCTIONS_NO_HARNESS"},
		{"docs/runbooks/verify.md", "No command here", "RUNBOOK_NO_HARNESS"},
		{"tools/verify.py", "", "FILE_EMPTY"},
		{"docs/STATUS.md", "# No evidence", "STATUS_SECTION"},
		{".codex/agents/domain-expert.toml", "invalid = [", "AGENT_TOML"},
		{".codex/agents/domain-expert.toml", `name = "missing-fields"`, "AGENT_FIELD"},
		{".codex/agents/domain-expert.toml", strings.Replace(validAgent, "Did NOT do/check:", "Skipped:", 1), "AGENT_OMISSIONS"},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			original := s.readFile(tc.relative)
			s.write(tc.relative, tc.content)
			if failures := Audit(s.root); !hasFailure(failures, tc.code) {
				t.Fatalf("expected FAIL %s, got %q", tc.code, failures)
			}
			s.write(tc.relative, original)
			assertPasses(t, s.root)
		})
	}
}

func TestMissingEvidenceAndDuplicateAgents(t *testing.T) {
	s := newScaffold(t)
	s.write("docs/STATUS.md", strings.ReplaceAll(s.readFile("docs/STATUS.md"), "  Evidence:", "  Notes:"))
	s.write(".codex/agents/another.toml", validAgent)
	failures := Audit(s.root)
	if !hasFailure(failures, "STATUS_FACT") {
		t.Errorf("expected STATUS_FACT, got %q", failures)
	}
	if !hasFailure(failures, "AGENT_DUPLICATE") {
		t.Errorf("expected AGENT_DUPLICATE, got %q", failures)
	}
}

func TestManifestPathsCannotEscapeProject(t *testing.T) {
	s := newScaffold(t)
	s.manifest["harness_entrypoint"] = "../outside.py"
	s.writeManifest()
	if failures := Audit(s.root); !hasFailure(failures, "PATH_INVALID") {
		t.Fatalf("expected PATH_INVALID, got %q", failures)
	}
}

func TestCLIVerdictAndExitStatus(t *testing.T) {
	s := newScaffold(t)
	for _, expected := range []int{0, 1} {
		if expected == 1 {
			s.remove("tools/verify.py")
		}
		var stdout, stderr bytes.Buffer
		if got := Main([]string{"--root", s.root}, &stdout, &stderr); got != expected {
			t.Fatalf("exit status %d, want %d; stderr: %s", got, expected, stderr.String())
		}
		verdict := "SCAFFOLD: PASS"
		if expected == 1 {
			verdict = "SCAFFOLD: FAIL"
		}
		if !strings.Contains(stdout.String(), verdict) {
			t.Fatalf("stdout %q does not contain %q", stdout.String(), verdict)
		}
	}
}

func TestMainRejectsNonDirectoryRoot(t *testing.T) {
	s := newScaffold(t)
	var stdout, stderr bytes.Buffer
	if got := Main([]string{"--root", s.path("AGENTS.md")}, &stdout, &stderr); got != 2 {
		t.Fatalf("exit status %d, want 2", got)
	}
	if !strings.Contains(stderr.String(), "--root must be an existing directory") {
		t.Fatalf("stderr %q lacks the usage error", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected no stdout, got %q", stdout.String())
	}
}
