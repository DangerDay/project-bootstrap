package server

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// TestBranches: the branch graph from a real repository: an In flight card's worktree branch ahead
// of and behind main, a merged branch not yet deleted, a leftover agent branch, an unrelated branch,
// an empty one, and the cap; refreshes only when refs change, and branches.updated only when the
// list does.
func TestBranches(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	gitT(t, repo, "config", "core.autocrlf", "false")
	writeT(t, filepath.Join(repo, "README.md"), "hello\n")
	writeT(t, filepath.Join(repo, ".gitignore"), ".agent-kanban/runtime/\n.worktrees/\n")
	st, _, err := store.Init(repo, store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "base")
	commit := func(dir, file, msg string) {
		t.Helper()
		writeT(t, filepath.Join(dir, file), msg+"\n")
		gitT(t, dir, "add", "--", file)
		gitT(t, dir, "commit", "-q", "-m", msg)
	}

	// k1: In flight in its worktree, two commits ahead; main then gains k2's commit, its merge, and
	// one more, so k1 is three behind.
	k1 := addTask(t, st, "Feature", false)
	gitT(t, repo, "worktree", "add", "-q", "-b", "agent/k1", filepath.Join(repo, ".worktrees", "k1"), "main")
	startTask(t, st, k1, "agent/k1")
	commit(filepath.Join(repo, ".worktrees", "k1"), "a.txt", "k1 a")
	commit(filepath.Join(repo, ".worktrees", "k1"), "b.txt", "k1 b")
	// k2: landed, its branch merged and not deleted.
	k2 := addTask(t, st, "Merged work", false)
	gitT(t, repo, "checkout", "-q", "-b", "agent/k2", "main")
	commit(repo, "c.txt", "k2")
	gitT(t, repo, "checkout", "-q", "main")
	gitT(t, repo, "merge", "-q", "--no-ff", "-m", "Merge agent/k2", "agent/k2")
	startTask(t, st, k2, "agent/k2")
	if _, err := st.Land(cli, k2, gitT(t, repo, "rev-parse", "agent/k2")); err != nil {
		t.Fatal(err)
	}
	commit(repo, "README.md", "main moves on")
	// A leftover agent branch, an unrelated branch, and one with nothing of its own.
	gitT(t, repo, "branch", "agent/old", "main")
	gitT(t, repo, "checkout", "-q", "agent/old")
	commit(repo, "old.txt", "abandoned")
	gitT(t, repo, "checkout", "-q", "-b", "feature/x", "main")
	commit(repo, "x.txt", "feature x")
	gitT(t, repo, "checkout", "-q", "main")
	gitT(t, repo, "branch", "scratch", "main")

	iv := fastIntervals()
	iv.branches = time.Nanosecond
	s, err := newServer(st, Options{iv: iv})
	if err != nil {
		t.Fatal(err)
	}
	events := func() int { return len(gitEvents(t, st, "branches.updated", 0)) }

	// A refresh git cannot finish within its bound records nothing; the next tick retries.
	s.pollBranches()
	if len(s.branchList()) != 0 || events() != 0 {
		t.Fatalf("a refresh past its bound left %+v, %d events", s.branchList(), events())
	}
	// Generous from here: a busy machine running every package's tests must not cut it short.
	s.iv.branches = 30 * time.Second

	calls, start := s.branchCalls.Load(), time.Now()
	s.pollBranches()
	t.Logf("refresh: %d git calls (plus worktrees.Leftovers' 2), %s", s.branchCalls.Load()-calls, time.Since(start))
	got := s.branchList()
	byName := map[string]branchView{}
	for _, v := range got {
		byName[v.Name] = v
		if v.LastCommitAt == "" {
			t.Errorf("%s has no last commit time", v.Name)
		}
		if _, err := time.Parse(time.RFC3339, v.LastCommitAt); err != nil {
			t.Errorf("%s last_commit_at %q", v.Name, v.LastCommitAt)
		}
	}
	for name, want := range map[string]branchView{
		"agent/k1":  {Name: "agent/k1", Card: k1, State: "in_flight", Worktree: ".worktrees/k1", Ahead: 2, Behind: 3},
		"agent/k2":  {Name: "agent/k2", Card: k2, State: "merged", Ahead: 0, Behind: 2},
		"agent/old": {Name: "agent/old", State: "leftover", Ahead: 1},
		"feature/x": {Name: "feature/x", State: "other", Ahead: 1},
		"scratch":   {Name: "scratch", State: "other"},
	} {
		v := byName[name]
		v.LastCommitAt = ""
		if v != want {
			t.Errorf("%s = %+v, want %+v", name, v, want)
		}
	}
	if _, ok := byName["main"]; ok || len(got) != 5 {
		t.Fatalf("list %+v", got)
	}
	if got[0].Name != "agent/k1" || got[1].Name != "agent/old" || got[2].Name != "agent/k2" {
		t.Fatalf("order %v %v %v", got[0].Name, got[1].Name, got[2].Name)
	}
	if n := events(); n != 1 {
		t.Fatalf("%d branches.updated events", n)
	}

	// Nothing changed: no git at all, no event.
	calls, start = s.branchCalls.Load(), time.Now()
	s.pollBranches()
	if n := s.branchCalls.Load() - calls; n != 0 || events() != 1 {
		t.Fatalf("an unchanged tick ran %d git calls, %d events", n, events())
	}
	t.Logf("unchanged tick: 0 git calls, %s", time.Since(start))

	// A new commit refreshes it; the list changed, so one more event.
	commit(filepath.Join(repo, ".worktrees", "k1"), "d.txt", "k1 d")
	s.pollBranches()
	if v := s.branchList()[0]; v.Name != "agent/k1" || v.Ahead != 3 || events() != 2 {
		t.Fatalf("after a commit: %+v, %d events", v, events())
	}

	// The cap: twelve shown, In flight first.
	for i := 0; i < 15; i++ {
		gitT(t, repo, "branch", "zz/"+strconv.Itoa(i), "main")
	}
	calls, start = s.branchCalls.Load(), time.Now()
	s.pollBranches()
	t.Logf("refresh at the cap: %d git calls (plus worktrees.Leftovers' 2), %s", s.branchCalls.Load()-calls, time.Since(start))
	if list := s.branchList(); len(list) != branchesShown || list[0].Name != "agent/k1" || list[1].State != "leftover" {
		t.Fatalf("capped list %d: %+v", len(list), list)
	}

	// GET /api/activity serves the cache.
	h := serve(t, st, func(o *Options) { o.iv.branches = 30 * time.Second })
	for end := time.Now().Add(60 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if b, _ := h.want(h.call("GET", "/api/activity", nil), 200).json(t)["branches"].([]any); len(b) == branchesShown {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the server's poller never filled the graph")
		}
	}
	first := h.want(h.call("GET", "/api/activity", nil), 200).json(t)["branches"].([]any)[0].(map[string]any)
	if first["name"] != "agent/k1" || first["card"] != float64(k1) || first["state"] != "in_flight" ||
		first["worktree"] != ".worktrees/k1" || first["ahead"] != float64(3) || first["behind"] != float64(3) || first["last_commit_at"] == "" {
		t.Fatalf("first branch %v", first)
	}
}
