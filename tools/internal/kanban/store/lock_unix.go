//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package store

import "syscall"

// osTryLock takes flock without waiting. flock belongs to the open file description, so two
// opens in one process exclude each other like two processes do.
func osTryLock(l *fileLock) (bool, error) {
	err := syscall.Flock(int(l.f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	switch err {
	case nil:
		return true, nil
	case syscall.EWOULDBLOCK, syscall.EINTR:
		return false, nil
	}
	return false, err
}

func osUnlock(l *fileLock) {
	syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
}

// processAlive reports whether pid names a running process. EPERM means it exists.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
