package install

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	actionInstall  = "INSTALL"
	actionReplace  = "REPLACE"
	actionSkip     = "SKIP"
	stagePrefix    = ".skill-stage-"
	incomingPrefix = ".skill-incoming-"
	backupsSuffix  = "-backups"
)

// rename performs every directory move. Tests replace it to simulate a failure at
// one precise step of the swap sequence.
var rename = os.Rename

// step is one planned bundle action, decided before anything is written.
type step struct {
	action string
	name   string
	source Bundle
	target string
}

// stoppedError reports an install that failed part-way through its plan, so the
// caller can say which bundles were changed and which were left alone.
type stoppedError struct {
	Done   int
	Total  int
	Name   string
	Backup string // set when the failing bundle could not be put back
	Err    error
}

func (e *stoppedError) Error() string { return e.Err.Error() }
func (e *stoppedError) Unwrap() error { return e.Err }

// Status is the human-readable summary printed before the underlying error.
func (e *stoppedError) Status() string {
	if e.Backup != "" {
		return fmt.Sprintf("stopped after %d of %d bundles; %s could not be restored, its previous contents are at %s",
			e.Done, e.Total, e.Name, e.Backup)
	}
	return fmt.Sprintf("stopped after %d of %d bundles; %s was not changed", e.Done, e.Total, e.Name)
}

// restoreError records that a replaced bundle could not be moved back after the
// final rename failed; the backup still holds its previous contents.
type restoreError struct {
	err     error
	restore error
	backup  string
}

func (e *restoreError) Error() string {
	return fmt.Sprintf("%v (restore failed: %v; previous contents kept at %s)", e.err, e.restore, e.backup)
}

func (e *restoreError) Unwrap() error { return e.err }

// Install copies the given bundles (by skill name) into destination.
// The whole selection is preflighted first: a destination that overlaps any skill
// source in the repository (by path or by file identity), a linked target, a
// non-directory target, or a differing local bundle without overwrite all abort
// before a single file is written. Each bundle is staged completely, proven
// placeable inside the destination, and only then swapped with the old bundle,
// which is moved to <parent>/<destination>-backups first.
func Install(repo string, bundles map[string]Bundle, destination string, dryRun, overwrite bool, stdout io.Writer) error {
	repoRoot, err := resolvePath(repo)
	if err != nil {
		return err
	}
	dest, err := resolvePath(expandUser(destination))
	if err != nil {
		return err
	}
	if err := checkDestination(dest); err != nil {
		return err
	}
	protected, err := protectedDirs(repoRoot, bundles)
	if err != nil {
		return err
	}
	plan, err := preflight(bundles, dest, protected, overwrite)
	if err != nil {
		return err
	}
	prefix := ""
	if dryRun {
		prefix = "DRY-RUN "
	}
	for _, planned := range plan {
		fmt.Fprintf(stdout, "%s%s %s -> %s\n", prefix, planned.action, planned.source.Source, planned.target)
	}
	if dryRun {
		return nil
	}
	if err := cleanStale(dest, stdout); err != nil {
		return err
	}
	return execute(plan, dest, stdout)
}

// Verify stages every selected bundle into a temporary directory and confirms each
// bundle file copies across intact, writing nothing to any skills root. It is the
// compiled, cross-platform equivalent of a manual staged-install check, so an agent
// proves that a skill's supporting resources travel with the bundle by running one
// binary rather than hand-writing a file-hashing shell or PowerShell loop (a shape
// antivirus heuristics flag as a trojan). It reports one line per bundle and a final
// INSTALL VERIFY: PASS or FAIL, returning a non-nil error on any failure.
func Verify(bundles map[string]Bundle, stdout io.Writer) error {
	stage, err := os.MkdirTemp("", stagePrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	var problems []string
	total := 0
	for _, name := range sortedKeys(bundles) {
		source := bundles[name]
		want, err := source.Digest()
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		staged := filepath.Join(stage, name)
		if err := os.MkdirAll(staged, 0o777); err != nil {
			return err
		}
		if err := copyBundle(source, staged); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		got, err := Digest(staged)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		for _, rel := range sortedKeys(want) {
			switch other, ok := got[rel]; {
			case !ok:
				problems = append(problems, fmt.Sprintf("%s: missing after staging: %s", name, rel))
			case other != want[rel]:
				problems = append(problems, fmt.Sprintf("%s: changed after staging: %s", name, rel))
			}
		}
		for _, rel := range sortedKeys(got) {
			if _, ok := want[rel]; !ok {
				problems = append(problems, fmt.Sprintf("%s: unexpected after staging: %s", name, rel))
			}
		}
		fmt.Fprintf(stdout, "VERIFY %s: %d files\n", name, len(want))
		total += len(want)
	}
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintf(stdout, "FAIL %s\n", p)
		}
		fmt.Fprintf(stdout, "INSTALL VERIFY: FAIL (%d problems)\n", len(problems))
		return fmt.Errorf("staged install verification failed with %d problem(s)", len(problems))
	}
	fmt.Fprintf(stdout, "INSTALL VERIFY: PASS (%d bundles, %d files)\n", len(bundles), total)
	return nil
}

