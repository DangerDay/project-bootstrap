// Package worktrees is the sweep that keeps agent worktrees, branches, and scratch copies from
// piling up. It reports every linked worktree, agent branch, remote agent branch, and scratch
// copy of a project, and with --clean removes only what it can prove holds no work: merged
// into the main branch, no uncommitted or untracked changes, in an agent-owned location, not
// locked, and idle longer than --min-age. Everything else is reported for a decision. It never
// pushes, never deletes a remote branch, and never forces a removal git itself refuses.
//
// SPEC.md in this folder is the contract the code and its selftest follow. A rule changes
// there first, then here and in the selftest; never edit SPEC.md to agree with the code.
package worktrees

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// ScratchDir is the gitignored folder, at the main checkout's root, that holds throwaway
// copies such as a release export. Everything in it is disposable once idle.
const ScratchDir = ".scratch"

// ownedDirs are the locations, relative to the main checkout, where agents create worktrees:
// Claude Code's `isolation: "worktree"` and EnterWorktree use .claude/worktrees; .worktrees
// is where the bootstrap skill tells agents to put one they create by hand.
var ownedDirs = []string{".claude/worktrees", ".worktrees"}

// codexReason marks a worktree the Codex app manages; the report counts these.
const codexReason = "managed by the Codex app, which removes it itself (archive the thread, or lower its worktree limit)"

// untouchedAge is how long a worktree still exactly at the landing branch's tip (nothing
// committed yet) is left alone: an agent may spend a long time reading before its first edit.
const untouchedAge = 24 * time.Hour

// agentBranchPrefixes name local branches that agents create. Claude Code names its
// isolation branches worktree-agent-<id> and EnterWorktree branches worktree-<name>; the
// bootstrap skill uses agent/<task>; Codex names the branches it creates codex/<task>. A person's own `claude --worktree <name>` session also
// gets a worktree-<name> branch, so a match is not proof an agent made it; that is why a
// branch is only ever deleted once merged, at the exact commit checked, which loses nothing.
var agentBranchPrefixes = []string{"worktree-", "agent/", "codex/"}

type options struct {
	root   string
	clean  bool
	quiet  bool
	minAge time.Duration
	main   string
	now    time.Time
	// only restricts the run to one worktree: the landing owner removing the worktree it
	// just merged. --min-age does not apply to it; every other check does.
	only string
	// cwd is the process's working directory: a worktree containing it is not removed.
	cwd string
	// placed reports when a file was put in place (creation or inode change time); nil
	// means the platform's placedAt. The self-test replaces it to simulate old copies.
	placed func(fs.FileInfo) time.Time
	// discard, with only, removes that agent worktree and branch even with unlanded work:
	// the orchestrator's decision for a task superseded by a redo that has landed.
	discard bool
	// landed, with only, skips the merged check for that worktree: the landing command
	// verified its work is on main another way (a squash commit of its tip, or no commits of
	// its own past origin). Every other check still applies.
	landed bool
	// clientManaged holds absolute directories where a client keeps worktrees it manages
	// itself. Tests set it; Run fills it from the environment.
	clientManaged []string
}

type kind int

const (
	keep   kind = iota // left alone on purpose, no attention needed
	remove             // provably disposable; removed with --clean
	ask                // may hold work or is external: a person or the orchestrator decides
	failed             // removal was attempted and did not complete
	done               // removed in this run
	note               // information for the reader; never changes the verdict
)

type item struct {
	kind   kind
	what   string // "worktree", "branch", "remote", "scratch", "registration", "link"
	name   string
	reason string
}

func (it item) render() string {
	label := map[kind]string{keep: "KEEP", remove: "REMOVE", ask: "ASK", failed: "FAIL", done: "REMOVED", note: "NOTE"}[it.kind]
	return fmt.Sprintf("%-7s %s %s: %s", label, it.what, it.name, it.reason)
}

// Run is the `worktrees` subcommand: `worktrees [--root DIR] [--clean] [--quiet]
// [--min-age DURATION] [--main BRANCH]`. Exit 0 when nothing needs attention, 1 when
// something is left to remove or decide, 2 on a usage error.
func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("worktrees", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", "", "project root (default: the working directory)")
	clean := fs.Bool("clean", false, "remove what is provably disposable (default: report only)")
	quiet := fs.Bool("quiet", false, "print only items needing attention, and the verdict")
	minAge := fs.Duration("min-age", 2*time.Hour, "leave anything active more recently than this")
	mainBranch := fs.String("main", "", "the branch work lands on (default: origin's HEAD, else main, else master)")
	discard := fs.Bool("discard", false, "with --only: remove that agent worktree and its branch even with unlanded work (a task superseded by a landed redo)")
	exitZero := fs.Bool("exit-zero", false, "exit 0 even when something needs attention (for a session-start hook, whose output reaches the session only on exit 0)")
	only := fs.String("only", "", "act on this one worktree only (its path), ignoring --min-age: for removing a worktree just landed")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: worktrees [--root DIR] [--clean] [--quiet] [--min-age 2h] [--main BRANCH] [--only PATH [--discard]] [--exit-zero]")
		fmt.Fprintln(stderr, "Report agent worktrees, branches, and scratch copies; --clean removes the provably disposable ones.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "worktrees: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	opt := options{root: *root, clean: *clean || *discard, quiet: *quiet, minAge: *minAge, main: *mainBranch, now: time.Now(), discard: *discard}
	if *discard && *only == "" {
		fmt.Fprintln(stderr, "worktrees: --discard needs --only PATH: it removes one named worktree, never a batch")
		return 2
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "worktrees: %s\n", err)
		return 2
	}
	opt.cwd = wd
	if opt.root == "" {
		opt.root = wd
	}
	if abs, err := filepath.Abs(opt.root); err == nil {
		opt.root = abs
	}
	if *only != "" {
		opt.only = *only
		if !filepath.IsAbs(opt.only) {
			// Relative to the project root, where the launcher runs it from.
			opt.only = filepath.Join(opt.root, filepath.FromSlash(opt.only))
		}
	}
	if info, err := os.Stat(opt.root); err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "worktrees: not a directory: %s\n", opt.root)
		return 2
	}
	opt.clientManaged = clientWorktreeStores()
	items, header, err := sweep(opt)
	if err != nil {
		fmt.Fprintf(stderr, "worktrees: %s\n", err)
		return 2
	}
	code := report(stdout, header, items, opt)
	if *exitZero {
		return 0
	}
	return code
}

