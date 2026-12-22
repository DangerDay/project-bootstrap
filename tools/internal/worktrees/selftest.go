package worktrees

// Negative and positive controls for the sweep, run against a real git fixture: every kind
// of worktree, branch, and scratch copy it must remove, and every kind it must leave alone,
// including a link into the main checkout that a careless removal would delete through.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type fixture struct {
	tmp, repo, codexStore string
	reflogCommit          string
	linksWork             bool
	err                   error
}

func (f *fixture) git(dir string, args ...string) string {
	if f.err != nil {
		return ""
	}
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.err = fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) write(path, content string) {
	if f.err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.err = err
		return
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.err = err
	}
}

// makeLink makes a directory link: a symlink, or on Windows without symlink rights, a
// junction (the shape that has deleted through into a main checkout before).
func makeLink(link, target string) bool {
	if err := os.Symlink(target, link); err == nil {
		return true
	}
	if runtime.GOOS == "windows" {
		return exec.Command("cmd", "/d", "/c", "mklink", "/J", link, target).Run() == nil
	}
	return false
}

func mustLstat(p string) fs.FileInfo {
	info, err := os.Lstat(p)
	if err != nil {
		return nil
	}
	return info
}

func backdate(paths []string, t time.Time) {
	for _, p := range paths {
		os.Chtimes(p, t, t)
	}
}

func adminFiles(wt string) []string {
	data, err := os.ReadFile(filepath.Join(wt, ".git"))
	if err != nil {
		return nil
	}
	admin := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:"))
	return []string{filepath.Join(admin, "HEAD"), filepath.Join(admin, "index"), filepath.Join(admin, "logs", "HEAD")}
}

