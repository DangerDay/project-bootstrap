package landing

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

// cleanup is L11: the landed worktree goes through the sweep's own --only removal. It never
// turns a landing into a stop; it returns "removed" or "ask". landed marks a worktree whose
// work is on main without its tip being merged (a squash, or no commits of its own).
func (l *lander) cleanup(landed bool) string {
	b := l.opt.branch
	defer l.submoduleLag()
	defer func() {
		// The branch is gone: its fork record goes too, so a reused name never inherits it.
		if l.r.revParse(l.brRef) == "" {
			forgetFork(l.r.common, b)
		}
		// A removed worktree's cached baseline goes too: a new one at that path lacks its setup.
		pruneBaseline(l.r.common)
		pruneTestDBs(l.ctx, l.r, l.o)
		pruneChecks(l.r)
	}()
	l.findWorktree()
	landed = landed || l.cfg.squash
	if l.wt == nil {
		tip := l.r.revParse(l.brRef)
		switch {
		case tip == "":
			l.o.note("ALREADY_REMOVED", "no worktree and no branch %s are left", b)
			return "removed"
		case !isAgentBranch(b):
			l.o.note("BRANCH_KEPT", "%s has no agent prefix, so it is the user's to delete or keep", b)
			return "removed"
		case l.opt.discard || landed || l.r.isAncestor(tip, l.mbRef):
			if res := l.r.write("update-ref", "-d", l.brRef, tip); !res.ok() {
				l.o.ask("CLEANUP_OTHER", "branch %s: git update-ref -d failed (%s)", b, res.detail())
				l.o.next(actAskUser, "the branch could not be deleted; ask the user")
				return "ask"
			}
			l.o.step("cleanup", "deleted branch %s (no worktree held it)", b)
			return "removed"
		}
		l.o.ask("CLEANUP_UNMERGED", "branch %s is not on %s and no worktree holds it", b, l.cfg.branch)
		l.o.next(actDecide, "land it, or discard it with land "+b+" --discard if the brief names it superseded")
		return "ask"
	}
	removed, outcomes, err := worktrees.RemoveLanded(l.r.main, l.wt.path, l.cfg.branch, l.opt.discard, landed)
	if err == nil && !removed && !l.opt.discard && onlyWhy(outcomes, worktrees.WhySubmodules) && l.submodulesPushed(l.wt.path) {
		// Every initialised submodule's commit is on a remote: the forced removal git
		// requires for submodules loses nothing.
		l.o.step("cleanup", "submodule commits are on their remotes; removing with --discard")
		removed, outcomes, err = worktrees.RemoveLanded(l.r.main, l.wt.path, l.cfg.branch, true, landed)
	}
	if err != nil {
		l.o.ask("CLEANUP_OTHER", "%s: %v", filepath.ToSlash(l.wt.path), err)
		l.o.next(actAskUser, "the worktree could not be checked for removal; ask the user")
		return "ask"
	}
	asked := false
	for _, oc := range outcomes {
		if !oc.Ask {
			l.o.step("cleanup", "%s", oc.Line)
			continue
		}
		asked = true
		l.cleanupAsk(oc)
	}
	if removed && !asked {
		return "removed"
	}
	return "ask"
}

func onlyWhy(outcomes []worktrees.Outcome, why string) bool {
	found := false
	for _, oc := range outcomes {
		if oc.Ask {
			if oc.Why != why {
				return false
			}
			found = true
		}
	}
	return found
}

// cleanupAsk prints a sweep ASK line with the NEXT for its reason.
func (l *lander) cleanupAsk(oc worktrees.Outcome) {
	b := l.opt.branch
	again := l.p.Launcher + " land " + b + " --cleanup-only"
	switch oc.Why {
	case worktrees.WhyKeptIgnored:
		l.o.ask("CLEANUP_KEPT_FILE", "%s", oc.Line)
		l.o.next(actResumeWriter, "the writer deletes the listed file (a copied .env or key) from its worktree; then run %s", again)
	case worktrees.WhyReflogOnly:
		l.o.ask("CLEANUP_REFLOG_ONLY", "%s", oc.Line)
		l.o.next(actDecide, "if the writer's report covered those commits, run %s --discard; otherwise ask the user", again)
	case worktrees.WhySubmodules:
		l.o.ask("CLEANUP_SUBMODULE", "%s", oc.Line)
		l.o.next(actResumeWriter, "the writer pushes its submodule commit to the submodule's remote; then run %s", again)
	case worktrees.WhyDirty:
		l.o.ask("CLEANUP_DIRTY", "%s", oc.Line)
		l.o.next(actResumeWriter, "the writer commits or removes the listed changes; then run %s", again)
	case worktrees.WhyUnmerged:
		l.o.ask("CLEANUP_UNMERGED", "%s", oc.Line)
		l.o.next(actDecide, "land it, or run %s --discard if the brief names it superseded", again)
	default:
		l.o.ask("CLEANUP_OTHER", "%s", oc.Line)
		l.o.next(actAskUser, "the worktree was not removed; ask the user")
	}
}

// gitlinks lists the submodule paths and commits recorded in the index of the checkout at
// dir.
func (l *lander) gitlinks(dir string) map[string]string {
	res := l.r.in(dir, true, "ls-files", "-s", "-z")
	links := map[string]string{}
	if !res.ok() {
		return links
	}
	for _, f := range zList(res.stdout) {
		meta, p, ok := strings.Cut(f, "\t")
		fields := strings.Fields(meta)
		if ok && len(fields) >= 2 && fields[0] == "160000" {
			links[p] = fields[1]
		}
	}
	return links
}

func initialised(dir, sub string) bool {
	_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(sub), ".git"))
	return err == nil
}

// submodulesPushed: the worktree has initialised submodules, and each one's HEAD is on one
// of its remote-tracking branches.
func (l *lander) submodulesPushed(dir string) bool {
	any := false
	for sub := range l.gitlinks(dir) {
		if !initialised(dir, sub) {
			continue
		}
		any = true
		res := l.r.in(filepath.Join(dir, filepath.FromSlash(sub)), true, "for-each-ref", "--contains", "HEAD", "--format=%(refname)", "refs/remotes")
		if !res.ok() || strings.TrimSpace(res.stdout) == "" {
			return false
		}
	}
	return any
}

// submoduleLag notes initialised submodules in the main checkout whose HEAD is not the
// commit main now records.
func (l *lander) submoduleLag() {
	var lag []string
	for sub, want := range l.gitlinks(l.r.main) {
		if !initialised(l.r.main, sub) {
			continue
		}
		head := strings.TrimSpace(l.r.in(filepath.Join(l.r.main, filepath.FromSlash(sub)), true, "rev-parse", "HEAD").stdout)
		if head != want {
			lag = append(lag, sub)
		}
	}
	if len(lag) > 0 {
		l.o.note("SUBMODULES_LAG", "initialised submodules in the main checkout lag %s: %s", l.cfg.branch, strings.Join(lag, " "))
		l.o.next(actTellUser, "run git submodule update in the main checkout")
	}
}
