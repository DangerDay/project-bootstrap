package landing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// gitResult is one git run: its exit status (-1 when git did not start), stdout, and stderr.
// Decisions read exit and stdout only; stderr is kept to quote in a detail.
type gitResult struct {
	exit           int
	stdout, stderr string
}

func (r gitResult) ok() bool { return r.exit == 0 }

// detail is stderr's last nonempty line, for quoting in a STOP or NOTE detail. It is never
// parsed: git translates it.
func (r gitResult) detail() string {
	lines := nonEmpty(strings.Split(strings.ReplaceAll(r.stderr, "\r\n", "\n"), "\n"))
	if len(lines) == 0 {
		return fmt.Sprintf("exit %d", r.exit)
	}
	return fmt.Sprintf("exit %d: %s", r.exit, strings.TrimSpace(lines[len(lines)-1]))
}

// gitEnv is the environment for every git call: no credential prompt, and paths unquoted.
// GIT_OPTIONAL_LOCKS=0 keeps reads such as `git status` from refreshing the index.
func gitEnv(read bool, extra ...string) []string {
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if read {
		env = append(env, "GIT_OPTIONAL_LOCKS=0")
	}
	return append(env, extra...)
}

// gitRun runs git in dir with stdin (may be nil). It never fails on a nonzero exit; the
// caller reads the exit status.
func gitRun(ctx context.Context, dir string, read bool, stdin io.Reader, env []string, args ...string) gitResult {
	full := append([]string{"-c", "core.quotePath=false", "-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = gitEnv(read, env...)
	cmd.Stdin = stdin
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	res := gitResult{stdout: so.String(), stderr: se.String()}
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		res.exit = exit.ExitCode()
	default:
		res.exit = -1
		res.stderr += err.Error()
	}
	return res
}

// repo is a git repository seen from its main checkout.
type repo struct {
	ctx    context.Context
	main   string // the main worktree's absolute path
	common string // the common git dir, absolute
}

func (r *repo) read(args ...string) gitResult {
	return gitRun(r.ctx, r.main, true, nil, nil, args...)
}

func (r *repo) write(args ...string) gitResult {
	return gitRun(r.ctx, r.main, false, nil, nil, args...)
}

func (r *repo) in(dir string, read bool, args ...string) gitResult {
	return gitRun(r.ctx, dir, read, nil, nil, args...)
}

// line is a read's trimmed stdout, or "" when git failed.
func (r *repo) line(args ...string) string {
	res := r.read(args...)
	if !res.ok() {
		return ""
	}
	return strings.TrimSpace(res.stdout)
}

// openRepo finds the main worktree and common dir from any directory inside the repository.
func openRepo(ctx context.Context, dir string) (*repo, error) {
	res := gitRun(ctx, dir, true, nil, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if !res.ok() {
		return nil, fmt.Errorf("not a git repository: %s", dir)
	}
	common := filepath.Clean(filepath.FromSlash(strings.TrimSpace(res.stdout)))
	r := &repo{ctx: ctx, common: common}
	list, err := listWorktrees(ctx, dir)
	if err != nil || len(list) == 0 || list[0].bare {
		return nil, fmt.Errorf("no main worktree found for %s", dir)
	}
	r.main = list[0].path
	return r, nil
}

// minGit is the oldest git with `merge-tree --write-tree`.
var minGit = [3]int{2, 38, 0}

var versionRe = regexp.MustCompile(`(\d+)\.(\d+)(?:\.(\d+))?`)

// gitVersion returns git's version numbers and the text found. `git version` prints a fixed,
// untranslated format.
func gitVersion(ctx context.Context) ([3]int, string, error) {
	res := gitRun(ctx, ".", true, nil, nil, "version")
	if !res.ok() {
		return [3]int{}, "", errors.New("git not found or not runnable")
	}
	m := versionRe.FindStringSubmatch(res.stdout)
	if m == nil {
		return [3]int{}, strings.TrimSpace(res.stdout), nil
	}
	var v [3]int
	for i := 0; i < 3; i++ {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, m[0], nil
}

func versionBelow(v, min [3]int) bool {
	for i := 0; i < 3; i++ {
		if v[i] != min[i] {
			return v[i] < min[i]
		}
	}
	return false
}

// worktree is one entry of `git worktree list --porcelain -z`.
type worktree struct {
	path     string
	head     string
	branch   string // short name; "" when detached
	bare     bool
	prunable bool
}

func listWorktrees(ctx context.Context, dir string) ([]worktree, error) {
	res := gitRun(ctx, dir, true, nil, nil, "worktree", "list", "--porcelain", "-z")
	if !res.ok() {
		return nil, errors.New("git worktree list failed: " + res.detail())
	}
	var list []worktree
	var cur *worktree
	for _, field := range strings.Split(res.stdout, "\x00") {
		if field == "" {
			cur = nil
			continue
		}
		key, val, _ := strings.Cut(field, " ")
		if key == "worktree" {
			list = append(list, worktree{path: filepath.Clean(filepath.FromSlash(val))})
			cur = &list[len(list)-1]
			continue
		}
		if cur == nil {
			continue
		}
		switch key {
		case "HEAD":
			cur.head = val
		case "branch":
			cur.branch = strings.TrimPrefix(val, "refs/heads/")
		case "bare":
			cur.bare = true
		case "prunable":
			cur.prunable = true
		}
	}
	return list, nil
}

// statusEntry is one entry of `git status --porcelain=v2 -z`.
type statusEntry struct {
	kind  byte   // '1' ordinary, '2' rename or copy, 'u' unmerged, '?' untracked, '!' ignored
	xy    string // index and worktree status, "." for unchanged; "??" for untracked
	path  string
	orig  string // the source path of a rename or copy
	isSub bool   // the entry is a submodule
	blob  string // the index's blob for an ordinary entry
	base  string // HEAD's blob for an ordinary entry
	mH    string // HEAD's, the index's, and the working tree's modes, for an ordinary entry
	mI    string
	mW    string
}

// staged reports a change in the index against HEAD.
func (e statusEntry) staged() bool { return len(e.xy) == 2 && e.xy[0] != '.' && e.kind != '?' }

// unstaged reports a change in the working tree against the index.
func (e statusEntry) unstaged() bool { return len(e.xy) == 2 && e.xy[1] != '.' && e.kind != '?' }

func parseStatus(out string) []statusEntry {
	fields := strings.Split(out, "\x00")
	var list []statusEntry
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if f == "" || f[0] == '#' {
			continue
		}
		switch f[0] {
		case '?', '!':
			list = append(list, statusEntry{kind: f[0], xy: string([]byte{f[0], f[0]}), path: f[2:]})
		case '1', '2', 'u':
			// 1 XY sub mH mI mW hH hI path; 2 adds a score before the path and the source
			// path in the next field; u has three modes and three hashes.
			n := map[byte]int{'1': 8, '2': 9, 'u': 10}[f[0]]
			parts := strings.SplitN(f, " ", n+1)
			if len(parts) < n+1 {
				continue
			}
			e := statusEntry{kind: f[0], xy: parts[1], path: parts[n], isSub: strings.HasPrefix(parts[2], "S")}
			if f[0] == '1' {
				e.mH, e.mI, e.mW, e.base, e.blob = parts[3], parts[4], parts[5], parts[6], parts[7]
			}
			if f[0] == '2' && i+1 < len(fields) {
				i++
				e.orig = fields[i]
			}
			list = append(list, e)
		}
	}
	return list
}

// status lists the entries of `git status --porcelain=v2 -z` in dir, untracked files one by
// one, ignored files left out. pathspec, when given, limits it.
func (r *repo) status(dir string, untracked bool, pathspec ...string) ([]statusEntry, error) {
	mode := "--untracked-files=all"
	if !untracked {
		mode = "--untracked-files=no"
	}
	args := []string{"status", "--porcelain=v2", "-z", mode, "--ignore-submodules=none"}
	if len(pathspec) > 0 {
		args = append(append(args, "--"), pathspec...)
	}
	res := r.in(dir, true, args...)
	if !res.ok() {
		return nil, errors.New("git status failed: " + res.detail())
	}
	return parseStatus(res.stdout), nil
}

// zList splits -z output into its nonempty fields.
func zList(out string) []string {
	var list []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			list = append(list, f)
		}
	}
	return list
}

