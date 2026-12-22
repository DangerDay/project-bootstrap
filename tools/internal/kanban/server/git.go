package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/autoland"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

// The git poller (contract sections 4.2 and 5.1, design section 5) watches each In flight card's
// branch: commits ahead of the main branch, files changed, uncommitted edits in its worktree,
// and whether it has been merged. A card whose branch is fully merged into main is landed, as
// `land --commit` would, by actor git. It only reads: no command here writes to the repository.

// gitView is what git.activity reports for a card.
type gitView struct {
	Branch       string `json:"branch"`
	Ahead        int    `json:"ahead"`
	FilesChanged int    `json:"files_changed"`
	Merged       bool   `json:"merged"`
}

// gitCard is the poller's memory of one In flight card.
type gitCard struct {
	branch    string
	key       string // branch tip and main tip the cached counts belong to
	tip       string
	ahead     int
	committed []string
	merged    bool
	seenAhead bool
	aheadMain string // main's tip at the last poll that saw the branch ahead
	landTried string // the tip auto-land already decided on, so it is not retried
	tipTime   time.Time
	touched   time.Time
	emitted   *gitView
}

type leftoverState struct {
	paths []string
}

const (
	maxDirtyStat     = 300
	maxLeftoverPaths = 20
)

// runGit runs a read-only git command in dir. GIT_OPTIONAL_LOCKS=0 stops git status from
// refreshing the index, so looking never counts as activity and never takes index.lock.
func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	hideWindow(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), errors.New(msg)
	}
	return out.String(), nil
}

// mainBranch is the branch work lands on: origin's HEAD, else main, else master.
func mainBranch(root string) (string, string, bool) {
	tip := func(b string) (string, bool) {
		out, err := runGit(root, "rev-parse", "--verify", "--quiet", "refs/heads/"+b+"^{commit}")
		return strings.TrimSpace(out), err == nil && strings.TrimSpace(out) != ""
	}
	if out, err := runGit(root, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if b := strings.TrimPrefix(strings.TrimSpace(out), "origin/"); b != "" {
			if t, ok := tip(b); ok {
				return b, t, true
			}
		}
	}
	for _, b := range []string{"main", "master"} {
		if t, ok := tip(b); ok {
			return b, t, true
		}
	}
	return "", "", false
}

// branchWorktrees maps each checked-out branch to its worktree folder.
func branchWorktrees(root string) map[string]string {
	out, err := runGit(root, "worktree", "list", "--porcelain")
	m := map[string]string{}
	if err != nil {
		return m
	}
	var path string
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		key, val, _ := strings.Cut(line, " ")
		switch key {
		case "worktree":
			path = filepath.Clean(filepath.FromSlash(val))
		case "branch":
			m[strings.TrimPrefix(val, "refs/heads/")] = path
		}
	}
	return m
}

