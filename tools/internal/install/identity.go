package install

import (
	"os"
	"path/filepath"
)

// protectedDir is a directory an install may never touch, with its identity
// precomputed once per run.
type protectedDir struct {
	path string
	id   identity
}

// identity describes a path by file identity rather than spelling: chain holds
// the FileInfo of the deepest existing prefix of the path followed by each of its
// ancestors, and exact reports whether the path itself exists (chain[0] is then
// the path). Two spellings of one directory (a subst or mapped drive, a junction)
// compare equal through os.SameFile even though their strings never do.
type identity struct {
	chain []os.FileInfo
	exact bool
}

// pathIdentity builds the identity of path, which need not exist.
func pathIdentity(path string) identity {
	var id identity
	dir := path
	for {
		if info, err := os.Stat(dir); err == nil {
			if len(id.chain) == 0 {
				id.exact = dir == path
			}
			id.chain = append(id.chain, info)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return id
		}
		dir = parent
	}
}

// overlapsIdentity reports whether one path contains the other (or both name
// the same directory) by identity. A path that does not exist yet is contained
// in b when the deepest existing prefix of a, or any ancestor of it, is b itself;
// it cannot contain anything, so that direction requires the path to exist.
func overlapsIdentity(a, b identity) bool {
	return containsIdentity(b, a) || containsIdentity(a, b)
}

// containsIdentity reports whether inner is outer itself or lies beneath it.
func containsIdentity(outer, inner identity) bool {
	if !outer.exact || len(inner.chain) == 0 {
		return false
	}
	for _, ancestor := range inner.chain {
		if os.SameFile(ancestor, outer.chain[0]) {
			return true
		}
	}
	return false
}