// clientWorktreeStores returns per-user directories where a client keeps worktrees it manages
// itself. The Codex app keeps them under $CODEX_HOME/worktrees (default ~/.codex/worktrees),
// deletes them on its own schedule (it keeps the most recent 15, and deletes one when its
// thread is archived, after snapshotting it for restore), and may track them in its own
// state. Removing one behind its back could break that restore, so they are left to Codex.
func clientWorktreeStores() []string {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = filepath.Join(h, ".codex")
		}
	}
	if home == "" {
		return nil
	}
	return []string{filepath.Join(home, "worktrees")}
}

func report(stdout io.Writer, header string, items []item, opt options) int {
	var out strings.Builder
	out.WriteString(header + "\n")
	counts := map[kind]int{}
	codex, keptWT, onCards, leftovers := 0, 0, 0, 0
	for _, it := range items {
		counts[it.kind]++
		switch {
		case it.reason == codexReason:
			codex++
		case it.kind == keep && it.what == "worktree":
			keptWT++
			if strings.Contains(it.reason, leftoverReason) {
				leftovers++
			} else if strings.Contains(it.reason, onCardMarker) {
				onCards++
			}
		}
		// --quiet hides what needs nothing: removals done and the Codex app's own worktrees.
		// A kept agent worktree stays visible: it is either a running task or a leftover, and
		// only the work queue can tell which.
		if opt.quiet && (it.kind == done || it.reason == codexReason) {
			continue
		}
		out.WriteString(it.render() + "\n")
	}
	if codex > 0 {
		fmt.Fprintf(&out, "NOTE    %d worktree(s) belong to the Codex app, which removes them itself; archive finished threads or lower its worktree limit to reduce them.\n", codex)
	}
	code := 0
	if counts[remove]+counts[ask]+counts[failed] == 0 {
		kept := ""
		switch {
		case onCards+leftovers > 0:
			// Board mode: the sweep matched each kept worktree against the board's cards.
			kept = fmt.Sprintf("; %d agent worktree(s) kept: %d holding a card's work, %d matching none (leftovers to land or remove with --only)", keptWT, onCards, leftovers)
		case keptWT > 0:
			kept = fmt.Sprintf("; %d agent worktree(s) kept: each must match an In flight item in the work queue, else it is a leftover to land or remove with --only", keptWT)
		}
		fmt.Fprintf(&out, "WORKTREES: CLEAN (%d removed, %d kept%s)\n", counts[done], counts[keep], kept)
	} else {
		fmt.Fprintf(&out, "WORKTREES: ATTENTION (%d to remove, %d need a decision, %d failed)\n",
			counts[remove], counts[ask], counts[failed])
		code = 1
	}
	if counts[remove] > 0 && !opt.clean {
		out.WriteString("Rerun with --clean to remove the REMOVE items. ASK items may hold work: land them, re-dispatch them, or ask the user.\n")
	}
	io.WriteString(stdout, out.String())
	return code
}

// git runs git in dir. GIT_OPTIONAL_LOCKS=0 stops `git status` refreshing the index, so
// looking at a worktree never makes it look recently active.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(se.String())
		if msg == "" {
			msg = err.Error()
		}
		return so.String(), errors.New(msg)
	}
	return so.String(), nil
}

type worktree struct {
	path     string
	head     string
	branch   string // short name; "" when detached
	locked   bool
	prunable bool
	bare     bool
}

func listWorktrees(root string) ([]worktree, error) {
	out, err := git(root, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var list []worktree
	var cur *worktree
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		key, val, _ := strings.Cut(line, " ")
		switch key {
		case "worktree":
			list = append(list, worktree{path: filepath.Clean(filepath.FromSlash(val))})
			cur = &list[len(list)-1]
		case "HEAD":
			if cur != nil {
				cur.head = val
			}
		case "branch":
			if cur != nil {
				cur.branch = strings.TrimPrefix(val, "refs/heads/")
			}
		case "locked":
			if cur != nil {
				cur.locked = true
			}
		case "prunable":
			if cur != nil {
				cur.prunable = true
			}
		case "bare":
			if cur != nil {
				cur.bare = true
			}
		}
	}
	if len(list) == 0 {
		return nil, errors.New("git worktree list returned nothing")
	}
	return list, nil
}

