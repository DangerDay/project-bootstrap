package worktrees

import (
	"io/fs"
	"syscall"
	"time"
)

// placedAt is the inode change time, which extraction cannot set back: `tar -x` restores
// modification times from the archive, and setting them is itself a change that moves ctime.
func placedAt(info fs.FileInfo) time.Time {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(int64(st.Ctimespec.Sec), int64(st.Ctimespec.Nsec))
	}
	return time.Time{}
}
