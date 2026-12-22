package prebuilt

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var binaryName = regexp.MustCompile(`^(.+)-(windows|darwin|linux)-(amd64|arm64)(\.exe)?$`)

// Build makes dir's missing binaries from the checkout's source, for a machine that has Go but
// cannot reach the release. The pinned Go version gives the same bytes, so they must pass the
// same checksums.
func Build(repo, dir string, out io.Writer) error {
	goTool := os.Getenv("GO")
	if goTool == "" {
		goTool = "go"
	}
	if _, err := exec.LookPath(goTool); err != nil {
		return errors.New("Go is not installed to build them instead")
	}
	version, err := os.ReadFile(filepath.Join(repo, "tools", ".go-version"))
	if err != nil {
		return err
	}
	missing, err := Missing(dir)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "prebuilt-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for _, s := range missing {
		m := binaryName.FindStringSubmatch(s.Name)
		if m == nil {
			return fmt.Errorf("%s: not a name this repository builds", s.Name)
		}
		fmt.Fprintf(out, "BUILD %s\n", s.Name)
		built := filepath.Join(tmp, s.Name)
		cmd := exec.Command(goTool, "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -buildid=", "-o", built, ".")
		cmd.Dir = filepath.Join(repo, "tools", "cmd", m[1])
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+m[2], "GOARCH="+m[3], "GOFLAGS=-mod=vendor",
			"GOTOOLCHAIN=go"+strings.TrimSpace(string(version)))
		if text, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %w\n%s", s.Name, err, text)
		}
		data, err := os.ReadFile(built)
		if err != nil {
			return err
		}
		if hashOf(data) != s.Hash {
			return fmt.Errorf("%s: the build does not match %s; if you changed tools/, run tools/build.sh", s.Name, SumsFile)
		}
		if err := place(filepath.Join(dir, s.Name), data); err != nil {
			return err
		}
	}
	return nil
}
