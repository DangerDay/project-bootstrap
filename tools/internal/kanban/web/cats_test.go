package web

import (
	"os/exec"
	"testing"
)

// Plays the page's cats.js in Node on a stub page. The page itself needs no Node, so a machine
// without it skips this.
func TestCats(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	out, err := exec.Command(node, "testdata/cats_test.mjs", "cats.js").CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("%s", out)
}
