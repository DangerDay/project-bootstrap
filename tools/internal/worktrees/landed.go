package worktrees

import (
	"os"
	"strings"
	"time"
)

// Why a single-worktree removal did not complete, for the landing command's NEXT lines.
const (
	WhyKeptIgnored = "kept-ignored" // an ignored file that may not be regenerable (.env, a key)
	WhyReflogOnly  = "reflog-only"  // commits only the worktree's reflog reaches
	WhySubmodules  = "submodules"   // initialised submodules block a plain removal
	WhyDirty       = "dirty"        // uncommitted or untracked changes
	WhyUnmerged    = "unmerged"     // commits not on the landing branch
	WhyOther       = "other"
)

// Outcome is one line of RemoveLanded's report.
type Outcome struct {
	Line string // as `worktrees` prints it
	Ask  bool   // needs a decision (ASK or FAIL)
	Why  string // for an Ask: one of the Why constants
}

// RemoveLanded is `worktrees --clean --only <path> --main <mainBranch> [--discard]` for the
// landing command, which reads the result instead of the printed report: the same checks,
// the same removal. landed skips the merged check (see options.landed). removed is true when
// the worktree itself was removed.
func RemoveLanded(root, path, mainBranch string, discard, landed bool) (removed bool, outcomes []Outcome, err error) {
	cwd, _ := os.Getwd()
	opt := options{root: root, clean: true, main: mainBranch, now: time.Now(), only: path, cwd: cwd,
		discard: discard, landed: landed, clientManaged: clientWorktreeStores()}
	items, _, err := sweep(opt)
	if err != nil {
		return false, nil, err
	}
	for _, it := range items {
		if it.kind == done && it.what == "worktree" {
			removed = true
		}
		o := Outcome{Line: strings.TrimSpace(it.render())}
		if it.kind == ask || it.kind == failed {
			o.Ask = true
			o.Why = whyOf(it.reason)
		}
		outcomes = append(outcomes, o)
	}
	return removed, outcomes, nil
}

func whyOf(reason string) string {
	switch {
	case strings.Contains(reason, "may not be regenerable"):
		return WhyKeptIgnored
	case strings.Contains(reason, "reachable only from this worktree's reflog"):
		return WhyReflogOnly
	case strings.Contains(reason, "initialised submodules"):
		return WhySubmodules
	case strings.Contains(reason, "uncommitted or untracked change"):
		return WhyDirty
	case strings.Contains(reason, "commit(s) not on"):
		return WhyUnmerged
	}
	return WhyOther
}

// SweepResult is a whole-project sweep, for the landing package's sweep command.
type SweepResult struct {
	Lines   []Outcome // the report's lines in order, verdict and rerun hint left out
	Removed int       // removed in this run
	Kept    int
	Ask     int // needing a decision: ASK, FAIL, and REMOVE not done (report only)
}

// SweepProject is `worktrees [--clean] [--quiet] --main <mainBranch>` over the whole project,
// returning its lines and counts instead of printing the verdict.
func SweepProject(root, mainBranch string, clean, quiet bool) (SweepResult, error) {
	cwd, _ := os.Getwd()
	opt := options{root: root, clean: clean, quiet: quiet, minAge: 2 * time.Hour, main: mainBranch, now: time.Now(),
		cwd: cwd, clientManaged: clientWorktreeStores()}
	items, header, err := sweep(opt)
	if err != nil {
		return SweepResult{}, err
	}
	var res SweepResult
	byLine := map[string]item{}
	for _, it := range items {
		byLine[it.render()] = it
		switch it.kind {
		case done:
			if it.what == "worktree" || it.what == "branch" || it.what == "scratch" || it.what == "registration" {
				res.Removed++
			}
		case keep:
			res.Kept++
		case ask, failed, remove:
			res.Ask++
		}
	}
	var buf strings.Builder
	report(&buf, header, items, opt)
	for i, line := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
		if i == 0 || strings.HasPrefix(line, "WORKTREES: ") || strings.HasPrefix(line, "Rerun with --clean") {
			continue
		}
		o := Outcome{Line: line}
		if it, ok := byLine[line]; ok && (it.kind == ask || it.kind == failed || it.kind == remove) {
			o.Ask = true
			o.Why = whyOf(it.reason)
		}
		res.Lines = append(res.Lines, o)
	}
	return res, nil
}
