//go:build !windows && !linux && !darwin

package worktrees

import (
	"io/fs"
	"time"
)

// placedAt is unknown on this platform; modification time alone decides.
func placedAt(fs.FileInfo) time.Time { return time.Time{} }
