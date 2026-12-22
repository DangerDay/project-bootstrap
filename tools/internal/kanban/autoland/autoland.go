// Package autoland lands merged cards at once (CONTRACT.md section 4.2, auto-land), where the
// server's git poller lands them within its 10 s tick. Board reads and hooks call Check first, so
// no read shows a merged card still In flight, and an agent spawned right after a merge finds that
// work landed: its blocker done, its brief naming what landed. land calls Tip, so a land that
// races the poller records the same commit. It reads refs and reflogs from files and runs git
// only when main's tip or the In flight branches changed since the last check. It lands as the
// poller does: LandMerged, actor git, the branch tip. The poller stays the backstop.
package autoland

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

const (
	// Wait bounds one check's git calls together.
	Wait = time.Second
	// cacheFile is runtime/autoland.json: what the last completed check saw.
	cacheFile = "autoland.json"
	// ownCommitsMax bounds the reflog commits read for one branch, as the poller does.
	ownCommitsMax = 100
)

// gitCalls counts git processes started, for tests.
var gitCalls atomic.Int64

// cache is runtime/autoland.json.
type cache struct {
	Schema int    `json:"schema"`
	Main   string `json:"main"`  // "<branch> <sha>": main and its tip
	Cards  string `json:"cards"` // "<id>:<branch>,...": the In flight tasks with a branch
}

// AfterTool is the main session's PostToolUse check. It reads only main's tip, from files, and
// takes a snapshot and runs Check only when main moved since the last check: the main session
// merged, or saw an agent merge.
func AfterTool(st *store.Store) bool {
	r, ok := findRepo(st.Root())
	if !ok {
		return false
	}
	main, sha := r.mainTip()
	if sha == "" {
		return false
	}
	var c cache
	if st.ReadRuntime(cacheFile, &c) == nil && c.Schema == 1 && c.Main == main+" "+sha {
		return false
	}
	sn, err := st.Snapshot()
	if err != nil {
		return false
	}
	return Check(st, sn)
}

// Check lands, as the git poller would, every In flight task whose branch is merged into main,
// when main's tip or the In flight branches changed since the last completed check, and reports
// whether it landed any; a caller holding sn then takes a fresh snapshot. Nothing changed costs a
// few file reads and no git. A check cut short by Wait is not recorded, so the next one retries.
func Check(st *store.Store, sn *store.Snapshot) bool {
	r, ok := findRepo(sn.Root)
	if !ok {
		return false
	}
	main, sha := r.mainTip()
	if sha == "" {
		return false
	}
	cards := inFlight(sn)
	now := cache{Schema: 1, Main: main + " " + sha, Cards: cards.key()}
	var c cache
	if st.ReadRuntime(cacheFile, &c) == nil && c == now {
		return false
	}
	landed, done := r.land(st, main, sha, cards)
	if done {
		st.WriteRuntime(cacheFile, now)
	}
	return landed
}

// Tip is what the poller would land card v with: for an In flight task whose branch is not main,
// is merged into main, has commits of its own in its reflog, and whose own commits leave
// .agent-kanban/ alone, the branch tip and the branch; for a branch deleted after its merge, the
// tip main's reflog recovers (recovered). ok is false otherwise and when git cannot tell within
// ctx.
func Tip(ctx context.Context, root string, v *store.View) (tip, branch string, ok bool) {
	c := v.Card
	if v.Lane != store.InFlight || c.Kind != store.KindTask || c.Branch == nil || !plainBranch(*c.Branch) {
		return "", "", false
	}
	r, found := findRepo(root)
	if !found {
		return "", "", false
	}
	branch = *c.Branch
	main, sha := r.mainTip()
	if sha == "" || main == branch {
		return "", "", false
	}
	if _, err := exec.LookPath("git"); err != nil {
		return "", "", false
	}
	if tip = r.ref("refs/heads/" + branch); tip == "" {
		if tip, ok = r.recovered(ctx, main, sha, flying{c.ID, branch, startedOf(c)}); !ok {
			return "", "", false
		}
		return tip, branch, true
	}
	if _, err := r.git(ctx, "merge-base", "--is-ancestor", tip, sha); err != nil {
		return "", "", false
	}
	if !r.ownWork(ctx, branch) {
		return "", "", false
	}
	return tip, branch, true
}