func (r *repo) revParse(ref string) string {
	return r.line("rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
}

// isAncestor: a is reachable from b (a equal to b counts).
func (r *repo) isAncestor(a, b string) bool {
	return r.read("merge-base", "--is-ancestor", a, b).ok()
}

func (r *repo) hasRemote(name string) bool {
	return r.read("config", "--get", "remote."+name+".url").ok()
}

// changedPaths lists the paths that differ between two commits.
func (r *repo) changedPaths(a, b string) ([]string, error) {
	res := r.read("diff", "--name-only", "-z", "--no-renames", a, b, "--")
	if !res.ok() {
		return nil, errors.New("git diff failed: " + res.detail())
	}
	return zList(res.stdout), nil
}

// gitDir is the git dir of the worktree at dir (the common dir for the main worktree).
func (r *repo) gitDir(dir string) string {
	res := r.in(dir, true, "rev-parse", "--path-format=absolute", "--git-dir")
	if !res.ok() {
		return ""
	}
	return filepath.Clean(filepath.FromSlash(strings.TrimSpace(res.stdout)))
}

// busyMarkers are files and folders in a worktree's git dir that mean an operation is in
// progress there.
var busyMarkers = []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "BISECT_LOG"}

func busyIn(gitDir string) string {
	for _, m := range busyMarkers {
		if _, err := os.Stat(filepath.Join(gitDir, m)); err == nil {
			return m
		}
	}
	return ""
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func nonEmpty(list []string) []string {
	var out []string
	for _, s := range list {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// commitTree writes a commit object for tree with the given parents and message, without
// moving any ref.
func (r *repo) commitTree(tree, message string, parents ...string) (string, error) {
	args := []string{"commit-tree", tree}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	args = append(args, "-F", "-")
	res := gitRun(r.ctx, r.main, false, strings.NewReader(message), nil, args...)
	if !res.ok() {
		return "", errors.New("git commit-tree failed: " + res.detail())
	}
	return strings.TrimSpace(res.stdout), nil
}

// mergeTree merges two commits into a tree without touching any worktree or ref. With base
// set, it is the merge base (a squash). It returns the tree, or the conflicted paths.
func (r *repo) mergeTree(base, ours, theirs string) (tree string, conflicts []string, err error) {
	args := []string{"merge-tree", "--write-tree", "-z", "--name-only", "--no-messages"}
	if base != "" {
		args = append(args, "--merge-base="+base)
	}
	args = append(args, ours, theirs)
	res := r.read(args...)
	if res.exit != 0 && res.exit != 1 {
		return "", nil, errors.New("git merge-tree failed: " + res.detail())
	}
	fields := strings.Split(res.stdout, "\x00")
	tree = fields[0]
	if res.exit == 0 {
		return tree, nil, nil
	}
	seen := map[string]bool{}
	for _, f := range fields[1:] {
		if f == "" {
			// The conflicted-file list ends with an empty field; messages would follow.
			break
		}
		if !seen[f] {
			seen[f] = true
			conflicts = append(conflicts, f)
		}
	}
	return tree, conflicts, nil
}

// waitFor polls cond up to tries times, wait apart, and reports whether it became true.
func waitFor(ctx context.Context, tries int, wait time.Duration, cond func() bool) bool {
	for i := 0; i < tries; i++ {
		if cond() {
			return true
		}
		if i < tries-1 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(wait):
			}
		}
	}
	return false
}

// remoteDetail is detail() plus the server's own lines (stderr lines starting "remote:",
// the sideband prefix, which git does not translate), which say why a push was refused.
func (r gitResult) remoteDetail() string {
	var remote []string
	for _, l := range strings.Split(strings.ReplaceAll(r.stderr, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "remote:") && strings.TrimSpace(strings.TrimPrefix(t, "remote:")) != "" {
			remote = append(remote, t)
		}
	}
	if len(remote) == 0 {
		return r.detail()
	}
	return r.detail() + "; " + strings.Join(remote, " | ")
}

// ignoredAt lists the paths among paths that are ignored, untracked files in the checkout at
// dir. git treats those as expendable and overwrites them in a merge or fast-forward, so a
// landing checks them first: a human's local config may sit there.
func (r *repo) ignoredAt(dir string, paths []string) []string {
	var hits []string
	for len(paths) > 0 {
		n := len(paths)
		if n > 200 {
			n = 200
		}
		args := append([]string{"ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--"}, literalSpecs(paths[:n])...)
		if res := r.in(dir, true, args...); res.ok() {
			hits = append(hits, zList(res.stdout)...)
		}
		paths = paths[n:]
	}
	return hits
}

func literalSpecs(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = ":(literal)" + p
	}
	return out
}
