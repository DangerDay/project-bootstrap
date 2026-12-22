package landing

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

// maxFixes is how many fixes may fail after the first failing check before the task goes to
// the user.
const maxFixes = 3

const (
	checkPassed = "pass"
	checkFailed = "fail"
	checkTests  = "tests" // the test writer's run, expected to fail
)

// checkState is what `check` remembers about one agent branch. It lives in the common git
// dir, keyed by branch: it holds whichever worktree the branch is in, or none, survives a new
// agent taking over, and goes when the branch does.
type checkState struct {
	Branch   string            `json:"branch"`
	Failures int               `json:"failures"` // failing checks since the last pass
	Tree     string            `json:"tree"`     // the content the last check left
	Result   string            `json:"result"`
	Log      string            `json:"log"`
	Tests    map[string]string `json:"tests,omitempty"` // locked test files and their blobs
	Relocked bool              `json:"relocked,omitempty"`
	Told     bool              `json:"told,omitempty"` // the hook told the writer to stop
}

func (s *checkState) limit() bool { return s.Failures > maxFixes }

func checkRoot(common string) string { return filepath.Join(common, "agent-land", "check") }

// checkKey names a branch's files: readable, and unique whatever the filesystem's case rules.
func checkKey(branch string) string {
	sum := sha256.Sum256([]byte(branch))
	return logLabel(branch) + "-" + hex.EncodeToString(sum[:4])
}

func checkPath(common, branch string) string {
	return filepath.Join(checkRoot(common), checkKey(branch)+".json")
}

func readCheck(common, branch string) checkState {
	var s checkState
	if data, err := os.ReadFile(checkPath(common, branch)); err == nil {
		if json.Unmarshal(data, &s) != nil {
			s = checkState{}
		}
	}
	s.Branch = branch
	return s
}

