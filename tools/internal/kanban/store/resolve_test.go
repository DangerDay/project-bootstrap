package store

import (
	"os"
	"path/filepath"
	"testing"
)

const boardStub = `{"schema": 1}`

func mkBoard(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, DirName, "board.json"), boardStub)
}

// layout builds a main checkout with a linked worktree inside it, the way Claude Code places
// them, and a stale board copy in the worktree.
func layout(t *testing.T, relGitdir bool) (main, wt string) {
	t.Helper()
	main = filepath.Join(t.TempDir(), "proj")
	mustOK(t, os.MkdirAll(filepath.Join(main, ".git", "worktrees", "agent-x"), 0o755))
	writeFile(t, filepath.Join(main, ".git", "worktrees", "agent-x", "commondir"), "../..\n")
	mkBoard(t, main)
	wt = filepath.Join(main, ".claude", "worktrees", "agent-x")
	gitdir := filepath.ToSlash(filepath.Join(main, ".git", "worktrees", "agent-x"))
	if relGitdir {
		gitdir = "../../../.git/worktrees/agent-x"
	}
	writeFile(t, filepath.Join(wt, ".git"), "gitdir: "+gitdir+"\n")
	mkBoard(t, wt) // the worktree's stale copy, which must never win
	mustOK(t, os.MkdirAll(filepath.Join(wt, "src", "deep"), 0o755))
	return main, wt
}

func TestResolve(t *testing.T) {
	main, wt := layout(t, false)
	_, wtRel := layout(t, true)
	mainRel := filepath.Dir(filepath.Dir(filepath.Dir(wtRel)))

	mono := filepath.Join(t.TempDir(), "mono")
	mustOK(t, os.MkdirAll(filepath.Join(mono, ".git", "worktrees", "w"), 0o755))
	writeFile(t, filepath.Join(mono, ".git", "worktrees", "w", "commondir"), "../..")
	mkBoard(t, filepath.Join(mono, "apps", "web"))
	monoWT := filepath.Join(t.TempDir(), "elsewhere-wt")
	writeFile(t, filepath.Join(monoWT, ".git"), "gitdir: "+filepath.Join(mono, ".git", "worktrees", "w"))
	mustOK(t, os.MkdirAll(filepath.Join(monoWT, "apps", "web", "src"), 0o755))

	super := filepath.Join(t.TempDir(), "super")
	mustOK(t, os.MkdirAll(filepath.Join(super, ".git", "modules", "sub"), 0o755))
	mkBoard(t, super)
	sub := filepath.Join(super, "sub")
	writeFile(t, filepath.Join(sub, ".git"), "gitdir: ../.git/modules/sub\n")
	mkBoard(t, sub)
	mustOK(t, os.MkdirAll(filepath.Join(sub, "lib"), 0o755))

	plain := filepath.Join(t.TempDir(), "plain")
	mkBoard(t, plain)
	mustOK(t, os.MkdirAll(filepath.Join(plain, "a", "b"), 0o755))

	cases := []struct{ name, start, want string }{
		{"main checkout top", main, main},
		{"main checkout subfolder", filepath.Join(main, ".claude"), main},
		{"worktree maps to main", wt, main},
		{"worktree subfolder maps to main", filepath.Join(wt, "src", "deep"), main},
		{"relative gitdir", filepath.Join(wtRel, "src"), mainRel},
		{"monorepo subfolder through a worktree", filepath.Join(monoWT, "apps", "web", "src"), filepath.Join(mono, "apps", "web")},
		{"submodule is its own checkout", filepath.Join(sub, "lib"), sub},
		{"no git walks up", filepath.Join(plain, "a", "b"), plain},
	}
	for _, tc := range cases {
		got, err := resolve(tc.start, "")
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if filepath.Clean(got) != filepath.Clean(tc.want) {
			t.Errorf("%s: got %s want %s", tc.name, got, tc.want)
		}
	}

	_, err := resolve(t.TempDir(), "")
	wantCode(t, err, CodeNoBoard)
	if ExitCode(err) != 4 {
		t.Fatalf("no_board exits 4")
	}
	got := must(resolve(wt, plain))
	if got != plain {
		t.Fatalf("AGENT_KANBAN_ROOT ignored: %s", got)
	}
	_, err = resolve(wt, t.TempDir())
	wantCode(t, err, CodeNoBoard)

	if target := must(InitTarget(filepath.Join(wt, "src"))); target != main {
		t.Fatalf("InitTarget from a worktree = %s, want %s", target, main)
	}
	if target := must(InitTarget(filepath.Join(plain, "a"))); target != filepath.Join(plain, "a") {
		t.Fatalf("InitTarget without git = %s", target)
	}
}

func TestOpenNeedsBoard(t *testing.T) {
	_, err := Open(t.TempDir())
	wantCode(t, err, CodeNoBoard)
	s, _ := newBoard(t)
	mustOK(t, os.Remove(s.path("board.json")))
	_, err = s.Snapshot()
	wantCode(t, err, CodeNoBoard)
}
