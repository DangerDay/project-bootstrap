package landing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/knowledge"
	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

// sweepFetchTimeout bounds the sweep's fetch, which runs at session start.
var sweepFetchTimeout = 60 * time.Second

type sweepOpts struct {
	hook, quiet, exitZero, noFetch bool
}

// runSweep is `sweep [--hook] [--quiet] [--exit-zero] [--no-fetch]`: the session-start
// cleanup. It reads the authorization and landing branch itself, so it is read-only by
// construction where commits are not authorized, and report-only while a landing holds the
// lock. Last line: SWEEP: CLEAN or SWEEP: ATTENTION.
func runSweep(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	var so sweepOpts
	for _, a := range args {
		switch a {
		case "--hook":
			so.hook = true
		case "--quiet":
			so.quiet = true
		case "--exit-zero":
			so.exitZero = true
		case "--no-fetch":
			so.noFetch = true
		default:
			return usage(o, "unexpected argument "+a)
		}
	}
	code := sweep(ctx, p, so, o)
	if so.exitZero {
		return 0
	}
	return code
}

func sweep(ctx context.Context, p Project, so sweepOpts, o *out) int {
	step := func(name, format string, a ...any) {
		if !so.quiet {
			o.step(name, format, a...)
		}
	}
	attention := func(detail string) int {
		o.line("SWEEP: ATTENTION (" + detail + ")")
		return 1
	}
	if v, found, err := gitVersion(ctx); err != nil || versionBelow(v, minGit) {
		o.note("GIT_TOO_OLD", "found git %s; the sweep needs 2.38 or newer", found)
		o.next(actTellUser, "git 2.38 or newer is needed")
		return attention("git too old")
	}
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		o.note("NOT_A_REPOSITORY", "%v", err)
		o.next(actTellUser, "the sweep runs only inside the project's git checkout")
		return attention("not a repository")
	}

	// Configuration. A project not yet migrated still gets a report-only sweep.
	cfg, cerr := loadConfig(p, r.main, false)
	readOnly := false
	if cerr != nil {
		readOnly = true
		o.note(cerr.code, "%s; the sweep only reports", cerr.detail)
		o.next(actRepair, "run "+p.Launcher+" migrate (or a project-bootstrap targeted repair), then scaffold-commit")
		cfg = fallbackConfig(p, r)
		if cfg.branch == "" {
			return attention("no landing branch")
		}
	}
	if !cfg.committing {
		readOnly = true
	}
	l := &lander{ctx: ctx, p: p, o: o, r: r, cfg: cfg, opt: landOpts{branch: "sweep"}}
	l.mbRef = "refs/heads/" + cfg.branch
	l.oRef = l.mbRef
	hasOrigin := r.hasRemote(remote)
	if cfg.pushing && hasOrigin {
		l.oRef = "refs/remotes/" + remote + "/" + cfg.branch
	}
	if r.revParse(l.mbRef) == "" {
		o.note("CONFIG_INVALID", "no local branch %s", cfg.branch)
		o.next(actRepair, "landing.branch must name the branch work lands on")
		return attention("no landing branch")
	}

	// The lock: a landing in progress makes this run report-only, and the hook never waits.
	if !readOnly {
		lock, stale, err := takeLock(r.common, "sweep", cfg.harnessTimeout+lockGrace, time.Now())
		var locked *errLocked
		switch {
		case errors.As(err, &locked):
			readOnly = true
			o.note("LANDING_IN_PROGRESS", "%s; the sweep only reports", locked.Error())
		case err != nil:
			readOnly = true
			o.note("LOCK_FAILED", "%v; the sweep only reports", err)
		default:
			defer lock.release()
			if stale != nil {
				o.note("LOCK_STALE", "took over a stale lock (pid %d on %s, started %s)", stale.PID, stale.Host, stale.Start)
			}
		}
	}

	if hasOrigin && !so.hook && !so.noFetch {
		fctx, cancel := context.WithTimeout(ctx, sweepFetchTimeout)
		res := gitRun(fctx, r.main, false, nil, nil, "fetch", "--prune", "--no-tags", remote)
		cancel()
		if !res.ok() {
			o.note("FETCH_FAILED", "git fetch --prune %s failed (%s); reporting from the last fetch", remote, res.detail())
		} else {
			step("fetch", "%s fetched and pruned", remote)
		}
	}

	// In flight, before the worktree sweep removes the merged ones.
	inflight := l.inFlight()

	// Worktrees, branches, scratch copies. A branch the sweep removes loses its fork record,
	// as land's removal does, so a reused name never inherits it.
	var forked []string
	for b := range readForks(r.common) {
		if validBranchName(b) && r.revParse("refs/heads/"+b) != "" {
			forked = append(forked, b)
		}
	}
	res, err := worktrees.SweepProject(r.main, cfg.branch, !readOnly, so.quiet)
	if !readOnly {
		for _, b := range forked {
			if r.revParse("refs/heads/"+b) == "" {
				forgetFork(r.common, b)
			}
		}
		pruneBaseline(r.common)
		pruneTestDBs(ctx, r, o)
		pruneChecks(r)
	}
	asks := 0
	removed, kept := 0, 0
	if err != nil {
		o.note("WORKTREES_FAILED", "%v", err)
		o.next(actTellUser, "the worktree sweep could not run; report this output")
		asks++
	} else {
		removed, kept, asks = res.Removed, res.Kept, res.Ask
		for _, oc := range res.Lines {
			o.line(oc.Line)
			if oc.Ask {
				sweepNext(o, oc, p.Launcher, readOnly)
			}
		}
	}

	// Knowledge freshness.
	stale := 0
	if _, declared := manifestOf(p, r)["knowledge_dir"]; declared {
		var kb, ke strings.Builder
		if code := knowledge.Run([]string{"--root", r.main, "--quiet"}, p.ManifestRel, &kb, &ke); code == 2 {
			o.note("KNOWLEDGE_REPORT_FAILED", "%s", strings.TrimSpace(ke.String()))
		}
		for i, line := range strings.Split(strings.TrimRight(kb.String(), "\n"), "\n") {
			if i == 0 || line == "" || strings.HasPrefix(line, "KNOWLEDGE: ") {
				continue
			}
			o.line(line)
			if strings.HasPrefix(line, "STALE") {
				stale++
				o.next(actDecide, "have a cheap agent refresh this knowledge file from the commits to its owned paths")
			}
		}
	}

	// The queue, then own commits to origin.
	dropped := 0
	if !readOnly {
		if err := l.hook("beforeSweepCommit", p.hooks.beforeSweepCommit); err != nil {
			o.line("STEP hook " + err.Error())
			return 3
		}
		if cfg.queue == worktrees.QueueBacklog {
			done := map[string]bool{}
			for _, f := range inflight {
				if f.landed {
					done[f.branch] = true
				}
			}
			for _, b := range l.dropInFlight(func(b string) bool { return done[b] }) {
				for i := range inflight {
					if inflight[i].branch == b && !inflight[i].dropped {
						inflight[i].next = "it landed; the sweep removed it from In flight"
						inflight[i].dropped = true
						dropped++
						o.note("INFLIGHT_DROPPED", "%s %s: it landed; the sweep removed it from In flight", inflight[i].label, b)
					}
				}
			}
		}
		if qs, detail := l.commitQueue(); qs == queueFailed {
			o.note("QUEUE_COMMIT_FAILED", "the work queue stays uncommitted: %s", detail)
			o.next(actRetry, "the next land or sweep commits it")
		}
		if cfg.pushing && hasOrigin && !so.hook && !so.noFetch && !r.isAncestor(l.mbRef, l.oRef) {
			l.cl = classifier{r: r, knowledgeDir: cfg.knowledgeDir, scaffold: l.scaffoldSet()}
			l.pushOwn(false)
		}
	}

	for _, f := range inflight {
		f.print(o)
	}

	uncommitted, changed := 0, 0
	if cfg.committing {
		if changes := l.scaffoldDirty(!readOnly); len(changes) > 0 {
			// The tools' own writes are scaffold-commit's; anything else changed is someone's
			// edit, committed only once the user says so. scaffold-commit classifies the same way.
			var ours, others []string
			for _, c := range changes {
				if c.own {
					ours = append(ours, c.path)
				} else {
					others = append(others, c.path)
				}
			}
			uncommitted, changed = len(ours), len(others)
			if len(ours) > 0 {
				o.note("SCAFFOLD_UNCOMMITTED", "%s", strings.Join(ours, " "))
				o.next(actDecide, "dispatch the landing owner for "+p.Launcher+" scaffold-commit")
			}
			if len(others) > 0 {
				o.note("SCAFFOLD_CHANGED", "%s", strings.Join(others, " "))
				o.next(actAskUser, "these scaffold files changed outside the landing tools; ask the user whether they go in with scaffold-commit --include <path>, or stay theirs")
			}
		}
	}

	open := 0
	for _, f := range inflight {
		if !f.dropped {
			open++
		}
	}
	// A dropped item is news the orchestrator must see, so it is never CLEAN.
	if asks+stale+open+uncommitted+changed+dropped == 0 {
		o.line(fmt.Sprintf("SWEEP: CLEAN (%d removed, %d kept)", removed, kept))
		return 0
	}
	return attention(fmt.Sprintf("%d ask, %d stale, %d in flight, %d uncommitted, %d changed, %d dropped", asks, stale, open, uncommitted, changed, dropped))
}