// checkDestination rejects destinations that can never be installed into safely.
func checkDestination(dest string) error {
	if filepath.Dir(dest) == dest {
		return fmt.Errorf("Destination must be a directory inside a parent, not a filesystem root: %s", dest)
	}
	if info, err := os.Stat(dest); err == nil && !info.IsDir() {
		return fmt.Errorf("Destination is not a directory: %s", dest)
	}
	return nil
}

// execute performs the plan in order, wrapping any failure with its position so
// the caller can report exactly which bundles were and were not changed.
func execute(plan []step, dest string, stdout io.Writer) error {
	for i, planned := range plan {
		if planned.action == actionSkip {
			continue
		}
		err := os.MkdirAll(dest, 0o777)
		if err == nil {
			err = installBundle(planned, dest, stdout)
		}
		if err != nil {
			stopped := &stoppedError{Done: i, Total: len(plan), Name: planned.name, Err: err}
			var lost *restoreError
			if errors.As(err, &lost) {
				stopped.Backup = lost.backup
			}
			return stopped
		}
	}
	return nil
}

// protectedDirs lists every directory an install must never write into: the
// selected sources, the repository root and every source bundle in it (so one
// client's variant cannot replace the other's), and the plugin snapshots.
func protectedDirs(repoRoot string, bundles map[string]Bundle) ([]protectedDir, error) {
	paths := []string{repoRoot, filepath.Join(repoRoot, "_marketplace")}
	for _, bundle := range bundles {
		for _, dir := range []string{bundle.Source, bundle.Overlay} {
			if dir == "" {
				continue
			}
			resolved, err := resolvePath(dir)
			if err != nil {
				return nil, err
			}
			paths = append(paths, resolved)
		}
	}
	for _, root := range skillRoots(repoRoot) {
		resolved, err := resolvePath(root)
		if err != nil {
			return nil, err
		}
		paths = append(paths, resolved)
	}
	dirs := make([]protectedDir, 0, len(paths))
	for _, path := range paths {
		dirs = append(dirs, protectedDir{path: path, id: pathIdentity(path)})
	}
	return dirs, nil
}

// skillRoots mirrors REPO.glob("*/SKILL.md") and REPO.glob("*/skills/*/SKILL.md"),
// returning the parent directory of each match.
func skillRoots(repoRoot string) []string {
	var roots []string
	for _, dir := range childDirs(repoRoot) {
		if existsFollowing(filepath.Join(dir, "SKILL.md")) {
			roots = append(roots, dir)
		}
		for _, nested := range childDirs(filepath.Join(dir, "skills")) {
			if existsFollowing(filepath.Join(nested, "SKILL.md")) {
				roots = append(roots, nested)
			}
		}
	}
	return roots
}

func childDirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, entry := range entries {
		if info, err := os.Stat(filepath.Join(dir, entry.Name())); err == nil && info.IsDir() {
			dirs = append(dirs, filepath.Join(dir, entry.Name()))
		}
	}
	return dirs
}

// preflight decides the action for every bundle, in name order, before any write.
func preflight(bundles map[string]Bundle, dest string, protected []protectedDir, overwrite bool) ([]step, error) {
	var plan []step
	for _, name := range sortedKeys(bundles) {
		source := bundles[name]
		target := filepath.Join(dest, name)
		resolved, err := resolvePath(target)
		if err != nil {
			return nil, err
		}
		if !samePath(resolved, target) || isSymlink(target) {
			return nil, fmt.Errorf("Refusing linked destination: %s", target)
		}
		if err := checkOverlap(resolved, target, protected); err != nil {
			return nil, err
		}
		sourceDigest, err := source.Digest()
		if err != nil {
			return nil, err
		}
		action, err := planAction(target, sourceDigest, overwrite)
		if err != nil {
			return nil, err
		}
		plan = append(plan, step{action: action, name: name, source: source, target: target})
	}
	return plan, nil
}