func (s checkState) save(common string) error {
	if err := os.MkdirAll(checkRoot(common), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeWhole(checkPath(common, s.Branch), data)
}

// pruneChecks forgets the state of branches that are gone.
func pruneChecks(r *repo) {
	// One listing that must succeed: a git that failed or was interrupted is not a missing branch.
	res := r.read("for-each-ref", "--format=%(refname)", "refs/heads/")
	if !res.ok() {
		return
	}
	alive := map[string]bool{}
	for _, ref := range strings.Fields(res.stdout) {
		alive[ref] = true
	}
	for _, s := range savedChecks(r.common) {
		if !alive["refs/heads/"+s.Branch] {
			os.Remove(checkPath(r.common, s.Branch))
		}
	}
}

func savedChecks(common string) []checkState {
	files, _ := filepath.Glob(filepath.Join(checkRoot(common), "*.json"))
	var all []checkState
	for _, f := range files {
		var s checkState
		if data, err := os.ReadFile(f); err == nil && json.Unmarshal(data, &s) == nil && s.Branch != "" {
			all = append(all, s)
		}
	}
	return all
}

// checkState is the branch's state. A branch no check has seen, made on top of another agent
// branch's unlanded work, goes on from that branch's: a new name is not a new task.
func (r *repo) checkState(branch, main string) checkState {
	if _, err := os.Stat(checkPath(r.common, branch)); err == nil {
		return readCheck(r.common, branch)
	}
	tip := "refs/heads/" + branch
	from := checkState{}
	for _, s := range savedChecks(r.common) {
		other := "refs/heads/" + s.Branch
		if r.revParse(other) == "" || !r.isAncestor(other, tip) || r.isAncestor(other, "refs/heads/"+main) {
			continue
		}
		if s.Failures > from.Failures || len(from.Tests) == 0 {
			tests := from.Tests
			from = s
			if len(from.Tests) == 0 {
				from.Tests = tests
			}
		}
	}
	from.Branch = branch
	return from
}

// errBusy: another command is using the branch's worktree or its test database.
type errBusy struct {
	holder  lockInfo
	running bool // a --run command, which may be a server left up, not a check or landing
}

func (e *errBusy) Error() string {
	return fmt.Sprintf("%s (pid %d on %s, started %s) is using this worktree", e.holder.Command, e.holder.PID, e.holder.Host, e.holder.Start)
}

const busyNext = "wait for it to end, or stop it if you started it, then rerun"

// holdBranch is the one-at-a-time lock on a branch's check state and test database. With
// alone it also refuses while a --run command is using that database.
func holdBranch(common, branch, command string, maxAge time.Duration, alone bool) (*heldLock, error) {
	if err := os.MkdirAll(checkRoot(common), 0o755); err != nil {
		return nil, err
	}
	base, now := filepath.Join(checkRoot(common), checkKey(branch)), time.Now()
	lock, _, err := takeLockAt(base+".lock", command, maxAge, now)
	var locked *errLocked
	if errors.As(err, &locked) {
		return nil, &errBusy{holder: locked.holder}
	}
	if err != nil || !alone {
		return lock, err
	}
	host, _ := os.Hostname()
	runs, _ := filepath.Glob(base + ".run-*")
	for _, f := range runs {
		var holder lockInfo
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if json.Unmarshal(data, &holder) != nil || lockStale(holder, host, maxAge, now) {
			os.Remove(f)
			continue
		}
		lock.release()
		return nil, &errBusy{holder, true}
	}
	return lock, nil
}

// markRun records that a --run command is using the branch's database. Call it under the lock.
func markRun(common, branch, command string, maxAge time.Duration) (*heldLock, error) {
	now := time.Now()
	p := filepath.Join(checkRoot(common), fmt.Sprintf("%s.run-%d-%d", checkKey(branch), os.Getpid(), now.UnixNano()))
	mark, _, err := takeLockAt(p, command, maxAge, now)
	return mark, err
}

// checker is one `check` run in the worktree at dir.
type checker struct {
	ctx    context.Context
	p      Project
	o      *out
	r      *repo
	cfg    config
	dir    string
	branch string
	gitDir string
	judged bool // the last check reached a verdict, rather than failing to run
}

// hold takes the branch's lock for a check.
func (c *checker) hold(alone bool) (*heldLock, error) {
	return holdBranch(c.r.common, c.branch, "check", c.cfg.harnessTimeout+lockGrace, alone && c.cfg.testDB != nil)
}

// runCheck is `check [<branch>]`: the harness in a writer's worktree, with that worktree's
// own test database, counting failed fixes. --tests PATH... is the test writer's form, which
// locks the test files; --run CMD runs one command with the same database and counts nothing;
// --reset clears the count once the user has decided; --hook is the SubagentStop hook.
func runCheck(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	var target, command string
	var tests []string
	hook, reset, testing, fresh := false, false, false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--hook":
			hook = true
		case a == "--reset":
			reset, testing = true, false
		case a == "--fresh":
			fresh = true
		case a == "--tests":
			testing = true
		case a == "--run":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return usage(o, "--run needs a command")
			}
			i++
			command, testing = args[i], false
		case strings.HasPrefix(a, "-"):
			return usage(o, "unknown option "+a)
		case testing:
			tests = append(tests, a)
		case target != "":
			return usage(o, "one worktree per run")
		default:
			target = a
		}
	}
	forms := 0
	for _, on := range []bool{hook, reset, testing || len(tests) > 0, command != ""} {
		if on {
			forms++
		}
	}
	if forms > 1 {
		return usage(o, "--tests, --run, --reset, and --hook are separate runs")
	}
	if fresh && command == "" {
		return usage(o, "--fresh goes with --run; every other check starts on a fresh test database already")
	}
	if testing && len(tests) == 0 {
		return usage(o, "--tests needs the test files or folders")
	}
	if hook {
		runCheckHook(ctx, p, stdout)
		return 0 // a hook that cannot check never keeps an agent running
	}
	subject := orText(target, "check")
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return o.stop("CONFIG_INVALID", subject, err.Error(), actRepair, "run it from the project, or fix --root")
	}
	cfg, cerr := loadConfig(p, r.main, true)
	if cerr != nil {
		return o.stop(cerr.code, subject, cerr.detail, actRepair, "fix the manifest or the Operating model's answers with a project-bootstrap targeted repair")
	}
	wt := r.findCheckWorktree(target, p.From)
	if wt == nil && reset && isAgentBranch(target) && r.revParse("refs/heads/"+target) != "" {
		wt = &worktree{path: r.main, branch: target} // the count outlives the worktree, so the reset does
	}
	if wt == nil {
		return o.stop("NOT_A_WORKTREE", subject, "no agent worktree matches", actDecide,
			"run it from the writer's worktree or name its branch; a writer in the main checkout runs the harness itself")
	}
	c := &checker{ctx: ctx, p: p, o: o, r: r, cfg: cfg, dir: wt.path, branch: wt.branch, gitDir: r.gitDir(wt.path)}
	if c.gitDir == "" {
		return o.stop("INTERNAL", subject, "the worktree's git folder cannot be read", actTellUser, "report this output")
	}
	if command != "" {
		return c.runOne(command, fresh)
	}
	lock, err := c.hold(!reset)
	if err != nil {
		return c.couldNotRun(err)
	}
	defer lock.release()
	switch {
	case reset:
		s := readCheck(r.common, c.branch)
		s.Failures, s.Tree, s.Result, s.Told = 0, "", "", false
		if err := s.save(r.common); err != nil {
			return o.stop("INTERNAL", c.branch, err.Error(), actTellUser, "report this output")
		}
		o.line("CHECK " + c.branch + ": RESET")
		return 0
	case len(tests) > 0:
		return c.lockTests(tests)
	}
	return c.check()
}