func build(tmp string) *fixture {
	f := &fixture{tmp: tmp, repo: filepath.Join(tmp, "repo"), codexStore: filepath.Join(tmp, "codexhome", "worktrees")}
	old := time.Now().Add(-30 * time.Hour)
	r := f.repo
	os.MkdirAll(r, 0o755)
	f.git(r, "init", "-q", "-b", "main")
	f.write(filepath.Join(r, ".gitignore"), "node_modules/\ndist/\n.scratch/\n.env\n.worktrees/\n.claude/worktrees/\n")
	f.write(filepath.Join(r, "README.md"), "fixture\n")
	f.write(filepath.Join(r, "shared", "keep.txt"), "must survive\n")
	f.git(r, "add", "-A")
	f.git(r, "commit", "-q", "-m", "base")

	wt := func(rel string) string { return filepath.Join(r, filepath.FromSlash(rel)) }
	// Just landed: a commit made in the worktree, fast-forwarded into main a moment ago.
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-landed", wt(".claude/worktrees/agent-landed"))
	f.write(wt(".claude/worktrees/agent-landed/landed.txt"), "landed\n")
	f.git(wt(".claude/worktrees/agent-landed"), "add", "landed.txt")
	f.git(wt(".claude/worktrees/agent-landed"), "commit", "-q", "-m", "landed work")
	f.git(r, "merge", "-q", "--ff-only", "worktree-agent-landed")
	// Owned, merged, clean, idle: removed, with its branch, its ignored output, and its link.
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-old", wt(".claude/worktrees/agent-old"))
	f.write(wt(".claude/worktrees/agent-old/dist/out.txt"), "ignored build output\n")
	f.linksWork = f.err == nil && makeLink(wt(".claude/worktrees/agent-old/node_modules"), wt("shared"))
	// Owned but holding work: an unmerged commit, a tracked edit, an untracked file.
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-work", wt(".claude/worktrees/agent-work"))
	f.write(wt(".claude/worktrees/agent-work/feature.txt"), "work\n")
	f.git(wt(".claude/worktrees/agent-work"), "add", "feature.txt")
	f.git(wt(".claude/worktrees/agent-work"), "commit", "-q", "-m", "unmerged work")
	if f.linksWork {
		makeLink(wt(".claude/worktrees/agent-work/node_modules"), wt("shared"))
	}
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-dirty", wt(".claude/worktrees/agent-dirty"))
	f.write(wt(".claude/worktrees/agent-dirty/README.md"), "edited\n")
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-new", wt(".worktrees/agent-new"))
	f.write(wt(".worktrees/agent-new/notes.txt"), "untracked\n")
	// Owned, merged, clean, but recent or locked: kept.
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-fresh", wt(".claude/worktrees/agent-fresh"))
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-locked", wt(".claude/worktrees/agent-locked"))
	f.git(r, "worktree", "lock", wt(".claude/worktrees/agent-locked"))
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-locked-fresh", wt(".claude/worktrees/agent-locked-fresh"))
	f.git(r, "worktree", "lock", wt(".claude/worktrees/agent-locked-fresh"))
	// A client's own detached worktree store (Codex-style): removed when idle.
	f.git(r, "worktree", "add", "-q", "--detach", filepath.Join(f.codexStore, "ab12", "repo"))
	// Beside the project, not agent-owned: only reported.
	f.git(r, "worktree", "add", "-q", "--detach", filepath.Join(tmp, "repo-release-1"))
	// A registration whose folder was deleted by hand: pruned, then its branch deleted.
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-gone", wt(".claude/worktrees/agent-gone"))
	os.RemoveAll(wt(".claude/worktrees/agent-gone"))
	// Branches with no worktree: merged agent (deleted), unmerged agent (asked), human (untouched).
	f.git(r, "branch", "agent/merged")
	f.git(r, "checkout", "-q", "-b", "agent/unmerged")
	f.write(filepath.Join(r, "wip.txt"), "wip\n")
	f.git(r, "add", "wip.txt")
	f.git(r, "commit", "-q", "-m", "wip")
	f.git(r, "checkout", "-q", "main")
	f.git(r, "branch", "feature/human")
	// A pushed agent branch: reported, never deleted from the remote.
	f.git(tmp, "init", "-q", "--bare", "-b", "main", filepath.Join(tmp, "remote.git"))
	f.git(r, "remote", "add", "origin", filepath.Join(tmp, "remote.git"))
	f.git(r, "push", "-q", "origin", "main", "agent/merged:agent/pushed")
	// Scratch copies: an idle one (with a link into the checkout) and a fresh one.
	f.write(filepath.Join(r, ".scratch", "release-old", "web", "index.html"), "export\n")
	if f.linksWork {
		makeLink(filepath.Join(r, ".scratch", "release-old", "node_modules"), wt("shared"))
	}
	f.write(filepath.Join(r, ".scratch", "release-new", "index.html"), "export\n")
	// Old at the top, busy deep inside: an install or test run still going.
	f.write(filepath.Join(r, ".scratch", "release-deep", "a", "b", "c", "busy.txt"), "writing\n")
	// A merged worktree holding another worktree with staged work (an agent that treated its
	// worktree as the project root): removing the outer one would delete the inner one's work.
	f.git(r, "worktree", "add", "-q", "-b", "agent/outer", wt(".worktrees/outer"))
	f.git(r, "worktree", "add", "-q", "-b", "agent/inner", wt(".worktrees/outer/.worktrees/inner"))
	f.write(wt(".worktrees/outer/.worktrees/inner/work.txt"), "inner work\n")
	f.git(wt(".worktrees/outer/.worktrees/inner"), "add", "work.txt")
	// A merged, clean worktree holding an ignored secret.
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-secret", wt(".claude/worktrees/agent-secret"))
	f.write(wt(".claude/worktrees/agent-secret/.env"), "TOKEN=only-copy\n")
	// A worktree that committed, then moved back to main: the commit lives only in its reflog.
	f.git(r, "worktree", "add", "-q", "--detach", wt(".worktrees/reflog"))
	f.write(wt(".worktrees/reflog/lost.txt"), "only in the reflog\n")
	f.git(wt(".worktrees/reflog"), "add", "lost.txt")
	f.git(wt(".worktrees/reflog"), "commit", "-q", "-m", "reflog-only work")
	f.reflogCommit = f.git(wt(".worktrees/reflog"), "rev-parse", "HEAD")
	f.git(wt(".worktrees/reflog"), "checkout", "-q", "--detach", "main")
	// A worktree the landing command tested a candidate merge in, then put back: the candidate
	// (its message carries an Agent-Land trailer) lives only in the reflog, as the tool's scratch.
	f.git(r, "worktree", "add", "-q", "--detach", wt(".worktrees/candidate"))
	f.write(wt(".worktrees/candidate/cand.txt"), "candidate\n")
	f.git(wt(".worktrees/candidate"), "add", "cand.txt")
	f.git(wt(".worktrees/candidate"), "commit", "-q", "-m", "Merge agent/x: task", "-m", "Agent-Land: merge agent/x")
	f.git(wt(".worktrees/candidate"), "checkout", "-q", "--detach", "main")
	// An idle, merged, clean worktree the sweep is run from.
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-cwd", wt(".claude/worktrees/agent-cwd"))
	// Created and never committed to: an agent possibly still reading. Main moves on below,
	// as it does while other writers land, and this must still count as untouched.
	f.git(r, "worktree", "add", "-q", "-b", "worktree-agent-untouched", wt(".claude/worktrees/agent-untouched"))
	// An owned worktree on a branch without an agent prefix: removed, its branch reported.
	f.git(r, "worktree", "add", "-q", "-b", "fix-login", wt(".worktrees/fix"))
	// A locked worktree beside the project: someone else's, so asked about, never kept silently.
	f.git(r, "worktree", "add", "-q", "--lock", "-b", "release-tmp", filepath.Join(tmp, "p-release"))
	// A superseded agent worktree whose agent moved it onto a plain branch with a commit.
	f.git(r, "worktree", "add", "-q", "-b", "agent/t1", wt(".worktrees/t1"), "main")
	f.git(wt(".worktrees/t1"), "checkout", "-q", "-b", "hotfix")
	f.write(wt(".worktrees/t1/hot.txt"), "hot\n")
	f.git(wt(".worktrees/t1"), "add", "hot.txt")
	f.git(wt(".worktrees/t1"), "commit", "-q", "-m", "unlanded hotfix")
	// A merged branch Codex created.
	f.git(r, "branch", "codex/done")
	// Git checkouts made where an archive copy belongs: a worktree with edits, a clone with a commit.
	f.git(r, "worktree", "add", "-q", "-b", "rel-tmp", filepath.Join(r, ".scratch", "wt"))
	f.write(filepath.Join(r, ".scratch", "wt", "README.md"), "release edit\n")
	f.git(r, "clone", "-q", r, filepath.Join(r, ".scratch", "clone"))
	f.write(filepath.Join(r, ".scratch", "clone", "c.txt"), "clone work\n")
	f.git(filepath.Join(r, ".scratch", "clone"), "add", "c.txt")
	f.git(filepath.Join(r, ".scratch", "clone"), "commit", "-q", "-m", "unpushed clone work")
	// Main moves on, so the worktrees above sit on older commits of it, as landed work does.
	f.write(filepath.Join(r, "later.txt"), "later\n")
	f.git(r, "add", "later.txt")
	f.git(r, "commit", "-q", "-m", "later work on main")
	// A plain release copy beside the project, named like it: the old habit.
	f.write(filepath.Join(tmp, "repo-release-old", "index.html"), "old release\n")
	// A folder in an owned location that git no longer registers.
	f.write(wt(".claude/worktrees/orphan/notes.txt"), "left behind\n")
	// The human's own uncommitted work in the main checkout.
	f.write(filepath.Join(r, "mine.txt"), "human work\n")
	f.write(filepath.Join(r, "README.md"), "human edit\n")
	if f.err != nil {
		return f
	}
	for _, rel := range []string{".claude/worktrees/agent-old", ".claude/worktrees/agent-work", ".claude/worktrees/agent-dirty", ".worktrees/agent-new", ".claude/worktrees/agent-locked",
		".worktrees/outer", ".worktrees/outer/.worktrees/inner", ".claude/worktrees/agent-secret", ".worktrees/reflog", ".worktrees/candidate", ".claude/worktrees/agent-cwd",
		".worktrees/fix"} {
		backdate(adminFiles(wt(rel)), old)
	}
	// Idle past --min-age but inside the 24h grace for a worktree nothing was done in.
	backdate(adminFiles(wt(".claude/worktrees/agent-untouched")), time.Now().Add(-3*time.Hour))
	backdate(adminFiles(filepath.Join(f.codexStore, "ab12", "repo")), old)
	backdate(adminFiles(filepath.Join(tmp, "repo-release-1")), old)
	oldScratch := filepath.Join(r, ".scratch", "release-old")
	backdate([]string{filepath.Join(oldScratch, "web", "index.html"), filepath.Join(oldScratch, "web"), oldScratch}, old)
	deep := filepath.Join(r, ".scratch", "release-deep")
	backdate([]string{filepath.Join(deep, "a", "b", "c"), filepath.Join(deep, "a", "b"), filepath.Join(deep, "a"), deep}, old)
	return f
}

