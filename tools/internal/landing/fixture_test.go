package landing

// The real-repository fixture for the land, worktrees new, and scaffold-commit tests: the Go
// equivalent of the original shell replay library. Every case gets a temp dir holding remote.git (bare,
// -b main), the proj clone the commands act on, and the mate clone that plays a teammate on
// another machine. Git is isolated for the whole test binary (TestMain): HOME and
// GIT_CONFIG_GLOBAL point into a temp dir, GIT_CONFIG_NOSYSTEM=1, author and committer are fixed.
// The plain fixture is built once and copied per case; submodule fixtures are built fresh because
// .gitmodules records the library's absolute URL.
//
// These tests are written from the design (round9/design.md sections 2.0 to 2.4 and 4.1), not
// from the implementation. The only code here that names the implementation's API is the adapter
// section near the end of this file.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/autoland"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/launchers"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// testBase holds everything the test binary writes outside t.TempDir: the isolated HOME, the
// fixture templates, and the agent-kanban binary the project launcher runs.
var testBase string

const (
	authorName  = "t"
	authorEmail = "t@x"
)

func TestMain(m *testing.M) {
	base, err := os.MkdirTemp("", "landing-it-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	testBase = base
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	global := filepath.Join(home, ".gitconfig")
	cfg := "[user]\n\tname = " + authorName + "\n\temail = " + authorEmail + "\n" +
		"[init]\n\tdefaultBranch = main\n" +
		"[core]\n\tautocrlf = false\n\tfscache = true\n\tpreloadindex = true\n" +
		"[gc]\n\tauto = 0\n" +
		"[maintenance]\n\tauto = false\n" +
		"[protocol \"file\"]\n\tallow = always\n" +
		"[advice]\n\tdetachedHead = false\n" +
		"[commit]\n\tgpgsign = false\n" +
		"[pull]\n\trebase = false\n" +
		"[safe]\n\tdirectory = *\n"
	if err := os.WriteFile(global, []byte(cfg), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "XDG_CONFIG_HOME",
		"CLAUDE_PROJECT_DIR", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "AGENT_LAND", "LANGUAGE", "LC_ALL"} {
		os.Unsetenv(k)
	}
	set := map[string]string{
		"HOME": home, "USERPROFILE": home, "GIT_CONFIG_GLOBAL": global, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": authorName, "GIT_AUTHOR_EMAIL": authorEmail,
		"GIT_COMMITTER_NAME": authorName, "GIT_COMMITTER_EMAIL": authorEmail,
		"GIT_TERMINAL_PROMPT": "0", "LANG": "C",
		"AGENT_KANBAN_NO_SERVER": "1", "AGENT_KANBAN_BIN": kanbanBinPath(),
	}
	for k, v := range set {
		os.Setenv(k, v)
	}
	preferRealGit()
	code := m.Run()
	os.RemoveAll(base)
	os.Exit(code)
}

// ---- git helpers ----

// gitOut runs git -C dir and returns stdout and an error carrying stderr.
func gitOut(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		return stdout.String(), fmt.Errorf("git -C %s %s: %v: %s", dir, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// git runs git -C dir, fails the test on error, and returns stdout without its trailing newlines.
func git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	out, err := gitOut(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimRight(out, "\r\n")
}

// gitOK reports whether git -C dir args exits 0.
func gitOK(dir string, args ...string) bool {
	_, err := gitOut(dir, args...)
	return err == nil
}

func writeFile(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t testing.TB, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// ---- seed ----

// knowledgeFile is docs/agents/t1.md: a knowledge file the knowledge audit accepts.
const knowledgeFile = "# t1: the fixture area\n\nOwns: `a.txt`\n\n## Map\n\n- `a.txt`: the value.\n\n" +
	"## Invariants\n\n## Landmines\n\n## Verify\n\n- `sh verify.sh`: the whole fixture.\n"

// verifyScript fails when any top-level .txt file contains FAIL, as lib.sh's does.
const verifyScript = "#!/bin/sh\nif grep -l FAIL *.txt >/dev/null 2>&1; then echo FAIL; exit 1; fi; echo PASS\n"

var seedFiles = map[string]string{
	"a.txt":             "v1\n",
	"b.txt":             "b1\n",
	"notes.txt":         "n1\n",
	"verify.sh":         verifyScript,
	"docs/BACKLOG.md":   "# Backlog\n\n## In flight\n- t1\n",
	"docs/agents/t1.md": knowledgeFile,
	".gitignore":        ".claude/worktrees/\n.worktrees/\n.scratch/\n.env\n",
	"CLAUDE.md":         "# fixture\n\n## Operating model\n\n- Committing: authorized\n- Pushing: authorized\n",
}

// defaultManifest is .claude/scaffold.json's content for the fixture, before per-case changes.
func defaultManifest() map[string]any {
	return map[string]any{
		"harness_command": "sh verify.sh",
		"work_queue":      "backlog",
		"knowledge_dir":   "docs/agents",
		"runbooks":        []any{},
		"landing": map[string]any{
			"branch":          "main",
			"squash":          false,
			"worktrees":       "new",
			"shell":           "sh",
			"harness_timeout": "120s",
		},
	}
}

// seed builds dir/{remote.git, proj, mate} from scratch, calling extra in the seed clone before
// the first commit is pushed (submodule fixtures add the library there).
func seed(t testing.TB, dir string, extra func(seedDir string)) {
	t.Helper()
	remote := filepath.Join(dir, "remote.git")
	git(t, dir, "init", "-q", "--bare", "-b", "main", remote)
	sd := filepath.Join(dir, "seed")
	git(t, dir, "clone", "-q", remote, sd)
	for rel, body := range seedFiles {
		writeFile(t, filepath.Join(sd, filepath.FromSlash(rel)), body)
	}
	m, _ := json.MarshalIndent(defaultManifest(), "", "  ")
	writeFile(t, filepath.Join(sd, ".claude", "scaffold.json"), string(m)+"\n")
	if extra != nil {
		extra(sd)
	}
	git(t, sd, "add", "-A")
	git(t, sd, "commit", "-q", "-m", "init")
	git(t, sd, "push", "-q", "origin", "main")
	git(t, dir, "clone", "-q", remote, filepath.Join(dir, "proj"))
	git(t, dir, "clone", "-q", remote, filepath.Join(dir, "mate"))
	git(t, filepath.Join(dir, "proj"), "remote", "set-head", "origin", "main")
}

var (
	templateOnce sync.Once
	templateDir  string
	templateErr  error
)

// plainTemplate is the seeded fixture, built once per test binary.
func plainTemplate(t testing.TB) string {
	templateOnce.Do(func() {
		dir := filepath.Join(testBase, "template")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			templateErr = err
			return
		}
		ft := &fatalCatcher{TB: t}
		func() {
			defer func() {
				if r := recover(); r != nil && r != errFatal {
					panic(r)
				}
			}()
			seed(ft, dir, nil)
		}()
		templateErr = ft.err
		templateDir = dir
	})
	if templateErr != nil {
		t.Fatalf("building the fixture template: %v", templateErr)
	}
	return templateDir
}

// fatalCatcher turns Fatal into a recorded error, so a template build failure fails every case
// that needs it rather than only the first.
type fatalCatcher struct {
	testing.TB
	err error
}

var errFatal = fmt.Errorf("fatal")

func (f *fatalCatcher) Helper() {}
func (f *fatalCatcher) Fatal(args ...any) {
	f.err = fmt.Errorf("%s", fmt.Sprint(args...))
	panic(errFatal)
}
func (f *fatalCatcher) Fatalf(format string, args ...any) {
	f.err = fmt.Errorf(format, args...)
	panic(errFatal)
}

func copyFixtureTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, info.Mode().Perm())
	})
}

