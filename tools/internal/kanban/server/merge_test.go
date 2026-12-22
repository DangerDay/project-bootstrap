package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// TestMergeWithDirtyBoard: board files left uncommitted never block a merge, fast-forward or
// not, because a card's branch never touches .agent-kanban/; the merge leaves them as they were,
// and still lands the card (no "Update board" commit before each merge).
func TestMergeWithDirtyBoard(t *testing.T) {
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
	work := func(branch, file string) {
		t.Helper()
		wt := filepath.Join(repo, ".worktrees", filepath.Base(branch))
		gitT(t, repo, "worktree", "add", "-q", "-b", branch, wt, "main")
		writeT(t, filepath.Join(wt, file), branch+"\n")
		gitT(t, wt, "add", "--", file)
		gitT(t, wt, "commit", "-q", "-m", branch)
	}
	board := func() map[string]string {
		t.Helper()
		files := map[string]string{}
		filepath.WalkDir(filepath.Join(repo, ".agent-kanban"), func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && !strings.HasPrefix(p, filepath.Join(repo, ".agent-kanban", "runtime")) {
				b, _ := os.ReadFile(p)
				files[p] = string(b)
			}
			return nil
		})
		return files
	}
	same := func(a, b map[string]string) bool {
		if len(a) != len(b) {
			return false
		}
		for k, v := range a {
			if b[k] != v {
				return false
			}
		}
		return true
	}

	k1, k2 := addTask(t, st, "One", false), addTask(t, st, "Two", false)
	work("agent/k1", "one.txt")
	work("agent/k2", "two.txt")
	startTask(t, st, k1, "agent/k1")
	startTask(t, st, k2, "agent/k2")
	if gitT(t, repo, "status", "--porcelain", "--", ".agent-kanban") == "" {
		t.Fatal("the board is not dirty")
	}
	before := board()

	// Fast-forward, with the board dirty.
	gitT(t, repo, "merge", "-q", "--ff-only", "agent/k1")
	if !same(before, board()) {
		t.Fatal("the merge changed board files")
	}
	s, err := newServer(st, Options{iv: fastIntervals()})
	if err != nil {
		t.Fatal(err)
	}
	s.pollGit()
	if v, _ := st.Get(k1); !store.Landed(v.Lane) {
		t.Fatalf("k1 in %s after its merge", v.Lane)
	}

	// A merge commit, with the board dirty again (the landing just wrote it).
	before = board()
	gitT(t, repo, "merge", "-q", "--no-ff", "-m", "Merge agent/k2", "agent/k2")
	if !same(before, board()) {
		t.Fatal("the merge commit changed board files")
	}
	s.pollGit()
	if v, _ := st.Get(k2); !store.Landed(v.Lane) {
		t.Fatalf("k2 in %s after its merge", v.Lane)
	}
}