func samePathKey(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		p = strings.ToLower(p)
	}
	return p
}

// within reports whether path is inside dir (not equal to it).
func within(path, dir string) bool {
	p, d := samePathKey(path), samePathKey(dir)
	return strings.HasPrefix(p, d+string(filepath.Separator))
}

func display(path, mainRoot string) string {
	if rel, err := filepath.Rel(mainRoot, path); err == nil && within(path, mainRoot) {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(path)
}

func isAgentBranch(name string) bool {
	for _, p := range agentBranchPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func mainBranchName(root, override string) (string, error) {
	exists := func(b string) bool {
		_, err := git(root, "show-ref", "--verify", "--quiet", "refs/heads/"+b)
		return err == nil
	}
	if override != "" {
		if !exists(override) {
			return "", fmt.Errorf("--main %s: no such local branch", override)
		}
		return override, nil
	}
	if out, err := git(root, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if b := strings.TrimPrefix(strings.TrimSpace(out), "origin/"); b != "" && exists(b) {
			return b, nil
		}
	}
	for _, b := range []string{"main", "master"} {
		if exists(b) {
			return b, nil
		}
	}
	return "", errors.New("no main branch found (no origin/HEAD, main, or master); pass --main")
}

func merged(root, commit, mainBranch string) bool {
	_, err := git(root, "merge-base", "--is-ancestor", commit, "refs/heads/"+mainBranch)
	return err == nil
}

func aheadCount(root, commit, mainBranch string) string {
	out, err := git(root, "rev-list", "--count", "refs/heads/"+mainBranch+".."+commit)
	if err != nil {
		return "some"
	}
	return strings.TrimSpace(out)
}

// lastActive is the newest modification among a worktree's own git state (HEAD, its reflog,
// its index): each changes when an agent checks out, commits, or stages there.
func lastActive(wtPath string) time.Time {
	var newest time.Time
	data, err := os.ReadFile(filepath.Join(wtPath, ".git"))
	if err != nil {
		if info, err := os.Stat(wtPath); err == nil {
			return info.ModTime()
		}
		return newest
	}
	admin := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:"))
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(wtPath, admin)
	}
	for _, name := range []string{"HEAD", "index", filepath.Join("logs", "HEAD")} {
		if info, err := os.Stat(filepath.Join(admin, name)); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest
}

func age(now, t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	d := now.Sub(t).Round(time.Minute)
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%.1fh", d.Hours())
}

func sweep(opt options) ([]item, string, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, "", errors.New("git not found on PATH")
	}
	top, err := git(opt.root, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, "", fmt.Errorf("not a git repository: %s", opt.root)
	}
	list, err := listWorktrees(strings.TrimSpace(top))
	if err != nil {
		return nil, "", err
	}
	mainWT := list[0]
	mainRoot := mainWT.path
	header := "worktrees: " + filepath.ToSlash(mainRoot)
	mainBranch, err := mainBranchName(mainRoot, opt.main)
	if err != nil {
		return nil, "", err
	}
	header += " (landing branch: " + mainBranch + ")"

	owned := []string{}
	for _, d := range ownedDirs {
		owned = append(owned, filepath.Join(mainRoot, filepath.FromSlash(d)))
	}
	isClientManaged := func(p string) bool {
		for _, d := range opt.clientManaged {
			if within(p, d) {
				return true
			}
		}
		return false
	}
	isOwned := func(p string) bool {
		for _, d := range owned {
			if within(p, d) {
				return true
			}
		}
		return false
	}

	// In board mode the In flight and Waiting on me cards name the branches holding work. Read
	// them from the live board in the main checkout, never from a worktree's stale copy.
	boardMode := ProjectQueue(mainRoot) == QueueBoard
	var cards []Card
	var boardErr error
	if boardMode {
		cards, boardErr = ReadCards(mainRoot)
	}
	ownedBranch := map[string]string{}

	var items []item
	checkedOut := map[string]bool{mainWT.branch: true}
	triedBranch := map[string]bool{}
	prune := false
	foundOnly := false
	registered := map[string]bool{}
	for _, wt := range list {
		registered[samePathKey(wt.path)] = true
	}
	// blocker names what makes a worktree unsafe to delete as a unit, whatever its contents.
	// For --discard, initialised submodules are no blocker: the forced removal git allows
	// is exactly what the orchestrator asked for, after checking the submodules' commits.
	blocker := func(wt worktree) string {
		if !isOwned(wt.path) {
			return "outside the agent-owned locations"
		}
		if inside(opt.cwd, wt.path) || inside(opt.root, wt.path) {
			return "the sweep is running from inside it; run it from the main checkout"
		}
		if nested := nestedWorktree(list, wt); nested != "" {
			return "contains another worktree (" + display(nested, mainRoot) + "); deal with that one first"
		}
		if !opt.discard && hasInitialisedSubmodules(wt.path) {
			// git refuses a plain removal of a worktree whose submodules were initialised;
			// unlinking first would leave a live worktree broken on every run. A tracked
			// .gitmodules alone does not block removal.
			return "has initialised submodules, which a plain git worktree remove refuses; once its work is landed and its submodules' commits are on their remotes, remove it with --discard --only"
		}
		return ""
	}
	for _, wt := range list[1:] {
		if wt.branch != "" && !wt.prunable {
			checkedOut[wt.branch] = true
		}
		if opt.only != "" {
			if samePathKey(wt.path) != samePathKey(opt.only) {
				continue
			}
			foundOnly = true
		}
		name := display(wt.path, mainRoot)
		if isOwned(wt.path) {
			ownedBranch[name] = wt.branch
		}
		active := lastActive(wt.path)
		idle := !active.IsZero() && opt.now.Sub(active) >= opt.minAge
		switch {
		case wt.bare:
			continue
		case wt.prunable:
			items = append(items, item{remove, "registration", name, "its folder is gone; git worktree prune clears it"})
			prune = true
			continue
		case isClientManaged(wt.path):
			items = append(items, item{keep, "worktree", name, codexReason})
			continue
		case wt.locked && isOwned(wt.path) && idle:
			items = append(items, item{ask, "worktree", name, "locked but idle " + age(opt.now, active) + "; unlock it (git worktree unlock), then land or remove it"})
			continue
		case wt.locked && !isOwned(wt.path):
			items = append(items, item{ask, "worktree", name, "locked, outside the agent-owned locations; find out whose it is, then unlock and remove it or keep it deliberately"})
			continue
		case wt.locked:
			items = append(items, item{keep, "worktree", name, "locked (git worktree unlock to release it)"})
			continue
		}
		if opt.discard {
			if why := blocker(wt); why != "" {
				items = append(items, item{ask, "worktree", name, "not discarded: " + why})
				continue
			}
			removed, out := discardWorktree(mainRoot, wt, name, mainBranch)
			items = append(items, out...)
			if wt.branch != "" {
				triedBranch[wt.branch] = true
				if removed {
					delete(checkedOut, wt.branch)
				}
			}
			continue
		}
		status, err := git(wt.path, "status", "--porcelain", "--untracked-files=normal")
		if err != nil {
			items = append(items, item{ask, "worktree", name, "git status failed: " + err.Error()})
			continue
		}
		if lines := workLines(wt.path, status); len(lines) > 0 {
			items = append(items, item{ask, "worktree", name, fmt.Sprintf("%d uncommitted or untracked change(s), first: %s; land or discard deliberately", len(lines), strings.TrimSpace(lines[0]))})
			continue
		}
		if !opt.landed && !merged(mainRoot, wt.head, mainBranch) {
			items = append(items, item{ask, "worktree", name, fmt.Sprintf("%s commit(s) not on %s; land it, or discard it once superseded (--discard --only)", aheadCount(mainRoot, wt.head, mainBranch), mainBranch)})
			continue
		}
		if n := reflogOnly(wt.path); n != "0" {
			items = append(items, item{ask, "worktree", name, n + " commit(s) reachable only from this worktree's reflog (committed, then moved away); removing it would lose them"})
			continue
		}
		if kept := keepworthyIgnored(wt.path); len(kept) > 0 {
			items = append(items, item{ask, "worktree", name, fmt.Sprintf("ignored file(s) that may not be regenerable, first: %s; move or delete them deliberately", kept[0])})
			continue
		}
		if why := blocker(wt); why != "" {
			if !isOwned(wt.path) {
				why = "merged and clean but " + why + "; if nobody uses it: git worktree remove " + filepath.ToSlash(wt.path)
			}
			items = append(items, item{ask, "worktree", name, why})
			continue
		}
		if opt.only == "" && active.IsZero() {
			items = append(items, item{keep, "worktree", name, "age unknown (its git state is unreadable); treated as active"})
			continue
		}
		if opt.only == "" && !idle {
			items = append(items, item{keep, "worktree", name, "active " + age(opt.now, active) + " ago; may belong to a running agent"})
			continue
		}
		// Nothing done since it was created (its HEAD reflog has one entry): an agent may be
		// reading before its first edit, so give it much longer before calling it abandoned.
		if opt.only == "" && untouched(wt.path) && opt.now.Sub(active) < untouchedAge {
			items = append(items, item{keep, "worktree", name, "no commits yet and active " + age(opt.now, active) + " ago; an agent may still be reading"})
			continue
		}
		reason := "merged into " + mainBranch + ", clean, idle " + age(opt.now, active)
		if opt.landed {
			reason = "its work is on " + mainBranch + " (a squash, or no commits of its own), clean"
		}
		if wt.branch != "" && isAgentBranch(wt.branch) {
			reason += "; its branch " + wt.branch + " goes too"
		}
		if !opt.clean {
			items = append(items, item{remove, "worktree", name, reason})
			continue
		}
		removed, out := removeWorktree(mainRoot, wt, name, reason, mainBranch, opt.landed)
		items = append(items, out...)
		if wt.branch != "" {
			// Its branch was handled (deleted, or its failure reported) with the worktree;
			// the branch pass must not try it again. On failure it stays checked out.
			triedBranch[wt.branch] = true
			if removed {
				delete(checkedOut, wt.branch)
			}
		}
	}
	if boardMode {
		items = annotate(items, ownedBranch, cards, boardErr)
	}
	if opt.only != "" {
		if !foundOnly {
			return nil, "", fmt.Errorf("--only %s: not a linked worktree of this repository", filepath.ToSlash(opt.only))
		}
		// The landing step asked for this worktree to go; anything short of that needs
		// attention, never a CLEAN verdict.
		for i := range items {
			if items[i].kind == keep {
				items[i].kind = ask
				items[i].reason += " (--only: not removed)"
			}
		}
		return items, header, nil
	}

	// Folders beside the project named like it (proj-release-0928, proj_copy): the old
	// release-copy habit. They may be deliberate, so they are noted, never judged.
	if siblings := namedLikeProject(mainRoot, registered); len(siblings) > 0 {
		shown := siblings
		if len(shown) > 5 {
			shown = shown[:5]
		}
		items = append(items, item{note, "folders", "(beside the project)", fmt.Sprintf("%d named like the project, not worktrees of it: %s; they are the user's, so ask the user before deleting any (new release copies belong in %s/)", len(siblings), strings.Join(shown, ", "), ScratchDir)})
	}

	// Folders in the agent-owned locations that git no longer registers: invisible to
	// `git worktree list`, so nothing else would ever report them.
	for _, d := range owned {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			p := filepath.Join(d, e.Name())
			if registered[samePathKey(p)] {
				continue
			}
			items = append(items, item{ask, "folder", display(p, mainRoot), "in an agent-owned location but not a registered worktree (a leftover); delete it if it holds nothing you need"})
		}
	}

	// Prune before the branch pass, so a pruned worktree's branch is free to delete.
	if prune && opt.clean {
		if _, err := git(mainRoot, "worktree", "prune"); err != nil {
			items = append(items, item{failed, "registration", "(all)", "git worktree prune: " + err.Error()})
		} else {
			for i := range items {
				if items[i].what == "registration" && items[i].kind == remove {
					items[i].kind = done
				}
			}
		}
	}

	// Local agent branches no worktree holds.
	otherLocal, otherRemote := 0, 0
	refs, err := git(mainRoot, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	if err != nil {
		return nil, "", err
	}
	for _, b := range nonEmptyLines(refs) {
		b = strings.TrimSpace(b)
		if b == mainBranch || checkedOut[b] || triedBranch[b] {
			continue
		}
		if !isAgentBranch(b) {
			otherLocal++
			continue
		}
		if !merged(mainRoot, "refs/heads/"+b, mainBranch) {
			items = append(items, item{ask, "branch", b, fmt.Sprintf("%s commit(s) not on %s; land it or re-dispatch", aheadCount(mainRoot, "refs/heads/"+b, mainBranch), mainBranch)})
			continue
		}
		if !opt.clean {
			items = append(items, item{remove, "branch", b, "merged into " + mainBranch})
			continue
		}
		if err := deleteMergedBranch(mainRoot, b, mainBranch); err != nil {
			items = append(items, item{failed, "branch", b, err.Error()})
		} else {
			items = append(items, item{done, "branch", b, "merged into " + mainBranch})
		}
	}

	// Remote agent branches: deleting them changes a shared remote, so only report.
	remotes, err := git(mainRoot, "for-each-ref", "--format=%(refname:short)", "refs/remotes/")
	if err == nil {
		for _, r := range nonEmptyLines(remotes) {
			r = strings.TrimSpace(r)
			remote, b, ok := strings.Cut(r, "/")
			if !ok || b == "HEAD" || b == mainBranch {
				continue
			}
			if !isAgentBranch(b) {
				otherRemote++
				continue
			}
			items = append(items, item{ask, "remote", r, "an agent branch on the shared remote; agent branches stay local. Unless it backs an open pull request (Codex cloud names those codex/...), deleting it is an external action for the user: git push " + remote + " --delete " + b})
		}
	}
	if otherLocal+otherRemote > 0 {
		items = append(items, item{note, "branches", "(other)", fmt.Sprintf("%d local and %d remote branch(es) have no agent prefix and are not reviewed; if agents may have made any, check them against the backlog", otherLocal, otherRemote)})
	}

	items = append(items, sweepScratch(mainRoot, opt)...)
	return items, header, nil
}

// workLines drops untracked entries that are links from `git status --porcelain` output. A
// directory pattern such as `node_modules/` does not match a symlink or junction, so git
// lists an agent's dependency link as untracked, but a link holds no work.
func workLines(dir, status string) []string {
	var out []string
	for _, l := range nonEmptyLines(status) {
		if strings.HasPrefix(l, "?? ") {
			// With -z-less porcelain, a path with special characters arrives quoted and
			// escaped; such a path fails the Lstat below and so still counts as work.
			p := strings.TrimSuffix(strings.TrimPrefix(l, "?? "), "/")
			if linkAt(filepath.Join(dir, filepath.FromSlash(p))) {
				continue
			}
		}
		out = append(out, l)
	}
	return out
}

// reflogOnly counts commits in a worktree's HEAD reflog that no branch, tag, or remote
// reaches: committed there, then moved away. Removing the worktree deletes that reflog, and
// with it the only reference to them. It returns "0" when there are none, or a count or
// "some" otherwise; an unreadable reflog is treated as "some". A candidate merge the landing
// command tested here (its message carries an Agent-Land trailer) and then rebuilt is the
// tool's own scratch commit, not work, so it is not counted.
func reflogOnly(wtPath string) string {
	out, err := git(wtPath, "reflog", "--format=%H", "HEAD")
	if err != nil {
		if strings.Contains(err.Error(), "does not have any commits") {
			return "0"
		}
		return "some"
	}
	seen := map[string]bool{}
	args := []string{"rev-list", "--format=%H%x1f%(trailers:key=Agent-Land,valueonly,separator=%x2C)"}
	for _, h := range nonEmptyLines(out) {
		h = strings.TrimSpace(h)
		if !seen[h] {
			seen[h] = true
			args = append(args, h)
		}
	}
	if len(seen) == 0 {
		return "0"
	}
	args = append(args, "--not", "--branches", "--tags", "--remotes")
	list, err := git(wtPath, args...)
	if err != nil {
		return "some"
	}
	n := 0
	for _, l := range nonEmptyLines(list) {
		// --format prints a "commit <sha>" header line, then the formatted line.
		if strings.HasPrefix(l, "commit ") {
			continue
		}
		if _, landing, _ := strings.Cut(l, unitSep); strings.TrimSpace(landing) == "" {
			n++
		}
	}
	return fmt.Sprint(n)
}

// unitSep separates fields in the --format reflogOnly asks for (%x1f).
const unitSep = string(rune(0x1f))

// keepworthyNames are ignored files and folders that are often irreplaceable (secrets,
// keys, local databases). Everything else ignored in an agent's merged worktree is treated
// as regenerable: dependencies, build output, caches, logs.
var keepworthyNames = []string{
	".env", ".env.*", "*.pem", "*.key", "*.p12", "*.pfx", "*.jks", "*.keystore", "id_rsa*",
	"id_ed25519*", "id_ecdsa*", "*.sqlite", "*.sqlite3", "*.db", "*secret*", "*credential*",
	"*.local", "*.local.*",
}

// keepworthyIgnored lists ignored entries in a worktree whose names suggest they cannot be
// regenerated. Git collapses a wholly ignored folder into one entry, so a secret inside an
// ignored dependency folder is not seen; only names at the level git reports are checked.
func keepworthyIgnored(wtPath string) []string {
	out, err := git(wtPath, "status", "--porcelain", "--ignored=matching", "--untracked-files=normal")
	if err != nil {
		return []string{"(git status --ignored failed: " + err.Error() + ")"}
	}
	var kept []string
	for _, l := range nonEmptyLines(out) {
		if !strings.HasPrefix(l, "!! ") {
			continue
		}
		p := strings.TrimSuffix(strings.TrimPrefix(l, "!! "), "/")
		if linkAt(filepath.Join(wtPath, filepath.FromSlash(p))) {
			continue
		}
		base := strings.ToLower(filepath.Base(filepath.FromSlash(strings.Trim(p, `"`))))
		for _, pat := range keepworthyNames {
			if ok, _ := filepath.Match(pat, base); ok {
				kept = append(kept, p)
				break
			}
		}
	}
	return kept
}

// untouched reports whether every entry in a worktree's HEAD reflog is the commit it was
// created at: no commit and no move since. (Creation itself writes two entries, the second
// a `reset: moving to HEAD` at the same commit.) Unlike comparing with the landing branch's
// tip, this stays true while other writers land and main moves on.
func untouched(wtPath string) bool {
	out, err := git(wtPath, "reflog", "--format=%H", "HEAD")
	if err != nil {
		return false
	}
	seen := map[string]bool{}
	for _, h := range nonEmptyLines(out) {
		seen[strings.TrimSpace(h)] = true
	}
	return len(seen) <= 1
}

// namedLikeProject lists folders beside the main checkout whose names start with its name
// followed by '-', '_' or '.', leaving out registered worktrees (reported on their own).
func namedLikeProject(mainRoot string, registered map[string]bool) []string {
	base := filepath.Base(mainRoot)
	entries, err := os.ReadDir(filepath.Dir(mainRoot))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() || len(n) <= len(base) || !strings.EqualFold(n[:len(base)], base) || !strings.ContainsRune("-_.", rune(n[len(base)])) {
			continue
		}
		if registered[samePathKey(filepath.Join(filepath.Dir(mainRoot), n))] {
			continue
		}
		out = append(out, n)
	}
	return out
}