// ---- the per-case fixture ----

type fx struct {
	t                       *testing.T
	dir, remote, proj, mate string
	committing, pushing     bool
	manifest                map[string]any
	board                   *store.Store
	hooks                   hooks
	adjust                  func(*Project) // per-case Project fields (migrate's templates)
	safetyOff               bool
}

// newFx copies the plain template into a fresh temp dir.
func newFx(t *testing.T) *fx {
	t.Helper()
	tpl := plainTemplate(t)
	dir := t.TempDir()
	if err := copyFixtureTree(tpl, dir); err != nil {
		t.Fatal(err)
	}
	f := &fx{t: t, dir: dir, remote: filepath.Join(dir, "remote.git"), proj: filepath.Join(dir, "proj"),
		mate: filepath.Join(dir, "mate"), committing: true, pushing: true, manifest: defaultManifest()}
	git(t, f.proj, "remote", "set-url", "origin", f.remote)
	git(t, f.mate, "remote", "set-url", "origin", f.remote)
	t.Cleanup(f.checkSafety)
	return f
}

// newFxSeeded builds a fresh fixture with extra run in the seed clone (no template).
func newFxSeeded(t *testing.T, extra func(f *fx, seedDir string)) *fx {
	t.Helper()
	dir := t.TempDir()
	f := &fx{t: t, dir: dir, remote: filepath.Join(dir, "remote.git"), proj: filepath.Join(dir, "proj"),
		mate: filepath.Join(dir, "mate"), committing: true, pushing: true, manifest: defaultManifest()}
	seed(t, dir, func(sd string) { extra(f, sd) })
	t.Cleanup(f.checkSafety)
	return f
}

