package codexaudit

import (
	"bytes"
	"strings"

	"testing"
)

func TestStatusRequiresVisibleContent(t *testing.T) {
	for _, tc := range statusVisibilityCases() {
		t.Run(tc.name, func(t *testing.T) {
			s := newScaffold(t)
			s.write("docs/STATUS.md", tc.content)
			failures := Audit(s.root)
			if tc.code == "" {
				assertPasses(t, s.root)
			} else if !hasFailure(failures, tc.code) {
				t.Fatalf("expected %s, got %q", tc.code, failures)
			}
		})
	}
}

func TestHarnessCommandBoundaries(t *testing.T) {
	for _, tc := range harnessBoundaryCases() {
		t.Run(tc.name, func(t *testing.T) {
			s := newScaffold(t)
			s.write("AGENTS.md", strings.Replace(controlInstructions, "Run `python tools/verify.py` before claiming completion.", tc.content, 1))
			s.write("docs/runbooks/verify.md", tc.content)
			failures := Audit(s.root)
			if tc.code == "" {
				assertPasses(t, s.root)
			} else {
				for _, code := range []string{"INSTRUCTIONS_NO_HARNESS", "RUNBOOK_NO_HARNESS"} {
					if !hasFailure(failures, code) {
						t.Fatalf("expected %s, got %q", code, failures)
					}
				}
			}
		})
	}
}

func TestSelftest(t *testing.T) {
	var out bytes.Buffer
	if code := Main([]string{"selftest"}, &out, &out); code != 0 {
		t.Fatalf("selftest exit %d: %s", code, out.String())
	}
}