// hasInitialisedSubmodules reports whether a worktree ever had a submodule initialised in it:
// its admin folder (where its .git file points) holds modules/. That is what makes
// `git worktree remove` refuse, and it keeps refusing after `submodule deinit`, which leaves
// modules/ in place. A tracked .gitmodules in a worktree that never initialised one does not.
func hasInitialisedSubmodules(wtPath string) bool {
	data, err := os.ReadFile(filepath.Join(wtPath, ".git"))
	if err != nil {
		return false
	}
	admin := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:"))
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(wtPath, admin)
	}
	info, err := os.Stat(filepath.Join(admin, "modules"))
	return err == nil && info.IsDir()
}

// inside reports whether path equals dir or lies within it.
func inside(path, dir string) bool {
	if path == "" {
		return false
	}
	return samePathKey(path) == samePathKey(dir) || within(path, dir)
}

// nestedWorktree returns the path of another registered worktree inside wt, if any:
// removing wt would delete that one's files too.
func nestedWorktree(list []worktree, wt worktree) string {
	for _, other := range list {
		if samePathKey(other.path) != samePathKey(wt.path) && within(other.path, wt.path) {
			return other.path
		}
	}
	return ""
}

// deleteMergedBranch deletes a local branch only if its tip is merged into the landing
// branch, and only if it still points where it was checked, whatever the main checkout has
// checked out (`git branch -d` would compare against HEAD instead).
func deleteMergedBranch(root, branch, mainBranch string) error {
	sha, err := git(root, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return fmt.Errorf("cannot resolve %s: %s", branch, err)
	}
	sha = strings.TrimSpace(sha)
	if !merged(root, sha, mainBranch) {
		return fmt.Errorf("not merged into %s; left in place", mainBranch)
	}
	if _, err := git(root, "update-ref", "-d", "refs/heads/"+branch, sha); err != nil {
		return fmt.Errorf("git update-ref -d: %s", err)
	}
	return nil
}