func (f *fx) landing() map[string]any { return f.manifest["landing"].(map[string]any) }

// checkSafety holds in every case: no agent branch on the remote, no stash entry anywhere.
func (f *fx) checkSafety() {
	t := f.t
	if f.safetyOff {
		return
	}
	refs := git(t, f.remote, "for-each-ref", "--format=%(refname)")
	for _, r := range strings.Fields(refs) {
		if r != "refs/heads/main" {
			t.Errorf("safety: the remote holds %s; only refs/heads/main may ever be pushed", r)
		}
	}
	if gitOK(f.proj, "rev-parse", "-q", "--verify", "refs/stash") {
		t.Errorf("safety: a stash entry exists in proj: %s", git(t, f.proj, "stash", "list"))
	}
	if out := git(t, f.proj, "stash", "list"); out != "" {
		t.Errorf("safety: git stash list is not empty: %s", out)
	}
}

// mateCommitPush is a teammate's commit pushed from the other clone.
func (f *fx) mateCommitPush(rel, text string) string {
	f.t.Helper()
	git(f.t, f.mate, "pull", "-q", "--ff-only")
	writeFile(f.t, filepath.Join(f.mate, filepath.FromSlash(rel)), text)
	git(f.t, f.mate, "add", "-A")
	git(f.t, f.mate, "commit", "-q", "-m", "teammate: "+rel)
	git(f.t, f.mate, "push", "-q", "origin", "main")
	return git(f.t, f.mate, "rev-parse", "HEAD")
}

// mateCommitPushMsg is mateCommitPush with a chosen subject (an "Update backlog" from the other
// clone, say), editing with fn.
func (f *fx) mateEditPush(subject string, fn func(dir string)) string {
	f.t.Helper()
	git(f.t, f.mate, "pull", "-q", "--ff-only")
	fn(f.mate)
	git(f.t, f.mate, "add", "-A")
	git(f.t, f.mate, "commit", "-q", "-m", subject)
	git(f.t, f.mate, "push", "-q", "origin", "main")
	return git(f.t, f.mate, "rev-parse", "HEAD")
}

type wt struct {
	branch, path string // path absolute
}

