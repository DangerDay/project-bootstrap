package server

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// TestFindBranches: without hooks, the poller records the worktree branch of an In flight task
// that has none, when git leaves one answer, and never guesses.
func TestFindBranches(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	gitT(t, repo, "config", "core.autocrlf", "false")
	writeT(t, filepath.Join(repo, "README.md"), "hello\n")
	writeT(t, filepath.Join(repo, ".gitignore"), ".agent-kanban/runtime/\n.worktrees/\n.claude/\n")
	st, _, err := store.Init(repo, store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "base")
	now := time.Now()
	startAt := func(id int, d time.Duration) {
		t.Helper()
		st.Now = func() time.Time { return now.Add(d) }
		startTask(t, st, id, "")
		st.Now = time.Now
	}
	worktree := func(dir, branch string) {
		t.Helper()
		gitT(t, repo, "worktree", "add", "-q", "-b", branch, filepath.Join(repo, filepath.FromSlash(dir)), "main")
	}
	branch := func(id int) string {
		t.Helper()
		v, err := st.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if v.Card.Branch == nil {
			return ""
		}
		return *v.Card.Branch
	}
	s, err := newServer(st, Options{iv: fastIntervals()})
	if err != nil {
		t.Fatal(err)
	}

	// k1 started an hour ago; one Claude worktree since: k1's. k2 starts an hour from now, but a
	// branch naming it is its own whatever its age, and is nobody else's candidate.
	k1, k2 := addTask(t, st, "One", false), addTask(t, st, "Two", false)
	startAt(k1, -time.Hour)
	startAt(k2, time.Hour)
	worktree(".claude/worktrees/agent-a1", "worktree-agent-a1")
	worktree(".worktrees/k2", "agent/k2-csv")
	worktree(".worktrees/k20", "agent/k20-other")          // names k20, not k2
	gitT(t, repo, "checkout", "-q", "-b", "user/k1-notes") // the main checkout's branch is the user's
	s.pollGit()
	if branch(k1) != "worktree-agent-a1" || branch(k2) != "agent/k2-csv" {
		t.Fatalf("k1 %q, k2 %q", branch(k1), branch(k2))
	}
	notes := gitEvents(t, st, "agent.note", 0)
	if len(notes) != 2 || !strings.Contains(notes[0]["text"].(string), "branch worktree-agent-a1 recorded from git") ||
		!strings.Contains(notes[1]["text"].(string), "its name has k2") {
		t.Fatalf("notes %v", notes)
	}

	// k3 and k4 both started before one new worktree: a guess, so neither gets it. Once k4 is
	// requeued, k3 is the only card it can be.
	k3, k4 := addTask(t, st, "Three", false), addTask(t, st, "Four", false)
	startAt(k3, -30*time.Minute)
	startAt(k4, -20*time.Minute)
	worktree(".claude/worktrees/agent-b2", "worktree-agent-b2")
	s.pollGit()
	if branch(k3) != "" || branch(k4) != "" {
		t.Fatalf("guessed: k3 %q, k4 %q", branch(k3), branch(k4))
	}
	if _, err := st.Requeue(cli, k4); err != nil {
		t.Fatal(err)
	}
	s.pollGit()
	if branch(k3) != "worktree-agent-b2" {
		t.Fatalf("k3 %q", branch(k3))
	}

	// One card, two new worktrees: a guess. A worktree made before a card started is never its.
	k5, k6 := addTask(t, st, "Five", false), addTask(t, st, "Six", false)
	startAt(k5, -10*time.Minute)
	worktree(".claude/worktrees/agent-c3", "worktree-agent-c3")
	worktree(".claude/worktrees/agent-d4", "worktree-agent-d4")
	startAt(k6, time.Hour)
	s.pollGit()
	if branch(k5) != "" || branch(k6) != "" {
		t.Fatalf("guessed: k5 %q, k6 %q", branch(k5), branch(k6))
	}
	if n := len(gitEvents(t, st, "agent.note", 0)); n != 3 {
		t.Fatalf("%d notes", n)
	}
}