// discardWorktree removes an agent-owned worktree and its agent branch whatever they hold:
// the orchestrator's explicit decision for a task superseded by a redo that has landed.
// Links inside are removed as links first, so the forced removal cannot delete through them.
func discardWorktree(mainRoot string, wt worktree, name, mainBranch string) (bool, []item) {
	status, _ := git(wt.path, "status", "--porcelain", "--untracked-files=normal")
	reason := fmt.Sprintf("discarded as superseded: %s commit(s) not on %s, %d uncommitted or untracked change(s)",
		aheadCount(mainRoot, wt.head, mainBranch), mainBranch, len(workLines(wt.path, status)))
	var items []item
	unlinked, err := unlinkUntracked(wt.path)
	for _, l := range unlinked {
		items = append(items, item{done, "link", display(l, mainRoot), "removed the link itself before the worktree, so removal cannot delete through it"})
	}
	if err != nil {
		return false, append(items, item{failed, "worktree", name, "removing links: " + err.Error()})
	}
	if _, err := git(mainRoot, "worktree", "remove", "--force", wt.path); err != nil {
		return false, append(items, item{failed, "worktree", name, "git worktree remove --force: " + err.Error()})
	}
	items = append(items, item{done, "worktree", name, reason})
	if wt.branch != "" && isAgentBranch(wt.branch) {
		if _, err := git(mainRoot, "update-ref", "-d", "refs/heads/"+wt.branch, wt.head); err != nil {
			items = append(items, item{failed, "branch", wt.branch, "git update-ref -d: " + err.Error()})
		} else {
			items = append(items, item{done, "branch", wt.branch, "discarded with its worktree"})
		}
	} else if wt.branch != "" {
		items = append(items, item{ask, "branch", wt.branch, "left behind by a discarded worktree; it has no agent prefix, so it is yours to delete (git branch -D " + wt.branch + ") or keep"})
	}
	return true, items
}