// sweepNext prints the NEXT for one of the worktree sweep's ASK, FAIL, or REMOVE lines.
func sweepNext(o *out, oc worktrees.Outcome, launcher string, readOnly bool) {
	switch {
	case strings.HasPrefix(oc.Line, "REMOVE "):
		if readOnly {
			o.next(actTellUser, "disposable; the next sweep that may commit removes it, or the user can")
		} else {
			o.next(actRetry, "disposable; the next sweep removes it")
		}
	case oc.Why == worktrees.WhyUnmerged:
		o.next(actDecide, "land it with "+launcher+" land <branch>, re-dispatch it, or discard it with land <branch> --discard if superseded")
	case oc.Why == worktrees.WhyKeptIgnored:
		o.next(actDecide, "a kept file (a copied .env or key) blocks removal; have its writer delete it, or ask the user")
	case oc.Why == worktrees.WhyReflogOnly:
		o.next(actDecide, "if the writer's report covered those commits, discard it with land <branch> --cleanup-only --discard; otherwise ask the user")
	case oc.Why == worktrees.WhySubmodules:
		o.next(actDecide, "once its submodule commits are on their remotes, land <branch> --cleanup-only removes it")
	case oc.Why == worktrees.WhyDirty:
		o.next(actDecide, "uncommitted work: resume its writer, land it, or ask the user")
	default:
		o.next(actAskUser, "ask the user about it")
	}
}

