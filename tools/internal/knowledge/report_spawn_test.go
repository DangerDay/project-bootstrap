package knowledge

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The git shim: TestReportListsFilesOnce puts a copy of this test binary first on PATH as
// git. Run that way (shimLog set), it logs its arguments and runs the real git.
const (
	shimLog  = "KNOWLEDGE_TEST_GIT_LOG"
	shimReal = "KNOWLEDGE_TEST_GIT_REAL"
)

func TestMain(m *testing.M) {
	if log := os.Getenv(shimLog); log != "" {
		os.Exit(gitShim(log))
	}
	os.Exit(m.Run())
}

func gitShim(log string) int {
	if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintln(f, strings.Join(os.Args[1:], "\x1f"))
		f.Close()
	}
	cmd := exec.Command(os.Getenv(shimReal), os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		fmt.Fprintln(os.Stderr, err)
		return 127
	}
	return 0
}

// TestReportListsFilesOnce: the report checks every knowledge file's Owns and map entries
// against the project's files with a small constant number of `git ls-files` runs, not one
// per entry, and still finds the entries that match nothing.
func TestReportListsFilesOnce(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	shimDir := t.TempDir()
	name := "git"
	if runtime.GOOS == "windows" {
		name = "git.exe"
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shimDir, name), data, 0o755); err != nil {
		t.Fatal(err)
	}

	small, smallOut := lsFilesRuns(t, real, shimDir, 3)
	t.Logf("git ls-files runs: %d for 3 files", small)
	large, largeOut := lsFilesRuns(t, real, shimDir, 15)
	t.Logf("git ls-files runs: %d for 15 files", large)
	if large > 3 || large != small {
		t.Fatalf("git ls-files ran %d times for 3 knowledge files and %d for 15; want the same small constant (at most 3)\n%s", small, large, largeOut)
	}
	for _, out := range []string{smallOut, largeOut} {
		for _, want := range []string{
			"STALE   k000: ", "owns missing/x.go, which matches no file", "owns nothing/*.go, which matches no file",
			"STALE   k001: ", "its map names src/gone.go, which is gone",
			"CURRENT k002: ",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("the report lacks %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "STALE   k002") || strings.Contains(out, "build/out.bin") || strings.Contains(out, "local/") {
			t.Fatalf("an entry that matches a file was reported:\n%s", out)
		}
	}
}

// lsFilesRuns builds a project with n knowledge files and reports on it with the git shim
// first on PATH. It returns how many git processes ran ls-files, and the report.
func lsFilesRuns(t *testing.T, real, shimDir string, n int) (int, string) {
	root := t.TempDir()
	gitIn := func(args ...string) {
		t.Helper()
		cmd := exec.Command(real, append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x", "GIT_CONFIG_GLOBAL="+filepath.Join(root, ".no-global"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	write := func(rel, text string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn("init", "-q", "-b", "main")
	gitIn("config", "core.autocrlf", "false")
	write(".claude/scaffold.json", `{"knowledge_dir": "docs/agents"}`+"\n")
	write(".gitignore", "build/\n")
	for i := 0; i < n; i++ {
		write(fmt.Sprintf("src/f%03d.go", i), "package src\n")
		write(fmt.Sprintf("gen/g%03d.go", i), "package gen\n")
	}
	// Commit the knowledge files with the tracked sources; the untracked and ignored files
	// come after, so they match through ls-files --others and the existence check.
	for i := 0; i < n; i++ {
		owns := fmt.Sprintf("`src/f%03d.go`, `gen/*.go`, `local/`, `build/out.bin`", i)
		mapLine := fmt.Sprintf("- `src/f%03d.go`: the source.", i)
		switch i {
		case 0:
			owns += ", `missing/x.go`, `nothing/*.go`"
		case 1:
			mapLine += "\n- `src/gone.go`: removed long ago."
		}
		write(fmt.Sprintf("docs/agents/k%03d.md", i), fmt.Sprintf(
			"# k%03d: an area\n\nOwns: %s\n\n## Map\n\n%s\n\n## Invariants\n\n- none.\n\n## Landmines\n\n- none.\n\n## Verify\n\n- `go test ./...`: all.\n",
			i, owns, mapLine))
	}
	gitIn("add", "-A")
	gitIn("commit", "-q", "-m", "init")
	write("local/notes.txt", "untracked\n")
	write("build/out.bin", "ignored\n")

	log := filepath.Join(t.TempDir(), "git.log")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(shimLog, log)
	t.Setenv(shimReal, real)
	text, _, err := report(root, ".claude/scaffold.json", DefaultMaxBehind, false)
	os.Unsetenv(shimLog)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the shim logged no git run (%v); is git resolved from PATH?", err)
	}
	runs := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if subcommand(strings.Split(strings.TrimRight(line, "\r"), "\x1f")) == "ls-files" {
			runs++
		}
	}
	return runs, text
}

// subcommand is git's subcommand in args, past the global options that take a value.
func subcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-C" || a == "-c" || a == "--git-dir" || a == "--work-tree":
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return a
		}
	}
	return ""
}
