package install

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// samePath reports whether two cleaned absolute paths name the same location.
// Windows file systems are case-insensitive, so the comparison is too there.
func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// isRelativeTo mirrors pathlib's is_relative_to for cleaned absolute paths:
// child is parent itself or lies somewhere beneath it.
func isRelativeTo(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolvePath mirrors Path.resolve(strict=False): the path is made absolute and
// cleaned, and symlinks in whatever prefix of it exists are evaluated.
func resolvePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	existing := abs
	var rest []string
	for {
		if resolved, err := filepath.EvalSymlinks(existing); err == nil {
			return filepath.Join(append([]string{resolved}, rest...)...), nil
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return abs, nil
		}
		rest = append([]string{filepath.Base(existing)}, rest...)
		existing = parent
	}
}

// expandUser mirrors Path.expanduser for a leading "~" component.
func expandUser(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") && !strings.HasPrefix(path, "~\\") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[1:])
}

// isSymlink reports whether path itself is a symbolic link (or, on Windows, a
// junction). A missing path is not a link.
func isSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

// exists reports whether path names anything at all, without following links.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// existsFollowing mirrors Path.exists: links are followed, so a dangling link
// does not count.
func existsFollowing(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// sortedKeys returns the keys of m in ascending order so that walks, plans, and
// output are deterministic.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