// checkOverlap refuses a target that contains or lies inside any protected
// directory, comparing first by path and then by file identity so that drive
// aliases (subst, mapped drives) cannot slip past the string comparison.
func checkOverlap(resolved, target string, protected []protectedDir) error {
	overlap := fmt.Errorf("Destination overlaps skill source: %s", target)
	for _, other := range protected {
		if isRelativeTo(resolved, other.path) || isRelativeTo(other.path, resolved) {
			return overlap
		}
	}
	targetID := pathIdentity(resolved)
	for _, other := range protected {
		if overlapsIdentity(targetID, other.id) {
			return overlap
		}
	}
	return nil
}

// planAction compares the target with the source digest to choose an action.
func planAction(target string, sourceDigest map[string]string, overwrite bool) (string, error) {
	info, err := os.Stat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return actionInstall, nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("Destination is not a directory: %s", target)
	}
	targetDigest, err := Digest(target)
	if err != nil {
		return "", err
	}
	if digestsEqual(sourceDigest, targetDigest) {
		return actionSkip, nil
	}
	if !overwrite {
		return "", fmt.Errorf("Local contents differ: %s. Use --overwrite to back up and replace.", target)
	}
	return actionReplace, nil
}

// cleanStale removes staging leftovers of earlier runs that were killed part-way:
// stage directories beside the destination and incoming holders inside it.
func cleanStale(dest string, stdout io.Writer) error {
	locations := []struct{ dir, prefix string }{
		{filepath.Dir(dest), stagePrefix},
		{dest, incomingPrefix},
	}
	for _, location := range locations {
		entries, err := os.ReadDir(location.dir)
		if err != nil {
			continue // The destination may not exist yet.
		}
		for _, entry := range entries {
			if !entry.IsDir() || !strings.HasPrefix(entry.Name(), location.prefix) {
				continue
			}
			stale := filepath.Join(location.dir, entry.Name())
			if err := os.RemoveAll(stale); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "CLEANUP %s\n", stale)
		}
	}
	return nil
}

// installBundle stages a complete copy beside the destination, moves it into the
// destination under a temporary name to prove the destination accepts it, and
// only then moves any old bundle to its backup and renames the new one into place.
// Every failure undoes the steps already taken and removes leftovers.
func installBundle(planned step, dest string, stdout io.Writer) error {
	name := filepath.Base(planned.target)
	stage, err := os.MkdirTemp(filepath.Dir(dest), stagePrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	staged := filepath.Join(stage, name)
	if err := os.Mkdir(staged, 0o777); err != nil {
		return err
	}
	if err := copyBundle(planned.source, staged); err != nil {
		return err
	}
	holder, err := os.MkdirTemp(dest, incomingPrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(holder)
	incoming := filepath.Join(holder, name)
	if err := rename(staged, incoming); err != nil {
		return err
	}
	backup := ""
	if planned.action == actionReplace {
		if backup, err = backupBundle(planned.target, dest); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "BACKUP %s\n", backup)
	}
	if err := rename(incoming, planned.target); err != nil {
		return restoreBackup(err, backup, planned.target)
	}
	return nil
}

// restoreBackup puts a replaced bundle back after the final rename failed.
func restoreBackup(cause error, backup, target string) error {
	if backup == "" || exists(target) {
		return cause
	}
	if err := rename(backup, target); err != nil {
		return &restoreError{err: cause, restore: err, backup: backup}
	}
	_ = os.Remove(filepath.Dir(backup)) // the now-empty holder
	return cause
}

// backupBundle moves target into a fresh directory under <parent>/<dest>-backups.
// A failed move leaves no empty holder behind.
func backupBundle(target, dest string) (string, error) {
	backupRoot := filepath.Join(filepath.Dir(dest), filepath.Base(dest)+backupsSuffix)
	if err := os.MkdirAll(backupRoot, 0o777); err != nil {
		return "", err
	}
	holder, err := os.MkdirTemp(backupRoot, filepath.Base(target)+"-")
	if err != nil {
		return "", err
	}
	backup := filepath.Join(holder, filepath.Base(target))
	if err := rename(target, backup); err != nil {
		return "", errors.Join(err, os.Remove(holder))
	}
	return backup, nil
}

// copyBundle copies every bundle file from source into staged, preserving
// permissions and modification times like shutil.copy2.
func copyBundle(source Bundle, staged string) error {
	files, err := source.Files()
	if err != nil {
		return err
	}
	for _, rel := range sortedKeys(files) {
		copied := filepath.Join(staged, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(copied), 0o777); err != nil {
			return err
		}
		if err := copyFile(files[rel], copied); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		return errors.Join(err, out.Close())
	}
	if err := out.Close(); err != nil {
		return err
	}
	// Times before mode: a read-only copy could refuse the timestamp update.
	if err := os.Chtimes(dst, info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	return os.Chmod(dst, info.Mode().Perm())
}