func orText(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

// findCheckWorktree is the agent worktree target names by branch or path, else the one that
// holds from (the launcher's project) or the working directory. Never the main checkout.
func (r *repo) findCheckWorktree(target, from string) *worktree {
	list, err := listWorktrees(r.ctx, r.main)
	if err != nil || len(list) == 0 {
		return nil
	}
	linked := list[1:]
	if target != "" {
		abs, _ := filepath.Abs(target)
		for i, wt := range linked {
			if !wt.prunable && isAgentBranch(wt.branch) && (wt.branch == target || samePath(realPath(wt.path), realPath(abs))) {
				return &linked[i]
			}
		}
		return nil
	}
	cwd, _ := os.Getwd()
	for _, start := range []string{from, cwd} {
		if start == "" {
			continue
		}
		// The nearest checkout above start: an agent worktree lies inside the main one.
		for d := realPath(start); ; d = filepath.Dir(d) {
			for i, wt := range linked {
				if !wt.prunable && isAgentBranch(wt.branch) && samePath(realPath(wt.path), d) {
					return &linked[i]
				}
			}
			if samePath(d, realPath(r.main)) || filepath.Dir(d) == d {
				break
			}
		}
	}
	return nil
}

func realPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}

// tree is the id of everything in the worktree git does not ignore, committed or not. It is
// built in a scratch index, so the writer's own staging is untouched.
func (c *checker) tree() (string, error) {
	tmp, err := os.MkdirTemp("", "agent-check-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	index := filepath.Join(tmp, "index")
	if data, err := os.ReadFile(filepath.Join(c.gitDir, "index")); err == nil {
		if err := os.WriteFile(index, data, 0o600); err != nil {
			return "", err
		}
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	if res := gitRun(c.ctx, c.dir, false, nil, env, "add", "-A"); !res.ok() {
		return "", errors.New("git add in a scratch index failed (" + res.detail() + ")")
	}
	res := gitRun(c.ctx, c.dir, false, nil, env, "write-tree")
	if !res.ok() {
		return "", errors.New("git write-tree failed (" + res.detail() + ")")
	}
	return strings.TrimSpace(res.stdout), nil
}

// blobs maps each path under specs in tree-ish to its blob.
func (r *repo) blobs(treeish string, specs ...string) (map[string]string, error) {
	res := r.read(append([]string{"ls-tree", "-r", "-z", "--full-tree", treeish, "--"}, specs...)...)
	if !res.ok() {
		return nil, errors.New("git ls-tree failed: " + res.detail())
	}
	found := map[string]string{}
	for _, line := range zList(res.stdout) {
		meta, p, ok := strings.Cut(line, "\t")
		f := strings.Fields(meta)
		if ok && len(f) == 3 && f[1] == "blob" {
			found[p] = f[2]
		}
	}
	return found, nil
}

// changedTests lists the locked test files that differ in treeish.
func (r *repo) changedTests(s checkState, treeish string) ([]string, error) {
	if len(s.Tests) == 0 {
		return nil, nil
	}
	now, err := r.blobs(treeish)
	if err != nil {
		return nil, err
	}
	var changed []string
	for p, blob := range s.Tests {
		if now[p] != blob {
			changed = append(changed, p)
		}
	}
	sort.Strings(changed)
	return changed, nil
}

const testsChangedNext = "the writer restores the locked test files; if a test is wrong, the report says why, and the test writer corrects it and runs check --tests again"

func (c *checker) internal(err error) int {
	return c.o.stop("INTERNAL", c.branch, err.Error(), actTellUser, "report this output")
}

func (c *checker) limitStop(s checkState) int {
	return c.o.stop("FIX_LIMIT", c.branch, fmt.Sprintf("the check still fails after %d fixes; log %s", maxFixes, s.Log), actAskUser,
		"stop fixing: tell the user what fails and what was tried; after their decision run "+c.p.Launcher+" check "+c.branch+" --reset")
}

// check runs the harness and counts the result. The caller holds the branch's lock.
func (c *checker) check() int {
	s := c.r.checkState(c.branch, c.cfg.branch)
	if s.limit() {
		c.judged = true
		return c.limitStop(s)
	}
	before, err := c.tree()
	if err != nil {
		return c.internal(err)
	}
	changed, err := c.r.changedTests(s, before)
	if err != nil {
		return c.internal(err)
	}
	if len(changed) > 0 {
		if code, stopped := c.failed(&s, before, before, s.Log); stopped {
			return code
		}
		c.o.indented(changed)
		return c.o.stop("TESTS_CHANGED", c.branch, fmt.Sprintf("%d locked test file(s) differ (listed above)%s", len(changed), triesLeft(s)), actResumeWriter, testsChangedNext)
	}
	hr, code, stopped := c.harness("check")
	if stopped {
		return code
	}
	after, err := c.tree()
	if err != nil {
		return c.internal(err)
	}
	log := filepath.ToSlash(hr.log)
	if hr.passed {
		s.Failures, s.Tree, s.Result, s.Log, s.Told = 0, after, checkPassed, log, false
		c.judged = true
		if err := s.save(c.r.common); err != nil {
			return c.internal(err)
		}
		c.o.line("CHECK " + c.branch + ": PASS; log " + log)
		return 0
	}
	c.o.indented(hr.tail)
	if code, stopped := c.failed(&s, before, after, log); stopped {
		return code
	}
	why := fmt.Sprintf("the harness exited %d", hr.exit)
	if hr.timedOut {
		why = "the harness ran past " + c.cfg.harnessTimeout.String()
	}
	return c.o.stop("CHECK_FAILED", c.branch, why+triesLeft(s)+"; log "+log, actResumeWriter, "fix the cause, not the test, commit, then rerun it with "+c.p.Launcher+" check "+c.branch+" (never the harness by hand, which misses the test database)")
}

// failed records one failing check. The same content failing again is not another fix.
func (c *checker) failed(s *checkState, before, after, log string) (int, bool) {
	if s.Result != checkFailed || s.Tree != before {
		s.Failures++
	}
	s.Tree, s.Result, s.Log = after, checkFailed, log
	c.judged = true
	if err := s.save(c.r.common); err != nil {
		return c.internal(err), true
	}
	if s.limit() {
		return c.limitStop(*s), true
	}
	return 0, false
}

func triesLeft(s checkState) string {
	return fmt.Sprintf("; %d of %d fixes left", maxFixes+1-s.Failures, maxFixes)
}

func (c *checker) harness(what string) (hr harnessResult, code int, stopped bool) {
	c.o.step("test", "%s in %s", c.cfg.harness, filepath.ToSlash(c.dir))
	hr, err := harnessIn(c.ctx, c.r, c.cfg, c.dir, what+"-"+logLabel(c.branch), true)
	if err != nil {
		return hr, c.couldNotRun(err), true
	}
	return hr, 0, false
}

func (c *checker) couldNotRun(err error) int {
	var db *errTestDB
	var busy *errBusy
	if errors.As(err, &busy) {
		return c.o.stop("WORKTREE_BUSY", c.branch, busy.Error(), actRetry, busyNext)
	}
	if errors.As(err, &db) {
		return c.o.stop("TESTDB_FAILED", c.branch, db.detail, actAskUser, "the test database is the user's environment: ask them to fix it (server running, tool installed, landing.test_db), then rerun")
	}
	return c.o.stop("INTERNAL", c.branch, "the command could not run: "+err.Error(), actTellUser, "report this output")
}

// runOne is --run: one command with the worktree's test database, counting nothing. Several
// may run at once; a check or a landing, which starts the database over, waits for them.
func (c *checker) runOne(command string, fresh bool) int {
	mark, env, err := c.startRun(command, fresh)
	if err != nil {
		return c.couldNotRun(err)
	}
	defer mark.release()
	hr, err := runHarnessEnv(c.ctx, c.dir, c.cfg.shell, command, c.cfg.harnessTimeout, filepath.Join(c.r.common, "agent-land", "logs"), "run-"+logLabel(c.branch), env)
	if err != nil {
		return c.couldNotRun(err)
	}
	c.o.indented(hr.tail)
	how := fmt.Sprintf("exit %d", hr.exit)
	if hr.timedOut {
		how = "killed after " + c.cfg.harnessTimeout.String()
	}
	c.o.line("RAN " + c.branch + ": " + how + "; log " + filepath.ToSlash(hr.log))
	if hr.passed {
		return 0
	}
	return 1
}

func (c *checker) startRun(command string, fresh bool) (*heldLock, []string, error) {
	lock, err := c.hold(fresh)
	if err != nil {
		return nil, nil, err
	}
	defer lock.release()
	env, err := ensureTestDB(c.ctx, c.r, c.cfg, c.dir, fresh)
	if err != nil {
		return nil, nil, err
	}
	mark, err := markRun(c.r.common, c.branch, "check --run "+command, c.cfg.harnessTimeout+lockGrace)
	return mark, env, err
}

// lockTests is --tests: records the committed test files under specs, which check and land
// then hold the implementer to, and runs the harness to show they fail without the change.
func (c *checker) lockTests(specs []string) int {
	s := c.r.checkState(c.branch, c.cfg.branch)
	first := len(s.Tests) == 0
	var rels []string
	for _, spec := range specs {
		abs := spec
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(c.dir, filepath.FromSlash(spec))
		}
		rel, err := filepath.Rel(realPath(c.dir), realPath(abs))
		rel = filepath.ToSlash(rel)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			return usage(c.o, "--tests "+spec+" is not a file or folder inside the worktree")
		}
		rels = append(rels, path.Clean(rel))
	}
	entries, err := c.r.status(c.dir, true, rels...)
	if err != nil {
		return c.internal(err)
	}
	if work := workEntries(c.dir, entries); len(work) > 0 {
		c.o.indented(work)
		return c.o.stop("TESTS_NOT_COMMITTED", c.branch, "test files have uncommitted changes (listed above)", actResumeWriter, "the test writer commits its tests on the branch, then runs this again")
	}
	head := c.r.revParse("refs/heads/" + c.branch)
	locked := map[string]string{}
	for p, blob := range s.Tests {
		if !underAny(p, rels) {
			locked[p] = blob
		}
	}
	found := 0
	for _, rel := range rels {
		now, err := c.r.blobs(head, rel)
		if err != nil {
			return c.internal(err)
		}
		if len(now) == 0 {
			gone := false
			for p := range s.Tests {
				gone = gone || underAny(p, []string{rel})
			}
			if !gone {
				return usage(c.o, "--tests "+rel+" holds no committed file")
			}
		}
		for p, blob := range now {
			locked[p] = blob
			found++
		}
	}
	hr, code, stopped := c.harness("tests")
	if stopped {
		return code
	}
	tree, err := c.tree()
	if err != nil {
		return c.internal(err)
	}
	for p, blob := range s.Tests {
		s.Relocked = s.Relocked || locked[p] != blob
	}
	s.Tests = locked
	s.Tree, s.Result, s.Log = tree, checkTests, filepath.ToSlash(hr.log)
	if err := s.save(c.r.common); err != nil {
		return c.internal(err)
	}
	if hr.passed && first {
		c.o.note("TESTS_ALREADY_PASS", "the harness passes with the new tests and no change, so they do not show what is missing")
		c.o.next(actDecide, "have the test writer make them fail for the missing behavior, unless they only pin what works today")
	} else if !hr.passed {
		c.o.indented(hr.tail)
		c.o.step("test", "fails without the change, as new tests should; confirm it fails for the right reason (log %s)", s.Log)
	}
	c.o.line(fmt.Sprintf("TESTS %s: LOCKED %d file(s)", c.branch, found))
	return 0
}