// Record keeps on card v, just landed into Review at tip, what its landing brought into main
// (store.RecordLanding: the page's git summary, through restarts). Main's tip before the merge
// comes from main's reflog entry for the branch's merge since the card started, else from pre
// (the poller's memory of main while the branch was ahead), else from the merge commit on main's
// first-parent line that brought tip in. Nothing is recorded when none tells within ctx: a
// landing never waits on, or fails for, its summary.
func Record(ctx context.Context, st *store.Store, v *store.View, tip, pre string) bool {
	if v == nil || v.Lane != store.Review {
		return false
	}
	r, ok := findRepo(st.Root())
	if !ok || !commitRE.MatchString(tip) {
		return false
	}
	if _, err := exec.LookPath("git"); err != nil {
		return false
	}
	branch := deref(v.Card.Branch)
	main, mainSha := r.mainTip()
	base := ""
	if plainBranch(branch) {
		if e, ok := r.mergeEntry(main, branch, startedOf(v.Card)); ok {
			base = e.old
		}
	}
	if base == "" && commitRE.MatchString(pre) {
		base = pre
	}
	if base == "" && mainSha != "" {
		base = r.mergedBy(ctx, tip, mainSha)
	}
	if base == "" {
		return false
	}
	return r.record(ctx, st, v.Card.ID, branch, base, tip)
}

// RecordCommit is Record for a landing by a commit land was given: a squash, a rebase's last
// commit, or a commit for a card with no merged branch. When the branch's merge does not tell
// (Record), the summary is that commit against its first parent.
func RecordCommit(ctx context.Context, st *store.Store, v *store.View, commit string) bool {
	if Record(ctx, st, v, commit, "") {
		return true
	}
	if v == nil || v.Lane != store.Review || !commitRE.MatchString(commit) || ctx.Err() != nil {
		return false
	}
	r, ok := findRepo(st.Root())
	if !ok {
		return false
	}
	return r.record(ctx, st, v.Card.ID, deref(v.Card.Branch), commit+"^", commit)
}

// record counts what base..tip brought (commits, and files changed since their merge base) and
// keeps it on the card.
func (r repo) record(ctx context.Context, st *store.Store, id int, branch, base, tip string) bool {
	out, err := r.git(ctx, "rev-list", "--count", base+".."+tip)
	ahead, cerr := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || cerr != nil {
		return false
	}
	names, err := r.git(ctx, "diff", "--name-only", "-z", base+"..."+tip, "--")
	if err != nil {
		return false
	}
	files := 0
	for _, p := range strings.Split(names, "\x00") {
		if strings.TrimSpace(p) != "" {
			files++
		}
	}
	// Base and tip as full shas (base can be "<commit>^"), so the page can list what landed.
	sha := func(rev string) string {
		if out, err := r.git(ctx, "rev-parse", "--verify", "--quiet", rev+"^{commit}"); err == nil && commitRE.MatchString(strings.TrimSpace(out)) {
			return strings.TrimSpace(out)
		}
		return ""
	}
	return st.RecordLanding(store.Actor{By: "git"}, id, store.GitSummary{Branch: branch, Ahead: ahead, FilesChanged: files,
		Base: sha(base), Tip: sha(tip)}) == nil
}