// fallbackConfig is what a sweep can use without a valid landing object: the branch from
// origin's HEAD, main, or master, nothing authorized.
func fallbackConfig(p Project, r *repo) config {
	c := config{queue: worktrees.QueueBacklog, harnessTimeout: defaultHarnessTimeout}
	man := manifestOf(p, r)
	if q, _ := man["work_queue"].(string); q == worktrees.QueueBoard {
		c.queue = q
	}
	if land, ok := man["landing"].(map[string]any); ok {
		if b, _ := land["branch"].(string); validBranchName(b) && r.revParse("refs/heads/"+b) != "" {
			c.branch = b
		}
	}
	if c.branch == "" {
		c.branch = defaultBranch(r)
	}
	return c
}

// defaultBranch is origin's HEAD branch, else main, else master, when it exists locally.
func defaultBranch(r *repo) string {
	if b := strings.TrimPrefix(r.line("symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"), "origin/"); b != "" && r.revParse("refs/heads/"+b) != "" {
		return b
	}
	for _, b := range []string{"main", "master"} {
		if r.revParse("refs/heads/"+b) != "" {
			return b
		}
	}
	return ""
}

func manifestOf(p Project, r *repo) map[string]any {
	if p.Manifest != nil {
		return p.Manifest
	}
	if m := readManifest(r.main, p.ManifestRel); m != nil {
		return m
	}
	return map[string]any{}
}

func (l *lander) scaffoldSet() []string {
	if l.p.ScaffoldPaths == nil {
		return nil
	}
	set, _ := l.p.ScaffoldPaths()
	return set
}

