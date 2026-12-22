package scaffoldaudit

import (
	"bytes"
	"regexp"
	"testing"
)

func TestSelftest(t *testing.T) {
	var out bytes.Buffer
	if code := runSelftest(nil, &out, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
}

// An absent hook is allowed, so the check list says it was not requested rather than blocked.
func TestHookCheckStateNamesWhyItSkipped(t *testing.T) {
	for _, tc := range []struct {
		name, hook, state string
		exit              int
	}{
		{"no hook requested", "", "SKIP (not requested)", 0},
		{"malformed hook", `,
  "hook": "verify-on-edit"`, "SKIP (blocked by an earlier failure)", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := both(buildFixture, sub(manifestPath, `,\n  "hook": [^\n]+`, tc.hook))(root); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if code := run([]string{"--root", root}, &out, &out); code != tc.exit {
				t.Fatalf("exit %d, want %d:\n%s", code, tc.exit, out.String())
			}
			want := regexp.MustCompile(`(?m)^  hook +` + regexp.QuoteMeta(tc.state) + `$`)
			if !want.MatchString(out.String()) {
				t.Fatalf("hook line is not %q:\n%s", tc.state, out.String())
			}
		})
	}
}
