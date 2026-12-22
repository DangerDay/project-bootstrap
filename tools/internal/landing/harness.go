package landing

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// findSh finds sh: on Windows Git for Windows' own sh.exe beside `git --exec-path`, so
// `sh verify.sh` works with only git on PATH; elsewhere sh on PATH.
func findSh(ctx context.Context) (string, error) {
	if runtime.GOOS != "windows" {
		return exec.LookPath("sh")
	}
	res := gitRun(ctx, ".", true, nil, nil, "--exec-path")
	if res.ok() {
		dir := filepath.Clean(filepath.FromSlash(strings.TrimSpace(res.stdout)))
		for d := dir; ; {
			for _, rel := range []string{`bin\sh.exe`, `usr\bin\sh.exe`} {
				if info, err := os.Stat(filepath.Join(d, rel)); err == nil && !info.IsDir() {
					return filepath.Join(d, rel), nil
				}
			}
			parent := filepath.Dir(d)
			if parent == d {
				break
			}
			d = parent
		}
	}
	if p, err := exec.LookPath("sh"); err == nil {
		return p, nil
	}
	return "", errors.New("no sh found beside git or on PATH")
}

// harnessResult is how one harness run ended.
type harnessResult struct {
	passed   bool
	timedOut bool
	exit     int
	log      string   // the log file's path
	tail     []string // its last lines, for a failure
}

// tailLines is how much of a failed harness log the STOP shows.
const tailLines = 20

// runHarness runs command in dir under shell, stdin empty, AGENT_LAND=1 set, output to a
// new log file under logDir. At the timeout, or when ctx ends, the whole process tree is
// killed. Output goes to the file directly, so a grandchild still holding it cannot keep
// the run waiting.
func runHarness(ctx context.Context, dir, shell, command string, timeout time.Duration, logDir, label string) (harnessResult, error) {
	return runHarnessEnv(ctx, dir, shell, command, timeout, logDir, label, nil)
}

// runHarnessEnv is runHarness with extra NAME=value variables.
func runHarnessEnv(ctx context.Context, dir, shell, command string, timeout time.Duration, logDir, label string, env []string) (harnessResult, error) {
	var res harnessResult
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return res, err
	}
	res.log = filepath.Join(logDir, fmt.Sprintf("%s-%s.log", label, time.Now().UTC().Format("20060102T150405.000000000Z")))
	logf, err := os.OpenFile(res.log, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return res, err
	}
	defer logf.Close()
	shPath := ""
	if shell == "sh" {
		if shPath, err = findSh(ctx); err != nil {
			return res, err
		}
	}
	cmd := shellCommand(shell, shPath, command)
	cmd.Dir = dir
	cmd.Stdin = nil
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.Env = append(append(os.Environ(), "AGENT_LAND=1"), env...)
	tree := newTree(cmd)
	if err := cmd.Start(); err != nil {
		return res, err
	}
	defer tree.close()
	if err := tree.started(); err != nil {
		cmd.Wait()
		return res, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var waitErr error
	select {
	case waitErr = <-done:
	case <-timer.C:
		res.timedOut = true
		tree.kill()
		waitErr = <-done
	case <-ctx.Done():
		tree.kill()
		<-done
		return res, ctx.Err()
	}
	if res.timedOut {
		fmt.Fprintf(logf, "\nagent-land: killed after %s (harness_timeout)\n", timeout)
	}
	var exitErr *exec.ExitError
	switch {
	case waitErr == nil:
		res.passed = !res.timedOut
	case errors.As(waitErr, &exitErr):
		res.exit = exitErr.ExitCode()
	default:
		return res, waitErr
	}
	logf.Sync()
	res.tail = lastLines(res.log, tailLines)
	return res, nil
}

func lastLines(path string, n int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var ring []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		ring = append(ring, strings.TrimRight(sc.Text(), "\r"))
		if len(ring) > n {
			ring = ring[1:]
		}
	}
	return ring
}

// logLabel makes a branch name safe as part of a file name.
func logLabel(branch string) string {
	var b strings.Builder
	for _, r := range branch {
		if r == '-' || r == '.' || r == '_' || ('0' <= r && r <= '9') || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