// scaffoldDirty lists the changed scaffold-set paths, classified as scaffold-commit
// classifies them, the queue aside (it is committed above, or is the orchestrator's live
// edit).
func (l *lander) scaffoldDirty(refresh bool) []scaffoldChange {
	var set []string
	for _, s := range l.scaffoldSet() {
		if !isQueuePath(s) && s != boardDirSlash {
			set = append(set, s)
		}
	}
	changes, err := l.r.scaffoldChanges(set, nil, l.p.AuditDir, refresh)
	if err != nil {
		return nil
	}
	var out []scaffoldChange
	for _, c := range changes {
		if !isQueuePath(c.path) {
			out = append(out, c)
		}
	}
	return out
}

// inflightItem is one In flight entry of the work queue and its branch's state.
type inflightItem struct {
	label, branch, state, next string
	landed                     bool // merged into main or landed by trailer: the entry is done
	dropped                    bool // the sweep removed it from the backlog
}

func (f inflightItem) print(o *out) {
	b := f.branch
	if b == "" {
		b = "-"
	}
	o.line(fmt.Sprintf("INFLIGHT %s %s: %s", f.label, b, f.state))
	if f.dropped {
		o.next(actTellUser, "%s", f.next)
		return
	}
	o.next(actDecide, "%s", f.next)
}

// inFlight reads the In flight entries (backlog items with a Branch: field, or board cards in
// the In flight lane) and classifies each branch against main and the worktrees.
func (l *lander) inFlight() []inflightItem {
	type entry struct{ label, branch string }
	var list []entry
	if l.cfg.queue == worktrees.QueueBoard {
		cards, err := worktrees.ReadCards(l.r.main)
		if err != nil {
			return nil
		}
		for _, c := range cards {
			if c.Lane == worktrees.LaneInFlight {
				list = append(list, entry{fmt.Sprintf("card %d", c.ID), c.Branch})
			}
		}
	} else {
		data, err := os.ReadFile(filepath.Join(l.r.main, filepath.FromSlash(worktrees.BacklogFile)))
		if err != nil {
			return nil
		}
		for i, b := range backlogInFlight(string(data)) {
			list = append(list, entry{fmt.Sprintf("item %d", i+1), b})
		}
	}
	wts, _ := listWorktrees(l.ctx, l.r.main)
	var out []inflightItem
	forks := readForks(l.r.common)
	for _, e := range list {
		f := inflightItem{label: e.label, branch: e.branch}
		tip := ""
		if e.branch != "" && validBranchName(e.branch) {
			tip = l.r.revParse("refs/heads/" + e.branch)
		}
		holder := ""
		for _, wt := range wts {
			if e.branch != "" && wt.branch == e.branch {
				holder = filepath.ToSlash(wt.path)
			}
		}
		switch {
		case e.branch == "":
			f.state = "no branch"
			f.next = "a read-only task, or the entry lacks its branch; confirm it is still running, else requeue or drop it"
		case tip == "":
			// Gone: it counts as landed only through a landing of this item's own branch, the one
			// worktrees new forked (a reused name matches an older landing's trailer too).
			sha, landedTip := l.r.findLandingTip(l.mbRef, e.branch)
			fork := forks[e.branch]
			switch {
			case sha != "" && fork != "" && landedTip != "" && l.r.isAncestor(fork, landedTip):
				f.state = "landed " + short(sha)
				f.landed = true
				f.next = "it landed on " + l.cfg.branch + "; move the entry out of In flight"
			case sha != "":
				f.state = "branch gone"
				f.next = "a landing of a branch with this name is on " + l.cfg.branch + " (" + short(sha) + "); confirm it is this item's, then drop it, else requeue it"
			default:
				f.state = "branch gone"
				f.next = "its branch no longer exists and no landing of it is on " + l.cfg.branch + "; requeue or drop the entry"
			}
		case l.r.isAncestor(tip, l.mbRef):
			sha, landedTip := l.r.findLandingTip(l.mbRef, e.branch)
			switch {
			case l.r.unmoved(e.branch, tip):
				// Created and not committed to yet: its tip is still where it forked.
				f.state = "no commits yet"
				f.next = "a writer may not have committed yet; leave it while it runs, else requeue or drop it"
				if holder != "" {
					f.state += ", worktree " + holder
				}
			case sha != "" && landedTip == tip && holder == "":
				f.state = "landed " + short(sha)
				f.landed = true
				f.next = "it landed on " + l.cfg.branch + "; move the entry out of In flight"
			case holder != "":
				f.state = "merged, worktree " + holder
				f.next = "its commits are on " + l.cfg.branch + " but a worktree still holds it; land it again for cleanup (" + l.p.Launcher + " land " + e.branch + "), or ask the user"
			default:
				f.state = "merged"
				f.next = "its commits are on " + l.cfg.branch + " without a landing record; move the entry out of In flight if this is done (the board lands a card itself)"
			}
		default:
			f.state = "unmerged, no worktree"
			f.next = "no worktree holds it: land it with " + l.p.Launcher + " land " + e.branch + ", or requeue or drop it"
			if holder != "" {
				f.state = "unmerged, worktree " + holder
				f.next = "a writer may still be running there; if none is, land it or re-dispatch it"
			}
		}
		out = append(out, f)
	}
	return out
}