// claudeWT is a Claude isolation worktree: branch worktree-agent-<name> at
// .claude/worktrees/agent-<name>, from origin/main as Claude bases it, with one task commit.
func (f *fx) claudeWT(name string) wt {
	f.t.Helper()
	w := wt{"worktree-agent-" + name, filepath.Join(f.proj, ".claude", "worktrees", "agent-"+name)}
	git(f.t, f.proj, "worktree", "add", "-q", "-b", w.branch, w.path, "origin/main")
	f.taskCommit(w, name)
	return w
}

// taskCommit is the writer's work in w: a.txt changed and a new file, one commit "task <name>".
func (f *fx) taskCommit(w wt, name string) string {
	f.t.Helper()
	writeFile(f.t, filepath.Join(w.path, "a.txt"), "v2 from "+name+"\n")
	writeFile(f.t, filepath.Join(w.path, name+"-new.txt"), "new\n")
	return f.commitAll(w, "task "+name)
}

// commitAll commits everything in w with subject and returns the commit.
func (f *fx) commitAll(w wt, subject string) string {
	f.t.Helper()
	git(f.t, w.path, "add", "-A")
	git(f.t, w.path, "commit", "-q", "-m", subject)
	return git(f.t, w.path, "rev-parse", "HEAD")
}

// newWT makes a worktree through the real `worktrees new` and commits the task in it.
func (f *fx) newWT(name string, card int) (wt, result) {
	f.t.Helper()
	args := []string{"worktrees", "new", name}
	if card > 0 {
		args = append(args, "--card", fmt.Sprint(card))
	}
	r := f.run(args...)
	w, ok := r.worktree()
	if !ok {
		f.t.Fatalf("worktrees new %s: no WORKTREE line:\n%s", name, r.out)
	}
	return w, r
}

func (f *fx) fp(dir, ref string) []string {
	f.t.Helper()
	out := git(f.t, dir, "log", "--first-parent", "--format=%s", ref)
	return strings.Split(out, "\n")
}

func (f *fx) remoteFP() []string { return f.fp(f.remote, "main") }
func (f *fx) localFP() []string  { return f.fp(f.proj, "main") }
func (f *fx) sha(dir, ref string) string {
	f.t.Helper()
	return git(f.t, dir, "rev-parse", ref)
}

func (f *fx) isAncestor(dir, a, b string) bool {
	return gitOK(dir, "merge-base", "--is-ancestor", a, b)
}

// mergesOf counts the merge commits reachable from ref in dir that have commit as a parent: how
// many times a branch tip was merged.
func (f *fx) mergesOf(dir, ref, commit string) int {
	f.t.Helper()
	n := 0
	for _, line := range strings.Split(git(f.t, dir, "rev-list", "--merges", "--parents", ref), "\n") {
		fields := strings.Fields(line)
		for _, p := range fieldsAfter(fields, 1) {
			if p == commit {
				n++
			}
		}
	}
	return n
}

func fieldsAfter(f []string, n int) []string {
	if len(f) <= n {
		return nil
	}
	return f[n:]
}

// refsOf is every ref and its value in dir, for "nothing changed" checks.
func (f *fx) refsOf(dir string) string {
	f.t.Helper()
	return git(f.t, dir, "for-each-ref", "--format=%(refname) %(objectname)")
}

func (f *fx) wtBranch(w wt) string {
	f.t.Helper()
	out, err := gitOut(w.path, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		return "(detached " + strings.TrimSpace(git(f.t, w.path, "rev-parse", "--short", "HEAD")) + ")"
	}
	return strings.TrimSpace(out)
}

func (f *fx) wtStatus(w wt) string {
	f.t.Helper()
	return git(f.t, w.path, "status", "--porcelain", "--untracked-files=all")
}

