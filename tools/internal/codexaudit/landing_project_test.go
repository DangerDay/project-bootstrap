package codexaudit

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexLandingProject(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("## Operating model\n\n- Committing: not authorized\n- Pushing: not authorized\n"), 0o644)
	p := codexProject(dir)
	if ok, denied, _ := p.Authorization("Committing"); ok || !denied {
		t.Errorf("Committing read as %v %v", ok, denied)
	}
	if p.Client != "codex" || p.ManifestRel != ".codex/scaffold.json" {
		t.Errorf("project: %+v", p)
	}
	var out, errOut bytes.Buffer
	code := Main([]string{"--root", dir, "worktrees", "new", "task"}, &out, &errOut)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if code != 1 || !strings.HasPrefix(lines[len(lines)-1], "STOP ") {
		t.Errorf("exit %d, output %q %q", code, out.String(), errOut.String())
	}
}
