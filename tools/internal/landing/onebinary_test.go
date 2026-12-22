package landing

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A Codex project bootstrapped while Codex had its own audit program keeps its codex-audit-*
// file name (its CI may call it), gets the merged binary's bytes, and learns its client.
func TestMigrateRefreshesPreMergeCodexBinary(t *testing.T) {
	f := newFx(t)
	bundle := filepath.Join(t.TempDir(), "audit")
	body := "the merged binary\n"
	writeFile(t, filepath.Join(bundle, "scaffold-audit"), "#!/bin/sh\n# merged launcher\n")
	writeFile(t, filepath.Join(bundle, "client"), "claude\n")
	writeFile(t, filepath.Join(bundle, "bin", "scaffold-audit-linux-amd64"), body)
	writeFile(t, filepath.Join(bundle, "bin", "codex-audit-linux-amd64"), body)
	writeFile(t, filepath.Join(bundle, "bin", "SHA256SUMS"), fmt.Sprintf("%x  scaffold-audit-linux-amd64\n", sha256.Sum256([]byte(body))))
	audit := filepath.Join(f.proj, ".codex", "scaffold-audit")
	writeFile(t, filepath.Join(audit, "scaffold-audit"), "#!/bin/sh\n# old launcher\n")
	writeFile(t, filepath.Join(audit, "bin", "codex-audit-linux-amd64"), "the old codex binary\n")
	f.commitAll(wt{path: f.proj}, "commit the audit copy")

	f.adjust = func(p *Project) {
		p.Client, p.AuditDir, p.BundleDir = "codex", ".codex/scaffold-audit", bundle
	}
	f.migrate()
	want := map[string]string{
		"scaffold-audit":              "#!/bin/sh\n# merged launcher\n",
		"client":                      "codex\n",
		"bin/codex-audit-linux-amd64": body,
	}
	for rel, text := range want {
		data, err := os.ReadFile(filepath.Join(audit, filepath.FromSlash(rel)))
		if err != nil || string(data) != text {
			t.Errorf("%s = %q, %v; want %q", rel, data, err, text)
		}
	}
	if _, err := os.Stat(filepath.Join(audit, "bin", "scaffold-audit-linux-amd64")); err == nil {
		t.Error("migrate added a second binary beside the project's own")
	}
}

// A project holding both names gets both refreshed, and a checksum list naming what it holds.
func TestMigrateRefreshesBothBinaryNames(t *testing.T) {
	f := newFx(t)
	bundle := filepath.Join(t.TempDir(), "audit")
	body := "the next version\n"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	for _, goos := range []string{"linux", "darwin"} {
		writeFile(t, filepath.Join(bundle, "bin", "scaffold-audit-"+goos+"-amd64"), body)
	}
	writeFile(t, filepath.Join(bundle, "bin", "SHA256SUMS"), sum+"  scaffold-audit-darwin-amd64\n"+sum+"  scaffold-audit-linux-amd64\n")
	audit := filepath.Join(f.proj, ".codex", "scaffold-audit")
	for _, name := range []string{"scaffold-audit-linux-amd64", "codex-audit-linux-amd64", "codex-audit-darwin-amd64", "SHA256SUMS"} {
		writeFile(t, filepath.Join(audit, "bin", name), "old\n")
	}
	f.commitAll(wt{path: f.proj}, "commit the audit copy")
	f.adjust = func(p *Project) {
		p.Client, p.AuditDir, p.BundleDir = "codex", ".codex/scaffold-audit", bundle
	}
	f.migrate()
	want := map[string]string{
		"scaffold-audit-linux-amd64": body, "codex-audit-linux-amd64": body, "codex-audit-darwin-amd64": body,
		"SHA256SUMS": sum + "  codex-audit-darwin-amd64\n" + sum + "  scaffold-audit-linux-amd64\n" + sum + "  codex-audit-linux-amd64\n",
	}
	for name, text := range want {
		if data, err := os.ReadFile(filepath.Join(audit, "bin", name)); err != nil || string(data) != text {
			t.Errorf("%s = %q, %v; want %q", name, data, err, text)
		}
	}
}

func TestMigrateFromTheProjectsOwnCopySaysSo(t *testing.T) {
	f := newFx(t)
	audit := filepath.Join(f.proj, ".codex", "scaffold-audit")
	writeFile(t, filepath.Join(audit, "scaffold-audit"), "#!/bin/sh\n")
	f.commitAll(wt{path: f.proj}, "commit the audit copy")
	f.adjust = func(p *Project) { p.Client, p.AuditDir, p.BundleDir = "codex", ".codex/scaffold-audit", audit }
	if out := fmt.Sprint(f.migrate()); !strings.Contains(out, "AUDIT_NOT_REFRESHED") {
		t.Errorf("no AUDIT_NOT_REFRESHED in %s", out)
	}
}

// Rerunning init (to switch to the board) must not give a project a second binary per platform.
func TestInitCopySkipsAPlatformHeldUnderItsOldName(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, goos := range []string{"linux", "darwin"} {
		writeFile(t, filepath.Join(src, "bin", "scaffold-audit-"+goos+"-amd64"), "new")
	}
	writeFile(t, filepath.Join(dst, "bin", "codex-audit-linux-amd64"), "old")
	copied, existing, err := copyBundle(src, dst, "codex", false)
	if err != nil || fmt.Sprint(copied, existing) != "[bin/scaffold-audit-darwin-amd64] [bin/codex-audit-linux-amd64]" {
		t.Errorf("copied %v, left %v, %v", copied, existing, err)
	}
}