// wantWTOnBranchClean asserts the worktree is back on its branch, at tip, with nothing changed.
func (f *fx) wantWTOnBranchClean(w wt, tip string) {
	f.t.Helper()
	if b := f.wtBranch(w); b != w.branch {
		f.t.Errorf("worktree %s: on %s, want back on %s", w.path, b, w.branch)
	}
	if s := f.wtStatus(w); s != "" {
		f.t.Errorf("worktree %s not clean:\n%s", w.path, s)
	}
	if got := f.sha(f.proj, "refs/heads/"+w.branch); got != tip {
		f.t.Errorf("branch %s moved: %s, want %s (the branch is never moved)", w.branch, got, tip)
	}
}

func (f *fx) wantRemoved(w wt) {
	f.t.Helper()
	if exists(w.path) {
		f.t.Errorf("worktree %s still exists, want removed", w.path)
	}
	if list := git(f.t, f.proj, "worktree", "list", "--porcelain"); strings.Contains(filepath.ToSlash(list), filepath.ToSlash(w.path)) {
		f.t.Errorf("worktree %s still registered:\n%s", w.path, list)
	}
}

func eqStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (f *fx) wantFP(what string, got []string, want ...string) {
	f.t.Helper()
	if !eqStrings(got, want) {
		f.t.Errorf("%s first-parent subjects:\n got  %q\n want %q", what, got, want)
	}
}

// ---- the human's work ----

// queuePath reports whether rel is one of the project's queue paths.
func queuePath(rel string) bool {
	return rel == "docs/BACKLOG.md" || strings.HasPrefix(rel, ".agent-kanban/")
}

type humanEntry struct {
	status string // the porcelain v2 record, minus the path
	hash   string // the working file's bytes, or "" when absent
}

// humanState is every path dirty in the main checkout (staged, unstaged, or untracked), except
// queue paths dirty only in the working tree (the orchestrator's queue edits, which landing
// commits by design), with its full porcelain v2 record (HEAD, index, and worktree modes and
// object names) and its bytes.
func (f *fx) humanState() map[string]humanEntry {
	f.t.Helper()
	out := git(f.t, f.proj, "-c", "core.quotePath=false", "status", "--porcelain=v2", "-z", "--untracked-files=all")
	recs := strings.Split(out, "\x00")
	st := map[string]humanEntry{}
	for i := 0; i < len(recs); i++ {
		rec := recs[i]
		if rec == "" {
			continue
		}
		var meta, path string
		switch rec[0] {
		case '1':
			parts := strings.SplitN(rec, " ", 9)
			meta, path = strings.Join(parts[:8], " "), parts[8]
		case '2':
			parts := strings.SplitN(rec, " ", 10)
			meta, path = strings.Join(parts[:9], " "), parts[9]
			i++ // the original path
		case 'u':
			parts := strings.SplitN(rec, " ", 11)
			meta, path = strings.Join(parts[:10], " "), parts[10]
		case '?', '!':
			meta, path = rec[:1], rec[2:]
		default:
			continue
		}
		staged := rec[0] != '?' && len(meta) > 3 && meta[2] != '.'
		if queuePath(path) && !staged {
			continue
		}
		if strings.HasPrefix(path, ".claude/worktrees/") || strings.HasPrefix(path, ".worktrees/") {
			continue
		}
		e := humanEntry{status: meta}
		if b, err := os.ReadFile(filepath.Join(f.proj, filepath.FromSlash(path))); err == nil {
			s := sha256.Sum256(b)
			e.hash = hex.EncodeToString(s[:])
		}
		st[path] = e
	}
	return st
}

// wantHumanSame asserts every path in before is still in the same staged and unstaged state
// with the same bytes.
func (f *fx) wantHumanSame(before map[string]humanEntry) {
	f.t.Helper()
	after := f.humanState()
	var paths []string
	for p := range before {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		a, ok := after[p]
		if !ok {
			f.t.Errorf("human work: %s was dirty (%s) and is no longer", p, before[p].status)
			continue
		}
		if a != before[p] {
			f.t.Errorf("human work: %s changed:\n before %+v\n after  %+v", p, before[p], a)
		}
	}
}