// mergedBy is main's tip before the merge commit on main's first-parent line that brought tip in:
// that merge's first parent. "" when tip came in some other way (a fast-forward, which main's
// reflog or the poller tells instead) or git cannot tell.
func (r repo) mergedBy(ctx context.Context, tip, mainSha string) string {
	out, err := r.git(ctx, "rev-list", "--first-parent", "--ancestry-path", "--reverse", tip+".."+mainSha)
	merge, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if err != nil || !shaRE.MatchString(strings.TrimSpace(merge)) {
		return ""
	}
	out, err = r.git(ctx, "rev-list", "--parents", "-n", "1", strings.TrimSpace(merge))
	f := strings.Fields(out)
	if err != nil || len(f) < 3 {
		return ""
	}
	if _, err := r.git(ctx, "merge-base", "--is-ancestor", tip, f[1]); err == nil {
		return "" // tip was on main before this merge
	}
	return f[1]
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

var commitRE = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// MainTip is the branch work lands on and its tip, read from ref files with no git (origin's HEAD
// branch, else main, else master); empty outside a repository or when refs are elsewhere.
func MainTip(root string) (branch, sha string) {
	r, ok := findRepo(root)
	if !ok {
		return "", ""
	}
	return r.mainTip()
}

// OwnCommits reports whether branch has commits made on it, from its reflog file (commit, amend,
// cherry-pick); false also when there is no reflog to tell.
func OwnCommits(root, branch string) bool {
	r, ok := findRepo(root)
	return ok && plainBranch(branch) && len(r.ownCommits(branch)) > 0
}

// BranchCreated is when branch was created: the time of the first entry in its reflog file, which
// git writes as it makes the branch. Zero when there is no reflog to tell.
func BranchCreated(root, branch string) time.Time {
	r, ok := findRepo(root)
	if !ok || !plainBranch(branch) {
		return time.Time{}
	}
	data, err := os.ReadFile(filepath.Join(r.common, "logs", "refs", "heads", filepath.FromSlash(branch)))
	if err != nil {
		return time.Time{}
	}
	line, _, _ := strings.Cut(string(data), "\n")
	head, _, _ := strings.Cut(line, "\t")
	f := strings.Fields(head)
	if len(f) < 4 {
		return time.Time{}
	}
	sec, err := strconv.ParseInt(f[len(f)-2], 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

// RefsStamp is a cheap fingerprint of the repository's branches and worktrees, from file names,
// sizes, and times only, no git: it changes when a branch is created, moved, or deleted, when
// packed-refs or HEAD changes, or when a worktree is added, removed, or switches branch. "" outside
// a repository.
func RefsStamp(root string) string {
	r, ok := findRepo(root)
	if !ok {
		return ""
	}
	var b strings.Builder
	stat := func(p string) {
		if info, err := os.Stat(p); err == nil {
			fmt.Fprintf(&b, "%s %d %d\n", p, info.Size(), info.ModTime().UnixNano())
		}
	}
	stat(filepath.Join(r.common, "packed-refs"))
	stat(filepath.Join(r.common, "HEAD"))
	filepath.WalkDir(filepath.Join(r.common, "refs", "heads"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			stat(p)
		}
		return nil
	})
	if entries, err := os.ReadDir(filepath.Join(r.common, "worktrees")); err == nil {
		for _, e := range entries {
			stat(filepath.Join(r.common, "worktrees", e.Name(), "HEAD"))
			stat(filepath.Join(r.common, "worktrees", e.Name(), "gitdir"))
		}
	}
	return b.String()
}

// flying is an In flight task with a branch, and when its agent started (zero when unknown).
type flying struct {
	id      int
	branch  string
	started time.Time
}

// startedOf is when card c's agent started, zero when unknown.
func startedOf(c *store.Card) time.Time {
	if c.Agent == nil {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339, c.Agent.Started)
	return t
}

type flyingList []flying

func (l flyingList) key() string {
	parts := make([]string, len(l))
	for i, f := range l {
		parts[i] = strconv.Itoa(f.id) + ":" + f.branch
	}
	return strings.Join(parts, ",")
}

// inFlight lists the In flight tasks with a plain branch, by id.
func inFlight(sn *store.Snapshot) flyingList {
	var out flyingList
	for _, id := range sn.Board.Lanes.InFlight {
		if c := sn.Cards[id]; c != nil && c.Kind == store.KindTask && c.Branch != nil && plainBranch(*c.Branch) {
			out = append(out, flying{id, *c.Branch, startedOf(c)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// land lands the cards whose branch git shows merged into main at sha: one for-each-ref for all
// of them, then for each merged one its own commits from the reflog and one log for the board
// check. done is false when Wait cut it short.
func (r repo) land(st *store.Store, main, sha string, cards flyingList) (landed, done bool) {
	if len(cards) == 0 {
		return false, true
	}
	if _, err := exec.LookPath("git"); err != nil {
		return false, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), Wait)
	defer cancel()
	args := []string{"for-each-ref", "--merged=" + sha, "--format=%(objectname) %(refname)"}
	for _, f := range cards {
		args = append(args, "refs/heads/"+f.branch)
	}
	out, err := r.git(ctx, args...)
	if err != nil {
		return false, ctx.Err() == nil
	}
	tips := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if obj, ref, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
				tips[b] = obj
			}
		}
	}
	for _, f := range cards {
		if f.branch == main {
			continue
		}
		tip, ok := tips[f.branch]
		switch {
		case ok:
			ok = r.ownWork(ctx, f.branch)
		case r.ref("refs/heads/"+f.branch) == "":
			tip, ok = r.recovered(ctx, main, sha, f)
		}
		if !ok {
			continue
		}
		if v, err := st.LandMerged(store.Actor{By: "git"}, f.id, f.branch, tip); err == nil && v != nil {
			landed = true
			Record(ctx, st, v, tip, "")
		}
	}
	return landed, ctx.Err() == nil
}

// recovered is the tip of a branch deleted right after its merge, in the same command (`git merge
// b && git branch -d b`), so before any hook could see it: from main's own reflog, the newest
// entry `merge <b>: ...` since the card's agent started. A fast-forward's new commit is the tip;
// a merge commit's second parent is. Either way the merge brought in commits main did not have
// (a fast-forward moved main, a merge commit exists only for a branch with commits of its own),
// so the branch had work of its own, and the commits it brought in (<old main>..<tip>) get the
// landing rule. The tip must still be on main. ok is false without such an entry (pull, rebase,
// squash, a conflicted merge committed by hand: `land` by hand), or when git cannot tell.
func (r repo) recovered(ctx context.Context, main, mainSha string, f flying) (string, bool) {
	e, ok := r.mergeEntry(main, f.branch, f.started)
	if !ok {
		return "", false
	}
	tip := e.new
	if !e.ff {
		out, err := r.git(ctx, "rev-parse", "--verify", "--quiet", e.new+"^2")
		if tip = strings.TrimSpace(out); err != nil || !shaRE.MatchString(tip) {
			return "", false
		}
	}
	if _, err := r.git(ctx, "merge-base", "--is-ancestor", tip, mainSha); err != nil {
		return "", false
	}
	out, err := r.git(ctx, "log", "--format=", "--name-only", e.old+".."+tip, "--", store.DirName+"/")
	if err != nil || strings.TrimSpace(out) != "" {
		return "", false
	}
	return tip, true
}

// mergeEntry is one `merge <branch>: ...` line of a main reflog.
type mergeEntry struct {
	old, new string
	ff       bool
}

var zeroSHA = regexp.MustCompile(`^0+$`)

// mergeEntry finds the newest entry in the reflog of the main branch (logs/refs/heads/<main> in
// the common git folder) whose message is `merge <branch>: ...`, written at or after started.
func (r repo) mergeEntry(main, branch string, started time.Time) (mergeEntry, bool) {
	data, err := os.ReadFile(filepath.Join(r.common, "logs", "refs", "heads", filepath.FromSlash(main)))
	if main == "" || err != nil {
		return mergeEntry{}, false
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		head, msg, ok := strings.Cut(lines[i], "\t")
		rest, isMerge := strings.CutPrefix(msg, "merge "+branch+": ")
		f := strings.Fields(head)
		if !ok || !isMerge || len(f) < 4 {
			continue
		}
		if at, err := strconv.ParseInt(f[len(f)-2], 10, 64); err != nil || (!started.IsZero() && at < started.Unix()) {
			return mergeEntry{}, false // the newest such merge came before this card's agent started
		}
		if !shaRE.MatchString(f[0]) || !shaRE.MatchString(f[1]) || zeroSHA.MatchString(f[0]) || f[0] == f[1] {
			return mergeEntry{}, false
		}
		return mergeEntry{old: f[0], new: f[1], ff: rest == "Fast-forward"}, true
	}
	return mergeEntry{}, false
}

// ownWork reports whether the branch has commits of its own (commit, amend, and cherry-pick
// entries in its reflog; a branch only fast-forwarded to main has none) and none of them changed
// .agent-kanban/: the landing rule. False when git cannot tell.
func (r repo) ownWork(ctx context.Context, branch string) bool {
	commits := r.ownCommits(branch)
	if len(commits) == 0 {
		return false
	}
	args := append([]string{"log", "--no-walk", "--format=", "--name-only"}, commits...)
	out, err := r.git(ctx, append(args, "--", store.DirName+"/")...)
	return err == nil && strings.TrimSpace(out) == ""
}

// repo is the git repository a board lives in: the board's folder (git's cwd) and the common git
// folder that holds refs, packed-refs, and branch reflogs.
type repo struct {
	root, common string
}

// findRepo finds the repository from the board's folder up: a .git folder, or a .git file naming
// one, with its commondir when it is a linked worktree's.
func findRepo(root string) (repo, bool) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return repo{}, false
	}
	for d := abs; ; {
		p := filepath.Join(d, ".git")
		if info, err := os.Stat(p); err == nil {
			gitDir := p
			if !info.IsDir() {
				data, err := os.ReadFile(p)
				target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
				if err != nil || !ok {
					return repo{}, false
				}
				if gitDir = filepath.FromSlash(strings.TrimSpace(target)); !filepath.IsAbs(gitDir) {
					gitDir = filepath.Join(d, gitDir)
				}
			}
			common := gitDir
			if data, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
				if common = filepath.FromSlash(strings.TrimSpace(string(data))); !filepath.IsAbs(common) {
					common = filepath.Join(gitDir, common)
				}
			}
			return repo{root: abs, common: filepath.Clean(common)}, true
		}
		parent := filepath.Dir(d)
		if parent == d {
			return repo{}, false
		}
		d = parent
	}
}

var shaRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// ref reads a ref's commit from its loose file, else packed-refs, following symbolic refs. "" when
// there is none, or the repository keeps refs elsewhere (reftable: the poller covers it).
func (r repo) ref(name string) string {
	for i := 0; i < 5; i++ {
		data, err := os.ReadFile(filepath.Join(r.common, filepath.FromSlash(name)))
		if err != nil {
			return r.packed(name)
		}
		s := strings.TrimSpace(string(data))
		if target, ok := strings.CutPrefix(s, "ref: "); ok {
			name = target
			continue
		}
		if shaRE.MatchString(s) {
			return s
		}
		return ""
	}
	return ""
}

func (r repo) packed(name string) string {
	data, err := os.ReadFile(filepath.Join(r.common, "packed-refs"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if sha, ref, ok := strings.Cut(strings.TrimRight(line, "\r"), " "); ok && ref == name && shaRE.MatchString(sha) {
			return sha
		}
	}
	return ""
}

// mainTip is the branch work lands on and its tip, as the poller picks it: origin's HEAD branch,
// else main, else master.
func (r repo) mainTip() (string, string) {
	if data, err := os.ReadFile(filepath.Join(r.common, "refs", "remotes", "origin", "HEAD")); err == nil {
		if b, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "ref: refs/remotes/origin/"); ok {
			if sha := r.ref("refs/heads/" + b); sha != "" {
				return b, sha
			}
		}
	}
	for _, b := range []string{"main", "master"} {
		if sha := r.ref("refs/heads/" + b); sha != "" {
			return b, sha
		}
	}
	return "", ""
}

