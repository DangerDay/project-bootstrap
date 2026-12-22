//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package store

import (
	"errors"
	"io/fs"
	"os"
	"time"
)

// Platforms without flock fall back to an exclusive-create marker next to the lock file. A
// marker older than a minute is taken to be left by a dead process; transactions take
// milliseconds. The shipped binaries never use this path.
func osTryLock(l *fileLock) (bool, error) {
	marker := l.path + ".excl"
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err == nil {
		f.Close()
		return true, nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return false, err
	}
	if info, serr := os.Stat(marker); serr == nil && time.Since(info.ModTime()) > time.Minute {
		os.Remove(marker)
	}
	return false, nil
}

func osUnlock(l *fileLock) {
	os.Remove(l.path + ".excl")
}

// processAlive cannot tell here, so a known pid counts as alive and only the lease's heartbeat
// age can make it stale.
func processAlive(pid int) bool { return pid > 0 }
