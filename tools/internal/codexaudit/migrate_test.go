package codexaudit

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DangerDay/agent-skills/tools/internal/scaffoldaudit"
)

// TestMigrateWritesTheShippedTemplate: migrate's rewrite of an older landing runbook is the
// shipped LandingTemplate filled with Codex's launcher, and the audit accepts what it wrote.
func TestMigrateWritesTheShippedTemplate(t *testing.T) {
	if !scaffoldaudit.GitAvailable() {
		t.Skip("git not on PATH")
	}
	const launcher = ".codex/scaffold-audit/scaffold-audit"
	root := filepath.Join(t.TempDir(), "proj")
	files := map[string]string{
		"AGENTS.md":  "# fixture\n\n## Operating model\n\n- Committing: authorized\n- Pushing: not authorized\n",
		manifestPath: `{"harness_command": "sh verify.sh", "runbooks": ["` + scaffoldaudit.LandingPath + `"]}` + "\n",
		scaffoldaudit.LandingPath: "# Landing runbook\n\nWork lands on `main`.\n\n" +
			"9. **Fast-forward main.** In the main checkout, `git merge --ff-only <branch>`.\n" +
			"13. **Remove the worktree**: `" + launcher + " worktrees --clean --main main --only <worktree>`.\n",
		"verify.sh": "echo PASS\n",
	}
	for rel, text := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@x", "commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CEILING_DIRECTORIES="+filepath.Dir(root))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	var out bytes.Buffer
	if code := Main([]string{"--root", root, "migrate"}, &out, &out); code != 0 {
		t.Fatalf("migrate: exit %d\n%s", code, out.String())
	}
	got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(scaffoldaudit.LandingPath)))
	if err != nil {
		t.Fatal(err)
	}
	if want := scaffoldaudit.FillLanding(launcher); string(got) != want {
		t.Fatalf("migrate wrote\n%s\nwant the shipped template\n%s", got, want)
	}
	for _, f := range Audit(root) {
		if strings.HasPrefix(f, "FAIL LANDING_") || strings.HasPrefix(f, "FAIL RUNBOOK_PLACEHOLDER") {
			t.Errorf("the audit rejects the migrated scaffold: %s", f)
		}
	}
}

// TestCapabilities: the launcher's version handshake, as in the Claude audit.
func TestCapabilities(t *testing.T) {
	var out bytes.Buffer
	if code := Main([]string{"capabilities"}, &out, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	for _, want := range []string{"land", "sweep", "migrate", "init", "capabilities"} {
		if !strings.Contains("\n"+out.String(), "\n"+want+"\n") {
			t.Errorf("capabilities lacks %s:\n%s", want, out.String())
		}
	}
}

// TestQuiet: --quiet is accepted, as by the Claude audit, and drops only the SKIP lines.
func TestQuiet(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".codex"), 0o755)
	os.WriteFile(filepath.Join(root, manifestPath), []byte("[]"), 0o644)
	var loud, quiet bytes.Buffer
	if code := Main([]string{"--root", root}, &loud, &loud); code != 1 || !strings.Contains(loud.String(), "SKIP ") {
		t.Fatalf("without --quiet: exit %d\n%s", code, loud.String())
	}
	if code := Main([]string{"--root", root, "--quiet"}, &quiet, &quiet); code != 1 || strings.Contains(quiet.String(), "SKIP ") ||
		!strings.Contains(quiet.String(), "FAIL MANIFEST_INVALID") {
		t.Fatalf("--quiet: exit %d\n%s", code, quiet.String())
	}
}
