package autoland

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeT(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixture is a repository on main with a committed board.
type fixture struct {
	t    *testing.T
	repo string
	st   *store.Store
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	gitT(t, repo, "config", "core.autocrlf", "false")
	writeT(t, filepath.Join(repo, "src", "cli.js"), "base\n")
	st, _, err := store.Init(repo, store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "base")
	return &fixture{t: t, repo: repo, st: st}
}

// card adds a Ready task and starts it on branch (none when "").
func (f *fixture) card(title, branch string) int {
	f.t.Helper()
	v, err := f.st.Add(store.Actor{By: "cli"}, store.NewTask{Title: title, Goal: "g", DoneWhen: []string{"d"}})
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.st.Start(store.Actor{By: "cli"}, v.Card.ID, store.AgentRef{Label: "x", Model: "haiku"}, branch); err != nil {
		f.t.Fatal(err)
	}
	return v.Card.ID
}

// work commits files on a new branch from main, in the main checkout or in a linked worktree
// under dir, and returns the branch tip. The main checkout is left on main.
func (f *fixture) work(branch, dir string, files ...string) string {
	f.t.Helper()
	where := f.repo
	if dir != "" {
		gitT(f.t, f.repo, "worktree", "add", "-q", "-b", branch, dir, "main")
		where = dir
	} else {
		gitT(f.t, f.repo, "checkout", "-q", "-b", branch, "main")
	}
	for _, p := range files {
		writeT(f.t, filepath.Join(where, filepath.FromSlash(p)), branch+"\n")
	}
	gitT(f.t, where, append([]string{"add", "--"}, files...)...)
	gitT(f.t, where, "commit", "-q", "-m", "work on "+branch)
	tip := gitT(f.t, where, "rev-parse", "HEAD")
	if dir == "" {
		gitT(f.t, f.repo, "checkout", "-q", "main")
	}
	return tip
}

func (f *fixture) merge(branch string) {
	f.t.Helper()
	gitT(f.t, f.repo, "merge", "-q", "--no-ff", "-m", "Merge "+branch, branch)
}

func (f *fixture) check() bool {
	f.t.Helper()
	sn, err := f.st.Snapshot()
	if err != nil {
		f.t.Fatal(err)
	}
	return Check(f.st, sn)
}

func (f *fixture) view(id int) *store.View {
	f.t.Helper()
	v, err := f.st.Get(id)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

// TestCheck: a merged branch lands with its tip, as the poller would; nothing changed runs no git;
// work in a linked worktree counts; a branch that touches the board, or has no commits of its own,
// is left for the poller and the user.
func TestCheck(t *testing.T) {
	f := newFixture(t)
	k1 := f.card("Version flag", "agent/k1")
	tip := f.work("agent/k1", "", "src/cli.js")

	// Not merged: one git call, nothing lands; then nothing changed, so no git at all.
	before := gitCalls.Load()
	if f.check() || f.view(k1).Lane != store.InFlight {
		t.Fatal("landed an unmerged branch")
	}
	if n := gitCalls.Load() - before; n != 1 {
		t.Fatalf("unmerged check ran %d git calls, want 1", n)
	}
	before = gitCalls.Load()
	if f.check() || AfterTool(f.st) || gitCalls.Load() != before {
		t.Fatalf("an unchanged board ran %d git calls", gitCalls.Load()-before)
	}

	// Merged: main moved, so the main session's next tool call lands it.
	f.merge("agent/k1")
	if !AfterTool(f.st) {
		t.Fatal("AfterTool landed nothing after the merge")
	}
	if v := f.view(k1); v.Lane != store.Review || deref(v.Card.Landed) != tip {
		t.Fatalf("k1 %s landed %q, want the tip %s", v.Lane, deref(v.Card.Landed), tip)
	}
	evs, err := f.st.ReadEvents(0)
	if err != nil {
		t.Fatal(err)
	}
	last := evs[len(evs)-1]
	for _, e := range evs {
		if e.Type == "card.moved" && e.Card == k1 && strings.Contains(string(e.Data), `"cause":"land"`) {
			last = e
		}
	}
	if last.By != "git" || last.Session != "" {
		t.Fatalf("landed by %q session %q, want the poller's actor", last.By, last.Session)
	}
	before = gitCalls.Load()
	if AfterTool(f.st) || f.check() || gitCalls.Load() != before {
		t.Fatal("checked again with nothing changed")
	}

	// Work committed in a linked worktree: its branch reflog is in the common git folder.
	k2 := f.card("Shout flag", "agent/k2")
	tip2 := f.work("agent/k2", filepath.Join(f.repo, ".worktrees", "k2"), "src/shout.js")
	f.merge("agent/k2")
	if !f.check() || deref(f.view(k2).Card.Landed) != tip2 {
		t.Fatalf("worktree branch: %s %q", f.view(k2).Lane, deref(f.view(k2).Card.Landed))
	}

	// The landing rule: a branch touching .agent-kanban/ stays; so does one only fast-forwarded.
	k3 := f.card("Board edit", "agent/k3")
	f.work("agent/k3", "", ".agent-kanban/notes.txt", "src/three.js")
	f.merge("agent/k3")
	k4 := f.card("Nothing of its own", "agent/k4")
	gitT(t, f.repo, "branch", "agent/k4", "main")
	if f.check() || f.view(k3).Lane != store.InFlight || f.view(k4).Lane != store.InFlight {
		t.Fatalf("landed k3 %s or k4 %s", f.view(k3).Lane, f.view(k4).Lane)
	}
}

// TestCheckDeletedBranch: an orchestrator that merges and deletes the branch in one command
// (`git merge b && git branch -d b`) leaves no branch for any hook to see. The tip comes back from
// main's reflog: a fast-forward's new commit, or a merge commit's second parent. A branch deleted
// unmerged, one that touches the board, or one whose only merge came before the card started is
// not landed.
func TestCheckDeletedBranch(t *testing.T) {
	f := newFixture(t)
	mergeDelete := func(branch string, ff bool) {
		t.Helper()
		if ff {
			gitT(t, f.repo, "merge", "-q", "--ff-only", branch)
		} else {
			gitT(t, f.repo, "merge", "-q", "--no-ff", "-m", "Merge "+branch, branch)
		}
		gitT(t, f.repo, "branch", "-d", branch)
	}

	k1 := f.card("Fast-forward", "agent/k1")
	tip1 := f.work("agent/k1", "", "src/ff.js")
	mergeDelete("agent/k1", true)
	if !AfterTool(f.st) || deref(f.view(k1).Card.Landed) != tip1 {
		t.Fatalf("fast-forward: %s %q, want %s", f.view(k1).Lane, deref(f.view(k1).Card.Landed), tip1)
	}

	k2 := f.card("Merge commit", "agent/k2")
	tip2 := f.work("agent/k2", "", "src/merge.js")
	mergeDelete("agent/k2", false)
	if !AfterTool(f.st) || deref(f.view(k2).Card.Landed) != tip2 {
		t.Fatalf("merge commit: %s %q, want the branch tip %s", f.view(k2).Lane, deref(f.view(k2).Card.Landed), tip2)
	}

	// land on a merged and deleted branch records the same tip.
	k3 := f.card("For land", "agent/k3")
	tip3 := f.work("agent/k3", "", "src/land.js")
	mergeDelete("agent/k3", false)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if got, _, ok := Tip(ctx, f.repo, f.view(k3)); !ok || got != tip3 {
		t.Fatalf("Tip = %s %v, want %s", got, ok, tip3)
	}
	f.check()

	// Deleted without a merge: main moves for another reason, nothing lands.
	k4 := f.card("Abandoned", "agent/k4")
	f.work("agent/k4", "", "src/gone.js")
	gitT(t, f.repo, "branch", "-D", "agent/k4")
	writeT(t, filepath.Join(f.repo, "README.md"), "moved\n")
	gitT(t, f.repo, "add", "--", "README.md")
	gitT(t, f.repo, "commit", "-q", "-m", "Move main")
	// Merged and deleted, but it touched the board: left for the poller's note and the user.
	k5 := f.card("Board edit", "agent/k5")
	f.work("agent/k5", "", ".agent-kanban/notes.txt", "src/five.js")
	mergeDelete("agent/k5", false)
	// The branch name was merged and deleted before this card's agent started: an earlier use.
	f.work("agent/k6", "", "src/old.js")
	mergeDelete("agent/k6", false)
	clock := f.st.Now
	f.st.Now = func() time.Time { return time.Now().Add(time.Hour) }
	k6 := f.card("Reused name", "agent/k6")
	f.st.Now = clock
	if f.check() || AfterTool(f.st) {
		t.Fatal("landed a card it should not have")
	}
	for _, id := range []int{k4, k5, k6} {
		if v := f.view(id); v.Lane != store.InFlight {
			t.Errorf("k%d %s", id, v.Lane)
		}
	}
}

// TestRefs: refs come from loose files, packed-refs, and origin's HEAD, without git.
func TestRefs(t *testing.T) {
	f := newFixture(t)
	r, ok := findRepo(filepath.Join(f.repo, "src"))
	if !ok {
		t.Fatal("no repository found from a subfolder")
	}
	head := gitT(t, f.repo, "rev-parse", "main")
	if b, sha := r.mainTip(); b != "main" || sha != head {
		t.Fatalf("mainTip = %s %s", b, sha)
	}
	gitT(t, f.repo, "branch", "trunk")
	gitT(t, f.repo, "pack-refs", "--all")
	if _, err := os.Stat(filepath.Join(r.common, "refs", "heads", "main")); err == nil {
		t.Fatal("pack-refs left a loose main")
	}
	if b, sha := r.mainTip(); b != "main" || sha != head {
		t.Fatalf("packed mainTip = %s %s", b, sha)
	}
	gitT(t, f.repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	if b, sha := r.mainTip(); b != "trunk" || sha != head {
		t.Fatalf("origin HEAD mainTip = %s %s", b, sha)
	}
	if r.ref("refs/heads/nope") != "" {
		t.Fatal("found a ref that does not exist")
	}
	// From a linked worktree the common folder is the main checkout's.
	wt := filepath.Join(f.repo, ".worktrees", "w")
	gitT(t, f.repo, "worktree", "add", "-q", "-b", "agent/w", wt, "main")
	if w, ok := findRepo(wt); !ok || filepath.Clean(w.common) != filepath.Clean(r.common) {
		t.Fatalf("worktree common %q, want %q", w.common, r.common)
	}
	// Outside any repository: nothing.
	if _, ok := findRepo(t.TempDir()); ok {
		t.Skip("the temp folder is inside a git repository")
	}
}

// TestTip: what land records for a card the poller would land.
func TestTip(t *testing.T) {
	f := newFixture(t)
	k1 := f.card("Version flag", "agent/k1")
	tip := f.work("agent/k1", "", "src/cli.js")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, _, ok := Tip(ctx, f.repo, f.view(k1)); ok {
		t.Fatal("unmerged branch has a tip to land")
	}
	f.merge("agent/k1")
	if got, b, ok := Tip(ctx, f.repo, f.view(k1)); !ok || got != tip || b != "agent/k1" {
		t.Fatalf("Tip = %s %s %v", got, b, ok)
	}
}

// twoCommits makes branch from main with two commits over three files and returns its tip.
func (f *fixture) twoCommits(branch string) string {
	f.t.Helper()
	gitT(f.t, f.repo, "checkout", "-q", "-b", branch, "main")
	for i, files := range [][]string{{"src/a.js"}, {"src/b.js", "src/c.js"}} {
		for _, p := range files {
			writeT(f.t, filepath.Join(f.repo, filepath.FromSlash(p)), branch+"\n")
		}
		gitT(f.t, f.repo, append([]string{"add", "--"}, files...)...)
		gitT(f.t, f.repo, "commit", "-q", "-m", branch+" "+string(rune('a'+i)))
	}
	tip := gitT(f.t, f.repo, "rev-parse", "HEAD")
	gitT(f.t, f.repo, "checkout", "-q", "main")
	return tip
}

func (f *fixture) summary(id int) *store.GitSummary {
	f.t.Helper()
	if lc := f.st.PeekLive().Cards[strconv.Itoa(id)]; lc != nil {
		return lc.Git
	}
	return nil
}

// TestRecordSummary: every synchronous landing into Review records what it brought into main,
// the commits main lacked and the files they changed, whether merged with a merge commit, fast-
// forwarded, or merged and deleted in one command; main moving on after does not change it.
func TestRecordSummary(t *testing.T) {
	f := newFixture(t)
	want := store.GitSummary{Ahead: 2, FilesChanged: 3}
	for _, c := range []struct {
		name  string
		merge func(branch string)
	}{
		{"merge commit", func(b string) { gitT(t, f.repo, "merge", "-q", "--no-ff", "-m", "Merge "+b, b) }},
		{"fast-forward", func(b string) { gitT(t, f.repo, "merge", "-q", "--ff-only", b) }},
		{"merge and delete", func(b string) {
			gitT(t, f.repo, "merge", "-q", "--no-ff", "-m", "Merge "+b, b)
			gitT(t, f.repo, "branch", "-d", b)
		}},
		// Merged by its commit, main's reflog names no branch: the merge commit on main's
		// first-parent line tells main's tip before it.
		{"merge by commit", func(b string) {
			gitT(t, f.repo, "merge", "-q", "--no-ff", "-m", "Merge "+b, gitT(t, f.repo, "rev-parse", b))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			branch := "agent/" + strings.ReplaceAll(c.name, " ", "-")
			id := f.card(c.name, branch)
			tip := f.twoCommits(branch)
			pre := gitT(t, f.repo, "rev-parse", "main")
			c.merge(branch)
			if !AfterTool(f.st) || deref(f.view(id).Card.Landed) != tip || f.view(id).Lane != store.Review {
				t.Fatalf("not landed: %s %q", f.view(id).Lane, deref(f.view(id).Card.Landed))
			}
			// Base and tip are full shas: main before the merge, and the landed tip.
			want.Branch, want.Base, want.Tip = branch, pre, tip
			if g := f.summary(id); g == nil || *g != want {
				t.Fatalf("summary %+v, want %+v", g, want)
			}
		})
	}
	// Main moves on with other work: the recorded summary stays what the landing brought.
	writeT(t, filepath.Join(f.repo, "README.md"), "more\n")
	gitT(t, f.repo, "add", "--", "README.md")
	gitT(t, f.repo, "commit", "-q", "-m", "More")
	if g := f.summary(1); g == nil || g.Ahead != 2 || g.FilesChanged != 3 {
		t.Fatalf("summary after main moved: %+v", g)
	}
}
