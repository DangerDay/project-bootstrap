package store

import (
	"fmt"
	"hash/fnv"
	"path/filepath"
	"runtime"
	"strings"
)

// BoardKey is the board root as the file system compares it: symlinks resolved, cleaned, and
// case folded on Windows and macOS, so two spellings of one folder give the same key. The
// server's port and the board's id both come from it (CONTRACT.md section 5.1).
func BoardKey(root string) string {
	key := root
	if real, err := filepath.EvalSymlinks(root); err == nil {
		key = real
	}
	key = filepath.Clean(key)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		key = strings.ToLower(key)
	}
	return key
}

// BoardID names the board at root: 16 hex characters of an FNV-1a hash of its key. A page
// compares it to tell this project's board from another one that took the same port.
func BoardID(root string) string {
	h := fnv.New64a()
	h.Write([]byte(BoardKey(root)))
	return fmt.Sprintf("%016x", h.Sum64())
}

// Alive reports whether process pid is running, as the lease checks it.
func (s *Store) Alive(pid int) bool { return s.alive(pid) }
