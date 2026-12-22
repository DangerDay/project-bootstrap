package worktrees

import (
	"io/fs"
	"syscall"
	"time"
)

// placedAt is when the file was put here: its creation time. Extracting an archive (`git
// archive | tar -x`) restores modification times from the commit, so only this shows that a
// just-extracted scratch copy is new.
func placedAt(info fs.FileInfo) time.Time {
	if d, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		return time.Unix(0, d.CreationTime.Nanoseconds())
	}
	return time.Time{}
}
