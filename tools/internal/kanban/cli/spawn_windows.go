//go:build windows

package cli

import (
	"os/exec"
	"syscall"
)

const (
	createNewProcessGroup  = 0x00000200
	createBreakawayFromJob = 0x01000000
	createNoWindow         = 0x08000000
)

// startDetached starts a process that outlives this one: its own process group, no console
// window, stdio on the null device so it never holds a hook's output pipe open, and out of the
// caller's job object when the job allows it (a client that kills its job when a hook ends
// would otherwise take the server with it). CREATE_NO_WINDOW rather than DETACHED_PROCESS gives
// it a hidden console that the git and client processes it starts share, so none of them flash
// a window.
func startDetached(name string, args []string, dir string) error {
	var err error
	for _, flags := range []uint32{
		createNewProcessGroup | createNoWindow | createBreakawayFromJob,
		createNewProcessGroup | createNoWindow,
	} {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
		if err = cmd.Start(); err == nil {
			go cmd.Wait()
			return nil
		}
	}
	return err
}