// holdWorktree keeps checks and --run commands off the branch while `land` tests, discards, or
// cleans up. release ends it.
func (l *lander) holdWorktree() (release func(), code int, stopped bool) {
	b := l.opt.branch
	if l.opt.dryRun {
		return func() {}, 0, false
	}
	lock, err := holdBranch(l.r.common, b, "land", l.cfg.harnessTimeout+lockGrace, l.cfg.testDB != nil)
	var busy *errBusy
	if errors.As(err, &busy) {
		return func() {}, l.o.stop("WORKTREE_BUSY", b, busy.Error(), actRetry, busyNext), true
	}
	if err != nil {
		return func() {}, l.o.stop("INTERNAL", b, err.Error(), actTellUser, "report this output"), true
	}
	return lock.release, 0, false
}

// checkGate is what `land` asks of a writer's branch: the fix limit is the user's to lift, and
// locked tests are as the test writer left them.
func (l *lander) checkGate() (int, bool) {
	b := l.opt.branch
	s := l.r.checkState(b, l.cfg.branch)
	if s.limit() {
		c := &checker{p: l.p, o: l.o, branch: b}
		return c.limitStop(s), true
	}
	changed, err := l.r.changedTests(s, l.tip)
	if err != nil {
		return l.o.stop("INTERNAL", b, err.Error(), actTellUser, "report this output"), true
	}
	if len(changed) > 0 {
		l.o.indented(changed)
		return l.o.stop("TESTS_CHANGED", b, fmt.Sprintf("%d locked test file(s) differ on the branch (listed above)", len(changed)), actResumeWriter, testsChangedNext), true
	}
	if len(s.Tests) > 0 {
		var names []string
		for p := range s.Tests {
			names = append(names, p)
		}
		sort.Strings(names)
		l.o.step("tests", "%d locked file(s), unchanged: %s", len(names), strings.Join(names, " "))
	}
	if s.Relocked {
		l.o.note("TESTS_RELOCKED", "the locked tests were changed and locked again after the first time")
		l.o.next(actDecide, "confirm the test writer did that, not the implementer")
	}
	return 0, false
}

