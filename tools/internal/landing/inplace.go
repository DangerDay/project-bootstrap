package landing

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// landInPlace is `land --in-place` for Codex's No worktrees projects: the writer's changes
// are in the main checkout, so the landing is one commit of the task's paths, tested there
// first. L0 to L2 have run. There is no rebuild: a rejected push holds.
func (l *lander) landInPlace() (int, error) {
	b := l.opt.branch
	if code, stopped := l.sync(); stopped {
		return code, nil
	}
	mb, o := l.r.revParse(l.mbRef), l.r.revParse(l.oRef)
	if mb != o && !l.r.isAncestor(o, mb) {
		if !l.r.isAncestor(mb, o) {
			return l.o.stop("MAIN_BEHIND_DIVERGED", b, "local "+l.cfg.branch+" and origin/"+l.cfg.branch+" have diverged", actAskUser,
				"ask the user to bring local "+l.cfg.branch+" up to date with origin, then rerun"), nil
		}
		if changed, err := l.r.changedPaths(mb, o); err == nil {
			if ignored := l.r.ignoredAt(l.r.main, changed); len(ignored) > 0 {
				l.o.indented(ignored)
				return l.o.stop("MAIN_DIRTY_OVERLAP", b, "ignored files in the main checkout sit where origin's new commits write (listed above)", actAskUser,
					"ask the user to move the listed files aside, then rerun"), nil
			}
		}
		if res := l.r.write("merge", "--ff-only", "--no-edit", o); !res.ok() {
			return l.o.stop("MAIN_DIRTY_OVERLAP", b, "local "+l.cfg.branch+" is behind origin and the fast-forward was refused ("+res.detail()+"), most likely because origin changed a file the task changed", actAskUser,
				"ask the user how to combine origin's change with the task's, then rerun"), nil
		}
		l.o.step("main", "%s fast-forwarded to origin/%s %s", l.cfg.branch, l.cfg.branch, short(o))
		mb = o
	}

	// The task's paths: each changed, none on the board, none staged differently from the
	// working tree.
	entries, err := l.r.status(l.r.main, true, l.opt.paths...)
	if err != nil {
		return 0, err
	}
	var commitPaths, untracked, partial, board []string
	for _, e := range entries {
		for _, p := range []string{e.path, e.orig} {
			if p != "" && isBoardPath(p) {
				board = append(board, p)
			}
		}
		if e.staged() && e.unstaged() {
			partial = append(partial, e.path)
		}
		commitPaths = append(commitPaths, e.path)
		if e.orig != "" {
			commitPaths = append(commitPaths, e.orig)
		}
		if e.kind == '?' {
			untracked = append(untracked, e.path)
		}
	}
	for _, p := range l.opt.paths {
		if p+"/" == boardDirSlash || isBoardPath(p) {
			board = append(board, p)
		}
	}
	if len(board) > 0 {
		l.o.indented(dedupe(board))
		return l.o.stop("BRANCH_TOUCHES_BOARD", b, "the task's paths include the board's files (listed above)", actResumeWriter,
			"the writer leaves "+boardDirSlash+" alone; pass only the task's own paths"), nil
	}
	var unchanged []string
	for _, p := range l.opt.paths {
		if !coveredBy(p, entries) {
			unchanged = append(unchanged, p)
		}
	}
	if len(unchanged) > 0 {
		l.o.indented(unchanged)
		return l.o.stop("PATH_UNCHANGED", b, "these --paths have no change in the main checkout (listed above)", actResumeWriter,
			"the writer reports the paths it actually changed; land again with those"), nil
	}
	if len(partial) > 0 {
		l.o.indented(partial)
		return l.o.stop("PATH_PARTIALLY_STAGED", b, "these paths are staged with content that differs from the working tree (listed above)", actAskUser,
			"ask the user whether the staged or the working copy is the one to commit"), nil
	}

	// Other tracked changes in the checkout are the human's or another task's; a failure
	// outside the task's paths may be theirs.
	before := map[string]bool{}
	if all, err := l.r.status(l.r.main, false); err == nil {
		var others []string
		for _, e := range all {
			before[e.path] = true
			if !underAny(e.path, l.opt.paths) && !isQueuePath(e.path) {
				others = append(others, e.path)
			}
		}
		if len(others) > 0 {
			l.o.note("HARNESS_SAW_HUMAN_WORK", "the main checkout has other tracked changes the harness also sees: %s", strings.Join(others, " "))
			l.o.next(actDecide, "a harness failure outside the task's paths may come from them")
		}
	}

	l.o.step("test", "%s in %s", l.cfg.harness, filepath.ToSlash(l.r.main))
	logDir := filepath.Join(l.r.common, "agent-land", "logs")
	hr, err := runHarness(l.ctx, l.r.main, l.cfg.shell, l.cfg.harness, l.cfg.harnessTimeout, logDir, "in-place")
	if err != nil {
		return l.o.stop("HARNESS_FAILED", b, "the harness could not run: "+err.Error(), actResumeWriter, "fix the harness command, then land again"), nil
	}
	if after, err := l.r.status(l.r.main, false); err == nil {
		var dirtied []string
		for _, e := range after {
			if !before[e.path] && !underAny(e.path, l.opt.paths) {
				dirtied = append(dirtied, e.path)
			}
		}
		if len(dirtied) > 0 {
			l.o.note("HARNESS_DIRTIED_TREE", "the harness changed tracked files: %s", strings.Join(dirtied, " "))
			l.o.next(actDecide, "record a landmine and queue the fix: builds must write only ignored paths")
		}
	}
	if !hr.passed {
		l.o.indented(hr.tail)
		log := filepath.ToSlash(hr.log)
		if hr.timedOut {
			return l.o.stop("HARNESS_TIMEOUT", b, fmt.Sprintf("the harness ran past %s and was killed; log %s", l.cfg.harnessTimeout, log), actResumeWriter,
				"the writer fixes its change in the main checkout with the log path "+log+", then land again"), nil
		}
		return l.o.stop("HARNESS_FAILED", b, fmt.Sprintf("the harness exited %d; log %s", hr.exit, log), actResumeWriter,
			"the writer fixes its change in the main checkout with the log path "+log+", then land again"), nil
	}
	l.o.step("test", "passed; log %s", filepath.ToSlash(hr.log))
	if l.r.revParse(l.mbRef) != mb {
		return l.o.stop("MAIN_MOVED", b, "local "+l.cfg.branch+" moved during the test", actRetry, "rerun land when main is quiet"), nil
	}

	if len(untracked) > 0 {
		if res := l.r.write(append([]string{"add", "--"}, untracked...)...); !res.ok() {
			return l.o.stop("COMMIT_FAILED", b, "git add failed ("+res.detail()+")", actAskUser, "look at the main checkout, then rerun"), nil
		}
	}
	commitPaths = dedupe(commitPaths)
	sort.Strings(commitPaths)
	if state, detail := l.commitPaths(l.opt.task, trailer(kindMerge, "in-place"), commitPaths...); state != queueCommitted {
		return l.o.stop("COMMIT_FAILED", b, detail, actAskUser, "a commit hook or the index refused the commit; look at the main checkout, then rerun"), nil
	}
	l.recordLearned()
	if qs, detail := l.commitQueue(); qs == queueFailed {
		l.o.note("QUEUE_COMMIT_FAILED", "the work queue stays uncommitted: %s", detail)
		l.o.next(actRetry, "the next land or sweep commits it")
	}
	state := "unpushed"
	if l.cfg.pushing {
		code, held, err := l.push()
		if err != nil || held {
			return code, err
		}
		state = "pushed"
	}
	l.o.line(fmt.Sprintf("LANDED in-place %s %s", short(l.r.revParse(l.mbRef)), state))
	return 0, nil
}

const boardDirSlash = ".agent-kanban/"

// coveredBy: some status entry is p or lies under it.
func coveredBy(p string, entries []statusEntry) bool {
	for _, e := range entries {
		if e.path == p || strings.HasPrefix(e.path, strings.TrimSuffix(p, "/")+"/") || e.orig == p {
			return true
		}
	}
	return false
}

// underAny: p is one of paths or lies under one.
func underAny(p string, paths []string) bool {
	for _, q := range paths {
		if p == q || strings.HasPrefix(p, strings.TrimSuffix(q, "/")+"/") {
			return true
		}
	}
	return false
}