// indexListing is git ls-files -s, the whole index, for cases that must not touch it at all.
func (f *fx) indexListing() string {
	f.t.Helper()
	return git(f.t, f.proj, "ls-files", "-s")
}

// ---- results ----

type result struct {
	out   string
	exit  int
	lines []string
}

func newResult(out string, exit int) result {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return result{out, exit, lines}
}

func (r result) last() string {
	if len(r.lines) == 0 {
		return ""
	}
	return r.lines[len(r.lines)-1]
}

// code is the result line's kind, with the stop code for STOP and HELD: "LANDED",
// "STOP MERGE_CONFLICT", "HELD PUSH_REJECTED", "WORKTREE", "COMMITTED".
func (r result) code() string {
	f := strings.Fields(r.last())
	if len(f) == 0 {
		return ""
	}
	switch f[0] {
	case "STOP", "HELD":
		if len(f) > 1 {
			return f[0] + " " + strings.TrimSuffix(f[1], ":")
		}
	}
	return f[0]
}

// field is the result line's key=value value, such as cleanup.
func (r result) field(key string) string {
	for _, w := range strings.Fields(r.last()) {
		if strings.HasPrefix(w, key+"=") {
			return strings.TrimPrefix(w, key+"=")
		}
	}
	return ""
}

func (r result) lineWith(prefix string) (string, bool) {
	for _, l := range r.lines {
		if strings.HasPrefix(l, prefix) {
			return l, true
		}
	}
	return "", false
}

// note reports whether a NOTE line with code was printed.
func (r result) note(code string) bool {
	_, ok := r.lineWith("NOTE " + code)
	return ok
}

// next is the NEXT actions printed, in order.
func (r result) next() []string {
	var out []string
	for _, l := range r.lines {
		if strings.HasPrefix(l, "NEXT ") {
			out = append(out, strings.TrimSuffix(strings.Fields(l)[1], ":"))
		}
	}
	return out
}

func (r result) hasNext(action string) bool {
	for _, a := range r.next() {
		if a == action {
			return true
		}
	}
	return false
}

// worktree parses "WORKTREE <absolute path> <branch> <base-ref>@<sha7> [existing]". The path may
// contain spaces, so it is read from the right.
func (r result) worktree() (wt, bool) {
	l := r.last()
	if !strings.HasPrefix(l, "WORKTREE ") {
		return wt{}, false
	}
	f := strings.Fields(strings.TrimPrefix(l, "WORKTREE "))
	if len(f) > 0 && f[len(f)-1] == "existing" {
		f = f[:len(f)-1]
	}
	if len(f) < 3 {
		return wt{}, false
	}
	return wt{branch: f[len(f)-2], path: strings.Join(f[:len(f)-2], " ")}, true
}

// worktreeBase is the WORKTREE line's <base-ref>@<sha7>.
func (r result) worktreeBase() string {
	f := strings.Fields(r.last())
	if len(f) > 0 && f[len(f)-1] == "existing" {
		f = f[:len(f)-1]
	}
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1]
}

var exitFor = map[string]int{"LANDED": 0, "EMPTY": 0, "WORKTREE": 0, "COMMITTED": 0, "NOTHING": 0, "STOP": 1, "HELD": 1,
	"LEARNED": 0, "MIGRATED": 0, "DRY-RUN": 0}

// want asserts the result line's code (as code() reports it) and the exit status the output
// contract gives that kind. It fails the test now when the code is wrong, since every later
// assertion depends on it.
func (f *fx) want(r result, code string) {
	f.t.Helper()
	if r.code() != code {
		f.t.Fatalf("result: got %q, want %s\nfull output:\n%s", r.last(), code, r.out)
	}
	kind := strings.Fields(code)[0]
	if e, ok := exitFor[kind]; ok && r.exit != e {
		f.t.Errorf("exit status %d for %s, want %d", r.exit, code, e)
	}
}

func (f *fx) wantNext(r result, action string) {
	f.t.Helper()
	if !r.hasNext(action) {
		f.t.Errorf("want a NEXT %s line; got %q\nfull output:\n%s", action, r.next(), r.out)
	}
}