// The SubagentStop hook. It finds the agent worktrees the stopping agent wrote in, from its
// transcript, and checks the ones whose content no check has seen. A failure goes back to the
// agent as a block; past the fix limit it is told once to stop and report.

// verdictLine opens the final line of an agent the hook leaves alone: a persona, and a writer
// that cannot go on. VERIFY: is not one, since every board agent's report ends with it; a
// verifier writes nothing, so its transcript already leaves it out.
var verdictLine = regexp.MustCompile(`(?m)^[\s>*_\x60-]*(PERSONA|BLOCKED|FIX_LIMIT)\b[*_\x60]*:`)

func runCheckHook(ctx context.Context, p Project, stdout io.Writer) {
	in := p.Stdin
	if in == nil {
		in = os.Stdin
	}
	warn := func(format string, a ...any) { fmt.Fprintf(os.Stderr, "check --hook: "+format+"\n", a...) }
	defer func() {
		// A crash exits 2, which a client reads as "keep the agent running".
		if e := recover(); e != nil {
			warn("internal error: %v", e)
		}
	}()
	var event struct {
		CWD        string `json:"cwd"`
		Transcript string `json:"agent_transcript_path"`
		Last       string `json:"last_assistant_message"`
	}
	if err := json.NewDecoder(in).Decode(&event); err != nil {
		warn("the event is not JSON: %v", err)
		return
	}
	if verdictLine.MatchString(event.Last) {
		return
	}
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		warn("%v", err)
		return
	}
	cfg, cerr := loadConfig(p, r.main, true)
	if cerr != nil {
		warn("%v", cerr)
		return
	}
	list, err := listWorktrees(ctx, r.main)
	if err != nil {
		warn("%v", err)
		return
	}
	var candidates []worktree
	for _, wt := range list[1:] {
		if !wt.prunable && isAgentBranch(wt.branch) {
			candidates = append(candidates, wt)
		}
	}
	if len(candidates) == 0 {
		return
	}
	f, err := os.Open(event.Transcript)
	if err != nil {
		warn("the agent's transcript cannot be read: %v", err)
		return
	}
	defer f.Close()
	for _, wt := range wroteIn(f, event.CWD, r.main, candidates) {
		c := &checker{ctx: ctx, p: p, r: r, cfg: cfg, dir: wt.path, branch: wt.branch, gitDir: r.gitDir(wt.path)}
		if c.gitDir == "" {
			continue
		}
		reason, err := c.hookVerdict()
		if err != nil {
			warn("%s: %v", c.branch, err)
			continue
		}
		if reason != "" {
			data, _ := json.Marshal(map[string]string{"decision": "block", "reason": reason})
			io.WriteString(stdout, string(data)+"\n")
			return
		}
	}
}

