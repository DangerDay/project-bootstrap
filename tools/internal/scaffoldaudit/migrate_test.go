package scaffoldaudit

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// migratedRunbook writes an older template's landing runbook into a committed project at
// root, runs migrate through main, and returns the runbook it leaves. Each audit's test calls
// it with its own launcher and adapter.
func migratedRunbook(t *testing.T, root, audit, manifest, instructions string, main func(args []string) (string, int)) string {
	t.Helper()
	if !GitAvailable() {
		t.Skip("git not on PATH")
	}
	files := map[string]string{
		instructions: "# fixture\n\n## Operating model\n\n- Committing: authorized\n- Pushing: not authorized\n",
		manifest:     `{"harness_command": "sh verify.sh", "runbooks": ["` + LandingPath + `"]}` + "\n",
		LandingPath:  legacyLanding(audit),
		"verify.sh":  "echo PASS\n",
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
	if out, code := main([]string{"--root", root, "migrate"}); code != 0 {
		t.Fatalf("migrate: exit %d\n%s", code, out)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(LandingPath)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestMigrateWritesTheShippedTemplate: migrate's rewrite of an older runbook is the shipped
// LandingTemplate filled with this client's launcher, so migrate and the template the audit
// checks cannot drift apart; and the audit accepts what migrate wrote.
func TestMigrateWritesTheShippedTemplate(t *testing.T) {
	const launcher = ".claude/scaffold-audit/scaffold-audit"
	root := filepath.Join(t.TempDir(), "proj")
	got := migratedRunbook(t, root, launcher, manifestPath, claudePath, func(args []string) (string, int) {
		var out bytes.Buffer
		code := Main(args, nil, &out, &out)
		return out.String(), code
	})
	if want := FillLanding(launcher); got != want {
		t.Fatalf("migrate wrote\n%s\nwant the shipped template\n%s", got, want)
	}
	a := &audit{root: root}
	for _, f := range a.run() {
		if strings.HasPrefix(f.code, "LANDING_") || f.code == "RUNBOOK_PLACEHOLDER" {
			t.Errorf("the audit rejects the migrated scaffold: %s", f.render())
		}
	}
}

// TestCapabilities: the launcher's version handshake asks the binary which landing commands it
// has; a binary that lists them is used, one that does not makes the launcher fall back.
func TestCapabilities(t *testing.T) {
	var out bytes.Buffer
	if code := Main([]string{"capabilities"}, nil, &out, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	for _, want := range []string{"land", "sweep", "migrate", "init", "capabilities"} {
		if !strings.Contains("\n"+out.String(), "\n"+want+"\n") {
			t.Errorf("capabilities lacks %s:\n%s", want, out.String())
		}
	}
}
