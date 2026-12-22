//go:build !windows

package landing

import (
	"os/exec"
	"syscall"
)

// pidAlive reports whether a process with this id is running.
func pidAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// shellCommand runs command under sh as one -c argument.
func shellCommand(shell, shPath, command string) *exec.Cmd {
	return exec.Command(shPath, "-c", command)
}

// procTree is the harness and everything it starts: its own process group.
type procTree struct{ cmd *exec.Cmd }

func newTree(cmd *exec.Cmd) *procTree {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &procTree{cmd: cmd}
}

func (t *procTree) started() error { return nil }

// kill ends the process group: the shell and everything it started.
func (t *procTree) kill() {
	if t.cmd.Process == nil {
		return
	}
	syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
	t.cmd.Process.Kill()
}

// close kills whatever the harness left running in its group.
func (t *procTree) close() {
	if t.cmd.Process != nil {
		syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
	}
}