// hookWait is how often the hook looks again while a check the writer started still runs.
var hookWait = time.Second

// holdForHook waits for a check already running on this worktree, then takes its place. A
// --run command may be a server someone left up, so the hook does not wait for one.
func (c *checker) holdForHook() (*heldLock, error) {
	for end := time.Now().Add(c.cfg.harnessTimeout); ; time.Sleep(hookWait) {
		lock, err := c.hold(true)
		var busy *errBusy
		if !errors.As(err, &busy) || busy.running || time.Now().After(end) || c.ctx.Err() != nil {
			return lock, err
		}
	}
}

// hookVerdict is why the writer must go on, "" when it may stop.
func (c *checker) hookVerdict() (string, error) {
	lock, err := c.holdForHook()
	if err != nil {
		return "", err
	}
	defer lock.release()
	s := c.r.checkState(c.branch, c.cfg.branch)
	tree, err := c.tree()
	if err != nil {
		return "", err
	}
	if !s.limit() {
		if s.Tree == tree && (s.Result == checkPassed || s.Result == checkTests) {
			return "", nil
		}
		if s.Tree == tree && s.Result == checkFailed {
			// Stopping on a known failure without changing anything uses up a fix, so the
			// hook cannot keep an agent going for ever.
			s.Failures++
			if err := s.save(c.r.common); err != nil {
				return "", err
			}
			if !s.limit() {
				return fmt.Sprintf("The check in %s still fails%s. Log: %s\nFix the cause, commit, and run `%s check %s`. If something the user owns blocks you, end your report with a line starting `BLOCKED:`.",
					filepath.ToSlash(c.dir), triesLeft(s), s.Log, c.p.Launcher, c.branch), nil
			}
		} else {
			var buf bytes.Buffer
			c.o = &out{w: &buf}
			code := c.check()
			s = c.r.checkState(c.branch, c.cfg.branch)
			if code == 0 {
				return "", nil
			}
			if !c.judged {
				return "", errors.New(lastLine(buf.String())) // it never got to a verdict
			}
			if !s.limit() {
				return "The check you owe before finishing failed:\n" + buf.String() + "\nIf something the user owns blocks you, end your report with a line starting `BLOCKED:`.", nil
			}
		}
	}
	if s.Told {
		return "", nil
	}
	s.Told = true
	if err := s.save(c.r.common); err != nil {
		return "", err
	}
	return fmt.Sprintf("The check in %s still fails after %d fixes. Stop fixing and change nothing more. Report what fails, what you tried, and your best guess at the cause, with the log %s, ending with a line starting `FIX_LIMIT:`. The user decides what happens next.",
		filepath.ToSlash(c.dir), maxFixes, s.Log), nil
}

