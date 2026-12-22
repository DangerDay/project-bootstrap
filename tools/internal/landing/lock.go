package landing

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// lockFile is the lock `land` and `scaffold-commit` share, in the common git dir so every
// worktree of the repository sees the same one.
const lockFile = "agent-land.lock"

// lockGrace is how long past the harness timeout a lock may live before it counts as stale.
const lockGrace = 15 * time.Minute

type lockInfo struct {
	PID     int    `json:"pid"`
	Host    string `json:"host"`
	Command string `json:"command"`
	Start   string `json:"start"` // RFC 3339, UTC
}

// heldLock is a lock this process holds; release removes it only while it is still ours.
type heldLock struct {
	path string
	info lockInfo
}

func (l *heldLock) release() {
	if l == nil {
		return
	}
	data, err := os.ReadFile(l.path)
	if err != nil {
		return
	}
	var now lockInfo
	if json.Unmarshal(data, &now) == nil && now == l.info {
		os.Remove(l.path)
	}
}

// errLocked carries the holder of a live lock.
type errLocked struct{ holder lockInfo }

func (e *errLocked) Error() string {
	return fmt.Sprintf("another %s (pid %d on %s, started %s) holds the landing lock", e.holder.Command, e.holder.PID, e.holder.Host, e.holder.Start)
}

// takeLock creates the lock with O_EXCL. A lock whose pid is dead on this host, one older
// than maxAge, or one that cannot be read is stale: it is replaced, and stale reports it.
func takeLock(common, command string, maxAge time.Duration, now time.Time) (l *heldLock, stale *lockInfo, err error) {
	return takeLockAt(filepath.Join(common, lockFile), command, maxAge, now)
}

func takeLockAt(p, command string, maxAge time.Duration, now time.Time) (l *heldLock, stale *lockInfo, err error) {
	host, _ := os.Hostname()
	info := lockInfo{PID: os.Getpid(), Host: host, Command: command, Start: now.UTC().Format(time.RFC3339)}
	data, _ := json.Marshal(info)
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			_, werr := f.Write(append(data, '\n'))
			cerr := f.Close()
			if werr != nil || cerr != nil {
				os.Remove(p)
				return nil, nil, errors.Join(werr, cerr)
			}
			return &heldLock{p, info}, stale, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, nil, err
		}
		old, readErr := os.ReadFile(p)
		if readErr != nil && errors.Is(readErr, os.ErrNotExist) {
			continue // released between the two calls
		}
		var holder lockInfo
		if readErr == nil && json.Unmarshal(old, &holder) == nil {
			if !lockStale(holder, host, maxAge, now) {
				return nil, nil, &errLocked{holder}
			}
		} else if info, err := os.Stat(p); err == nil && now.Sub(info.ModTime()) <= maxAge {
			// Unreadable but recent: another process has created it and not yet written it.
			holder = lockInfo{Command: "land or scaffold-commit", Start: info.ModTime().UTC().Format(time.RFC3339)}
			return nil, nil, &errLocked{holder}
		}
		stale = &holder
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, err
		}
	}
	return nil, nil, errors.New("could not take the landing lock")
}

func lockStale(h lockInfo, host string, maxAge time.Duration, now time.Time) bool {
	start, err := time.Parse(time.RFC3339, h.Start)
	if err != nil || now.Sub(start) > maxAge {
		return true
	}
	return h.Host == host && h.PID > 0 && !pidAlive(h.PID)
}