func removeWorktree(mainRoot string, wt worktree, name, reason, mainBranch string, landed bool) (bool, []item) {
	var items []item
	unlinked, err := unlinkUntracked(wt.path)
	for _, l := range unlinked {
		items = append(items, item{done, "link", display(l, mainRoot), "removed the link itself before the worktree, so removal cannot delete through it"})
	}
	if err != nil {
		return false, append(items, item{failed, "worktree", name, "removing links: " + err.Error()})
	}
	if _, err := git(mainRoot, "worktree", "remove", wt.path); err != nil {
		return false, append(items, item{failed, "worktree", name, "git worktree remove: " + err.Error()})
	}
	items = append(items, item{done, "worktree", name, reason})
	if wt.branch != "" && isAgentBranch(wt.branch) {
		var err error
		if landed {
			// Its work reached main another way; delete it only at the commit checked.
			if _, gerr := git(mainRoot, "update-ref", "-d", "refs/heads/"+wt.branch, wt.head); gerr != nil {
				err = fmt.Errorf("git update-ref -d: %s", gerr)
			}
		} else {
			err = deleteMergedBranch(mainRoot, wt.branch, mainBranch)
		}
		if err != nil {
			items = append(items, item{failed, "branch", wt.branch, err.Error()})
		} else {
			items = append(items, item{done, "branch", wt.branch, "its worktree was removed"})
		}
	} else if wt.branch != "" {
		items = append(items, item{ask, "branch", wt.branch, "left behind by a removed worktree; it has no agent prefix, so it is yours to delete (git branch -d " + wt.branch + ") or keep"})
	}
	return true, items
}

