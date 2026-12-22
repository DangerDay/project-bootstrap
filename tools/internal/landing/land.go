package landing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

// errHook is what a test hook's error becomes: the run ends where it stood.
type errHook struct{ name string }

func (e *errHook) Error() string { return "test hook " + e.name + " ended the run" }

// maxRebuilds bounds how often L8 sends a landing back to L2 because main moved or a queue
// commit was made.
const maxRebuilds = 2

// mainLockTries and mainLockWait: an index.lock in the main checkout is retried 3 times
// over about 10 s before MAIN_LOCKED.
var (
	mainLockTries = 3
	mainLockWait  = 5 * time.Second
)

type landOpts struct {
	branch      string
	task        string
	learned     []string
	discard     bool
	cleanupOnly bool
	dryRun      bool
	inPlace     bool     // land the main checkout's own changes (Codex No worktrees)
	paths       []string // with inPlace: the task's paths, project-relative
}

func parseLandArgs(args []string) (landOpts, error) {
	var o landOpts
	for i := 0; i < len(args); i++ {
		a := args[i]
		value := func() (string, error) {
			if k, v, ok := strings.Cut(a, "="); ok && strings.HasPrefix(k, "--") {
				return v, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", a)
			}
			i++
			return args[i], nil
		}
		name, _, _ := strings.Cut(a, "=")
		switch name {
		case "--task":
			v, err := value()
			if err != nil {
				return o, err
			}
			o.task = v
		case "--learned":
			v, err := value()
			if err != nil {
				return o, err
			}
			o.learned = append(o.learned, v)
		case "--learned-file":
			v, err := value()
			if err != nil {
				return o, err
			}
			data, err := os.ReadFile(v)
			if err != nil {
				return o, fmt.Errorf("--learned-file: %v", err)
			}
			for _, l := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
				if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
					o.learned = append(o.learned, l)
				}
			}
		case "--discard":
			o.discard = true
		case "--cleanup-only":
			o.cleanupOnly = true
		case "--dry-run":
			o.dryRun = true
		case "--in-place":
			o.inPlace = true
		case "--paths":
			for i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				i++
				o.paths = append(o.paths, args[i])
			}
		default:
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("unknown option %s", a)
			}
			if o.branch != "" {
				return o, fmt.Errorf("one branch per run; got %s and %s", o.branch, a)
			}
			o.branch = strings.TrimPrefix(a, "refs/heads/")
		}
	}
	if o.inPlace {
		switch {
		case o.branch != "":
			return o, errors.New("--in-place lands the main checkout's changes; it takes no branch")
		case o.task == "":
			return o, errors.New("--in-place needs --task")
		case len(o.paths) == 0:
			return o, errors.New("--in-place needs --paths")
		case o.discard || o.cleanupOnly || o.dryRun:
			return o, errors.New("--in-place takes no --discard, --cleanup-only, or --dry-run")
		}
		for i, p := range o.paths {
			c := path.Clean(strings.ReplaceAll(p, `\`, "/"))
			if c == "." || c == ".." || strings.HasPrefix(c, "../") || strings.HasPrefix(c, "/") || (len(c) > 1 && c[1] == ':') {
				return o, fmt.Errorf("--paths %s: not a path inside the project", p)
			}
			o.paths[i] = c
		}
		o.branch = "in-place"
		for _, e := range o.learned {
			if _, err := parseLearned(e); err != nil {
				return o, err
			}
		}
		return o, nil
	}
	if len(o.paths) > 0 {
		return o, errors.New("--paths needs --in-place")
	}
	if o.branch == "" {
		return o, errors.New("land needs a branch")
	}
	if !validBranchName(o.branch) {
		return o, fmt.Errorf("%q is not a valid branch name", o.branch)
	}
	for _, e := range o.learned {
		if _, err := parseLearned(e); err != nil {
			return o, err
		}
	}
	if o.task == "" {
		o.task = taskFromBranch(o.branch)
	}
	return o, nil
}

// agentPrefixes are the branch prefixes agents use; --task defaults to the name without one.
var agentPrefixes = []string{"agent/", "codex/", "worktree-"}

func taskFromBranch(b string) string {
	for _, p := range agentPrefixes {
		if strings.HasPrefix(b, p) && len(b) > len(p) {
			return b[len(p):]
		}
	}
	return b
}

func isAgentBranch(b string) bool {
	for _, p := range agentPrefixes {
		if strings.HasPrefix(b, p) {
			return true
		}
	}
	return false
}

// lander is one `land` run.
type lander struct {
	ctx    context.Context
	p      Project
	o      *out
	r      *repo
	cfg    config
	opt    landOpts
	cl     classifier
	mbRef  string // refs/heads/<MB>
	oRef   string // refs/remotes/origin/<MB> when pushing, else mbRef
	brRef  string // refs/heads/<branch>
	tip    string
	wt     *worktree // the worktree with the branch checked out; nil for none
	temp   string    // the temporary test worktree, once made
	pushed bool
}

func runLand(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	opt, err := parseLandArgs(args)
	if err != nil {
		o.line("usage error: " + err.Error())
		io.WriteString(stdout, usageText)
		return 2
	}
	l := &lander{ctx: ctx, p: p, o: o, opt: opt, brRef: "refs/heads/" + opt.branch}
	code, err := l.run()
	if err != nil {
		var hook *errHook
		if errors.As(err, &hook) {
			o.line("STEP hook " + hook.Error())
			return 3
		}
		return o.stop("INTERNAL", opt.branch, err.Error(), actTellUser, "land failed unexpectedly; nothing after the last STEP happened; report this output")
	}
	return code
}

func (l *lander) hook(name string, fn func() error) error {
	if fn == nil {
		return nil
	}
	if err := fn(); err != nil {
		return &errHook{name}
	}
	return nil
}

// run is L0 to L11. It returns the exit code; an error is unexpected (or a test hook).
func (l *lander) run() (int, error) {
	b := l.opt.branch
	// L0: config, git, lock.
	if v, found, err := gitVersion(l.ctx); err != nil {
		return l.o.stop("GIT_TOO_OLD", b, err.Error(), actTellUser, "install git 2.38 or newer"), nil
	} else if versionBelow(v, minGit) {
		return l.o.stop("GIT_TOO_OLD", b, "found git "+found, actTellUser, "git 2.38 or newer is needed (merge-tree --write-tree)"), nil
	}
	r, err := openRepo(l.ctx, l.p.Root)
	if err != nil {
		return l.o.stop("CONFIG_INVALID", b, err.Error(), actRepair, "run land from the project, or fix --root"), nil
	}
	l.r = r
	needHarness := !l.opt.cleanupOnly && !l.opt.discard
	cfg, cerr := loadConfig(l.p, r.main, needHarness)
	if cerr != nil {
		return l.o.stop(cerr.code, b, cerr.detail, actRepair, "fix the manifest landing object or the Operating model's Committing/Pushing answers with a project-bootstrap targeted repair, then rerun"), nil
	}
	l.cfg = cfg
	if !cfg.committing {
		return l.o.stop("CONFIG_AUTHORIZATION", b, "Committing: is not authorized, and land commits to "+cfg.branch, actAskUser, "landing needs the user's commit authorization; until then writers leave changes uncommitted"), nil
	}
	if cfg.pushing && !r.hasRemote(remote) {
		return l.o.stop("NO_REMOTE", b, "Pushing: is authorized but there is no origin remote", actRepair, "add the origin remote, or record Pushing: not authorized"), nil
	}
	l.mbRef = "refs/heads/" + cfg.branch
	l.oRef = l.mbRef
	if cfg.pushing {
		l.oRef = "refs/remotes/" + remote + "/" + cfg.branch
	}
	var scaffold []string
	if l.p.ScaffoldPaths != nil {
		scaffold, _ = l.p.ScaffoldPaths()
	}
	l.cl = classifier{r: r, knowledgeDir: cfg.knowledgeDir, scaffold: scaffold}
	if !l.opt.dryRun {
		lock, stale, err := takeLock(r.common, "land "+b, cfg.harnessTimeout+lockGrace, time.Now())
		var locked *errLocked
		if errors.As(err, &locked) {
			return l.o.stop("LOCKED", b, locked.Error(), actRetry, "another land or sweep is running; rerun when it ends"), nil
		}
		if err != nil {
			return 0, err
		}
		defer lock.release()
		if stale != nil {
			l.o.note("LOCK_STALE", "took over a stale lock (pid %d on %s, started %s)", stale.PID, stale.Host, stale.Start)
		}
	}
	defer l.removeTemp()

	// L1: the main checkout.
	if code, stopped := l.checkMain(); stopped {
		return code, nil
	}
	if l.opt.inPlace {
		return l.landInPlace()
	}
	release, code, stopped := l.holdWorktree()
	defer release()
	if stopped {
		return code, nil
	}
	if l.opt.cleanupOnly || l.opt.discard {
		return l.cleanupOnly()
	}
	return l.land()
}

// checkMain is L1.
func (l *lander) checkMain() (int, bool) {
	b := l.opt.branch
	head := l.r.line("symbolic-ref", "--quiet", "--short", "HEAD")
	if head != l.cfg.branch {
		if head == "" {
			head = "a detached HEAD"
		}
		return l.o.stop("MAIN_NOT_ON_BRANCH", b, "the main checkout is on "+head+", not "+l.cfg.branch, actAskUser,
			"the main checkout must have "+l.cfg.branch+" checked out; ask the user to switch it back, then rerun"), true
	}
	if m := busyIn(l.r.common); m != "" {
		return l.o.stop("MAIN_BUSY", b, "an operation is in progress in the main checkout ("+m+")", actAskUser,
			"the user is mid-merge, rebase, cherry-pick, or bisect in the main checkout; ask them to finish it, then rerun"), true
	}
	lockPath := filepath.Join(l.r.common, "index.lock")
	free := waitFor(l.ctx, mainLockTries, mainLockWait, func() bool {
		_, err := os.Stat(lockPath)
		return errors.Is(err, os.ErrNotExist)
	})
	if !free {
		return l.o.stop("MAIN_LOCKED", b, "index.lock in the main checkout persisted over 3 tries", actRetry,
			"another git process holds the main checkout's index; rerun shortly, and ask the user if it persists"), true
	}
	return 0, false
}

// sync is L2: fetch origin, then classify every pending commit on local main.
func (l *lander) sync() (int, bool) {
	b := l.opt.branch
	if l.cfg.pushing && !l.opt.dryRun {
		res := l.r.write("fetch", "--no-tags", remote, "+"+l.mbRef+":"+l.oRef)
		if !res.ok() {
			return l.o.stop("FETCH_FAILED", b, "git fetch "+remote+" "+l.cfg.branch+" failed ("+res.detail()+")", actRetry,
				"rerun later; if it persists, tell the user git's error (network or credentials)"), true
		}
	}
	if l.r.revParse(l.oRef) == "" {
		return l.o.stop("CONFIG_INVALID", b, l.oRef+" does not exist", actRepair, "landing.branch must name a branch that exists here and on origin"), true
	}
	bad, err := l.cl.foreign(l.oRef, l.mbRef)
	if err != nil {
		return l.o.stop("INTERNAL", b, err.Error(), actTellUser, "report this output"), true
	}
	if len(bad) > 0 {
		var lines []string
		for _, c := range bad {
			lines = append(lines, short(c.sha)+" "+c.subject)
		}
		l.o.indented(lines)
		return l.o.stop("UNPUSHED_FOREIGN", b, fmt.Sprintf("local %s has %d commit(s) no tool made, not on origin (listed above)", l.cfg.branch, len(bad)), actAskUser,
			"local "+l.cfg.branch+" has commits no tool made; ask the user to push or move them, then rerun"), true
	}
	return 0, false
}

// producedNothing reports a branch whose writer committed nothing since its fork: its tip is
// the fork recorded for it, or, with no record, main already holds the tip, no landing
// record names the branch, and its reflog shows it never moved from where it was created. A
// landing record of this very tip is a rerun after LANDED, and a branch that moved past its
// fork onto main (a fast-forward by hand) has landed; neither is empty.
func (l *lander) producedNothing() bool {
	if _, tip := l.r.findLandingTip(l.mbRef, l.opt.branch); tip != "" && tip == l.tip {
		return false
	}
	if fork, ok := readForks(l.r.common)[l.opt.branch]; ok {
		return fork == l.tip
	}
	if !l.r.isAncestor(l.tip, l.mbRef) {
		return false
	}
	if sha, _ := l.r.findLanding(l.mbRef, l.opt.branch); sha != "" {
		return false
	}
	return l.r.unmoved(l.opt.branch, l.tip)
}

// landedAt reports where the branch already landed: its tip on main, or a squash commit of
// that same tip. It returns "" when it has not.
func (l *lander) landedAt() string {
	if l.tip != "" && l.r.isAncestor(l.tip, l.mbRef) {
		return l.r.revParse(l.mbRef)
	}
	list, err := l.r.commits("--first-parent", "--fixed-strings", "--grep="+trailer(kindSquash, l.opt.branch), l.mbRef, "--")
	if err != nil {
		return ""
	}
	for _, c := range list {
		for _, t := range c.trailers {
			f := strings.Fields(t)
			if len(f) == 3 && f[0] == kindSquash && f[1] == l.opt.branch && (l.tip == "" || f[2] == l.tip) {
				return c.sha
			}
		}
	}
	return ""
}

func (l *lander) land() (int, error) {
	b := l.opt.branch
	if code, stopped := l.sync(); stopped {
		return code, nil
	}
	// L3: already landed?
	l.tip = l.r.revParse(l.brRef)
	if l.tip == "" {
		if sha, _ := l.r.findLanding(l.mbRef, b); sha != "" {
			return l.finish("already", sha)
		}
		return l.o.stop("BRANCH_MISSING", b, "no branch "+b+" and no landing of it on "+l.cfg.branch, actDecide,
			"check the writer's report for the branch name, or requeue the task"), nil
	}
	if l.producedNothing() {
		l.o.step("inspect", "%s has no commits of its own", b)
		if l.opt.dryRun {
			l.o.line("DRY-RUN " + b + ": empty, nothing to merge")
			return 0, nil
		}
		return l.finishEmpty()
	}
	if at := l.landedAt(); at != "" {
		if l.cfg.pushing && !l.r.isAncestor(l.mbRef, l.oRef) {
			// A held landing: it is on local main, not on origin. Resume at the record step.
			l.o.step("resume", "%s is on local %s, not on origin; resuming at push", b, l.cfg.branch)
			l.findWorktree()
			return l.recordAndPush(l.r.revParse(l.mbRef), "already")
		}
		return l.finish("already", l.r.revParse(l.mbRef))
	}

	// L4: inspect the branch's own commits.
	res := l.r.read("rev-list", l.tip, "--not", l.oRef, l.mbRef, "--")
	if !res.ok() {
		return 0, errors.New("git rev-list failed: " + res.detail())
	}
	own := nonEmpty(strings.Split(strings.ReplaceAll(res.stdout, "\r\n", "\n"), "\n"))
	if len(own) == 0 {
		l.o.step("inspect", "%s has no commits of its own", b)
		if l.opt.dryRun {
			l.o.line("DRY-RUN " + b + ": empty, nothing to merge")
			return 0, nil
		}
		return l.finishEmpty()
	}
	res = l.r.read("log", "--format=", "--name-only", "-z", "--no-renames", l.tip, "--not", l.oRef, l.mbRef, "--")
	if !res.ok() {
		return 0, errors.New("git log failed: " + res.detail())
	}
	var board []string
	for _, p := range zList(strings.ReplaceAll(res.stdout, "\n", "\x00")) {
		if isBoardPath(p) {
			board = append(board, p)
		}
	}
	if len(board) > 0 {
		l.o.indented(dedupe(board))
		return l.o.stop("BRANCH_TOUCHES_BOARD", b, "the branch changes "+worktrees.BoardDir+"/ (listed above)", actResumeWriter,
			"the writer drops its "+worktrees.BoardDir+"/ changes with a new commit on its branch, then land again"), nil
	}
	l.o.step("inspect", "%d commit(s) of its own", len(own))

	// L5: the worktree.
	if code, stopped := l.checkWorktree(); stopped {
		return code, nil
	}
	if code, stopped := l.checkGate(); stopped {
		return code, nil
	}

	// L6 to L8, repeated when main moves under the landing.
	var landing string
	for pass := 0; ; pass++ {
		if pass > 0 {
			if code, stopped := l.sync(); stopped {
				return code, nil
			}
		}
		o, mb := l.r.revParse(l.oRef), l.r.revParse(l.mbRef)
		c, conflicts, code := l.build(o, mb, l.opt.dryRun)
		if code != "" {
			return l.buildStop(code, conflicts, o, mb), nil
		}
		if l.opt.dryRun {
			return l.dryRunPlan(len(own)), nil
		}
		l.o.step("build", "candidate %s", short(c))
		if err := l.hook("afterBuild", l.p.hooks.afterBuild); err != nil {
			return 0, err
		}
		// L7: test.
		if code, stopped := l.test(c, false); stopped {
			return code, nil
		}
		if err := l.hook("beforeFF", l.p.hooks.beforeFF); err != nil {
			return 0, err
		}
		// L8: move main.
		moved, exit, stopped := l.moveMain(c, o, pass)
		if stopped {
			return exit, nil
		}
		if moved {
			landing = c
			break
		}
	}
	if err := l.hook("afterFF", l.p.hooks.afterFF); err != nil {
		return 0, err
	}
	return l.recordAndPush(landing, "")
}

// build is L6 for origin o and local main mb. It returns the candidate, or a STOP code with
// the conflicted paths. With dry set it only checks the merge, writing no commit.
func (l *lander) build(o, mb string, dry bool) (string, []string, string) {
	b := l.opt.branch
	if l.cfg.squash {
		var s0 string
		switch {
		case l.r.isAncestor(mb, o):
			s0 = o
		case l.r.isAncestor(o, mb):
			s0 = mb
		default:
			return "", nil, "SQUASH_DIVERGED"
		}
		base := l.r.line("merge-base", s0, l.tip)
		if base == "" {
			return "", nil, "MERGE_CONFLICT"
		}
		tree, conflicts, err := l.r.mergeTree(base, s0, l.tip)
		if err != nil {
			return "", []string{err.Error()}, "MERGE_CONFLICT"
		}
		if len(conflicts) > 0 {
			return "", conflicts, conflictCode(conflicts)
		}
		if dry {
			return "", nil, ""
		}
		c, err := l.r.commitTree(tree, message(l.opt.task, "", trailer(kindSquash, b, l.tip)), s0)
		if err != nil {
			return "", []string{err.Error()}, "MERGE_CONFLICT"
		}
		return c, nil, ""
	}
	t1, conflicts, err := l.r.mergeTree("", o, l.tip)
	if err != nil {
		return "", []string{err.Error()}, "MERGE_CONFLICT"
	}
	if len(conflicts) > 0 {
		return "", conflicts, conflictCode(conflicts)
	}
	if dry {
		if !l.r.isAncestor(mb, o) {
			// A rebuild would merge local main in too; check that it would merge.
			if _, conflicts, err := l.r.mergeTree("", mb, l.tip); err == nil && len(conflicts) > 0 {
				return "", conflicts, conflictCode(conflicts)
			}
		}
		return "", nil, ""
	}
	c1, err := l.r.commitTree(t1, message("Merge "+b+": "+l.opt.task, "", trailer(kindMerge, b)), o, l.tip)
	if err != nil {
		return "", []string{err.Error()}, "MERGE_CONFLICT"
	}
	if l.r.isAncestor(mb, c1) {
		return c1, nil, ""
	}
	// Local main holds own commits the merge lacks: merge them in, origin's line first.
	t, conflicts, err := l.r.mergeTree("", c1, mb)
	if err != nil {
		return "", []string{err.Error()}, "MERGE_CONFLICT"
	}
	if len(conflicts) > 0 {
		return "", conflicts, conflictCode(conflicts)
	}
	c, err := l.r.commitTree(t, message("Merge local "+l.cfg.branch+" into the landing of "+b, "", trailer(kindRebuild)), c1, mb)
	if err != nil {
		return "", []string{err.Error()}, "MERGE_CONFLICT"
	}
	return c, nil, ""
}

// conflictCode: conflicts only in queue paths mean two clones edited the queue.
func conflictCode(paths []string) string {
	for _, p := range paths {
		if !isQueuePath(p) {
			return "MERGE_CONFLICT"
		}
	}
	return "QUEUE_CONFLICT"
}

func (l *lander) buildStop(code string, conflicts []string, o, mb string) int {
	b := l.opt.branch
	switch code {
	case "SQUASH_DIVERGED":
		return l.o.stop(code, b, "local "+l.cfg.branch+" and origin/"+l.cfg.branch+" have diverged, and a squash lands linearly", actAskUser,
			"in the main checkout run git pull --rebase origin "+l.cfg.branch+", then rerun")
	case "QUEUE_CONFLICT":
		l.o.indented(conflicts)
		return l.o.stop(code, b, "only the work queue conflicts: two clones edited it", actAskUser,
			"two clones edited the queue; ask the user to reconcile "+strings.Join(l.cfg.queuePaths(), " ")+", then rerun")
	}
	l.o.indented(conflicts)
	return l.o.stop("MERGE_CONFLICT", b, fmt.Sprintf("%d path(s) conflict with %s (listed above)", len(conflicts), l.cfg.branch), actRedispatch,
		"send the task to a fresh writer from current "+l.cfg.branch+" with the conflicted paths; ask the user only if the two tasks' goals contradict")
}

func (l *lander) dryRunPlan(n int) int {
	b := l.opt.branch
	l.o.step("would", "test the merge in %s with: %s", l.testPlace(), l.cfg.harness)
	l.o.step("would", "git merge --ff-only <candidate> in %s", filepath.ToSlash(l.r.main))
	if l.cfg.pushing {
		l.o.step("would", "git push --porcelain %s %s:%s", remote, l.mbRef, l.mbRef)
	}
	l.o.step("would", "remove the worktree through the sweep's --only removal")
	mode := "merge"
	if l.cfg.squash {
		mode = "squash"
	}
	l.o.line(fmt.Sprintf("DRY-RUN %s: would %s %d commit(s); nothing was written", b, mode, n))
	return 0
}

func (l *lander) testPlace() string {
	if l.wt != nil {
		return filepath.ToSlash(l.wt.path)
	}
	return "a temporary worktree"
}

// findWorktree sets l.wt to the worktree with the branch checked out, if any.
func (l *lander) findWorktree() {
	l.wt = nil
	list, err := listWorktrees(l.ctx, l.r.main)
	if err != nil {
		return
	}
	for i := range list[1:] {
		wt := list[i+1]
		if wt.branch == l.opt.branch && !wt.prunable {
			l.wt = &wt
			return
		}
	}
}

// checkWorktree is L5.
func (l *lander) checkWorktree() (int, bool) {
	b := l.opt.branch
	l.findWorktree()
	if l.wt == nil {
		// An interrupted run may have left the worktree detached at its candidate.
		if wt := l.detachedCandidate(); wt != nil {
			entries, err := l.r.status(wt.path, true)
			if err == nil && len(workEntries(wt.path, entries)) == 0 && busyIn(l.r.gitDir(wt.path)) == "" {
				if res := l.r.in(wt.path, false, "switch", "--no-guess", b); res.ok() {
					l.o.step("worktree", "switched %s back to %s after an interrupted landing", filepath.ToSlash(wt.path), b)
					l.findWorktree()
				}
			}
		}
	}
	if l.wt == nil {
		l.o.note("NO_WORKTREE", "no worktree has %s checked out; testing in a temporary worktree, where dependencies may be missing", b)
		return 0, false
	}
	if m := busyIn(l.r.gitDir(l.wt.path)); m != "" {
		return l.o.stop("WORKTREE_BUSY", b, "an operation is in progress in "+filepath.ToSlash(l.wt.path)+" ("+m+")", actResumeWriter,
			"the writer finishes or aborts its operation; ask the user if the writer is gone"), true
	}
	entries, err := l.r.status(l.wt.path, true)
	if err != nil {
		return l.o.stop("WORKTREE_BUSY", b, err.Error(), actAskUser, "the worktree cannot be read; ask the user"), true
	}
	if work := workEntries(l.wt.path, entries); len(work) > 0 {
		l.o.indented(work)
		return l.o.stop("WORKTREE_DIRTY", b, fmt.Sprintf("%d uncommitted or untracked change(s) in %s (listed above)", len(work), filepath.ToSlash(l.wt.path)), actResumeWriter,
			"the writer commits or removes the listed changes, then land again"), true
	}
	return 0, false
}

// detachedCandidate finds a linked worktree left detached at a commit a landing of this
// branch made: one with an Agent-Land trailer that contains the branch tip.
func (l *lander) detachedCandidate() *worktree {
	list, err := listWorktrees(l.ctx, l.r.main)
	if err != nil {
		return nil
	}
	for i := range list[1:] {
		wt := list[i+1]
		if wt.branch != "" || wt.prunable || wt.head == "" || samePath(wt.path, l.tempPath()) {
			continue
		}
		cs, err := l.r.commits("-1", wt.head, "--")
		if err != nil || len(cs) == 0 || len(cs[0].trailers) == 0 {
			continue
		}
		if l.r.isAncestor(l.tip, wt.head) {
			return &wt
		}
	}
	return nil
}

// workEntries renders status entries that hold work: untracked links (a dependency link)
// do not.
func workEntries(dir string, entries []statusEntry) []string {
	var work []string
	for _, e := range entries {
		if e.kind == '!' {
			continue
		}
		if e.kind == '?' && linkAt(filepath.Join(dir, filepath.FromSlash(strings.TrimSuffix(e.path, "/")))) {
			continue
		}
		work = append(work, e.xy+" "+e.path)
	}
	return work
}

func linkAt(p string) bool {
	info, err := os.Lstat(p)
	if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return false
	}
	_, err = os.Readlink(p)
	return err == nil
}

func (l *lander) tempPath() string { return filepath.Join(l.r.common, "agent-land", "wt") }

func (l *lander) removeTemp() {
	if l.temp == "" {
		return
	}
	l.r.write("worktree", "remove", "--force", l.temp)
	l.temp = ""
}

// testDir returns the worktree to test in, checked out detached at c.
func (l *lander) testDir(c string) (string, error) {
	if l.wt != nil {
		res := l.r.in(l.wt.path, false, "switch", "--detach", c)
		if !res.ok() {
			return "", errors.New("git switch --detach in " + filepath.ToSlash(l.wt.path) + " failed (" + res.detail() + ")")
		}
		return l.wt.path, nil
	}
	if l.temp == "" {
		p := l.tempPath()
		// A run that crashed may have left one; it is this tool's own.
		l.r.write("worktree", "remove", "--force", p)
		l.r.write("worktree", "prune")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		res := l.r.write("worktree", "add", "--detach", p, c)
		if !res.ok() {
			return "", errors.New("git worktree add failed (" + res.detail() + ")")
		}
		l.temp = p
		return p, nil
	}
	res := l.r.in(l.temp, false, "switch", "--detach", "--discard-changes", c)
	if !res.ok() {
		return "", errors.New("git switch in the temporary worktree failed (" + res.detail() + ")")
	}
	return l.temp, nil
}

// restore puts the agent worktree back on its branch. The branch never moved and the
// worktree was clean before the test, so this loses nothing.
func (l *lander) restore() {
	if l.wt == nil {
		return
	}
	if res := l.r.in(l.wt.path, false, "switch", "--no-guess", l.opt.branch); !res.ok() {
		l.o.note("WORKTREE_LEFT_DETACHED", "%s stays detached: git switch %s failed (%s)", filepath.ToSlash(l.wt.path), l.opt.branch, res.detail())
	}
}

// test is L7 for candidate c. rebuild marks the after-push rebuild, whose failures hold.
func (l *lander) test(c string, rebuild bool) (int, bool) {
	b := l.opt.branch
	fail := func(code, detail, next string) (int, bool) {
		if rebuild {
			return l.o.held("REBUILD_HARNESS_FAILED", b, l.r.revParse(l.mbRef), detail, actAskUser,
				"the landing is on local "+l.cfg.branch+", unpushed; do not re-dispatch. "+next+" Rerunning land after the user acts resumes it"), true
		}
		return l.o.stop(code, b, detail, actRedispatch, next), true
	}
	dir, err := l.testDir(c)
	if err != nil {
		l.restore()
		return fail("HARNESS_FAILED", err.Error(), "send the task to a fresh writer from current "+l.cfg.branch+".")
	}
	if l.r.read("cat-file", "-e", c+":.gitmodules").ok() {
		res := l.r.in(dir, false, "submodule", "update", "--init", "--recursive")
		if !res.ok() {
			l.restore()
			return fail("SUBMODULE_FAILED", "git submodule update --init --recursive failed ("+res.detail()+")",
				"send the task to a fresh writer from current "+l.cfg.branch+" with this output.")
		}
	}
	l.o.step("test", "%s in %s", l.cfg.harness, filepath.ToSlash(dir))
	hr, err := harnessIn(l.ctx, l.r, l.cfg, dir, logLabel(b), true)
	spendTestDB(l.r, dir)
	if err != nil {
		l.restore()
		var db *errTestDB
		if errors.As(err, &db) {
			next := "the test database is the user's environment: ask them to fix it (server running, tool installed, landing.test_db), then rerun land"
			if rebuild {
				return l.o.held("TESTDB_FAILED", b, l.r.revParse(l.mbRef), db.detail, actAskUser, next), true
			}
			return l.o.stop("TESTDB_FAILED", b, db.detail, actAskUser, next), true
		}
		return fail("HARNESS_FAILED", "the harness could not run: "+err.Error(), "send the task to a fresh writer from current "+l.cfg.branch+".")
	}
	if dirtied, err := l.r.status(dir, false); err == nil && len(dirtied) > 0 {
		var paths []string
		for _, e := range dirtied {
			paths = append(paths, e.path)
		}
		l.o.note("HARNESS_DIRTIED_TREE", "the harness changed tracked files: %s", strings.Join(paths, " "))
		l.o.next(actDecide, "record a landmine and queue the fix: builds must write only ignored paths")
	}
	if !hr.passed {
		l.restore()
		l.o.indented(hr.tail)
		log := filepath.ToSlash(hr.log)
		if hr.timedOut {
			return fail("HARNESS_TIMEOUT", fmt.Sprintf("the harness ran past %s and was killed; log %s", l.cfg.harnessTimeout, log),
				"send the task to a fresh writer from current "+l.cfg.branch+" with the log path "+log+".")
		}
		if !rebuild {
			if baseLog, failed := l.baselineFails(c, dir); failed {
				where := filepath.ToSlash(dir)
				return l.o.stop("HARNESS_FAILED_ON_MAIN", b, fmt.Sprintf("the harness fails on %s itself as well, run in %s (log %s; the merge's log %s)", l.cfg.branch, where, baseLog, log), actAskUser,
					"a fresh writer would fail the same way: ask the user to fix the environment where the harness ran, "+where+" (the dependencies the log names must be installed there; a missing tool or login), or "+l.cfg.branch+" itself, then rerun land"), true
			}
		}
		return fail("HARNESS_FAILED", fmt.Sprintf("the harness exited %d on the merge; log %s", hr.exit, log),
			"send the task to a fresh writer from current "+l.cfg.branch+" with the log path "+log+".")
	}
	l.o.step("test", "passed; log %s", filepath.ToSlash(hr.log))
	l.restore()
	return 0, false
}

// moveMain is L8 for candidate c built on origin o. It returns moved when main now points at
// c; otherwise main moved (or a queue commit was made) and the caller rebuilds.
func (l *lander) moveMain(c, o string, pass int) (moved bool, code int, stopped bool) {
	b := l.opt.branch
	again := func(why string) (bool, int, bool) {
		if pass >= maxRebuilds {
			return false, l.o.stop("MAIN_MOVED", b, why+", and the landing was rebuilt "+fmt.Sprint(maxRebuilds)+" times", actRetry, "rerun land when main is quiet"), true
		}
		l.o.step("rebuild", "%s; building again", why)
		return false, 0, false
	}
	mb := l.r.revParse(l.mbRef)
	if !l.r.isAncestor(mb, c) {
		return again("local " + l.cfg.branch + " moved during the landing")
	}
	changed, err := l.r.changedPaths(mb, c)
	if err != nil {
		return false, l.o.stop("INTERNAL", b, err.Error(), actTellUser, "report this output"), true
	}
	dirty, err := l.r.status(l.r.main, true)
	if err != nil {
		return false, l.o.stop("INTERNAL", b, err.Error(), actTellUser, "report this output"), true
	}
	dirtySet := map[string]bool{}
	for _, e := range dirty {
		if e.kind == '!' {
			continue
		}
		dirtySet[e.path] = true
		if e.orig != "" {
			dirtySet[e.orig] = true
		}
	}
	var overlap []string
	queueOnly := true
	for _, p := range changed {
		if dirtySet[p] {
			overlap = append(overlap, p)
			if !isQueuePath(p) {
				queueOnly = false
			}
		}
	}
	if len(overlap) > 0 && queueOnly {
		// The orchestrator's live queue edit, or board files: commit them, then rebuild.
		if code, stopped := l.precheckQueue(o); stopped {
			return false, code, true
		}
		if state, detail := l.commitQueue(); state != queueCommitted {
			if state == queueStaged {
				detail = "a human staged it"
			}
			l.o.indented(overlap)
			return false, l.o.stop("MAIN_DIRTY_OVERLAP", b, "the landing changes queue files that are dirty in the main checkout, and they were not committed: "+detail, actAskUser,
				"ask the user to commit or set aside the listed files, then rerun"), true
		}
		return again("committed the work queue, which the landing also changes")
	}
	if len(overlap) > 0 {
		l.o.indented(overlap)
		return false, l.o.stop("MAIN_DIRTY_OVERLAP", b, fmt.Sprintf("%d file(s) the landing changes are modified, staged, or untracked in the main checkout (listed above)", len(overlap)), actAskUser,
			"ask the user to commit or set aside the listed files, then rerun"), true
	}
	if ignored := l.r.ignoredAt(l.r.main, changed); len(ignored) > 0 {
		l.o.indented(ignored)
		return false, l.o.stop("MAIN_DIRTY_OVERLAP", b, fmt.Sprintf("%d ignored file(s) in the main checkout sit where the landing writes (listed above); git would overwrite them", len(ignored)), actAskUser,
			"ask the user to move the listed files aside (they may be local config), then rerun"), true
	}
	res := l.r.write("merge", "--ff-only", "--no-edit", c)
	if !res.ok() {
		if l.r.revParse(l.mbRef) != mb {
			return again("local " + l.cfg.branch + " moved during the fast-forward")
		}
		return false, l.o.stop("MAIN_DIRTY_OVERLAP", b, "git refused the fast-forward ("+res.detail()+")", actAskUser,
			"something in the main checkout blocks the fast-forward; ask the user to look, then rerun"), true
	}
	l.o.step("main", "%s fast-forwarded to %s", l.cfg.branch, short(c))
	return true, 0, false
}

// precheckQueue builds, without moving any ref, the queue commit L8 is about to make, and
// checks the rebuild it forces would merge. A conflict stops before main changes.
func (l *lander) precheckQueue(o string) (int, bool) {
	b := l.opt.branch
	idx := filepath.Join(l.r.common, "agent-land", "index.precheck")
	os.MkdirAll(filepath.Dir(idx), 0o755)
	defer os.Remove(idx)
	env := []string{"GIT_INDEX_FILE=" + idx}
	run := func(args ...string) gitResult { return gitRun(l.ctx, l.r.main, false, nil, env, args...) }
	if res := run("read-tree", l.mbRef); !res.ok() {
		return l.o.stop("INTERNAL", b, "git read-tree failed ("+res.detail()+")", actTellUser, "report this output"), true
	}
	if res := run(append([]string{"add", "-A", "--"}, l.cfg.queuePaths()...)...); !res.ok() {
		return l.o.stop("INTERNAL", b, "git add into a scratch index failed ("+res.detail()+")", actTellUser, "report this output"), true
	}
	res := run("write-tree")
	if !res.ok() {
		return l.o.stop("INTERNAL", b, "git write-tree failed ("+res.detail()+")", actTellUser, "report this output"), true
	}
	q, err := l.r.commitTree(strings.TrimSpace(res.stdout), message("Update queue (check)", "", trailer(kindQueue)), l.r.revParse(l.mbRef))
	if err != nil {
		return l.o.stop("INTERNAL", b, err.Error(), actTellUser, "report this output"), true
	}
	if _, conflicts, code := l.build(o, q, false); code != "" {
		return l.buildStop(code, conflicts, o, q), true
	}
	return 0, false
}

// recordAndPush is L9 to L11 for a landing now on local main at landing.
func (l *lander) recordAndPush(landing, state string) (int, error) {
	if !l.opt.inPlace && l.tip != "" {
		// A branch worktrees new did not make (Claude isolation) gets its landed tip as its
		// fork record, so the sweep can still tell this landing from a reused name's.
		if _, known := readForks(l.r.common)[l.opt.branch]; !known {
			recordFork(l.r.common, l.opt.branch, l.tip)
		}
	}
	l.recordLearned()
	l.landCard(landing)
	if l.cfg.queue == worktrees.QueueBacklog && !l.opt.inPlace {
		l.dropInFlight(func(b string) bool { return b == l.opt.branch })
	}
	if qs, detail := l.commitQueue(); qs == queueFailed {
		l.o.note("QUEUE_COMMIT_FAILED", "the work queue stays uncommitted: %s", detail)
		l.o.next(actRetry, "the next land or sweep commits it")
	}
	if !l.cfg.pushing {
		if state == "" {
			state = "unpushed"
		}
		return l.finish(state, l.r.revParse(l.mbRef))
	}
	code, held, err := l.push()
	if err != nil || held {
		return code, err
	}
	if state == "" || l.pushed {
		state = "pushed"
	}
	return l.finish(state, l.r.revParse(l.mbRef))
}

// finish is L11 and the result line for a landing.
func (l *lander) finish(state, sha string) (int, error) {
	cleanup := l.cleanup(false)
	l.o.line(fmt.Sprintf("LANDED %s %s %s cleanup=%s", l.opt.branch, short(sha), state, cleanup))
	return 0, nil
}

// finishEmpty ends a landing of a branch with no commits of its own. It pushes nothing: main
// holds nothing of this branch's to publish, and the sweep pushes the tools' own commits.
func (l *lander) finishEmpty() (int, error) {
	l.findWorktree()
	cleanup := l.cleanup(true)
	l.o.next(actDecide, "the writer produced nothing: check its report, then re-dispatch the task or drop it")
	l.o.line(fmt.Sprintf("EMPTY %s: no commits of its own cleanup=%s", l.opt.branch, cleanup))
	return 0, nil
}

// cleanupOnly is `--cleanup-only` and `--discard`: L0, L1, L3, and L11.
func (l *lander) cleanupOnly() (int, error) {
	b := l.opt.branch
	l.tip = l.r.revParse(l.brRef)
	l.findWorktree()
	at := ""
	if l.tip != "" {
		if !l.opt.discard && l.producedNothing() {
			return l.finishEmpty()
		}
		at = l.landedAt()
	} else if sha, _ := l.r.findLanding(l.mbRef, b); sha != "" {
		at = sha
	}
	if at == "" && !l.opt.discard {
		if l.tip == "" && l.wt == nil {
			return l.o.stop("BRANCH_MISSING", b, "no branch "+b+" and no landing of it on "+l.cfg.branch, actDecide,
				"check the writer's report for the branch name; nothing is left to clean up"), nil
		}
		return l.o.stop("NOT_LANDED", b, b+" is not on "+l.cfg.branch, actDecide,
			"land it first, or pass --discard if the brief names it superseded"), nil
	}
	if at == "" {
		cleanup := l.cleanup(false)
		l.o.line(fmt.Sprintf("DISCARDED %s cleanup=%s", b, cleanup))
		return 0, nil
	}
	return l.finish("already", l.r.revParse(l.mbRef))
}

func dedupe(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if os.PathSeparator == '\\' {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// baselineFails runs the harness once on the candidate's first parent (what main becomes
// without this branch: origin's tip, or local main) in the same test worktree. A failure there
// too means the environment or main is broken, not the writer's change. It returns the log.
// A pass is cached by that tree, the harness command, and the directory it ran in, so a run
// of writer failures on one healthy main runs main's harness once per worktree: another
// worktree may lack the dependencies this one has. A failure is not: the user fixes the environment
// and reruns, and that rerun must check main again.
func (l *lander) baselineFails(c, mergeDir string) (string, bool) {
	base := l.r.revParse(c + "^1")
	tree := l.r.line("rev-parse", "--verify", "--quiet", c+"^1^{tree}")
	if base == "" || tree == "" {
		return "", false
	}
	if log, ok := readBaseline(l.r.common, tree, baselineDir(mergeDir), l.cfg.harness); ok {
		l.o.step("test", "the merge failed; %s at %s alone: cached passed result (log %s)", l.cfg.branch, short(base), log)
		return "", false
	}
	l.o.step("test", "the merge failed; checking %s at %s alone", l.cfg.branch, short(base))
	dir, err := l.testDir(base)
	if err != nil {
		l.restore()
		return "", false
	}
	hr, err := harnessIn(l.ctx, l.r, l.cfg, dir, logLabel(l.cfg.branch)+"-baseline", true)
	spendTestDB(l.r, dir)
	l.restore()
	if err != nil || hr.timedOut {
		return "", false
	}
	log := filepath.ToSlash(hr.log)
	if hr.passed {
		writeBaseline(l.r.common, tree, baselineDir(dir), l.cfg.harness, log)
		return "", false
	}
	return log, true
}

// baselineFile caches main's passing harness runs:
// "<tree>\tpass\t<log>\t<dir>\t<identity>\t<command>" per line, one line per directory and
// harness command (the newest main's). A line in an older form never matches and is dropped
// on the next write, as is one whose worktree is gone or was recreated.
const baselineFile = "baseline.txt"

// baselineDir is the cache's key for the directory a harness ran in: absolute and clean.
func baselineDir(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return filepath.ToSlash(filepath.Clean(dir))
}

// worktreeIdentity tells one worktree at dir from another made later at the same path: its
// admin folder and the time git wrote that folder's commondir, which only worktree add
// writes. The main checkout is "main". It returns "" when dir is neither.
func worktreeIdentity(dir string) string {
	gitPath := filepath.Join(filepath.FromSlash(dir), ".git")
	info, err := os.Lstat(gitPath)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return "main"
	}
	data, err := os.ReadFile(gitPath)
	if err != nil {
		return ""
	}
	admin, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return ""
	}
	admin = strings.TrimSpace(admin)
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(filepath.FromSlash(dir), admin)
	}
	stamp, err := os.Stat(filepath.Join(admin, "commondir"))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%s@%d", filepath.ToSlash(filepath.Clean(admin)), stamp.ModTime().UnixNano())
}

// baselineLines is the cache's current lines, those whose worktree still exists as the one
// that ran, with keep deciding the rest.
func baselineLines(common string, keep func(f []string) bool) []string {
	data, _ := os.ReadFile(filepath.Join(common, "agent-land", baselineFile))
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		f := strings.SplitN(line, "\t", 6)
		if len(f) == 6 && f[4] != "" && worktreeIdentity(f[3]) == f[4] && keep(f) {
			lines = append(lines, line)
		}
	}
	return lines
}

func readBaseline(common, tree, dir, command string) (log string, ok bool) {
	id := worktreeIdentity(dir)
	if id == "" {
		return "", false
	}
	for _, line := range baselineLines(common, func([]string) bool { return true }) {
		f := strings.SplitN(line, "\t", 6)
		if f[0] == tree && f[1] == "pass" && samePath(f[3], dir) && f[4] == id && f[5] == command {
			return f[2], true
		}
	}
	return "", false
}

func writeBaseline(common, tree, dir, command, log string) {
	id := worktreeIdentity(dir)
	if id == "" || strings.ContainsAny(command+log+dir+id, "\t\r\n") {
		return // not representable on one line, or no worktree to key on; the next failure reruns main
	}
	lines := baselineLines(common, func(f []string) bool { return !(samePath(f[3], dir) && f[5] == command) })
	lines = append(lines, strings.Join([]string{tree, "pass", log, dir, id, command}, "\t"))
	saveBaseline(common, lines)
}

// pruneBaseline drops the cache's lines for worktrees that are gone or were recreated: land
// and the sweep call it after removing worktrees, so a fresh worktree at a reused path never
// inherits a pass it did not run.
func pruneBaseline(common string) {
	data, err := os.ReadFile(filepath.Join(common, "agent-land", baselineFile))
	if err != nil {
		return
	}
	lines := baselineLines(common, func([]string) bool { return true })
	if strings.Join(lines, "\n")+"\n" != strings.ReplaceAll(string(data), "\r\n", "\n") {
		saveBaseline(common, lines)
	}
}

func saveBaseline(common string, lines []string) {
	agentDir := filepath.Join(common, "agent-land")
	os.MkdirAll(agentDir, 0o755)
	text := ""
	if len(lines) > 0 {
		text = strings.Join(lines, "\n") + "\n"
	}
	os.WriteFile(filepath.Join(agentDir, baselineFile), []byte(text), 0o644)
}
