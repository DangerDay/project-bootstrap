package landing

import (
	"strings"
)

// pushRejected: `git push --porcelain` printed a ref line flagged `!`, which it does for a
// ref the remote or the local side refused (as opposed to a transport failure, which prints
// no ref line). The flag column is fixed and untranslated.
func pushRejected(stdout string) bool {
	for _, l := range strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(l, "!\t") {
			return true
		}
	}
	return false
}

// push is L10. Only refs/heads/<MB> is ever pushed, never forced. A rejection where origin
// moved is a race: the landing is rebuilt on origin once (merging local main, which already
// holds the branch) and pushed again. A rejection where origin did not move is the remote's
// refusal (a protected branch, a hook) and holds.
func (l *lander) push() (code int, held bool, err error) {
	b := l.opt.branch
	mbName := l.cfg.branch
	heldNext := "the landing is on local " + mbName + ", unpushed; do not re-dispatch."
	for attempt := 1; ; attempt++ {
		if l.r.isAncestor(l.mbRef, l.oRef) {
			return 0, false, nil
		}
		if h := l.p.hooks.beforePush; h != nil {
			n := attempt
			if err := l.hook("beforePush", func() error { return h(n) }); err != nil {
				return 0, false, err
			}
		}
		res := l.r.write("push", "--porcelain", remote, l.mbRef+":"+l.mbRef)
		if res.ok() {
			l.pushed = true
			l.o.step("push", "%s pushed to %s", mbName, remote)
			return 0, false, nil
		}
		rejected := pushRejected(res.stdout)
		mb := l.r.revParse(l.mbRef)
		if f := l.r.write("fetch", "--no-tags", remote, "+"+l.mbRef+":"+l.oRef); !f.ok() {
			return l.o.held("PUSH_FAILED", b, mb, "git push failed ("+res.remoteDetail()+"), and so did the fetch after it", actRetry,
				heldNext+" Rerun land later; it resumes at the push"), true, nil
		}
		if l.r.isAncestor(l.oRef, l.mbRef) {
			if rejected {
				return l.o.held("PUSH_REJECTED", b, mb, "origin refused the push and has not moved (a protected branch or a server hook): "+res.remoteDetail(), actAskUser,
					heldNext+" Ask the user how this branch reaches origin; rerunning land after they act resumes it"), true, nil
			}
			return l.o.held("PUSH_FAILED", b, mb, "git push failed ("+res.remoteDetail()+")", actRetry,
				heldNext+" Rerun land later; it resumes at the push"), true, nil
		}
		if l.opt.inPlace {
			return l.o.held("PUSH_REJECTED", b, mb, "origin moved, and an in-place landing is never rebuilt", actAskUser,
				heldNext+" Ask the user to bring origin's commits into local "+mbName+" and push; rerunning land does not resume an in-place landing"), true, nil
		}
		if l.cfg.squash {
			return l.o.held("SQUASH_PUSH_RACE", b, mb, "origin moved, and a squash landing is never rebuilt with a merge", actAskUser,
				heldNext+" Ask the user to run git pull --rebase origin "+mbName+" in the main checkout, then rerun land"), true, nil
		}
		if attempt >= 2 {
			return l.o.held("PUSH_RACE", b, mb, "origin moved again after the rebuild", actRetry,
				heldNext+" Rerun land; it rebuilds on origin and pushes"), true, nil
		}
		code, held := l.rebuildOnOrigin(mb, heldNext)
		if held {
			return code, true, nil
		}
	}
}

// rebuildOnOrigin merges local main (which holds the landing) onto origin's new tip, tests
// the result, and fast-forwards main to it. Only main is merged: the branch is already in it.
func (l *lander) rebuildOnOrigin(mb, heldNext string) (int, bool) {
	b := l.opt.branch
	mbName := l.cfg.branch
	o := l.r.revParse(l.oRef)
	l.o.step("rebuild", "origin moved; merging local %s onto %s", mbName, short(o))
	tree, conflicts, err := l.r.mergeTree("", o, mb)
	if err != nil || len(conflicts) > 0 {
		if err != nil {
			conflicts = []string{err.Error()}
		}
		l.o.indented(conflicts)
		return l.o.held("REBUILD_CONFLICT", b, mb, "origin's new commits conflict with local "+mbName+" (listed above)", actAskUser,
			heldNext+" Ask the user to merge origin/"+mbName+" into "+mbName+" and push; rerunning land after they act resumes it"), true
	}
	r, err := l.r.commitTree(tree, message("Merge local "+mbName+" onto origin/"+mbName, "", trailer(kindRebuild)), o, mb)
	if err != nil {
		return l.o.held("REBUILD_CONFLICT", b, mb, err.Error(), actAskUser, heldNext+" Ask the user"), true
	}
	if l.wt == nil {
		l.findWorktree()
	}
	if code, stopped := l.test(r, true); stopped {
		return code, true
	}
	if l.r.revParse(l.mbRef) != mb {
		return l.o.held("PUSH_RACE", b, mb, "local "+mbName+" moved during the rebuild", actRetry, heldNext+" Rerun land"), true
	}
	changed, _ := l.r.changedPaths(mb, r)
	dirty, _ := l.r.status(l.r.main, true)
	dirtySet := map[string]bool{}
	for _, e := range dirty {
		dirtySet[e.path] = true
	}
	var overlap []string
	for _, p := range changed {
		if dirtySet[p] {
			overlap = append(overlap, p)
		}
	}
	if len(overlap) > 0 {
		l.o.indented(overlap)
		return l.o.held("MAIN_DIRTY_OVERLAP", b, mb, "origin's new commits change files that are dirty in the main checkout (listed above)", actAskUser,
			heldNext+" Ask the user to commit or set aside the listed files, then rerun land; it resumes at the push"), true
	}
	if ignored := l.r.ignoredAt(l.r.main, changed); len(ignored) > 0 {
		l.o.indented(ignored)
		return l.o.held("MAIN_DIRTY_OVERLAP", b, mb, "ignored files in the main checkout sit where origin's new commits write (listed above)", actAskUser,
			heldNext+" Ask the user to move the listed files aside, then rerun land; it resumes at the push"), true
	}
	if res := l.r.write("merge", "--ff-only", "--no-edit", r); !res.ok() {
		return l.o.held("MAIN_DIRTY_OVERLAP", b, mb, "git refused the fast-forward to the rebuild ("+res.detail()+")", actAskUser,
			heldNext+" Ask the user to look at the main checkout, then rerun land"), true
	}
	l.o.step("main", "%s fast-forwarded to the rebuild %s", mbName, short(r))
	return 0, false
}