type check struct {
	name string
	ok   func(out string, f *fixture) bool
}

func has(line string) func(string, *fixture) bool {
	return func(out string, _ *fixture) bool { return strings.Contains(out, line) }
}

func exists(rel string) func(string, *fixture) bool {
	return func(_ string, f *fixture) bool {
		_, err := os.Lstat(filepath.Join(f.repo, filepath.FromSlash(rel)))
		return err == nil
	}
}

func gone(rel string) func(string, *fixture) bool {
	e := exists(rel)
	return func(out string, f *fixture) bool { return !e(out, f) }
}

func branch(name string, want bool) func(string, *fixture) bool {
	return func(_ string, f *fixture) bool {
		err := exec.Command("git", "-C", f.repo, "show-ref", "--verify", "--quiet", "refs/heads/"+name).Run()
		return (err == nil) == want
	}
}

func all(fns ...func(string, *fixture) bool) func(string, *fixture) bool {
	return func(out string, f *fixture) bool {
		for _, fn := range fns {
			if !fn(out, f) {
				return false
			}
		}
		return true
	}
}

func fileIs(rel, content string) func(string, *fixture) bool {
	return func(_ string, f *fixture) bool {
		data, err := os.ReadFile(filepath.Join(f.repo, filepath.FromSlash(rel)))
		return err == nil && strings.ReplaceAll(string(data), "\r\n", "\n") == content
	}
}

