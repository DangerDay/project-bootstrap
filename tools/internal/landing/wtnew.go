package landing

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

// taskName is what `worktrees new` accepts as a task.
var taskName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

// worktreesDir is where `worktrees new` puts worktrees, relative to the main checkout.
const worktreesDir = ".worktrees"

// fetchTimeout bounds the fetch `worktrees new` makes, since it runs at dispatch.
var fetchTimeout = 30 * time.Second

// runWorktreesNew is `worktrees new <task> [--card <id>] [--no-fetch]`: the orchestrator's
// worktree for a writer, on a new agent branch from the right base, recorded on the card.
func runWorktreesNew(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	var task string
	card := 0
	noFetch := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--no-fetch":
			noFetch = true
		case a == "--card" || strings.HasPrefix(a, "--card="):
			v := strings.TrimPrefix(a, "--card=")
			if a == "--card" {
				if i+1 >= len(args) {
					return usage(o, "--card needs a card id")
				}
				i++
				v = args[i]
			}
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return usage(o, "--card needs a positive card id")
			}
			card = n
		case strings.HasPrefix(a, "-"):
			return usage(o, "unknown option "+a)
		case task != "":
			return usage(o, "one task per run")
		default:
			task = a
		}
	}
	if !taskName.MatchString(task) {
		return usage(o, "the task must match [a-z0-9][a-z0-9-]{0,47}")
	}
	name := task
	if card > 0 {
		name = fmt.Sprintf("k%d-%s", card, task)
	}
	branch := "agent/" + name
	rel := worktreesDir + "/" + name

	if v, found, err := gitVersion(ctx); err != nil || versionBelow(v, minGit) {
		return o.stop("GIT_TOO_OLD", task, "found git "+found, actTellUser, "git 2.38 or newer is needed")
	}
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return o.stop("CONFIG_INVALID", task, err.Error(), actRepair, "run it from the project, or fix --root")
	}
	cfg, cerr := loadConfig(p, r.main, false)
	if cerr != nil {
		return o.stop(cerr.code, task, cerr.detail, actRepair, "fix the manifest landing object or the Operating model's answers with a project-bootstrap targeted repair")
	}
	// 1: configuration.
	if !cfg.committing {
		return o.stop("NOT_AUTHORIZED", task, "Committing: is not authorized, so writers do not commit in worktrees", actDecide,
			"writers use the main checkout one at a time and leave changes uncommitted")
	}
	switch cfg.worktrees {
	case worktreesIsolation:
		o.note("USE_ISOLATION", "the manifest's landing.worktrees is isolation; no worktree was made")
		o.next(actDecide, `spawn the writer with isolation: "worktree"`)
		o.line("ISOLATION " + task)
		return 0
	case worktreesInPlace:
		o.note("USE_MAIN_CHECKOUT", "the manifest's landing.worktrees is in-place; no worktree was made")
		o.next(actDecide, "the writer works in the main checkout, one at a time")
		o.line("IN-PLACE " + task)
		return 0
	}
	// 2: the worktrees folder is ignored.
	if !r.read("check-ignore", "-q", "--no-index", worktreesDir+"/x").ok() {
		return o.stop("NOT_IGNORED", task, worktreesDir+"/ is not ignored by git", actRepair,
			"add "+worktreesDir+"/ to the root .gitignore (a project-bootstrap repair), then rerun")
	}
	mbRef := "refs/heads/" + cfg.branch
	mb := r.revParse(mbRef)
	if mb == "" {
		return o.stop("CONFIG_INVALID", task, "no local branch "+cfg.branch, actRepair, "landing.branch must name a local branch")
	}
	// 3: the board's launcher is committed, so the worktree has it.
	if cfg.queue == worktrees.QueueBoard && !r.read("cat-file", "-e", mbRef+":"+boardLauncher).ok() {
		return o.stop("BOARD_NOT_COMMITTED", task, boardLauncher+" is not in "+cfg.branch+"'s committed tree", actDecide,
			"dispatch the landing owner for scaffold-commit first, then rerun")
	}
	// 5: idempotent rerun, or a clash.
	abs := filepath.Join(r.main, filepath.FromSlash(rel))
	list, err := listWorktrees(ctx, r.main)
	if err != nil {
		return o.stop("INTERNAL", task, err.Error(), actTellUser, "report this output")
	}
	for _, wt := range list {
		if samePath(wt.path, abs) {
			if wt.branch == branch && !wt.prunable {
				o.line(fmt.Sprintf("WORKTREE %s %s %s@%s existing", filepath.ToSlash(abs), branch, branch, short(wt.head)))
				return 0
			}
			return o.stop("PATH_EXISTS", task, filepath.ToSlash(abs)+" is registered as another worktree", actAskUser,
				"ask the user what that worktree holds, or pick another task name")
		}
	}
	if _, err := os.Lstat(abs); err == nil {
		return o.stop("PATH_EXISTS", task, filepath.ToSlash(abs)+" exists and is not this task's worktree", actAskUser,
			"ask the user what the folder holds, or pick another task name")
	}
	if r.revParse("refs/heads/"+branch) != "" {
		return o.stop("BRANCH_EXISTS", task, "branch "+branch+" exists without a worktree", actDecide,
			"land or discard the earlier task ("+p.Launcher+" land "+branch+"), or pick another name")
	}
	// 4: the base.
	baseRef, base := cfg.branch, mb
	if cfg.pushing && r.hasRemote(remote) {
		oRef := "refs/remotes/" + remote + "/" + cfg.branch
		fetched := true
		if !noFetch {
			fctx, cancel := context.WithTimeout(ctx, fetchTimeout)
			res := gitRun(fctx, r.main, false, nil, nil, "fetch", "--no-tags", remote, "+"+mbRef+":"+oRef)
			cancel()
			if !res.ok() {
				fetched = false
				o.note("FETCH_FAILED", "git fetch %s %s failed (%s); basing on local %s", remote, cfg.branch, res.detail(), cfg.branch)
			}
		}
		if oSha := r.revParse(oRef); fetched && oSha != "" && r.isAncestor(mb, oSha) {
			baseRef, base = remote+"/"+cfg.branch, oSha
		}
	}
	// 6: create it from a sha, so the branch tracks nothing.
	if err := os.MkdirAll(filepath.Join(r.main, worktreesDir), 0o755); err != nil {
		return o.stop("INTERNAL", task, err.Error(), actTellUser, "report this output")
	}
	res := gitRun(ctx, r.main, false, nil, nil, "-c", "branch.autoSetupMerge=false", "worktree", "add", "-b", branch, abs, base)
	if !res.ok() {
		return o.stop("INTERNAL", task, "git worktree add failed ("+res.detail()+")", actTellUser, "report this output")
	}
	recordFork(r.common, branch, base)
	os.Remove(checkPath(r.common, branch)) // a new task starts with its own count
	if r.read("cat-file", "-e", base+":.gitmodules").ok() {
		if res := r.in(abs, false, "submodule", "update", "--init", "--recursive"); !res.ok() {
			o.note("SUBMODULE_FAILED", "git submodule update --init --recursive failed in the new worktree (%s)", res.detail())
			o.next(actTellUser, "the writer runs git submodule update --init --recursive in its worktree")
		}
	}
	if cfg.testDB != nil {
		if env, err := ensureTestDB(ctx, r, cfg, abs, true); err != nil {
			o.note("TESTDB_FAILED", "%v", err)
			o.next(actAskUser, "the worktree is ready but its test database is not: ask the user to fix it (server running, tool installed, landing.test_db); check makes it on its next run")
		} else {
			o.step("testdb", "%s, used by check and land", strings.TrimPrefix(env[len(env)-1], testIDVar+"="))
		}
	}
	// 7: record the branch on the card before the agent exists.
	if card > 0 && cfg.queue == worktrees.QueueBoard {
		args := []string{"edit", strconv.Itoa(card), "--branch", branch}
		output, exit := runBoard(ctx, p, r.main, args)
		if exit != 0 {
			o.note("BOARD_BRANCH_NOT_RECORDED", "%s %s exited %d: %s", boardLauncher, strings.Join(args, " "), exit, lastLine(output))
			o.next(actDecide, "run %s %s yourself", boardLauncher, strings.Join(args, " "))
		} else {
			o.step("board", "card %d records branch %s", card, branch)
		}
	}
	o.line(fmt.Sprintf("WORKTREE %s %s %s@%s", filepath.ToSlash(abs), branch, baseRef, short(base)))
	return 0
}

