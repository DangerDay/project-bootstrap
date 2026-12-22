package landing

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAuditBundlesKeepTheLauncherLF: the audit bundle carries a .gitattributes that
// keeps the POSIX launcher LF, so init's copy checks out runnable in a core.autocrlf=true
// clone (the selftest case "init: the audit copy's .gitattributes ..." follows it there).
func TestAuditBundlesKeepTheLauncherLF(t *testing.T) {
	for _, dir := range []string{"project-bootstrap/audit"} {
		p := filepath.Join("..", "..", "..", filepath.FromSlash(dir))
		if _, err := os.Stat(filepath.Join(p, "scaffold-audit")); err != nil {
			t.Fatalf("%s: no launcher: %v", dir, err)
		}
		data, err := os.ReadFile(filepath.Join(p, ".gitattributes"))
		if err != nil {
			t.Errorf("%s has no .gitattributes: %v", dir, err)
			continue
		}
		if !hasAttrLine(string(data)) {
			t.Errorf("%s/.gitattributes lacks the line `scaffold-audit text eol=lf`:\n%s", dir, data)
		}
	}
}