var (
	editTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}
	// A commit is run, not mentioned: git opens a command, and only options come before the
	// subcommand.
	gitCommit = commitPattern(`(?:^|[;&|({\x60]|\b(?:then|do|else|time|exec|command|sudo|env)\s|\bsh\s+-\w*c\s+["']|\b(?:ba|z|da)sh\s+-\w*c\s+["'])`)
	// In a script handed to a tool whole, the command is a string of its own.
	scriptCommit = commitPattern(`(?:^|[;&|({\x60"'])`)
	slashes      = regexp.MustCompile(`[\\/]+`)
	patchOpening = "*** Begin Patch"
)

func commitPattern(opens string) *regexp.Regexp {
	const word = `(?:[^\s"';&|()]|"[^"\n]*"|'[^'\n]*')+`
	return regexp.MustCompile(`(?m)` + opens + `\s*(?:\w+=(?:` + word + `)?\s+)*` +
		`(?:"[^"\n]*\bgit(?:\.exe)?"|'[^'\n]*\bgit(?:\.exe)?'|(?:[^\s"';&|()]*[\\/])?git(?:\.exe)?)` +
		`(?:\s+(?:-[Cc]|--git-dir|--work-tree|--namespace)\s+` + word + `|\s+-` + word + `)*` +
		`\s+(?:commit|cherry-pick|revert|merge|am)(?:$|[\s;&|)"'\x60])`)
}

