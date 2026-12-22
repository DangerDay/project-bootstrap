//go:build !windows

package chat

import (
	"os"
	"os/exec"
	"syscall"
)

// ownProcessGroup puts the child in its own process group so the whole tree
// can be killed.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killTree(p *os.Process) error {
	if p == nil {
		return nil
	}
	if err := syscall.Kill(-p.Pid, syscall.SIGKILL); err != nil {
		return p.Kill()
	}
	return nil
}
