//go:build windows

package chat

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// ownProcessGroup hides the console window; the server runs detached.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// killTree ends the child and everything it started. taskkill /T walks the
// parent links, which is what Windows has instead of process groups.
func killTree(p *os.Process) error {
	if p == nil {
		return nil
	}
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(p.Pid))
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := kill.Run(); err != nil {
		return p.Kill()
	}
	return nil
}
