package knowledge

import (
	"bytes"
	"testing"
)

func TestReportControls(t *testing.T) {
	var out bytes.Buffer
	if failed := Selftest(&out); failed > 0 {
		t.Fatalf("%d knowledge report controls failed:\n%s", failed, out.String())
	}
}

func TestValidFilePasses(t *testing.T) {
	if got := CheckFile("docs/agents/x.md", ValidFile()); len(got) > 0 {
		t.Fatalf("the shared valid knowledge file fails: %+v", got)
	}
}

func TestMapPathsSkipWhatOnlyLooksLikeAPath(t *testing.T) {
	d := parse("Owns: `src/`\n\n## Map\n\n- `src/a.go:12`, `origin/main`, `https://x.dev/a`, `--flag/x`, `./src/b.go#L3`\n")
	got := mapPaths(t.TempDir(), d) // nothing exists there, so no span names a top-level entry
	if len(got) != 0 {
		t.Fatalf("expected no mapped paths in an empty root, got %v", got)
	}
}
