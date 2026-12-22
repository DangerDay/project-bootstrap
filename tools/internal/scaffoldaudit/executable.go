package scaffoldaudit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// posixBinary is a non-Windows audit binary in a committed bin/, which runs only with its
// executable bit.
var posixBinary = regexp.MustCompile(`^(?:scaffold|codex)-audit-(?:linux|darwin)-(?:amd64|arm64)$`)

// boardLauncher is agent-kanban's project launcher, which the Operating model's board commands
// run.
const boardLauncher = ".agent-kanban/agent-kanban"

// checkExecutable: a launcher or POSIX binary committed under auditDir (the project's
// .claude/scaffold-audit or .codex/scaffold-audit), and the board launcher, are recorded in
// the index as 100755. From Windows, git records 100644 unless told otherwise, and Linux,
// macOS, and CI then refuse to run the session hook, the runbook's commands, land, and the
// board. Only a repository whose own .git git can read is checked; untracked files are not.
func (a *audit) checkExecutable(g, auditDir string) {
	if _, err := os.Stat(filepath.Join(a.root, ".git")); err != nil || !GitAvailable() {
		return
	}
	out, err := exec.Command("git", "-C", a.root, "-c", "core.quotePath=false", "ls-files", "-s", "-z", "--", auditDir, boardLauncher).Output()
	if err != nil {
		return
	}
	for _, entry := range strings.Split(string(out), "\x00") {
		meta, rel, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) < 1 || fields[0] != "100644" {
			continue
		}
		dir, name := filepath.ToSlash(filepath.Dir(rel)), filepath.Base(rel)
		launcher := dir == auditDir && name == "scaffold-audit"
		binary := dir == auditDir+"/bin" && posixBinary.MatchString(name)
		if launcher || binary || rel == boardLauncher {
			a.fail(g, "AUDIT_NOT_EXECUTABLE", rel, 0,
				"committed without its executable bit (100644), so Linux, macOS, and CI cannot run it - dispatch the landing owner for scaffold-commit, which sets the mode")
		}
	}
}

// ExecutableFailures is checkExecutable for the Codex adapter.
func ExecutableFailures(root, auditDir string) []string {
	a := &audit{root: root}
	a.checkExecutable("required-files", auditDir)
	return portableFailures(a.failures)
}

// ExecCase is one control of AUDIT_NOT_EXECUTABLE that both audits run: Files written into
// the baseline fixture made a repository, then staged, with Executable marked 100755 in the
// index. Code is the failure, or "" for a shape that passes.
type ExecCase struct {
	Name       string
	Files      map[string]string
	Executable []string
	Unstaged   bool // write the files but stage none
	Code       string
}

// ExecCases are the shared controls for the audit folder auditDir; prefix names its binaries
// ("scaffold" or "codex").
func ExecCases(auditDir, prefix string) []ExecCase {
	launcher := auditDir + "/scaffold-audit"
	linux := auditDir + "/bin/" + prefix + "-audit-linux-amd64"
	darwin := auditDir + "/bin/" + prefix + "-audit-darwin-arm64"
	all := map[string]string{
		launcher: "#!/bin/sh\n", auditDir + "/scaffold-audit.cmd": "@echo off\r\n",
		linux: "elf\n", darwin: "mach-o\n", auditDir + "/bin/" + prefix + "-audit-windows-amd64.exe": "pe\n",
		auditDir + "/bin/README.md": "# bin\n", auditDir + "/bin/SHA256SUMS": "sums\n",
	}
	return []ExecCase{
		{Name: "executable: committed launcher without its executable bit", Files: map[string]string{launcher: "#!/bin/sh\n"}, Code: "AUDIT_NOT_EXECUTABLE"},
		{Name: "executable: committed linux binary without its executable bit", Files: all, Executable: []string{launcher, darwin}, Code: "AUDIT_NOT_EXECUTABLE"},
		{Name: "executable: committed launcher and binaries marked executable", Files: all, Executable: []string{launcher, linux, darwin}},
		{Name: "executable: committed board launcher without its executable bit", Files: map[string]string{boardLauncher: "#!/bin/sh\n"}, Code: "AUDIT_NOT_EXECUTABLE"},
		{Name: "executable: committed board launcher marked executable", Files: map[string]string{boardLauncher: "#!/bin/sh\n"}, Executable: []string{boardLauncher}},
		{Name: "executable: launcher on disk but not committed", Files: map[string]string{launcher: "#!/bin/sh\n"}, Unstaged: true},
	}
}

// StageExecCase makes root a repository holding c: its files written and staged, its
// Executable paths marked 100755 in the index. A launcher file c names but does not stage
// stays untracked.
func StageExecCase(root string, c ExecCase) error {
	if err := GitRepoFixture(root); err != nil {
		return err
	}
	git := func(args ...string) error {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
		return nil
	}
	for rel, text := range c.Files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			return err
		}
		if c.Unstaged {
			continue
		}
		if err := git("add", "--", rel); err != nil {
			return err
		}
	}
	for _, rel := range c.Executable {
		if err := git("update-index", "--chmod=+x", "--", rel); err != nil {
			return err
		}
	}
	return nil
}
