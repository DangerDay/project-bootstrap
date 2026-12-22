package worktrees

import (
	"strings"
	"testing"
)

func TestSelftest(t *testing.T) {
	var out strings.Builder
	if failed := Selftest(&out); failed > 0 {
		t.Fatalf("%d worktree sweep cases failed:\n%s", failed, out.String())
	}
}