func usage(o *out, msg string) int {
	o.line("usage error: " + msg)
	o.line(strings.TrimRight(usageText, "\n"))
	return 2
}

// forksFile records the commit each branch worktrees new made started at: "<branch> <sha>".
// The sweep uses it to tell this item's landing from an older landing of a reused name.
const forksFile = "forks.txt"

func recordFork(common, branch, sha string) {
	forks := readForks(common)
	forks[branch] = sha
	writeForks(common, forks)
}

// forgetFork drops branch's record once land removed the branch: a later branch reusing the
// name gets its own record, or none, and is never matched to this one's landing.
func forgetFork(common, branch string) {
	forks := readForks(common)
	if _, ok := forks[branch]; !ok {
		return
	}
	delete(forks, branch)
	writeForks(common, forks)
}

func writeForks(common string, forks map[string]string) {
	dir := filepath.Join(common, "agent-land")
	os.MkdirAll(dir, 0o755)
	var lines []string
	for b, s := range forks {
		lines = append(lines, b+" "+s)
	}
	sort.Strings(lines)
	os.WriteFile(filepath.Join(dir, forksFile), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func readForks(common string) map[string]string {
	forks := map[string]string{}
	data, err := os.ReadFile(filepath.Join(common, "agent-land", forksFile))
	if err != nil {
		return forks
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if b, s, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			forks[b] = s
		}
	}
	return forks
}
