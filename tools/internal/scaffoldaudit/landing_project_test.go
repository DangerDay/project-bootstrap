package scaffoldaudit

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuthorizationReadsOperatingModel(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# P\n\n@docs/om.md\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, "docs"), 0o755)
	os.WriteFile(filepath.Join(dir, "docs", "om.md"), []byte("## Operating model\n\n- Committing: authorized\n- Pushing: not authorized\n"), 0o644)
	auth := Authorization(dir, claudePath, true)
	if ok, denied, where := auth("Committing"); !ok || denied || !strings.HasPrefix(where, "docs/om.md:") {
		t.Errorf("Committing: %v %v %q", ok, denied, where)
	}
	if ok, denied, _ := auth("Pushing"); ok || !denied {
		t.Errorf("Pushing: %v %v", ok, denied)
	}
	if got := InstructionFiles(dir, claudePath, true); strings.Join(got, ",") != "CLAUDE.md,docs/om.md" {
		t.Errorf("instruction files: %q", got)
	}
}

func TestMainDispatchesLanding(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"--root", dir, "land", "agent/x"},
		{"--root", dir, "worktrees", "new", "task"},
		{"scaffold-commit", "--root", dir},
	} {
		var out, errOut bytes.Buffer
		code := Main(args, nil, &out, &errOut)
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if code != 1 || !strings.HasPrefix(lines[len(lines)-1], "STOP ") {
			t.Errorf("%v: exit %d, output %q %q", args, code, out.String(), errOut.String())
		}
	}
}
