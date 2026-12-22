//go:build windows

package server

import (
	"os/exec"
	"syscall"
)

// createNoWindow is CREATE_NO_WINDOW: the server usually runs detached, and without it every git
// call would flash a console window.
const createNoWindow = 0x08000000

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