// lineFor returns the output line that starts with prefix, or "".
func lineFor(out, prefix string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

// boardControls: in board mode the sweep reads card branches from the live board in the main
// checkout, never a worktree's stale copy, and marks each kept agent worktree as holding an In
// flight or Waiting on me card's work, or a leftover. Backlog mode and an unreadable board leave
// the lines unmarked. Leftovers, the board server's read-only view, agrees and changes nothing.
func boardControls(tmp string, runOpt func(options) (string, int), placed func(fs.FileInfo) time.Time, result func(string, bool, string)) {
	bd := &fixture{repo: filepath.Join(tmp, "kanban")}
	r := bd.repo
	os.MkdirAll(r, 0o755)
	wt := func(rel string) string { return filepath.Join(r, filepath.FromSlash(rel)) }
	manifest := wt(".claude/scaffold.json")
	// Card 3 waits on the user with its worktree kept; card 4 is a decision, which has no
	// branch; card 5 waits with a branch and no worktree.
	board := `{"schema": 1, "lanes": {"ready": [], "in_flight": [1, 2], "waiting_on_me": [3, 4, 5]}}`
	bd.git(r, "init", "-q", "-b", "main")
	bd.write(wt(".gitignore"), ".claude/worktrees/\n.worktrees/\n"+BoardDir+"/runtime/\n")
	bd.write(manifest, `{"work_queue": "agent-kanban"}`)
	bd.write(wt(BoardFile), board)
	// The committed card names the stray worktree's branch; the live board below names another.
	bd.write(wt(CardFile(1)), `{"id": 1, "branch": "worktree-agent-stray"}`)
	bd.write(wt(CardFile(2)), `{"id": 2, "branch": "agent/dirty"}`)
	bd.write(wt(CardFile(3)), `{"id": 3, "kind": "task", "branch": "agent/waiting"}`)
	bd.write(wt(CardFile(4)), `{"id": 4, "kind": "decision", "question": "Which name?"}`)
	bd.write(wt(CardFile(5)), `{"id": 5, "kind": "task", "branch": "agent/parked"}`)
	bd.write(wt("README.md"), "board fixture\n")
	bd.git(r, "add", "-A")
	bd.git(r, "commit", "-q", "-m", "board")
	bd.git(r, "worktree", "add", "-q", "-b", "worktree-agent-run", wt(".claude/worktrees/agent-run"))
	bd.git(r, "worktree", "add", "-q", "-b", "worktree-agent-stray", wt(".claude/worktrees/agent-stray"))
	bd.git(r, "worktree", "add", "-q", "-b", "agent/dirty", wt(".worktrees/dirty"))
	bd.git(r, "worktree", "add", "-q", "-b", "agent/runner", wt(".worktrees/runner"))
	bd.git(r, "worktree", "add", "-q", "-b", "agent/waiting", wt(".worktrees/waiting"))
	bd.write(wt(".worktrees/dirty/README.md"), "work in progress\n")
	bd.write(wt(CardFile(1)), `{"id": 1, "branch": "worktree-agent-run"}`)
	if bd.err != nil {
		result("board fixture builds", false, bd.err.Error())
		return
	}
	opt := func(root string) options {
		return options{root: root, minAge: 2 * time.Hour, now: time.Now(), placed: placed}
	}

	// Run from inside another worktree, whose own copy of the board is stale.
	o, _ := runOpt(opt(wt(".worktrees/runner")))
	result("board mode: a kept worktree an In flight card names holds its work",
		strings.Contains(lineFor(o, "KEEP    worktree .claude/worktrees/agent-run:"), fmt.Sprintf(onCardReason, 1, "In flight")), o)
	result("board mode: a kept worktree a Waiting on me card names holds its work",
		strings.Contains(lineFor(o, "KEEP    worktree .worktrees/waiting:"), fmt.Sprintf(onCardReason, 3, "Waiting on me")), o)
	result("board mode: a kept worktree no card names is a leftover",
		strings.Contains(lineFor(o, "KEEP    worktree .claude/worktrees/agent-stray:"), leftoverReason), o)
	result("board mode: an ASK worktree an In flight card names says whose work it holds",
		strings.Contains(lineFor(o, "ASK     worktree .worktrees/dirty: 1 uncommitted"), fmt.Sprintf(onCardReason, 2, "In flight")), o)

	bd.git(wt(".worktrees/dirty"), "checkout", "--", "README.md")
	o, c := runOpt(opt(r))
	result("board mode: CLEAN counts kept worktrees holding cards' work and leftovers", c == 0 &&
		strings.Contains(o, "WORKTREES: CLEAN (0 removed, 5 kept; 5 agent worktree(s) kept: 3 holding a card's work, 2 matching none"), o)

	// The board server's read-only view: leftovers only, from the live board, nothing changed.
	bd.git(r, "branch", "agent/orphan")
	bd.git(r, "branch", "agent/parked") // held by Waiting on me card 5, with no worktree
	bd.write(wt(".worktrees/stray-folder/notes.txt"), "left behind\n")
	if bd.err != nil {
		result("board leftovers fixture builds", false, bd.err.Error())
		return
	}
	left, err := Leftovers(wt(".worktrees/runner"))
	var names []string
	for _, l := range left {
		names = append(names, l.Kind+" "+l.Name)
	}
	got := strings.Join(names, ", ")
	want := []string{"worktree .claude/worktrees/agent-stray", "worktree .worktrees/runner", "folder .worktrees/stray-folder", "branch agent/orphan"}
	ok := err == nil && len(left) == len(want)
	for _, w := range want {
		ok = ok && strings.Contains(", "+got+", ", ", "+w+", ")
	}
	result("Leftovers lists unheld worktrees, folders, and agent branches, nothing held", ok, fmt.Sprintf("got %q, err %v", got, err))
	result("Leftovers changes nothing", exists(".worktrees/stray-folder/notes.txt")(o, bd) && branch("agent/orphan", true)(o, bd) &&
		exists(".claude/worktrees/agent-stray")(o, bd), "")
	if err := os.Rename(wt(BoardFile), wt(BoardFile)+".off"); err == nil {
		_, err = Leftovers(r)
		result("Leftovers without a board reports ErrNoBoard", errors.Is(err, ErrNoBoard), fmt.Sprint(err))
		os.Rename(wt(BoardFile)+".off", wt(BoardFile))
	}
	// Back to the state the sweep controls below expect.
	bd.git(r, "branch", "-D", "agent/orphan", "agent/parked")
	os.RemoveAll(wt(".worktrees/stray-folder"))

	bd.write(wt(BoardFile), `{"schema": 1, "lanes": `)
	o, c = runOpt(opt(r))
	result("board mode: an unreadable board is a note, never a crash or a guess", c == 0 &&
		strings.Contains(o, "NOTE    board "+BoardFile+": cannot be read") && !strings.Contains(o, onCardMarker) &&
		!strings.Contains(o, leftoverReason) && strings.Contains(o, "each must match an In flight item in the work queue"), o)

	bd.write(wt(BoardFile), board)
	bd.write(manifest, `{"work_queue": "backlog"}`)
	o, c = runOpt(opt(r))
	result("backlog mode ignores a board in the tree", c == 0 && !strings.Contains(o, "NOTE    board") &&
		!strings.Contains(o, onCardMarker) && !strings.Contains(o, leftoverReason) &&
		strings.Contains(o, "each must match an In flight item in the work queue"), o)
}

// Selftest runs the sweep's controls and returns the number of failed cases.
func Selftest(stdout io.Writer) int {
	if _, err := exec.LookPath("git"); err != nil {
		fmt.Fprintln(stdout, "ok   worktree sweep controls                      not exercised: git not available")
		return 0
	}
	tmp, err := os.MkdirTemp("", "worktrees-selftest-")
	if err != nil {
		fmt.Fprintf(stdout, "FAIL worktree sweep controls: %s\n", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	emptyConfig := filepath.Join(tmp, "gitconfig")
	os.WriteFile(emptyConfig, nil, 0o644)
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": emptyConfig, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "selftest", "GIT_AUTHOR_EMAIL": "selftest@example.invalid",
		"GIT_COMMITTER_NAME": "selftest", "GIT_COMMITTER_EMAIL": "selftest@example.invalid",
	} {
		prev, had := os.LookupEnv(k)
		os.Setenv(k, v)
		defer func(k, prev string, had bool) {
			if had {
				os.Setenv(k, prev)
			} else {
				os.Unsetenv(k)
			}
		}(k, prev, had)
	}

	failed, cases := 0, 0
	result := func(name string, ok bool, detail string) {
		cases++
		if ok {
			fmt.Fprintf(stdout, "ok   %-58s\n", name)
			return
		}
		failed++
		fmt.Fprintf(stdout, "FAIL %-58s\n%s\n", name, detail)
	}
	// The fixtures backdate modification times to model old copies; placement time cannot be
	// backdated, so the fixture runs judge scratch age by modification time alone. The real
	// placement time has its own control below.
	mtimeOnly := func(fs.FileInfo) time.Time { return time.Time{} }
	runOpt := func(opt options) (string, int) {
		items, header, err := sweep(opt)
		if err != nil {
			return "error: " + err.Error(), 2
		}
		var b strings.Builder
		code := report(&b, header, items, opt)
		return b.String(), code
	}
	runWith := func(f *fixture, clean bool, only, cwd string) (string, int) {
		opt := options{root: f.repo, clean: clean, minAge: 2 * time.Hour, now: time.Now(), clientManaged: []string{f.codexStore}, only: only, cwd: cwd, placed: mtimeOnly}
		items, header, err := sweep(opt)
		if err != nil {
			return "error: " + err.Error(), 2
		}
		var b strings.Builder
		code := report(&b, header, items, opt)
		return b.String(), code
	}
	runOnly := func(f *fixture, clean bool, only string) (string, int) { return runWith(f, clean, only, "") }

	// A copy just extracted from an archive carries the commit's old modification times; its
	// placement time shows it is new, so it must not be deleted mid-release.
	ex := &fixture{repo: filepath.Join(tmp, "extracted")}
	os.MkdirAll(ex.repo, 0o755)
	ex.git(ex.repo, "init", "-q", "-b", "main")
	ex.write(filepath.Join(ex.repo, ".gitignore"), ".scratch/\n")
	ex.git(ex.repo, "add", "-A")
	ex.git(ex.repo, "commit", "-q", "-m", "a")
	rel := filepath.Join(ex.repo, ".scratch", "rel")
	ex.write(filepath.Join(rel, "web", "index.html"), "export\n")
	if ex.err != nil {
		result("extracted fixture builds", false, ex.err.Error())
	} else {
		longAgo := time.Now().Add(-6000 * time.Hour)
		backdate([]string{filepath.Join(rel, "web", "index.html"), filepath.Join(rel, "web"), rel}, longAgo)
		// Decide whether the platform reports placement time before the run can delete rel.
		if info := mustLstat(rel); info == nil || placedAt(info).IsZero() {
			fmt.Fprintf(stdout, "ok   %-58s not exercised: no placement time on this platform\n", "keeps a just-extracted scratch copy")
		} else {
			o, _ := runOpt(options{root: ex.repo, clean: true, minAge: 2 * time.Hour, now: time.Now()})
			_, err := os.Stat(filepath.Join(rel, "web", "index.html"))
			result("keeps a just-extracted scratch copy with old modification times", err == nil && strings.Contains(o, "KEEP    scratch .scratch/rel: active"), o)
		}
	}
	run := func(f *fixture, clean bool) (string, int) { return runWith(f, clean, "", "") }

	// A .scratch that is a link to a folder outside the project: never deleted through.
	sj := &fixture{repo: filepath.Join(tmp, "scratchlink")}
	os.MkdirAll(sj.repo, 0o755)
	outside := filepath.Join(tmp, "outside")
	sj.write(filepath.Join(outside, "keepme", "data.txt"), "outside data\n")
	sj.git(sj.repo, "init", "-q", "-b", "main")
	sj.write(filepath.Join(sj.repo, ".gitignore"), ".scratch/\n")
	sj.git(sj.repo, "add", "-A")
	sj.git(sj.repo, "commit", "-q", "-m", "a")
	if sj.err == nil && makeLink(filepath.Join(sj.repo, ".scratch"), outside) {
		old := time.Now().Add(-3 * time.Hour)
		backdate([]string{filepath.Join(outside, "keepme")}, old)
		o, _ := run(sj, true)
		_, err := os.Stat(filepath.Join(outside, "keepme", "data.txt"))
		result("a .scratch that is a link is asked about, not deleted through", err == nil && strings.Contains(o, "ASK     scratch .scratch: is a link"), o)
	} else {
		fmt.Fprintf(stdout, "ok   %-58s not exercised: cannot create a link here\n", "a .scratch link is never deleted through")
	}

	// Kept agent worktrees stay visible under --quiet (the hook's form), and a CLEAN verdict
	// says how many there are: a crashed session's leftovers must not hide behind CLEAN.
	kp := &fixture{repo: filepath.Join(tmp, "kept")}
	os.MkdirAll(kp.repo, 0o755)
	kp.git(kp.repo, "init", "-q", "-b", "main")
	kp.write(filepath.Join(kp.repo, ".gitignore"), ".claude/worktrees/\n")
	kp.git(kp.repo, "add", "-A")
	kp.git(kp.repo, "commit", "-q", "-m", "a")
	kp.git(kp.repo, "worktree", "add", "-q", "-b", "worktree-agent-k", filepath.Join(kp.repo, ".claude", "worktrees", "agent-k"))
	if kp.err != nil {
		result("kept fixture builds", false, kp.err.Error())
	} else {
		o, c := runOpt(options{root: kp.repo, clean: true, quiet: true, minAge: 2 * time.Hour, now: time.Now(), placed: mtimeOnly})
		result("--quiet still shows a kept agent worktree and counts it in CLEAN", c == 0 &&
			strings.Contains(o, "KEEP    worktree .claude/worktrees/agent-k") && strings.Contains(o, "1 agent worktree(s) kept"), o)
	}

	// Submodules: a worktree that initialised one cannot be removed by git, so it is asked
	// about and its links are left alone; a worktree of the same project that never
	// initialised it (only the tracked .gitmodules) is removed like any other.
	sm := &fixture{repo: filepath.Join(tmp, "submod")}
	lib := filepath.Join(tmp, "lib")
	os.MkdirAll(lib, 0o755)
	sm.git(lib, "init", "-q", "-b", "main")
	sm.write(filepath.Join(lib, "l.txt"), "lib\n")
	sm.git(lib, "add", "-A")
	sm.git(lib, "commit", "-q", "-m", "lib")
	os.MkdirAll(sm.repo, 0o755)
	sm.git(sm.repo, "init", "-q", "-b", "main")
	sm.write(filepath.Join(sm.repo, ".gitignore"), "node_modules/\n.claude/worktrees/\n")
	sm.write(filepath.Join(sm.repo, "shared", "keep.txt"), "shared\n")
	sm.git(sm.repo, "add", "-A")
	sm.git(sm.repo, "commit", "-q", "-m", "a")
	sm.git(sm.repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "lib")
	sm.git(sm.repo, "commit", "-q", "-m", "add submodule")
	smInit := filepath.Join(sm.repo, ".claude", "worktrees", "agent-sub")
	smPlain := filepath.Join(sm.repo, ".claude", "worktrees", "agent-plain")
	sm.git(sm.repo, "worktree", "add", "-q", "-b", "worktree-agent-sub", smInit)
	sm.git(smInit, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
	sm.git(sm.repo, "worktree", "add", "-q", "-b", "worktree-agent-plain", smPlain)
	sm.git(sm.repo, "commit", "-q", "--allow-empty", "-m", "main moves on")
	if sm.err != nil {
		result("submodule fixture builds", false, sm.err.Error())
	} else {
		linked := makeLink(filepath.Join(smInit, "node_modules"), filepath.Join(sm.repo, "shared"))
		backdate(adminFiles(smInit), time.Now().Add(-30*time.Hour))
		backdate(adminFiles(smPlain), time.Now().Add(-30*time.Hour))
		o, _ := run(sm, true)
		ok := strings.Contains(o, "ASK     worktree .claude/worktrees/agent-sub: has initialised submodules")
		if linked {
			_, err := os.Lstat(filepath.Join(smInit, "node_modules"))
			ok = ok && err == nil
		}
		result("asks about a worktree with initialised submodules without touching its links", ok, o)
		_, err := os.Stat(smPlain)
		result("removes a worktree whose submodules were never initialised", os.IsNotExist(err) && strings.Contains(o, "REMOVED worktree .claude/worktrees/agent-plain"), o)
		o, c := runOpt(options{root: sm.repo, clean: true, discard: true, only: smInit, minAge: 2 * time.Hour, now: time.Now(), placed: mtimeOnly})
		_, err = os.Stat(smInit)
		ok = c == 0 && os.IsNotExist(err) && strings.Contains(o, "REMOVED worktree .claude/worktrees/agent-sub: discarded")
		if linked {
			ok = ok && fileIs("shared/keep.txt", "shared\n")(o, sm)
		}
		result("--discard removes a worktree with initialised submodules, links first", ok, o)
	}

	// The main checkout on another branch: merged means merged into the landing branch, not HEAD.
	ob := &fixture{repo: filepath.Join(tmp, "offbranch")}
	os.MkdirAll(ob.repo, 0o755)
	ob.git(ob.repo, "init", "-q", "-b", "main")
	ob.write(filepath.Join(ob.repo, "a.txt"), "a\n")
	ob.git(ob.repo, "add", "-A")
	ob.git(ob.repo, "commit", "-q", "-m", "a")
	ob.git(ob.repo, "branch", "human")
	ob.git(ob.repo, "checkout", "-q", "-b", "agent/a")
	ob.write(filepath.Join(ob.repo, "b.txt"), "b\n")
	ob.git(ob.repo, "add", "-A")
	ob.git(ob.repo, "commit", "-q", "-m", "b")
	ob.git(ob.repo, "checkout", "-q", "main")
	ob.git(ob.repo, "merge", "-q", "--ff-only", "agent/a")
	ob.git(ob.repo, "checkout", "-q", "human")
	if ob.err != nil {
		result("off-branch fixture builds", false, ob.err.Error())
	} else {
		o, code := run(ob, true)
		result("deletes a merged agent branch while the checkout is on another branch", code == 0 && strings.Contains(o, "REMOVED branch agent/a") && !strings.Contains(o, "FAIL") && branch("agent/a", false)(o, ob), o)
	}

	// A project with nothing stray is clean, exit 0.
	plain := &fixture{repo: filepath.Join(tmp, "plain")}
	os.MkdirAll(plain.repo, 0o755)
	plain.git(plain.repo, "init", "-q", "-b", "main")
	plain.write(filepath.Join(plain.repo, "a.txt"), "a\n")
	plain.git(plain.repo, "add", "-A")
	plain.git(plain.repo, "commit", "-q", "-m", "a")
	if plain.err != nil {
		result("plain fixture builds", false, plain.err.Error())
	} else {
		out, code := run(plain, true)
		result("nothing stray: WORKTREES: CLEAN, exit 0", code == 0 && strings.Contains(out, "WORKTREES: CLEAN"), out)
	}

	boardControls(tmp, runOpt, mtimeOnly, result)

	f := build(filepath.Join(tmp, "big"))
	if f.err != nil {
		result("sweep fixture builds", false, f.err.Error())
		fmt.Fprintf(stdout, "%d worktree sweep cases, %d failed\n", cases, failed)
		return failed
	}

	dry := []check{
		{"dry run lists the idle merged owned worktree", has("REMOVE  worktree .claude/worktrees/agent-old: merged into main, clean")},
		{"dry run lists the idle scratch copy", has("REMOVE  scratch .scratch/release-old")},
		{"dry run removes nothing", all(exists(".claude/worktrees/agent-old"), exists(".scratch/release-old"), branch("worktree-agent-old", true), branch("agent/merged", true))},
	}
	out, code := run(f, false)
	for _, c := range dry {
		result(c.name, c.ok(out, f), out)
	}
	result("dry run with removable items exits 1", code == 1, out)

	cwdPath := filepath.Join(f.repo, ".claude", "worktrees", "agent-cwd")
	o, c := runWith(f, true, cwdPath, filepath.Join(cwdPath, "sub"))
	result("never removes the worktree the sweep runs from", c == 1 && strings.Contains(o, "ASK     worktree .claude/worktrees/agent-cwd: the sweep is running from inside it") && exists(".claude/worktrees/agent-cwd")(o, f), o)

	out, code = run(f, true)
	checks := []check{
		{"asks about a worktree that contains another, keeps both", all(has("ASK     worktree .worktrees/outer: contains another worktree"), exists(".worktrees/outer/.worktrees/inner/work.txt"))},
		{"asks about an ignored secret, keeps it", all(has("ASK     worktree .claude/worktrees/agent-secret: ignored file(s) that may not be regenerable, first: .env"), exists(".claude/worktrees/agent-secret/.env"))},
		{"asks about commits only in a worktree's reflog, keeps them", func(o string, f *fixture) bool {
			err := exec.Command("git", "-C", f.repo, "cat-file", "-e", f.reflogCommit).Run()
			return err == nil && strings.Contains(o, "ASK     worktree .worktrees/reflog: 1 commit(s) reachable only from this worktree's reflog") && exists(".worktrees/reflog")(o, f)
		}},
		{"removes a worktree whose reflog holds only a landing candidate", all(has("REMOVED worktree .worktrees/candidate"), gone(".worktrees/candidate"))},
		{"removes a worktree whose only ignored files are regenerable", all(has("REMOVED worktree .claude/worktrees/agent-cwd"), gone(".claude/worktrees/agent-cwd"))},
		{"removes the idle merged owned worktree and its branch", all(has("REMOVED worktree .claude/worktrees/agent-old"), gone(".claude/worktrees/agent-old"), branch("worktree-agent-old", false))},
		{"leaves an idle Codex-app worktree to the app", func(o string, f *fixture) bool {
			_, err := os.Stat(filepath.Join(f.codexStore, "ab12", "repo"))
			return err == nil && strings.Contains(o, "KEEP    worktree "+filepath.ToSlash(filepath.Join(f.codexStore, "ab12", "repo"))+": managed by the Codex app")
		}},
		{"asks about an unmerged commit, keeps it", all(has("ASK     worktree .claude/worktrees/agent-work: 1 commit(s) not on main"), exists(".claude/worktrees/agent-work"), branch("worktree-agent-work", true))},
		{"asks about a tracked edit, keeps it", all(has("ASK     worktree .claude/worktrees/agent-dirty: 1 uncommitted"), exists(".claude/worktrees/agent-dirty/README.md"))},
		{"asks about an untracked file, keeps it", all(has("ASK     worktree .worktrees/agent-new: 1 uncommitted or untracked"), exists(".worktrees/agent-new/notes.txt"))},
		{"keeps a recently active worktree", all(has("KEEP    worktree .claude/worktrees/agent-fresh: active"), exists(".claude/worktrees/agent-fresh"))},
		{"keeps a recently locked worktree", all(has("KEEP    worktree .claude/worktrees/agent-locked-fresh: locked"), exists(".claude/worktrees/agent-locked-fresh"))},
		{"asks about a locked worktree left idle, keeps it", all(has("ASK     worktree .claude/worktrees/agent-locked: locked but idle"), exists(".claude/worktrees/agent-locked"))},
		{"keeps an idle worktree with nothing committed yet", all(has("KEEP    worktree .claude/worktrees/agent-untouched: no commits yet"), exists(".claude/worktrees/agent-untouched"))},
		{"asks about an unregistered folder in an owned location", all(has("ASK     folder .claude/worktrees/orphan: in an agent-owned location but not a registered worktree"), exists(".claude/worktrees/orphan/notes.txt"))},
		{"notes how many worktrees the Codex app keeps", has("NOTE    1 worktree(s) belong to the Codex app")},
		{"removes an owned worktree on a plain branch, reports the branch", all(has("REMOVED worktree .worktrees/fix"), gone(".worktrees/fix"), has("ASK     branch fix-login: left behind by a removed worktree"), branch("fix-login", true))},
		{"asks about a locked worktree beside the project", func(o string, f *fixture) bool {
			_, err := os.Stat(filepath.Join(f.tmp, "p-release"))
			return err == nil && strings.Contains(o, "ASK     worktree "+filepath.ToSlash(filepath.Join(f.tmp, "p-release"))+": locked, outside")
		}},
		{"deletes a merged codex/ branch", all(has("REMOVED branch codex/done"), branch("codex/done", false))},
		{"notes branches without an agent prefix it does not review", has("NOTE    branches (other): ")},
		{"notes a release copy beside the project, not the worktree there", func(o string, f *fixture) bool {
			line := ""
			for _, l := range strings.Split(o, "\n") {
				if strings.HasPrefix(l, "NOTE    folders (beside the project)") {
					line = l
				}
			}
			_, err := os.Stat(filepath.Join(f.tmp, "repo-release-old"))
			return err == nil && strings.Contains(line, "1 named like the project") && strings.Contains(line, "repo-release-old") && !strings.Contains(line, "repo-release-1") &&
				// The folders are the user's: the note asks before any delete and never tells the reader to delete.
				strings.Contains(line, "they are the user's, so ask the user before deleting any") && !strings.Contains(line, "so delete") && !strings.Contains(line, "delete any")
		}},
		{"never deletes a worktree inside .scratch as scratch", all(has("ASK     scratch .scratch/wt: a git checkout"), exists(".scratch/wt/README.md"), fileIs(".scratch/wt/README.md", "release edit\n"))},
		{"never deletes a clone inside .scratch as scratch", all(has("ASK     scratch .scratch/clone: a git checkout"), exists(".scratch/clone/c.txt"))},
		{"only reports a worktree beside the project", func(o string, f *fixture) bool {
			_, err := os.Stat(filepath.Join(f.tmp, "repo-release-1"))
			return err == nil && strings.Contains(o, "ASK     worktree "+filepath.ToSlash(filepath.Join(f.tmp, "repo-release-1"))+": merged and clean but outside")
		}},
		{"prunes a registration whose folder is gone", has("REMOVED registration .claude/worktrees/agent-gone")},
		{"deletes a merged agent branch", all(has("REMOVED branch agent/merged"), branch("agent/merged", false))},
		{"deletes the pruned worktree's merged branch", all(has("REMOVED branch worktree-agent-gone"), branch("worktree-agent-gone", false))},
		{"asks about an unmerged agent branch, keeps it", all(has("ASK     branch agent/unmerged: 1 commit(s) not on main"), branch("agent/unmerged", true))},
		{"never touches a human branch", func(o string, f *fixture) bool {
			return branch("feature/human", true)(o, f) && !strings.Contains(o, "feature/human")
		}},
		{"reports a pushed agent branch, never deletes it", func(o string, f *fixture) bool {
			err := exec.Command("git", "-C", filepath.Join(f.tmp, "remote.git"), "show-ref", "--verify", "--quiet", "refs/heads/agent/pushed").Run()
			return err == nil && strings.Contains(o, "ASK     remote origin/agent/pushed")
		}},
		{"removes the idle scratch copy, keeps the fresh one", all(has("REMOVED scratch .scratch/release-old"), gone(".scratch/release-old"), exists(".scratch/release-new"))},
		{"keeps a scratch copy busy deep inside", all(has("KEEP    scratch .scratch/release-deep: active"), exists(".scratch/release-deep/a/b/c/busy.txt"))},
		{"leaves the human's uncommitted work byte-identical", all(fileIs("mine.txt", "human work\n"), fileIs("README.md", "human edit\n"))},
		{"clean run with decisions left exits 1", func(string, *fixture) bool { return code == 1 }},
	}
	if f.linksWork {
		checks = append(checks,
			check{"removes the link, not the checkout it points into", all(has("REMOVED link .claude/worktrees/agent-old/node_modules"), fileIs("shared/keep.txt", "must survive\n"))})
	} else {
		fmt.Fprintf(stdout, "ok   %-58s not exercised: cannot create a symlink or junction here\n", "link removal does not delete through")
	}
	for _, c := range checks {
		result(c.name, c.ok(out, f), out)
	}

	// The landing owner removes the worktree it just merged, without waiting for it to idle,
	// and nothing else is touched.
	result("a normal sweep keeps the just-landed worktree", strings.Contains(out, "KEEP    worktree .claude/worktrees/agent-landed: active"), out)
	o, c = runOnly(f, true, filepath.Join(f.repo, ".claude", "worktrees", "agent-landed"))
	result("--only removes the just-landed worktree and its branch", c == 0 && strings.Contains(o, "REMOVED worktree .claude/worktrees/agent-landed") &&
		gone(".claude/worktrees/agent-landed")(o, f) && branch("worktree-agent-landed", false)(o, f), o)
	result("--only leaves every other worktree alone", exists(".claude/worktrees/agent-fresh")(o, f) && !strings.Contains(o, "agent-fresh"), o)
	o, c = runOnly(f, true, filepath.Join(f.repo, ".claude", "worktrees", "agent-work"))
	result("--only still refuses an unmerged worktree", c == 1 && strings.Contains(o, "ASK     worktree .claude/worktrees/agent-work") && exists(".claude/worktrees/agent-work")(o, f), o)
	o, c = runOnly(f, true, filepath.Join(f.repo, "no-such-worktree"))
	result("--only on an unknown path is an error", c == 2, o)
	o, c = runOnly(f, true, filepath.Join(f.repo, ".claude", "worktrees", "agent-locked-fresh"))
	result("--only on a worktree it keeps is ATTENTION, never CLEAN", c == 1 && strings.Contains(o, "(--only: not removed)") && !strings.Contains(o, "WORKTREES: CLEAN"), o)

	// A superseded task: --discard --only removes its unlanded work on purpose, links first.
	discard := func(path string) (string, int) {
		return runOpt(options{root: f.repo, clean: true, discard: true, only: path, minAge: 2 * time.Hour, now: time.Now(), clientManaged: []string{f.codexStore}, placed: mtimeOnly})
	}
	o, c = discard(filepath.Join(f.repo, ".claude", "worktrees", "agent-work"))
	result("--discard removes a superseded worktree and its branch", c == 0 && strings.Contains(o, "REMOVED worktree .claude/worktrees/agent-work: discarded as superseded: 1 commit(s)") &&
		gone(".claude/worktrees/agent-work")(o, f) && branch("worktree-agent-work", false)(o, f), o)
	if f.linksWork {
		result("--discard removes the link, not the checkout it points into", strings.Contains(o, "REMOVED link .claude/worktrees/agent-work/node_modules") && fileIs("shared/keep.txt", "must survive\n")(o, f), o)
	}
	o, c = discard(filepath.Join(f.tmp, "repo-release-1"))
	result("--discard refuses a worktree outside the agent-owned locations", c == 1 && strings.Contains(o, "not discarded: outside the agent-owned locations") && func() bool {
		_, err := os.Stat(filepath.Join(f.tmp, "repo-release-1"))
		return err == nil
	}(), o)
	o, c = discard(filepath.Join(f.repo, ".worktrees", "t1"))
	result("--discard reports a plain branch it leaves, never CLEAN", c == 1 && strings.Contains(o, "REMOVED worktree .worktrees/t1") &&
		strings.Contains(o, "ASK     branch hotfix: left behind by a discarded worktree") && branch("hotfix", true)(o, f), o)
	var usage strings.Builder
	result("--discard without --only is a usage error", Run([]string{"--root", f.repo, "--discard"}, io.Discard, &usage) == 2, usage.String())

	// Through the command line: the verdict still says ATTENTION, but a hook gets exit 0.
	var cli strings.Builder
	c = Run([]string{"--root", f.repo, "--exit-zero"}, &cli, io.Discard)
	result("--exit-zero reports ATTENTION and exits 0", c == 0 && strings.Contains(cli.String(), "WORKTREES: ATTENTION"), cli.String())
	cli.Reset()
	c = Run([]string{"--root", f.repo}, &cli, io.Discard)
	result("without --exit-zero the same state exits 1", c == 1, cli.String())

	// A second clean run is stable: nothing left to remove, only the decisions.
	out2, _ := run(f, true)
	result("second clean run has nothing left to remove", !strings.Contains(out2, "REMOVE ") && strings.Contains(out2, "(0 to remove"), out2)

	fmt.Fprintf(stdout, "%d worktree sweep cases, %d failed\n", cases, failed)
	return failed
}
