package secretscan

import (
	"bytes"
	"testing"
)

func TestControls(t *testing.T) {
	var output bytes.Buffer
	if n := Selftest(&output); n != 0 {
		t.Fatal(output.String())
	}
}