// ownCommits are the commits made on the branch itself, from its reflog file: commit, amend, and
// cherry-pick entries. Merges and fast-forwards bring in other work, so they are left out.
func (r repo) ownCommits(branch string) []string {
	data, err := os.ReadFile(filepath.Join(r.common, "logs", "refs", "heads", filepath.FromSlash(branch)))
	if err != nil {
		return nil
	}
	var list []string
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		head, msg, ok := strings.Cut(line, "\t")
		f := strings.Fields(head)
		if !ok || len(f) < 2 || !shaRE.MatchString(f[1]) || strings.HasPrefix(msg, "commit (merge)") {
			continue
		}
		if strings.HasPrefix(msg, "commit") || strings.HasPrefix(msg, "cherry-pick") {
			list = append(list, f[1])
		}
	}
	if len(list) > ownCommitsMax {
		list = list[len(list)-ownCommitsMax:]
	}
	return list
}

// git runs a read-only git command in the board's folder. GIT_OPTIONAL_LOCKS=0 keeps it from
// refreshing the index, as the server's git poller does.
func (r repo) git(ctx context.Context, args ...string) (string, error) {
	gitCalls.Add(1)
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", r.root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.Output()
	return string(out), err
}

// plainBranch refuses branch names that are not plain refs, so card text never reaches git as an
// option or a revision range.
func plainBranch(b string) bool {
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
