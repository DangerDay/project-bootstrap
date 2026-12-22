package codexaudit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEffectiveInstructions(t *testing.T) {
	for _, tc := range instructionDiscoveryCases() {
		t.Run(tc.name, func(t *testing.T) {
			s := newScaffold(t)
			for path, content := range tc.files {
				s.write(path, content)
			}
			if tc.removeBase {
				s.remove(instructionsPath)
			}
			failures := Audit(s.root)
			if tc.code == "" {
				assertPasses(t, s.root)
			} else if !hasFailure(failures, tc.code) || !strings.Contains(strings.Join(failures, "\n"), "AGENTS.override.md") {
				t.Fatalf("expected %s against override, got %v", tc.code, failures)
			}
		})
	}
	t.Run("unreadable override", func(t *testing.T) {
		s := newScaffold(t)
		if err := os.Mkdir(s.path("AGENTS.override.md"), 0755); err != nil {
			t.Fatal(err)
		}
		if failures := Audit(s.root); !hasFailure(failures, "FILE_MISSING") {
			t.Fatalf("unreadable override fell back to base: %v", failures)
		}
	})
	t.Run("escaping override", func(t *testing.T) {
		s := newScaffold(t)
		outside := filepath.Join(t.TempDir(), "outside.md")
		if err := os.WriteFile(outside, []byte(controlInstructions), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, s.path("AGENTS.override.md")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if failures := Audit(s.root); !hasFailure(failures, "PATH_INVALID") {
			t.Fatalf("override escaped root: %v", failures)
		}
	})
}