var (
	backlogHeading = regexp.MustCompile(`^ {0,3}##\s+(.*?)\s*$`)
	branchField    = regexp.MustCompile("Branch:\\s*`?([^\\s`]+)")
)

// backlogItem is one item under the backlog's "## In flight" heading: its lines [start, end)
// and the branch its Branch: field names ("" for none).
type backlogItem struct {
	start, end int
	branch     string
}

// backlogItems lists the In flight items. An item is a top-level "- " or "* " line and the
// indented lines after it.
func backlogItems(lines []string) []backlogItem {
	var items []backlogItem
	var texts []string
	in := false
	cur := -1
	for i, line := range lines {
		if m := backlogHeading.FindStringSubmatch(line); m != nil {
			in = strings.EqualFold(strings.TrimRight(m[1], ":"), "In flight")
			cur = -1
			continue
		}
		if !in {
			continue
		}
		switch {
		case strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* "):
			items = append(items, backlogItem{start: i, end: i + 1})
			texts = append(texts, line)
			cur = len(items) - 1
		case cur >= 0 && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")):
			items[cur].end = i + 1
			texts[cur] += " " + strings.TrimSpace(line)
		case strings.TrimSpace(line) == "":
		default:
			cur = -1
		}
	}
	for i, t := range texts {
		if m := branchField.FindStringSubmatch(t); m != nil {
			items[i].branch = strings.TrimRight(m[1], ".,;:)")
		}
	}
	return items
}

// backlogInFlight returns the branch of each In flight item, "" for one that names none.
func backlogInFlight(text string) []string {
	var out []string
	for _, it := range backlogItems(strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")) {
		out = append(out, it.branch)
	}
	return out
}

// dropInFlight removes the backlog's In flight items whose branch landed, as the board
// lands a card: the landing commands know it from refs and trailers. A backlog a human
// staged is left alone (the queue commit reports it). It returns the branches dropped.
func (l *lander) dropInFlight(landed func(branch string) bool) []string {
	rel := filepath.FromSlash(worktrees.BacklogFile)
	abs := filepath.Join(l.r.main, rel)
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil
	}
	if entries, err := l.r.status(l.r.main, true, worktrees.BacklogFile); err != nil {
		return nil
	} else {
		for _, e := range entries {
			if e.staged() {
				return nil
			}
		}
	}
	text := string(data)
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	items := backlogItems(lines)
	var dropped []string
	for k := len(items) - 1; k >= 0; k-- {
		it := items[k]
		if it.branch == "" || !landed(it.branch) {
			continue
		}
		lines = append(append([]string{}, lines[:it.start]...), lines[it.end:]...)
		// The blank lines that set the item off would now run together: keep one.
		if it.start > 0 && it.start < len(lines) && strings.TrimSpace(lines[it.start-1]) == "" && strings.TrimSpace(lines[it.start]) == "" {
			lines = append(lines[:it.start], lines[it.start+1:]...)
		}
		dropped = append(dropped, it.branch)
	}
	if len(dropped) == 0 {
		return nil
	}
	if err := os.WriteFile(abs, []byte(strings.Join(lines, eol)), 0o644); err != nil {
		return nil
	}
	for _, b := range dropped {
		l.o.step("backlog", "dropped the In flight item for %s from %s", b, worktrees.BacklogFile)
	}
	return dropped
}
