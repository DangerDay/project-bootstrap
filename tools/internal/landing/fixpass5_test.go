package landing

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundleBytesCmdIsCRLF(t *testing.T) {
	for _, in := range []string{"@echo off\nexit /b 0\n", "@echo off\r\nexit /b 0\r\n", "@echo off\r\nexit /b 0\n"} {
		if got := string(bundleBytes("scaffold-audit.cmd", "claude", []byte(in))); got != "@echo off\r\nexit /b 0\r\n" {
			t.Errorf("bundleBytes(%q) = %q", in, got)
		}
	}
	if got := string(bundleBytes("scaffold-audit", "claude", []byte("#!/bin/sh\n"))); got != "#!/bin/sh\n" {
		t.Errorf("the POSIX launcher changed: %q", got)
	}
}

// A cached pass whose directory is gone, or was never a worktree, is dropped on every write.
func TestBaselinePrunesGoneDirectories(t *testing.T) {
	common := t.TempDir()
	gone := filepath.ToSlash(filepath.Join(t.TempDir(), "gone"))
	stale := strings.Join([]string{"tree1", "pass", "log1", gone, "admin@1", "sh verify.sh"}, "\t")
	os.MkdirAll(filepath.Join(common, "agent-land"), 0o755)
	os.WriteFile(filepath.Join(common, "agent-land", baselineFile), []byte(stale+"\nold\tpass\tlog\tcmd\n"), 0o644)
	main := t.TempDir()
	os.Mkdir(filepath.Join(main, ".git"), 0o755)
	writeBaseline(common, "tree2", baselineDir(main), "sh verify.sh", "log2")
	data, _ := os.ReadFile(filepath.Join(common, "agent-land", baselineFile))
	if strings.Contains(string(data), gone) || strings.Contains(string(data), "old\t") {
		t.Fatalf("stale lines kept:\n%s", data)
	}
	if log, ok := readBaseline(common, "tree2", baselineDir(main), "sh verify.sh"); !ok || log != "log2" {
		t.Fatalf("the new pass is not read back: %q %v\n%s", log, ok, data)
	}
	os.Remove(filepath.Join(main, ".git"))
	pruneBaseline(common)
	if data, _ := os.ReadFile(filepath.Join(common, "agent-land", baselineFile)); len(strings.TrimSpace(string(data))) != 0 {
		t.Fatalf("a pass for a checkout that is gone survives the prune:\n%s", data)
	}
}