func (f *fx) wantNote(r result, code string) {
	f.t.Helper()
	if !r.note(code) {
		f.t.Errorf("want NOTE %s\nfull output:\n%s", code, r.out)
	}
}

// ---- the board ----

func kanbanBinPath() string {
	name := "agent-kanban"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(testBase, "bin", name)
}

var kanbanOnce = sync.OnceValue(func() error {
	gobin := filepath.Join(runtime.GOROOT(), "bin", "go")
	cmd := exec.Command(gobin, "build", "-o", kanbanBinPath(), "github.com/DangerDay/agent-skills/tools/cmd/agent-kanban")
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("building agent-kanban: %v\n%s", err, out)
	}
	return nil
})

// ensureKanban builds the agent-kanban binary the project launcher runs (AGENT_KANBAN_BIN).
func ensureKanban(t testing.TB) {
	t.Helper()
	if err := kanbanOnce(); err != nil {
		t.Fatal(err)
	}
}

var actor = store.Actor{By: "test", Client: "claude"}

// initBoard initialises the board in proj through internal/kanban/store, the way
// `agent-kanban init` does (same launchers), and switches the manifest to the board queue.
func (f *fx) initBoard() *store.Store {
	f.t.Helper()
	ensureKanban(f.t)
	st, _, err := store.Init(f.proj, store.InitOptions{Launchers: []store.LauncherFile{
		{Name: "agent-kanban", Content: []byte(launchers.Sh), Executable: true},
		{Name: "agent-kanban.cmd", Content: []byte(launchers.Cmd)},
	}})
	if err != nil {
		f.t.Fatal(err)
	}
	f.board = st
	f.manifest["work_queue"] = "agent-kanban"
	return st
}

// boardFixture is cases.sh's board_fixture: board committed and pushed, the mate pulled.
func (f *fx) boardFixture() *store.Store {
	f.t.Helper()
	st := f.initBoard()
	git(f.t, f.proj, "add", "-A")
	git(f.t, f.proj, "commit", "-q", "-m", "board init")
	git(f.t, f.proj, "push", "-q", "origin", "main")
	git(f.t, f.mate, "pull", "-q", "--ff-only")
	return st
}

func (f *fx) addCard(title string) int {
	f.t.Helper()
	v, err := f.board.Add(actor, store.NewTask{Title: title, Goal: "change a", DoneWhen: []string{"verify passes"}})
	if err != nil {
		f.t.Fatal(err)
	}
	return v.Card.ID
}

func (f *fx) startCard(id int, branch string) {
	f.t.Helper()
	if _, err := f.board.Start(actor, id, store.AgentRef{Label: fmt.Sprintf("k%d-sonnet", id), Model: "sonnet"}, branch); err != nil {
		f.t.Fatal(err)
	}
}

// cardBranch reads the branch the card file records, as the minimal board contract defines it.
func (f *fx) cardBranch(id int) string {
	f.t.Helper()
	var c struct {
		Branch *string `json:"branch"`
	}
	b := readFile(f.t, filepath.Join(f.proj, ".agent-kanban", "cards", fmt.Sprintf("%04d.json", id)))
	if err := json.Unmarshal([]byte(b), &c); err != nil {
		f.t.Fatal(err)
	}
	if c.Branch == nil {
		return ""
	}
	return *c.Branch
}

// cardLane is the card's lane after a board read: the read lands merged cards first
// (autoland.Check), as every board read does.
func (f *fx) cardLane(id int) store.Lane {
	f.t.Helper()
	st, err := store.Open(f.proj)
	if err != nil {
		f.t.Fatal(err)
	}
	sn, err := st.Snapshot()
	if err != nil {
		f.t.Fatal(err)
	}
	autoland.Check(st, sn)
	v, err := st.Get(id)
	if err != nil {
		f.t.Fatal(err)
	}
	return v.Lane
}

