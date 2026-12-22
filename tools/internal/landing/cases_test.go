package landing

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// TestCases runs the selftest's case table (cases.go) through the in-package adapter; each
// audit's TestSelftest runs it again through its own. It runs in parallel with the other
// tests, on TestMain's isolated git, so it skips the cases that change the process
// (TestCasesAlone runs those). Each failing case is its own error, with its result line and
// full output, so a failure under load explains itself.
func TestCases(t *testing.T) {
	t.Parallel()
	runCases(t, selftestOpts{shared: true})
}

// TestCasesAlone runs the Alone cases (they change PATH), before any parallel test starts.
func TestCasesAlone(t *testing.T) {
	runCases(t, selftestOpts{alone: true})
}

func runCases(t *testing.T, opts selftestOpts) {
	var out bytes.Buffer
	opts.onFail = func(name, why string) { t.Errorf("landing case %q failed:\n%s", name, why) }
	selftest(&out, func(root string) Project { return testProject(root, true, true) }, opts)
	if t.Failed() || testing.Verbose() {
		t.Log(out.String())
	}
}

// TestCase runs the cases whose names match $LANDING_CASE (a regexp), each as a subtest, so a
// fix or a planted mutant can be checked against a few cases without the whole table. It
// skips without the variable, and skips Templates and Alone cases (TestCases' adapter has no
// templates, and Alone cases change PATH).
func TestCase(t *testing.T) {
	pat := os.Getenv("LANDING_CASE")
	if pat == "" {
		t.Skip("LANDING_CASE not set")
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	template := filepath.Join(tmp, "template")
	if err := buildTemplate(template); err != nil {
		t.Fatal(err)
	}
	project := func(root string) Project { return testProject(root, true, true) }
	for i, c := range Cases() {
		if !re.MatchString(c.Name) || c.Templates || c.Alone {
			continue
		}
		i, c := i, c
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			if why := runCase(filepath.Join(tmp, fmt.Sprint(i)), template, c, project); why != "" {
				t.Error(why)
			}
		})
	}
}