// okBranch refuses branch names that are not plain refs, so a card's text never reaches git as
// an option or a revision range.
func okBranch(b string) bool {
	if b == "" || strings.HasPrefix(b, "-") || strings.Contains(b, "..") {
		return false
	}
	for _, r := range b {
		if r <= ' ' || r == 0x7f || strings.ContainsRune(`~^:?*[\`, r) {
			return false
		}
	}
	return true
}

func nulList(out string) []string {
	var list []string
	for _, p := range strings.Split(out, "\x00") {
		if p = strings.TrimSpace(p); p != "" {
			list = append(list, p)
		}
	}
	return list
}

// dirtyFiles lists the worktree's uncommitted paths with the newest change time among them.
func dirtyFiles(wt string) ([]string, time.Time) {
	out, err := runGit(wt, "status", "--porcelain=v1", "-z")
	if err != nil {
		return nil, time.Time{}
	}
	var paths []string
	var newest time.Time
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 4 {
			continue
		}
		status, p := f[:2], f[3:]
		if status[0] == 'R' || status[0] == 'C' {
			i++ // the source path of a rename or copy follows
		}
		paths = append(paths, p)
		if len(paths) <= maxDirtyStat {
			if info, err := os.Stat(filepath.Join(wt, filepath.FromSlash(p))); err == nil && info.ModTime().After(newest) {
				newest = info.ModTime()
			}
		}
	}
	return paths, newest
}

func (s *server) gitLoop() {
	for {
		s.pollGit()
		s.pollBranches()
		if !s.sleep(s.iv.git) {
			return
		}
	}
}

// pollGit looks at every In flight card that names a branch, and finds the branch of one that
// names none (branchfind.go). With neither it runs no git at all.
func (s *server) pollGit() {
	sn, err := s.st.Snapshot()
	if err != nil {
		return
	}
	cards := map[int]string{}
	for _, id := range sn.Board.Lanes.InFlight {
		if c := sn.Cards[id]; c != nil && c.Branch != nil && okBranch(*c.Branch) {
			cards[id] = *c.Branch
		}
	}
	s.trackMu.Lock()
	for id, g := range s.gitState {
		if cards[id] != g.branch {
			delete(s.gitState, id)
		}
	}
	s.trackMu.Unlock()
	if _, err := exec.LookPath("git"); err != nil {
		return
	}
	s.findBranches(sn, s.st.Root())
	if len(cards) == 0 {
		return
	}
	root := s.st.Root()
	main, mainTip, ok := mainBranch(root)
	if !ok {
		return
	}
	wts := branchWorktrees(root)
	ids := make([]int, 0, len(cards))
	for id := range cards {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		select {
		case <-s.quit:
			return
		default:
		}
		s.pollCard(id, cards[id], root, main, mainTip, wts[cards[id]])
	}
}

func (s *server) pollCard(id int, branch, root, main, mainTip, wt string) {
	out, err := runGit(root, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")
	tip := strings.TrimSpace(out)
	if err != nil || tip == "" {
		s.landGone(id, branch, root, main, mainTip)
		return // not created yet, or gone
	}
	s.trackMu.Lock()
	g := s.gitState[id]
	if g == nil {
		g = &gitCard{branch: branch}
		s.gitState[id] = g
	}
	cached := *g
	s.trackMu.Unlock()

	if key := tip + " " + mainTip; key != cached.key {
		n, err := runGit(root, "rev-list", "--count", "refs/heads/"+main+".."+tip)
		if err != nil {
			return
		}
		cached.ahead, _ = strconv.Atoi(strings.TrimSpace(n))
		names, _ := runGit(root, "diff", "--name-only", "-z", "refs/heads/"+main+"..."+tip)
		cached.committed = nulList(names)
		cached.tip = tip
		cached.tipTime = time.Time{}
		if cached.ahead > 0 {
			cached.seenAhead = true
			cached.aheadMain = mainTip
			if ct, err := runGit(root, "log", "-1", "--format=%ct", tip); err == nil {
				if sec, err := strconv.ParseInt(strings.TrimSpace(ct), 10, 64); err == nil {
					cached.tipTime = time.Unix(sec, 0)
				}
			}
		}
		// Ahead 0 is both "no commits yet" and "merged". A branch that once had commits, or
		// whose reflog shows it moved after it was created, was merged.
		cached.merged = cached.ahead == 0 && (cached.seenAhead || reflogMoved(root, branch))
		cached.key = key
	}

	files := map[string]bool{}
	for _, p := range cached.committed {
		files[p] = true
	}
	activity := cached.tipTime
	if wt != "" {
		dirty, newest := dirtyFiles(wt)
		for _, p := range dirty {
			files[p] = true
		}
		if newest.After(activity) {
			activity = newest
		}
	}
	if now := s.now(); activity.After(now) {
		activity = now
	}
	view := gitView{Branch: branch, Ahead: cached.ahead, FilesChanged: len(files), Merged: cached.merged}
	emit := cached.emitted == nil || *cached.emitted != view
	touch := !activity.IsZero() && activity.After(cached.touched)
	if emit {
		v := view
		cached.emitted = &v
	}
	if touch {
		cached.touched = activity
	}
	s.trackMu.Lock()
	if cur := s.gitState[id]; cur != nil && cur.branch == branch {
		*cur = cached
	}
	s.trackMu.Unlock()

	if touch {
		if err := s.st.Touch(actor("server"), id, activity); err != nil {
			s.log.Debug("git touch", "card", id, "err", err)
		}
	}
	if emit {
		if _, err := s.st.Emit(actor("server"), "git.activity", id, map[string]any{"branch": view.Branch,
			"ahead": view.Ahead, "files_changed": view.FilesChanged, "merged": view.Merged}); err != nil {
			s.log.Debug("git.activity", "card", id, "err", err)
		}
	}
	if cached.merged && branch != main && cached.landTried != tip {
		own, touched, known := landCheck(root, branch, tip, cached)
		s.autoLand(id, branch, tip, main, cached.aheadMain, own, touched, known)
	}
}

// landCheck looks at a branch whose tip is on main. own reports work of its own: the poller saw
// it ahead of main, or its reflog has commits made on it (a branch only fast-forwarded to main
// has none). touched reports whether that work changed .agent-kanban/, the landing rule's check:
// the diff since it forked from main as the last poll that saw it ahead knew main, else its own
// commits from the reflog. known is false when git cannot tell.
func landCheck(root, branch, tip string, g gitCard) (own, touched, known bool) {
	if g.aheadMain != "" {
		if touched, ok := boardDiff(root, g.aheadMain, tip); ok {
			return true, touched, true
		}
	}
	commits := ownCommits(root, branch)
	if len(commits) == 0 {
		return g.seenAhead, false, false
	}
	args := append([]string{"log", "--no-walk", "--format=", "--name-only"}, commits...)
	out, err := runGit(root, append(args, "--", store.DirName+"/")...)
	if err != nil {
		return true, false, false
	}
	return true, strings.TrimSpace(out) != "", true
}

// boardDiff is the landing rule's check, `git diff --name-only <main>...<tip> -- .agent-kanban/`:
// whether the branch changed the board since it forked from main. The pathspec is relative to
// the board's folder, so a board in a monorepo subfolder is checked where it is.
func boardDiff(root, main, tip string) (touched, ok bool) {
	out, err := runGit(root, "diff", "--name-only", "-z", main+"..."+tip, "--", store.DirName+"/")
	return len(nulList(out)) > 0, err == nil
}

// ownCommitsMax bounds how many reflog commits landCheck reads.
const ownCommitsMax = 100

// ownCommits are the commits made on the branch itself, from its reflog: commit, amend, and
// cherry-pick entries. Merge commits and fast-forwards bring in other work, so they are left out.
func ownCommits(root, branch string) []string {
	out, err := runGit(root, "reflog", "show", "--format=%H %gs", "refs/heads/"+branch, "--")
	if err != nil {
		return nil
	}
	var list []string
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		sha, subject, _ := strings.Cut(strings.TrimSpace(line), " ")
		if sha == "" || strings.HasPrefix(subject, "commit (merge)") {
			continue
		}
		if strings.HasPrefix(subject, "commit") || strings.HasPrefix(subject, "cherry-pick") {
			list = append(list, sha)
		}
		if len(list) == ownCommitsMax {
			break
		}
	}
	return list
}

// landGone lands a card whose branch was merged and then deleted between two polls, as the
// landing sweep does right after a merge. It needs the tip the poller last saw while the branch
// was ahead, on main now; the commits are still there, so the landing rule's diff still works.
func (s *server) landGone(id int, branch, root, main, mainTip string) {
	s.trackMu.Lock()
	var g gitCard
	if cur := s.gitState[id]; cur != nil && cur.branch == branch {
		g = *cur
	}
	s.trackMu.Unlock()
	if g.tip == "" || g.aheadMain == "" || g.landTried == g.tip {
		return
	}
	if _, err := runGit(root, "merge-base", "--is-ancestor", g.tip, mainTip); err != nil {
		return // not on main: discarded, or the repository cannot tell
	}
	touched, known := boardDiff(root, g.aheadMain, g.tip)
	s.autoLand(id, branch, g.tip, main, g.aheadMain, true, touched, known)
}

// autoLand lands card id now that its branch is fully merged into main: its tip is an ancestor of
// main's tip, the branch is not main, and it has work of its own. It records the branch tip, which
// is on main by definition and the same whenever the poller notices, as a `land` that races it
// does. Like the landing rule it refuses a branch whose own work touches .agent-kanban/, and says
// so on the card once. When git cannot tell, it leaves the card for a manual land. LandMerged
// rechecks the card under the board lock, so a manual land, requeue, or new dispatch that got
// there first wins. A landing into Review then records its git summary (autoland.Record), with
// pre, main's tip when the poller last saw the branch ahead, as main before the merge.
func (s *server) autoLand(id int, branch, tip, main, pre string, own, touched, known bool) {
	switch {
	case !own:
		// A branch fast-forwarded to main with nothing of its own: not a landing.
	case !known:
		s.log.Debug("auto-land: cannot tell what the branch changed", "card", id, "branch", branch)
	case touched:
		note := fmt.Sprintf("branch %s is merged into %s but touches %s/; not landed automatically. "+
			"Check the board files on %s, then land by hand", branch, main, store.DirName, main)
		if err := s.st.Note(actor("git"), id, note, ""); err != nil {
			s.log.Debug("auto-land note", "card", id, "err", err)
			return
		}
	default:
		v, err := s.st.LandMerged(actor("git"), id, branch, tip)
		if err != nil {
			s.log.Debug("auto-land", "card", id, "err", err)
			return // retried on the next poll
		}
		if v != nil {
			s.log.Info("auto-landed", "card", id, "branch", branch, "commit", tip)
			ctx, cancel := context.WithTimeout(context.Background(), autoland.Wait)
			autoland.Record(ctx, s.st, v, tip, pre)
			cancel()
		}
	}
	s.trackMu.Lock()
	if cur := s.gitState[id]; cur != nil && cur.branch == branch {
		cur.landTried = tip
	}
	s.trackMu.Unlock()
}

// reflogMoved reports whether the branch's reflog has more than its creation entry.
func reflogMoved(root, branch string) bool {
	out, err := runGit(root, "reflog", "show", "--format=%H", "-n", "2", "refs/heads/"+branch, "--")
	return err == nil && len(nulList(strings.ReplaceAll(out, "\n", "\x00"))) >= 2
}

func (s *server) leftoverLoop() {
	for {
		s.computeLeftovers()
		t := time.NewTimer(s.iv.leftovers)
		select {
		case <-s.quit:
			t.Stop()
			return
		case <-t.C:
			s.refreshCommitURL()
		case <-s.kick:
			t.Stop()
			// Let a burst of lane changes settle before running git.
			if !s.sleep(s.iv.tail * 8) {
				return
			}
		}
	}
}

// refreshCommitURL rereads origin's commit link template; the remote rarely changes, so it is
// read at start and then once per leftover interval.
func (s *server) refreshCommitURL() {
	u := originCommitURL(s.st.Root())
	s.trackMu.Lock()
	s.commitURL = u
	s.trackMu.Unlock()
}

// shownPaths caps a leftover list for the header and the worktree.leftovers event; the count
// stays exact.
func shownPaths(paths []string) []string {
	if len(paths) > maxLeftoverPaths {
		paths = paths[:maxLeftoverPaths]
	}
	return append([]string{}, paths...)
}

// kickLeftovers asks for a leftover recount soon, as after a card leaves In flight.
func (s *server) kickLeftovers() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// computeLeftovers counts agent worktrees and branches no card holds, for the header. A
// worktree active within the dispatch grace is skipped: its card may not name its branch yet.
func (s *server) computeLeftovers() {
	list, err := worktrees.Leftovers(s.st.Root())
	if err != nil && !errors.Is(err, worktrees.ErrNoBoard) {
		s.log.Debug("leftovers", "err", err)
	}
	now := s.now()
	paths := []string{}
	for _, l := range list {
		if l.Kind == "worktree" && !l.Active.IsZero() && now.Sub(l.Active) < s.iv.grace {
			continue
		}
		paths = append(paths, l.Name)
	}
	sort.Strings(paths)
	s.trackMu.Lock()
	changed := strings.Join(paths, "\x00") != strings.Join(s.leftovers.paths, "\x00")
	s.leftovers.paths = paths
	s.trackMu.Unlock()
	if changed {
		if _, err := s.st.Emit(actor("server"), "worktree.leftovers", 0,
			map[string]any{"count": len(paths), "paths": shownPaths(paths)}); err != nil {
			s.log.Debug("worktree.leftovers", "err", err)
		}
	}
}

// statusPhase is the header's phase: the first "Phase:" line of docs/STATUS.md or STATUS.md,
// else that file's first heading.
func statusPhase(root string) string {
	for _, name := range []string{"docs/STATUS.md", "STATUS.md"} {
		f, err := os.Open(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			continue
		}
		buf := make([]byte, 64<<10)
		n, _ := f.Read(buf)
		f.Close()
		heading := ""
		for _, line := range strings.Split(string(buf[:n]), "\n") {
			t := strings.TrimSpace(line)
			plain := strings.TrimLeft(t, "-*>_ ")
			if lower := strings.ToLower(plain); strings.HasPrefix(lower, "phase:") || strings.HasPrefix(lower, "phase**:") {
				_, rest, _ := strings.Cut(plain, ":")
				return clip(strings.Trim(strings.TrimSpace(rest), "*_ "))
			}
			if heading == "" && strings.HasPrefix(t, "#") {
				heading = strings.TrimSpace(strings.TrimLeft(t, "#"))
			}
		}
		return clip(heading)
	}
	return ""
}

func clip(s string) string {
	s = store.OneLine(s)
	if r := []rune(s); len(r) > 80 {
		return string(r[:80])
	}
	return s
}