// kanban runs the real board binary through the project launcher, from proj.
func (f *fx) kanban(args ...string) (string, error) {
	f.t.Helper()
	ensureKanban(f.t)
	sh, err := gitSh()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(sh, append([]string{filepath.ToSlash(filepath.Join(f.proj, ".agent-kanban", "agent-kanban"))}, args...)...)
	cmd.Dir = f.proj
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// gitSh is the POSIX shell: Git for Windows' own sh.exe on Windows, sh elsewhere.
func gitSh() (string, error) {
	if runtime.GOOS != "windows" {
		return exec.LookPath("sh")
	}
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		return "", err
	}
	// <git>/mingw64/libexec/git-core -> <git>/usr/bin/sh.exe, or <git>/bin/sh.exe
	root := filepath.Dir(filepath.Dir(filepath.Dir(strings.TrimSpace(string(out)))))
	for _, c := range []string{filepath.Join(root, "usr", "bin", "sh.exe"), filepath.Join(root, "bin", "sh.exe")} {
		if exists(c) {
			return c, nil
		}
	}
	return exec.LookPath("sh")
}

// boardBytes is every tracked-or-not board file outside runtime/, with its bytes.
func (f *fx) boardBytes() map[string]string {
	f.t.Helper()
	out := map[string]string{}
	root := filepath.Join(f.proj, ".agent-kanban")
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "runtime" {
				return filepath.SkipDir
			}
			return nil
		}
		b, _ := os.ReadFile(p)
		out[rel] = string(b)
		return nil
	})
	return out
}

// ---- small utilities ----

// waitGone waits up to d for path to stay absent, returning false if it appears.
func neverAppears(path string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if exists(path) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
	return !exists(path)
}

func countLines(s, line string) int {
	n := 0
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimRight(l, "\r") == line {
			n++
		}
	}
	return n
}

// ---- adapter: the only code that names the implementation's API ----

// project is the Project an audit would hand landing for proj: the impl's testProject (stub
// Committing and Pushing answers, ScaffoldSet for the scaffold set) with this case's manifest
// in memory and its hooks.
func (f *fx) project(h hooks) Project {
	p := testProject(f.proj, f.committing, f.pushing)
	if f.manifest != nil {
		p.Manifest = f.manifest // nil: read from disk at run time, as migrate cases need
	}
	p.hooks = h
	if f.adjust != nil {
		f.adjust(&p)
	}
	return p
}

// run runs one command through Run with this case's hooks. "worktrees new" is the audits'
// spelling; Run takes "worktrees-new".
func (f *fx) run(args ...string) result { return f.runHooks(f.hooks, args...) }

func (f *fx) runHooks(h hooks, args ...string) result {
	f.t.Helper()
	if len(args) > 1 && args[0] == "worktrees" && args[1] == "new" {
		args = append([]string{"worktrees-new"}, args[2:]...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var out bytes.Buffer
	code := Run(ctx, f.project(h), args, &out)
	f.t.Logf("$ %s -> exit %d\n%s", strings.Join(args, " "), code, out.String())
	return newResult(out.String(), code)
}

// land runs `land <branch> args...`.
func (f *fx) land(branch string, args ...string) result {
	f.t.Helper()
	return f.run(append([]string{"land", branch}, args...)...)
}

// preferRealGit puts Git for Windows' own bin/ (beside --exec-path) first on PATH. The git on
// PATH is usually cmd\git.exe, a wrapper that starts a second process for every call; these
// tests and the commands they run make thousands of git calls, so the wrapper doubles the
// cost of each. Elsewhere it changes nothing.
func preferRealGit() {
	if runtime.GOOS != "windows" {
		return
	}
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		return
	}
	bin := filepath.Join(filepath.Dir(filepath.Dir(strings.TrimSpace(string(out)))), "bin")
	if !exists(filepath.Join(bin, "git.exe")) {
		return
	}
	os.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}
