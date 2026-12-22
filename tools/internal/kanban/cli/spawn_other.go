//go:build !windows

package cli

import (
	"os/exec"
	"syscall"
)

// startDetached starts a process that outlives this one: a new session, so a terminal hangup or
// a process-group kill of the caller does not reach it, and stdio on the null device so it never
// holds a hook's output pipe open.
func startDetached(name string, args []string, dir string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
