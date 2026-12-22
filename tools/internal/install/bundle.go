package install

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ignoredDirs are pruned from every bundle walk, matching the Python installer.
var ignoredDirs = map[string]bool{
	".git":         true,
	"__pycache__":  true,
	"node_modules": true,
	".venv":        true,
}

// Bundle is one skill as a client receives it: the shared Source, plus the files only that
// client needs from Overlay ("" when it has none).
type Bundle struct {
	Source  string
	Overlay string
}

// layered is the bundle for a skill, with <repo>/<agent>/<skill> as its overlay if present.
func layered(repoRoot, agent, name, source string) (Bundle, error) {
	overlay := filepath.Join(repoRoot, agent, name)
	info, err := os.Lstat(overlay)
	if errors.Is(err, fs.ErrNotExist) || samePath(overlay, source) {
		return Bundle{Source: source}, nil
	}
	if err != nil {
		return Bundle{}, err
	}
	if !info.IsDir() {
		return Bundle{}, fmt.Errorf("Client files for %s must be a plain directory: %s", name, overlay)
	}
	return Bundle{Source: source, Overlay: overlay}, nil
}

// An audit binary's name now, and while Codex shipped its own audit program. Launchers
// committed to Codex projects before then look for only the old name in the installed skill, so
// the Codex bundle offers every platform under both: a skill installed into a project is shared
// with machines unlike the one that installed it.
const (
	auditBinary       = "audit/bin/scaffold-audit-"
	legacyAuditBinary = "audit/bin/codex-audit-"
)

// Files lists the bundle's files as they install. A file in both the source and the overlay
// is an error: neither copy may silently win.
func (b Bundle) Files() (map[string]string, error) {
	files, err := BundleFiles(b.Source)
	if err != nil || b.Overlay == "" {
		return files, err
	}
	own, err := BundleFiles(b.Overlay)
	if err != nil {
		return nil, err
	}
	for _, rel := range sortedKeys(own) {
		if shared, both := files[rel]; both {
			return nil, fmt.Errorf("Client file also exists in the shared skill: %s and %s", own[rel], shared)
		}
		files[rel] = own[rel]
	}
	if marker, ok := own["audit/client"]; ok {
		client, err := os.ReadFile(marker)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(string(client)) == "codex" {
			for _, rel := range sortedKeys(files) {
				if platform, ok := strings.CutPrefix(rel, auditBinary); ok {
					files[legacyAuditBinary+platform] = files[rel]
				}
			}
		}
	}
	return files, nil
}

// Digest returns the SHA-256 hex digest of every file the bundle installs.
func (b Bundle) Digest() (map[string]string, error) {
	files, err := b.Files()
	if err != nil {
		return nil, err
	}
	return digestFiles(files)
}

// BundleFiles lists the portable files of a skill bundle. Keys are slash-separated
// paths relative to root and values are absolute paths on disk. Ignored directories
// and compiled Python files are skipped, and any linked path inside the bundle is an
// error: links are never followed out of a skill.
func BundleFiles(root string) (map[string]string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, err
	}
	result := map[string]string{}
	if err := walkBundle(absRoot, realRoot, "", result); err != nil {
		return nil, err
	}
	return result, nil
}

// walkBundle descends one directory level: dir is the path being walked, realDir
// its canonical spelling, and rel the slash path of dir relative to the bundle root.
func walkBundle(dir, realDir, rel string, result map[string]string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	// IsDir does not follow links, so a link to a directory lands in files rather
	// than dirs as os.walk would classify it. That is harmless only because every
	// entry of both lists is passed through rejectLinked before anything is
	// recursed into or recorded; keep that ordering if this is refactored.
	var dirs, files []os.DirEntry
	for _, entry := range entries {
		switch {
		case entry.IsDir() && ignoredDirs[entry.Name()]:
		case entry.IsDir():
			dirs = append(dirs, entry)
		default:
			files = append(files, entry)
		}
	}
	for _, entry := range append(append([]os.DirEntry{}, dirs...), files...) {
		if err := rejectLinked(dir, realDir, entry); err != nil {
			return err
		}
	}
	for _, entry := range dirs {
		name := entry.Name()
		child := filepath.Join(dir, name)
		if err := walkBundle(child, filepath.Join(realDir, name), path.Join(rel, name), result); err != nil {
			return err
		}
	}
	for _, entry := range files {
		name := entry.Name()
		if strings.HasSuffix(name, ".pyc") {
			continue
		}
		result[path.Join(rel, name)] = filepath.Join(dir, name)
	}
	return nil
}

// rejectLinked fails when an entry is a link or resolves somewhere other than its
// own canonical location under the bundle root.
func rejectLinked(dir, realDir string, entry os.DirEntry) error {
	target := filepath.Join(dir, entry.Name())
	linked := fmt.Errorf("Linked bundle paths are not supported: %s", target)
	if entry.Type()&os.ModeSymlink != 0 {
		return linked
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return err
	}
	if !samePath(resolved, filepath.Join(realDir, entry.Name())) {
		return linked
	}
	return nil
}

// Digest returns the SHA-256 hex digest of every bundle file, keyed like BundleFiles.
func Digest(root string) (map[string]string, error) {
	files, err := BundleFiles(root)
	if err != nil {
		return nil, err
	}
	return digestFiles(files)
}

func digestFiles(files map[string]string) (map[string]string, error) {
	result := make(map[string]string, len(files))
	for rel, file := range files {
		sum, err := fileDigest(file)
		if err != nil {
			return nil, err
		}
		result[rel] = sum
	}
	return result, nil
}

func fileDigest(file string) (string, error) {
	handle, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer handle.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, handle); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// digestsEqual reports whether two digest maps describe identical bundles.
func digestsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for rel, sum := range a {
		if other, ok := b[rel]; !ok || other != sum {
			return false
		}
	}
	return true
}