// wroteIn reads a Claude Code or Codex transcript and returns the candidates the agent edited
// or committed in. A call names its worktree by path, or runs inside it.
func wroteIn(transcript io.Reader, cwd, main string, candidates []worktree) []worktree {
	norm := func(s string) string {
		s = slashes.ReplaceAllString(s, "/")
		if runtime.GOOS == "windows" {
			s = strings.ToLower(s)
		}
		return s
	}
	names := make([][]string, len(candidates))
	for i, wt := range candidates {
		// Without its drive, so Git Bash's /c/... spelling matches as well.
		abs := norm(strings.TrimPrefix(wt.path, filepath.VolumeName(wt.path)))
		names[i] = []string{abs}
		if rel, err := filepath.Rel(realPath(main), realPath(wt.path)); err == nil && !strings.HasPrefix(rel, "..") {
			names[i] = append(names[i], norm(rel))
		}
	}
	hit := make([]bool, len(candidates))
	mark := func(text string) bool {
		text, any := norm(text), false
		for i := range candidates {
			for _, name := range names[i] {
				if holdsPath(text, name) {
					hit[i], any = true, true
				}
			}
		}
		return any
	}
	rd := bufio.NewReaderSize(transcript, 1<<20)
	for {
		line, err := rd.ReadBytes('\n')
		var entry map[string]any
		if len(bytes.TrimSpace(line)) > 0 && json.Unmarshal(line, &entry) == nil {
			if s, ok := entry["cwd"].(string); ok && s != "" {
				cwd = s
			}
			if pl, ok := entry["payload"].(map[string]any); ok {
				if s, ok := pl["cwd"].(string); ok && s != "" {
					cwd = s
				}
			}
			for _, call := range toolCalls(entry) {
				text, wrote := call.writes()
				if !wrote || mark(text) || (editTools[call.name] && filepath.IsAbs(text)) {
					continue // an edit by full path elsewhere is not one here
				}
				mark(cwd)
			}
		}
		if err != nil {
			break
		}
	}
	var wrote []worktree
	for i, wt := range candidates {
		if hit[i] {
			wrote = append(wrote, wt)
		}
	}
	return wrote
}

// holdsPath: text contains name as a whole path, not as the start of a longer name.
func holdsPath(text, name string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], name)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(name)
		if (end == len(text) || !nameByte(text[end])) && (name[0] == '/' || start == 0 || !nameByte(text[start-1])) {
			return true
		}
		from = start + 1
	}
}

func nameByte(b byte) bool {
	return b == '-' || b == '_' || b == '.' || ('0' <= b && b <= '9') || ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}

type toolCall struct {
	name  string
	input any
}

// writes reports whether the call edits a file or commits, and the text that says where.
func (t toolCall) writes() (string, bool) {
	if editTools[t.name] {
		if m, ok := t.input.(map[string]any); ok {
			for _, k := range []string{"file_path", "notebook_path"} {
				if s, ok := m[k].(string); ok {
					return s, true
				}
			}
		}
		return "", false
	}
	var parts []string
	collectText(t.input, &parts)
	text := strings.Join(parts, "\n")
	if t.name == "apply_patch" || strings.Contains(text, patchOpening) {
		return text, true
	}
	// Only what a shell tool runs counts, never a description, a search pattern, or a brief.
	m, ok := t.input.(map[string]any)
	if !ok {
		return text, scriptCommit.MatchString(text)
	}
	for _, k := range []string{"command", "cmd"} {
		var command string
		switch v := m[k].(type) {
		case string:
			command = v
		case []any: // an argument list: git's own, or a shell with the script last
			var argv []string
			collectText(v, &argv)
			command = strings.Join(argv, " ") + "\n" + strings.Join(argv, "\n")
		}
		if gitCommit.MatchString(command) {
			return text, true
		}
	}
	return "", false
}

func collectText(v any, parts *[]string) {
	switch v := v.(type) {
	case string:
		*parts = append(*parts, v)
	case []any:
		for _, e := range v {
			collectText(e, parts)
		}
	case map[string]any:
		for _, e := range v {
			collectText(e, parts)
		}
	}
}

// toolCalls finds the tool calls in one transcript line: Claude Code's tool_use blocks, and
// Codex's function_call, custom_tool_call, and local_shell_call items.
func toolCalls(v any) []toolCall {
	var calls []toolCall
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			calls = append(calls, toolCalls(e)...)
		}
	case map[string]any:
		name, _ := v["name"].(string)
		switch v["type"] {
		case "tool_use", "custom_tool_call":
			return []toolCall{{name, v["input"]}}
		case "function_call":
			if s, ok := v["arguments"].(string); ok {
				var args any
				if json.Unmarshal([]byte(s), &args) == nil {
					return []toolCall{{name, args}}
				}
				return []toolCall{{name, s}}
			}
		case "local_shell_call":
			return []toolCall{{name, v["action"]}}
		}
		for _, k := range []string{"message", "content", "payload"} {
			calls = append(calls, toolCalls(v[k])...)
		}
	}
	return calls
}