// unlinkUntracked removes every symlink or junction under dir that git does not track, as
// the link itself, never its target. Tracked symlinks are left for git, which removes them as
// links. Go reports a Windows junction as an irregular file and does not walk into it.
func unlinkUntracked(dir string) ([]string, error) {
	tracked := map[string]bool{}
	if out, err := git(dir, "ls-files", "-s"); err == nil {
		for _, line := range nonEmptyLines(out) {
			meta, path, ok := strings.Cut(line, "\t")
			if ok && strings.HasPrefix(meta, "120000 ") {
				tracked[samePathKey(filepath.Join(dir, filepath.FromSlash(path)))] = true
			}
		}
	}
	var links []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != dir && isLink(d.Type()) && linkAt(p) && !tracked[samePathKey(p)] {
			links = append(links, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, l := range links {
		if err := os.Remove(l); err != nil {
			return removed, fmt.Errorf("%s: %w", l, err)
		}
		removed = append(removed, l)
	}
	return removed, nil
}

func isLink(m fs.FileMode) bool { return m&(fs.ModeSymlink|fs.ModeIrregular) != 0 }

// linkAt reports whether p is a symlink or junction. Go reports every Windows reparse point it
// does not recognise as irregular, including cloud placeholder files (OneDrive), which are real
// data; only an entry Readlink can resolve is treated as a link.
func linkAt(p string) bool {
	info, err := os.Lstat(p)
	if err != nil || !isLink(info.Mode()) {
		return false
	}
	_, err = os.Readlink(p)
	return err == nil
}

func sweepScratch(mainRoot string, opt options) []item {
	dir := filepath.Join(mainRoot, ScratchDir)
	info, err := os.Lstat(dir)
	if err != nil {
		return nil
	}
	if linkAt(dir) || !info.IsDir() {
		return []item{{ask, "scratch", ScratchDir, "is a link or not a folder; the sweep will not delete through it"}}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	if out, err := git(mainRoot, "ls-files", "--", ScratchDir); err == nil && strings.TrimSpace(out) != "" {
		return []item{{ask, "scratch", ScratchDir, "git tracks files in it; scratch copies must be gitignored, so it is left alone"}}
	}
	if _, err := git(mainRoot, "check-ignore", "-q", ScratchDir+"/x"); err != nil {
		return []item{{ask, "scratch", ScratchDir, "not gitignored; add " + ScratchDir + "/ to .gitignore so copies never get committed"}}
	}
	var items []item
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		name := display(p, mainRoot)
		if holdsGit(p) {
			// A worktree or clone made where an archive copy belongs can hold commits and
			// edits nobody landed; never delete it as scratch.
			items = append(items, item{ask, "scratch", name, "a git checkout (worktree or clone), not an archive copy; land its work, then remove it with git"})
			continue
		}
		placed := opt.placed
		if placed == nil {
			placed = placedAt
		}
		active := scratchActive(p, placed)
		if active.IsZero() {
			items = append(items, item{keep, "scratch", name, "age unknown; treated as in use"})
			continue
		}
		if opt.now.Sub(active) < opt.minAge {
			items = append(items, item{keep, "scratch", name, "active " + age(opt.now, active) + " ago; may be in use"})
			continue
		}
		reason := "scratch copy idle " + age(opt.now, active)
		if !opt.clean {
			items = append(items, item{remove, "scratch", name, reason})
			continue
		}
		if err := removeTree(p); err != nil {
			items = append(items, item{failed, "scratch", name, err.Error()})
		} else {
			items = append(items, item{done, "scratch", name, reason})
		}
	}
	return items
}

// scratchWalkCap bounds how many entries scratchActive inspects; a copy larger than that
// with nothing recent among them is judged by what was seen.
const scratchWalkCap = 200000

// scratchActive is the newest time anything in the entry was modified or placed, so a
// release still installing or testing deep inside it reads as active, and so does a copy
// just extracted from an archive whose modification times are the commit's. Links are not
// followed and their own timestamps are skipped: a link's time is when it was made, not when
// anything used it.
func scratchActive(p string, placed func(fs.FileInfo) time.Time) time.Time {
	info, err := os.Lstat(p)
	if err != nil {
		return time.Time{}
	}
	newest := time.Time{}
	note := func(fi fs.FileInfo) {
		for _, t := range []time.Time{fi.ModTime(), placed(fi)} {
			if t.After(newest) {
				newest = t
			}
		}
	}
	note(info)
	if !info.IsDir() {
		return newest
	}
	seen := 0
	filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil || isLink(d.Type()) {
			return nil
		}
		if seen++; seen > scratchWalkCap {
			return filepath.SkipAll
		}
		if di, err := d.Info(); err == nil {
			note(di)
		}
		return nil
	})
	return newest
}

// holdsGit reports whether a scratch entry is, or contains, a git checkout: an entry named
// .git anywhere inside (a clone's folder or a worktree's file), not following links.
func holdsGit(p string) bool {
	found := false
	filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil || isLink(d.Type()) {
			return nil
		}
		if d.Name() == ".git" {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// removeTree deletes a scratch entry: links first, as links, then the rest. Read-only files
// (common in copied dependency trees on Windows) are made writable and retried once.
func removeTree(p string) error {
	info, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if isLink(info.Mode()) || !info.IsDir() {
		return os.Remove(p)
	}
	var links []string
	filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err == nil && q != p && isLink(d.Type()) && linkAt(q) {
			links = append(links, q)
		}
		return nil
	})
	for _, l := range links {
		if err := os.Remove(l); err != nil {
			return fmt.Errorf("%s: %w", l, err)
		}
	}
	if err := os.RemoveAll(p); err == nil {
		return nil
	}
	filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err == nil {
			os.Chmod(q, 0o777)
		}
		return nil
	})
	return os.RemoveAll(p)
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}
