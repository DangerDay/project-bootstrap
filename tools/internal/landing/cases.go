package landing

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/knowledge"
)

// Cases are the landing commands' shared controls (design 4.2): one fixture for each STOP,
// HELD, NOTE, and ASK code a fixture can reach, and the shapes that must still land. The
// selftest (selftest.go) runs them through each audit's adapter; TestCases runs them in go
// test. The Go integration tests (land_integration_test.go) assert far more about each
// landing; these check the result line and the lines named, so a code that stopped being
// reachable, or a shape that stopped landing, fails here in the shipped binary too.
func Cases() []Case { return append(landingCases(), checkCases()...) }

func landingCases() []Case {
	land := func(branch string, extra ...string) []string {
		return append([]string{"land", branch, "--task", "the task"}, extra...)
	}
	// t1 is the usual writer: a Claude isolation worktree with one task commit.
	t1 := func(f *Fixture) string { return f.worktree("t1") }
	t1Dir := func(f *Fixture) string { return f.wtDir(".claude/worktrees/agent-t1") }
	landT1 := func(f *Fixture) []string { return land(t1(f)) }
	// editInstructions dirties both clients' instruction files, so either adapter's
	// scaffold set holds a change.
	editInstructions := func(f *Fixture) {
		for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
			f.write(f.Proj, rel, f.read(f.Proj, rel)+"\nOne more line.\n")
		}
	}
	appendTo := func(f *Fixture, dir, rel, line string) { f.write(dir, rel, f.read(dir, rel)+line) }
	rejectPushes := func(f *Fixture) {
		f.write(filepath.Join(f.Remote, "hooks"), "pre-receive", "#!/bin/sh\necho protected >&2\nexit 1\n")
		if err := os.Chmod(filepath.Join(f.Remote, "hooks", "pre-receive"), 0o755); err != nil {
			f.fail("%v", err)
		}
	}
	// submodule gives origin's main a submodule lib, from lib.git beside the fixture.
	submodule := func(f *Fixture) string {
		lib := filepath.Join(f.Dir, "lib.git")
		f.git(f.Dir, "init", "-q", "--bare", "-b", "main", lib)
		seed := filepath.Join(f.Dir, "libseed")
		f.git(f.Dir, "clone", "-q", lib, seed)
		f.write(seed, "lib.txt", "lib\n")
		f.commitAll(seed, "lib")
		f.git(seed, "push", "-q", "origin", "main")
		f.git(f.Mate, "submodule", "add", "-q", lib, "lib")
		f.matePushAll("add the lib submodule")
		f.git(f.Proj, "pull", "-q", "--ff-only")
		return lib
	}
	worktreesNew := func(extra ...string) []string { return append([]string{"worktrees-new", "t2"}, extra...) }

	return append([]Case{
		// Shapes that land.
		{Name: "land: a Claude isolation worktree (worktree-agent-*)", Want: "LANDED", Run: landT1},
		{Name: "land: a codex/ branch in .worktrees", Want: "LANDED", Run: func(f *Fixture) []string {
			return land(f.worktreeAt("codex/t1", ".worktrees/t1", "t1"))
		}},
		{Name: "land: squash", Want: "LANDED", Run: func(f *Fixture) []string {
			f.landing()["squash"] = true
			return landT1(f)
		}},
		{Name: "land: CRLF checkout, a path with spaces and non-ASCII", Want: "LANDED", Run: func(f *Fixture) []string {
			f.git(f.Proj, "config", "core.autocrlf", "true")
			b := t1(f)
			f.write(t1Dir(f), "dir with space/café.txt", "one\r\ntwo\r\n")
			f.commitAll(t1Dir(f), "add a spaced path")
			return land(b)
		}},
		{Name: "land: no remote where pushing is not authorized", Want: "LANDED", Run: func(f *Fixture) []string {
			b := t1(f)
			f.git(f.Proj, "remote", "remove", "origin")
			f.Pushing = false
			return land(b)
		}},
		{Name: "land: board files dirty in the main checkout during the fast-forward", Want: "LANDED", Run: func(f *Fixture) []string {
			b := t1(f)
			f.board(b, 0)
			return land(b)
		}},
		{Name: "land: a project with a submodule", Want: "LANDED", Run: func(f *Fixture) []string {
			submodule(f)
			return landT1(f)
		}},
		{Name: "land: --learned adds the line to its knowledge file", Want: "LANDED", Run: func(f *Fixture) []string {
			return land(t1(f), "--learned", "t1: a.txt holds the value")
		}},
		{Name: "land: rerun after LANDED", Want: "LANDED", Has: "already", Run: func(f *Fixture) []string {
			b := t1(f)
			if out, code := f.run(land(b)...); code != 0 {
				f.fail("the first land: exit %d\n%s", code, out)
			}
			return land(b)
		}},
		{Name: "land: --dry-run", Want: "DRY-RUN", Run: func(f *Fixture) []string { return land(t1(f), "--dry-run") }},
		// Its tip is a teammate's commit, on origin's main but not yet on local main.
		{Name: "land: a branch with no commits of its own", Want: "EMPTY", Run: func(f *Fixture) []string {
			f.matePush("m.txt", "mate\n")
			f.git(f.Proj, "fetch", "-q", "origin")
			f.git(f.Proj, "worktree", "add", "-q", "-b", "worktree-agent-t1", t1Dir(f), "origin/main")
			return land("worktree-agent-t1")
		}, Check: func(f *Fixture, out string) string { return remoteMainIs(f, f.git(f.Mate, "rev-parse", "HEAD")) }},
		{Name: "land: --discard of a superseded worktree", Want: "DISCARDED", Run: func(f *Fixture) []string {
			return land(t1(f), "--discard")
		}},

		// STOP: nothing on main changed.
		{Name: "land: STOP CONFIG_MISSING", Want: "STOP CONFIG_MISSING", Run: func(f *Fixture) []string {
			delete(f.Manifest, "landing")
			return landT1(f)
		}},
		{Name: "land: STOP CONFIG_INVALID", Want: "STOP CONFIG_INVALID", Run: func(f *Fixture) []string {
			f.landing()["branch"] = "-main"
			return landT1(f)
		}},
		{Name: "land: STOP CONFIG_AUTHORIZATION", Want: "STOP CONFIG_AUTHORIZATION", Run: func(f *Fixture) []string {
			f.Committing = false
			return landT1(f)
		}},
		{Name: "land: STOP NO_REMOTE", Want: "STOP NO_REMOTE", Run: func(f *Fixture) []string {
			b := t1(f)
			f.git(f.Proj, "remote", "remove", "origin")
			return land(b)
		}},
		{Name: "land: STOP LOCKED", Want: "STOP LOCKED", Run: func(f *Fixture) []string {
			f.lock(os.Getpid(), time.Now())
			return landT1(f)
		}},
		{Name: "land: STOP MAIN_NOT_ON_BRANCH", Want: "STOP MAIN_NOT_ON_BRANCH", Run: func(f *Fixture) []string {
			b := t1(f)
			f.git(f.Proj, "switch", "-q", "-c", "side")
			return land(b)
		}},
		{Name: "land: STOP MAIN_BUSY", Want: "STOP MAIN_BUSY", Run: func(f *Fixture) []string {
			f.write(filepath.Join(f.Proj, ".git"), "MERGE_HEAD", f.git(f.Proj, "rev-parse", "HEAD")+"\n")
			return landT1(f)
		}},
		{Name: "land: STOP MAIN_LOCKED", Want: "STOP MAIN_LOCKED", Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(filepath.Join(f.Proj, ".git"), "index.lock", "")
			return land(b)
		}},
		{Name: "land: STOP FETCH_FAILED", Want: "STOP FETCH_FAILED", Run: func(f *Fixture) []string {
			b := t1(f)
			f.git(f.Proj, "remote", "set-url", "origin", filepath.Join(f.Dir, "gone.git"))
			return land(b)
		}},
		{Name: "land: STOP UNPUSHED_FOREIGN", Want: "STOP UNPUSHED_FOREIGN", Run: func(f *Fixture) []string {
			appendTo(f, f.Proj, "docs/BACKLOG.md", "- human reorder\n")
			f.git(f.Proj, "commit", "-q", "-m", "Reorder backlog", "--", "docs/BACKLOG.md")
			return landT1(f)
		}},
		{Name: "land: STOP BRANCH_MISSING", Want: "STOP BRANCH_MISSING", Run: func(f *Fixture) []string {
			return land("agent/nothing-here")
		}},
		{Name: "land: STOP BRANCH_TOUCHES_BOARD", Want: "STOP BRANCH_TOUCHES_BOARD", Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(t1Dir(f), ".agent-kanban/x.json", "{}\n")
			f.commitAll(t1Dir(f), "a stale board copy")
			return land(b)
		}},
		{Name: "land: STOP WORKTREE_BUSY", Want: "STOP WORKTREE_BUSY", Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(filepath.Join(f.Proj, ".git", "worktrees", "agent-t1"), "MERGE_HEAD", f.git(t1Dir(f), "rev-parse", "HEAD")+"\n")
			return land(b)
		}},
		{Name: "land: STOP WORKTREE_DIRTY", Want: "STOP WORKTREE_DIRTY", Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(t1Dir(f), "b.txt", "uncommitted\n")
			return land(b)
		}},
		{Name: "land: STOP MERGE_CONFLICT", Want: "STOP MERGE_CONFLICT", Run: func(f *Fixture) []string {
			b := t1(f)
			f.matePush("a.txt", "mate\n")
			return land(b)
		}},
		{Name: "land: STOP QUEUE_CONFLICT", Want: "STOP QUEUE_CONFLICT", Run: func(f *Fixture) []string {
			b := t1(f)
			f.git(f.Mate, "pull", "-q", "--ff-only")
			appendTo(f, f.Mate, "docs/BACKLOG.md", "- mate item\n")
			f.matePushAll("Update backlog")
			appendTo(f, f.Proj, "docs/BACKLOG.md", "- our item\n")
			return land(b)
		}},
		{Name: "land: STOP SQUASH_DIVERGED", Want: "STOP SQUASH_DIVERGED", Run: func(f *Fixture) []string {
			f.landing()["squash"] = true
			b := t1(f)
			f.ownCommit("docs/BACKLOG.md", f.read(f.Proj, "docs/BACKLOG.md")+"- sweep item\n")
			f.matePush("notes.txt", "mate\n")
			return land(b)
		}},
		{Name: "land: STOP HARNESS_FAILED", Want: "STOP HARNESS_FAILED", Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(t1Dir(f), "a.txt", "FAIL\n")
			f.commitAll(t1Dir(f), "break it")
			return land(b)
		}},
		{Name: "land: STOP HARNESS_FAILED_ON_MAIN", Want: "STOP HARNESS_FAILED_ON_MAIN", Run: func(f *Fixture) []string {
			// A harness that needs an ignored dependency fails on main as well as on the merge.
			f.Manifest["harness_command"] = "test -f node_modules/ok && sh verify.sh"
			return landT1(f)
		}},
		{Name: "land: STOP HARNESS_TIMEOUT", Want: "STOP HARNESS_TIMEOUT", Run: func(f *Fixture) []string {
			f.Manifest["harness_command"] = "sleep 30"
			f.landing()["harness_timeout"] = "2s"
			return landT1(f)
		}},
		{Name: "land: STOP SUBMODULE_FAILED", Want: "STOP SUBMODULE_FAILED", Run: func(f *Fixture) []string {
			lib := submodule(f)
			b := t1(f)
			if err := os.Rename(lib, lib+".gone"); err != nil {
				f.fail("%v", err)
			}
			return land(b)
		}},
		{Name: "land: STOP MAIN_DIRTY_OVERLAP", Want: "STOP MAIN_DIRTY_OVERLAP", Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(f.Proj, "a.txt", "human\n")
			return land(b)
		}},
		{Name: "land: STOP MAIN_MOVED", Want: "STOP MAIN_MOVED", Run: func(f *Fixture) []string {
			b := t1(f)
			f.hooks.beforeFF = func() error {
				f.ownCommit("docs/BACKLOG.md", f.read(f.Proj, "docs/BACKLOG.md")+"- moved\n")
				return nil
			}
			return land(b)
		}},
		{Name: "land: STOP NOT_LANDED", Want: "STOP NOT_LANDED", Run: func(f *Fixture) []string {
			return land(t1(f), "--cleanup-only")
		}},
		{Name: "land: STOP GIT_TOO_OLD", Want: "STOP GIT_TOO_OLD", Alone: true, Run: func(f *Fixture) []string {
			args := landT1(f)
			fake := filepath.Join(f.Dir, "oldgit")
			if runtime.GOOS == "windows" {
				f.write(fake, "git.bat", "@echo git version 2.30.1\r\n")
			} else {
				f.write(fake, "git", "#!/bin/sh\necho git version 2.30.1\n")
				os.Chmod(filepath.Join(fake, "git"), 0o755)
			}
			path := os.Getenv("PATH")
			os.Setenv("PATH", fake+string(os.PathListSeparator)+path)
			f.after = append(f.after, func() { os.Setenv("PATH", path) })
			return args
		}},

		// HELD: the landing is on local main, unpushed.
		{Name: "land: HELD PUSH_REJECTED", Want: "HELD PUSH_REJECTED", Run: func(f *Fixture) []string {
			b := t1(f)
			rejectPushes(f)
			return land(b)
		}},
		{Name: "land: HELD PUSH_FAILED", Want: "HELD PUSH_FAILED", Run: func(f *Fixture) []string {
			b := t1(f)
			f.hooks.beforePush = func(int) error {
				if err := os.Rename(f.Remote, f.Remote+".gone"); err != nil {
					f.fail("%v", err)
				}
				return nil
			}
			return land(b)
		}},
		{Name: "land: HELD PUSH_RACE", Want: "HELD PUSH_RACE", Run: func(f *Fixture) []string {
			b := t1(f)
			f.hooks.beforePush = func(attempt int) error {
				f.matePush(fmt.Sprintf("m%d.txt", attempt), "mate\n")
				return nil
			}
			return land(b)
		}},
		{Name: "land: HELD REBUILD_CONFLICT", Want: "HELD REBUILD_CONFLICT", Run: func(f *Fixture) []string {
			b := t1(f)
			f.hooks.beforePush = func(attempt int) error {
				if attempt == 1 {
					f.matePush("a.txt", "mate\n")
				}
				return nil
			}
			return land(b)
		}},
		{Name: "land: HELD REBUILD_HARNESS_FAILED", Want: "HELD REBUILD_HARNESS_FAILED", Run: func(f *Fixture) []string {
			b := t1(f)
			f.hooks.beforePush = func(attempt int) error {
				if attempt == 1 {
					f.matePush("m.txt", "FAIL\n")
				}
				return nil
			}
			return land(b)
		}},
		{Name: "land: HELD SQUASH_PUSH_RACE", Want: "HELD SQUASH_PUSH_RACE", Run: func(f *Fixture) []string {
			f.landing()["squash"] = true
			b := t1(f)
			f.hooks.beforePush = func(attempt int) error {
				if attempt == 1 {
					f.matePush("m.txt", "mate\n")
				}
				return nil
			}
			return land(b)
		}},
		{Name: "land: HELD MAIN_DIRTY_OVERLAP", Want: "HELD MAIN_DIRTY_OVERLAP", Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(f.Proj, "notes.txt", "human\n")
			f.hooks.beforePush = func(attempt int) error {
				if attempt == 1 {
					f.matePush("notes.txt", "mate\n")
				}
				return nil
			}
			return land(b)
		}},

		// NOTE and ASK lines beside a landing.
		{Name: "land: NOTE LOCK_STALE", Want: "LANDED", Lines: []string{"NOTE LOCK_STALE"}, Run: func(f *Fixture) []string {
			f.lock(os.Getpid(), time.Now().Add(-48*time.Hour))
			return landT1(f)
		}},
		{Name: "land: NOTE NO_WORKTREE and NOTE BRANCH_KEPT", Want: "LANDED", Lines: []string{"NOTE NO_WORKTREE", "NOTE BRANCH_KEPT"}, Run: func(f *Fixture) []string {
			f.git(f.Proj, "switch", "-q", "-c", "feature")
			f.write(f.Proj, "c.txt", "c\n")
			f.commitAll(f.Proj, "feature work")
			f.git(f.Proj, "switch", "-q", "main")
			return land("feature")
		}},
		{Name: "land: NOTE ALREADY_REMOVED", Want: "LANDED", Lines: []string{"NOTE ALREADY_REMOVED"}, Run: func(f *Fixture) []string {
			b := t1(f)
			if out, code := f.run(land(b)...); code != 0 {
				f.fail("the first land: exit %d\n%s", code, out)
			}
			return land(b, "--cleanup-only")
		}},
		{Name: "land: NOTE HARNESS_DIRTIED_TREE", Want: "LANDED", Lines: []string{"NOTE HARNESS_DIRTIED_TREE"}, Run: func(f *Fixture) []string {
			f.Manifest["harness_command"] = "sh verify.sh && echo dirty >> notes.txt"
			return landT1(f)
		}},
		{Name: "land: NOTE QUEUE_COMMIT_FAILED", Want: "LANDED", Lines: []string{"NOTE QUEUE_COMMIT_FAILED"}, Run: func(f *Fixture) []string {
			b := t1(f)
			appendTo(f, f.Proj, "docs/BACKLOG.md", "- orchestrator item\n")
			f.hooks.afterFF = func() error {
				f.write(filepath.Join(f.Proj, ".git"), "index.lock", "")
				return nil
			}
			return land(b)
		}},
		{Name: "land: NOTE QUEUE_STAGED", Want: "LANDED", Lines: []string{"NOTE QUEUE_STAGED"}, Run: func(f *Fixture) []string {
			b := t1(f)
			appendTo(f, f.Proj, "docs/BACKLOG.md", "- staged by a human\n")
			f.git(f.Proj, "add", "docs/BACKLOG.md")
			return land(b)
		}},
		{Name: "land: NOTE KNOWLEDGE_UNKNOWN", Want: "LANDED", Lines: []string{"NOTE KNOWLEDGE_UNKNOWN"}, Run: func(f *Fixture) []string {
			return land(t1(f), "--learned", "nobody: a fact")
		}},
		{Name: "land: NOTE KNOWLEDGE_FULL", Want: "LANDED", Lines: []string{"NOTE KNOWLEDGE_FULL"}, Run: func(f *Fixture) []string {
			f.git(f.Mate, "pull", "-q", "--ff-only")
			text := f.read(f.Mate, "docs/agents/t1.md")
			for n := strings.Count(text, "\n"); n < knowledge.MaxLines; n++ {
				text += "- filler fact.\n"
			}
			f.write(f.Mate, "docs/agents/t1.md", text)
			f.matePushAll("t1 knowledge: fill it")
			return land(t1(f), "--learned", "t1: one line too many")
		}},
		{Name: "land: NOTE LEARNED_SKIPPED", Want: "LANDED", Lines: []string{"NOTE LEARNED_SKIPPED"}, Run: func(f *Fixture) []string {
			appendTo(f, f.Proj, "docs/agents/t1.md", "- a human's edit\n")
			return land(t1(f), "--learned", "t1: a fact")
		}},
		{Name: "land: NOTE BOARD_LAND_FAILED", Want: "LANDED", Lines: []string{"NOTE BOARD_LAND_FAILED"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.board(b, 1)
			return land(b)
		}},
		{Name: "land: ASK CLEANUP_KEPT_FILE", Want: "LANDED", Lines: []string{"ASK CLEANUP_KEPT_FILE"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(t1Dir(f), ".env", "KEY=1\n")
			return land(b)
		}},
		{Name: "land: ASK CLEANUP_DIRTY", Want: "LANDED", Lines: []string{"ASK CLEANUP_DIRTY"}, Run: func(f *Fixture) []string {
			f.Manifest["harness_command"] = "sh verify.sh && echo log > out.log"
			return landT1(f)
		}},
		{Name: "land: ASK CLEANUP_UNMERGED", Want: "LANDED", Lines: []string{"ASK CLEANUP_UNMERGED"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.hooks.afterFF = func() error {
				f.write(t1Dir(f), "late.txt", "late\n")
				f.commitAll(t1Dir(f), "a commit after the landing")
				return nil
			}
			return land(b)
		}},
		{Name: "land: ASK CLEANUP_OTHER", Want: "LANDED", Lines: []string{"ASK CLEANUP_OTHER"}, Run: func(f *Fixture) []string {
			return land(f.worktreeAt("agent/t1", "../sibling", "t1"))
		}},
		{Name: "land: NOTE WORKTREE_LEFT_DETACHED", Want: "LANDED", Lines: []string{"NOTE WORKTREE_LEFT_DETACHED"}, Run: func(f *Fixture) []string {
			dir := t1Dir(f)
			f.git(f.Proj, "worktree", "add", "-q", "-b", "worktree-agent-t1", dir, "origin/main")
			f.write(dir, "t1-new.txt", "new\n")
			f.commitAll(dir, "task t1")
			f.matePush("a.txt", "mate\n")
			f.Manifest["harness_command"] = "sh verify.sh && echo x >> a.txt"
			return land("worktree-agent-t1")
		}},
		{Name: "land: NOTE SUBMODULES_LAG", Want: "LANDED", Lines: []string{"NOTE SUBMODULES_LAG"}, Run: func(f *Fixture) []string {
			return land(bumpSubmodule(f, submodule(f), true))
		}},
		{Name: "land: ASK CLEANUP_SUBMODULE", Want: "LANDED", Lines: []string{"ASK CLEANUP_SUBMODULE"}, Run: func(f *Fixture) []string {
			return land(bumpSubmodule(f, submodule(f), false))
		}},
		{Name: "land: ASK CLEANUP_REFLOG_ONLY", Want: "LANDED", Lines: []string{"ASK CLEANUP_REFLOG_ONLY"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(t1Dir(f), "scratch.txt", "x\n")
			f.commitAll(t1Dir(f), "scratch")
			f.git(t1Dir(f), "reset", "-q", "--hard", "HEAD~1")
			return land(b)
		}},

		// worktrees new.
		{Name: "worktrees new: a worktree from origin's main", Want: "WORKTREE", Run: func(f *Fixture) []string { return worktreesNew() }},
		{Name: "worktrees new: rerun on its worktree", Want: "WORKTREE", Run: func(f *Fixture) []string {
			if out, code := f.run(worktreesNew()...); code != 0 {
				f.fail("the first run: exit %d\n%s", code, out)
			}
			return worktreesNew()
		}},
		{Name: "worktrees new: isolation", Want: "ISOLATION", Lines: []string{"NOTE USE_ISOLATION"}, Client: "claude", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "isolation"
			return worktreesNew()
		}},
		{Name: "worktrees new: in-place", Want: "IN-PLACE", Lines: []string{"NOTE USE_MAIN_CHECKOUT"}, Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			return worktreesNew()
		}},
		{Name: "worktrees new: STOP NOT_AUTHORIZED", Want: "STOP NOT_AUTHORIZED", Run: func(f *Fixture) []string {
			f.Committing = false
			return worktreesNew()
		}},
		{Name: "worktrees new: STOP NOT_IGNORED", Want: "STOP NOT_IGNORED", Run: func(f *Fixture) []string {
			f.write(f.Proj, ".gitignore", ".env\n")
			return worktreesNew()
		}},
		{Name: "worktrees new: STOP BOARD_NOT_COMMITTED", Want: "STOP BOARD_NOT_COMMITTED", Run: func(f *Fixture) []string {
			f.Manifest["work_queue"] = "agent-kanban"
			return worktreesNew()
		}},
		{Name: "worktrees new: STOP PATH_EXISTS", Want: "STOP PATH_EXISTS", Run: func(f *Fixture) []string {
			f.write(f.Proj, ".worktrees/t2/keep.txt", "the user's\n")
			return worktreesNew()
		}},
		{Name: "worktrees new: STOP BRANCH_EXISTS", Want: "STOP BRANCH_EXISTS", Run: func(f *Fixture) []string {
			f.git(f.Proj, "branch", "agent/t2")
			return worktreesNew()
		}},
		{Name: "worktrees new: NOTE FETCH_FAILED", Want: "WORKTREE", Lines: []string{"NOTE FETCH_FAILED"}, Run: func(f *Fixture) []string {
			f.git(f.Proj, "remote", "set-url", "origin", filepath.Join(f.Dir, "gone.git"))
			return worktreesNew()
		}},
		{Name: "worktrees new: NOTE SUBMODULE_FAILED", Want: "WORKTREE", Lines: []string{"NOTE SUBMODULE_FAILED"}, Run: func(f *Fixture) []string {
			lib := submodule(f)
			if err := os.Rename(lib, lib+".gone"); err != nil {
				f.fail("%v", err)
			}
			return worktreesNew()
		}},
		{Name: "worktrees new: NOTE BOARD_BRANCH_NOT_RECORDED", Want: "WORKTREE", Lines: []string{"NOTE BOARD_BRANCH_NOT_RECORDED"}, Run: func(f *Fixture) []string {
			f.git(f.Mate, "pull", "-q", "--ff-only")
			f.write(f.Mate, boardLauncher, "#!/bin/sh\n")
			f.matePushAll("add the board launcher")
			f.git(f.Proj, "pull", "-q", "--ff-only")
			f.board("", 1)
			return worktreesNew("--card", "3")
		}},

		// scaffold-commit.
		{Name: "scaffold-commit: commits the scaffold", Want: "COMMITTED", Run: func(f *Fixture) []string {
			editInstructions(f)
			return scaffoldCommit()
		}},
		{Name: "scaffold-commit: ASK PREEXISTING_CHANGE for a hand edit", Want: "NOTHING", Lines: []string{"ASK PREEXISTING_CHANGE"}, Run: func(f *Fixture) []string {
			editInstructions(f)
			return []string{"scaffold-commit"}
		}},
		{Name: "scaffold-commit: a pre-commit hook that rewrites a file", Want: "COMMITTED", Lines: []string{"STEP hook pre-commit"}, Run: func(f *Fixture) []string {
			editInstructions(f)
			f.write(filepath.Join(f.Proj, ".git", "hooks"), "pre-commit", "#!/bin/sh\necho rewriting CLAUDE.md\necho hooked >> CLAUDE.md\ngit add CLAUDE.md\n")
			os.Chmod(filepath.Join(f.Proj, ".git", "hooks", "pre-commit"), 0o755)
			return scaffoldCommit()
		}},
		{Name: "scaffold-commit: nothing to commit", Want: "NOTHING", Run: func(f *Fixture) []string { return []string{"scaffold-commit"} }},
		{Name: "scaffold-commit: --dry-run", Want: "DRY-RUN", Run: func(f *Fixture) []string {
			editInstructions(f)
			return scaffoldCommit("--dry-run")
		}},
		{Name: "scaffold-commit: STOP PATH_PARTIALLY_STAGED", Want: "STOP PATH_PARTIALLY_STAGED", Run: func(f *Fixture) []string {
			editInstructions(f)
			f.git(f.Proj, "add", "CLAUDE.md", "AGENTS.md")
			editInstructions(f)
			return scaffoldCommit()
		}},
		{Name: "scaffold-commit: STOP COMMIT_FAILED", Want: "STOP COMMIT_FAILED", Run: func(f *Fixture) []string {
			editInstructions(f)
			f.write(filepath.Join(f.Proj, ".git", "hooks"), "pre-commit", "#!/bin/sh\nexit 1\n")
			os.Chmod(filepath.Join(f.Proj, ".git", "hooks", "pre-commit"), 0o755)
			return scaffoldCommit()
		}},
		{Name: "scaffold-commit: NOTE PUSH_SKIPPED", Want: "COMMITTED", Lines: []string{"NOTE PUSH_SKIPPED"}, Run: func(f *Fixture) []string {
			editInstructions(f)
			f.matePush("notes.txt", "mate\n")
			return scaffoldCommit("--push")
		}},
		{Name: "scaffold-commit: NOTE PUSH_REJECTED", Want: "COMMITTED", Lines: []string{"NOTE PUSH_REJECTED"}, Run: func(f *Fixture) []string {
			editInstructions(f)
			rejectPushes(f)
			return scaffoldCommit("--push")
		}},

		// sweep. The fixture's backlog has an In flight item with no branch.
		{Name: "sweep: nothing in flight", Want: "SWEEP: CLEAN", Run: func(f *Fixture) []string {
			noInflight(f)
			return []string{"sweep"}
		}},
		{Name: "sweep: an In flight item with an unmerged worktree", Want: "SWEEP: ATTENTION", Lines: []string{"INFLIGHT item"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(f.Proj, "docs/BACKLOG.md", "# Backlog\n\n## In flight\n- t1 Branch: "+b+"\n")
			return []string{"sweep"}
		}},
		{Name: "sweep: NOTE LANDING_IN_PROGRESS", Want: "SWEEP", Lines: []string{"NOTE LANDING_IN_PROGRESS"}, Run: func(f *Fixture) []string {
			f.lock(os.Getpid(), time.Now())
			return []string{"sweep"}
		}},
		{Name: "sweep: NOTE FETCH_FAILED", Want: "SWEEP", Lines: []string{"NOTE FETCH_FAILED"}, Run: func(f *Fixture) []string {
			f.git(f.Proj, "remote", "set-url", "origin", filepath.Join(f.Dir, "gone.git"))
			return []string{"sweep"}
		}},
		{Name: "sweep: NOTE CONFIG_MISSING", Want: "SWEEP", Lines: []string{"NOTE CONFIG_MISSING"}, Run: func(f *Fixture) []string {
			delete(f.Manifest, "landing")
			return []string{"sweep"}
		}},
		{Name: "sweep: NOTE CONFIG_INVALID", Want: "SWEEP", Lines: []string{"NOTE CONFIG_INVALID"}, Run: func(f *Fixture) []string {
			f.landing()["squash"] = "yes"
			return []string{"sweep"}
		}},
		// The sweep splits scaffold files a landing tool wrote from ones someone else changed.
		{Name: "sweep: NOTE SCAFFOLD_CHANGED", Want: "SWEEP: ATTENTION", Lines: []string{"NOTE SCAFFOLD_CHANGED"}, Run: func(f *Fixture) []string {
			noInflight(f)
			f.write(f.Proj, ".claude/agents/x.md", "---\nname: x\n---\n")
			f.write(f.Proj, ".codex/agents/x.toml", "name = \"x\"\n")
			return []string{"sweep"}
		}},
		{Name: "sweep: NOTE SCAFFOLD_UNCOMMITTED", Want: "SWEEP: ATTENTION", Lines: []string{"NOTE SCAFFOLD_UNCOMMITTED"}, Templates: true, Run: func(f *Fixture) []string {
			noInflight(f)
			if out, code := f.run("hooks-install", "--sweep"); code != 0 {
				f.fail("hooks install: exit %d\n%s", code, out)
			}
			return []string{"sweep"}
		}},
		// In flight items: a branch with nothing committed yet, and one merged by hand.
		{Name: "sweep: an In flight item with no commits yet", Want: "SWEEP", Lines: []string{"INFLIGHT item 1 agent/t2: no commits yet"}, Run: func(f *Fixture) []string {
			if out, code := f.run("worktrees-new", "t2"); code != 0 {
				f.fail("worktrees new: exit %d\n%s", code, out)
			}
			f.write(f.Proj, "docs/BACKLOG.md", "# Backlog\n\n## In flight\n- t2. Branch: agent/t2\n")
			return []string{"sweep"}
		}},
		{Name: "sweep: an In flight item merged without land", Want: "SWEEP", Lines: []string{"INFLIGHT item 1 worktree-agent-t1: merged"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.git(f.Proj, "merge", "-q", "--no-ff", "-m", "merged by hand", b)
			f.write(f.Proj, "docs/BACKLOG.md", "# Backlog\n\n## In flight\n- t1. Branch: "+b+"\n")
			return []string{"sweep"}
		}},
		{Name: "sweep: NOTE PUSH_SKIPPED", Want: "SWEEP", Lines: []string{"NOTE PUSH_SKIPPED"}, Run: func(f *Fixture) []string {
			appendTo(f, f.Proj, "docs/BACKLOG.md", "- a queue edit\n")
			f.write(f.Proj, "c.txt", "c\n")
			f.commitAll(f.Proj, "a human's commit")
			return []string{"sweep"}
		}},
		{Name: "sweep: NOTE PUSH_REJECTED", Want: "SWEEP", Lines: []string{"NOTE PUSH_REJECTED"}, Run: func(f *Fixture) []string {
			appendTo(f, f.Proj, "docs/BACKLOG.md", "- a queue edit\n")
			rejectPushes(f)
			return []string{"sweep"}
		}},
		{Name: "sweep: NOTE QUEUE_STAGED", Want: "SWEEP", Lines: []string{"NOTE QUEUE_STAGED"}, Run: func(f *Fixture) []string {
			appendTo(f, f.Proj, "docs/BACKLOG.md", "- staged by a human\n")
			f.git(f.Proj, "add", "docs/BACKLOG.md")
			return []string{"sweep"}
		}},

		// land --in-place: the main checkout's own changes, by path.
		{Name: "land --in-place: lands the named paths", Want: "LANDED in-place", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			f.write(f.Proj, "a.txt", "v2 in place\n")
			return inPlace("a.txt")
		}},
		{Name: "land --in-place: NOTE HARNESS_SAW_HUMAN_WORK", Want: "LANDED in-place", Lines: []string{"NOTE HARNESS_SAW_HUMAN_WORK"}, Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			f.write(f.Proj, "a.txt", "v2 in place\n")
			f.write(f.Proj, "notes.txt", "a human's edit\n")
			return inPlace("a.txt")
		}},
		{Name: "land --in-place: STOP PATH_UNCHANGED", Want: "STOP PATH_UNCHANGED", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			return inPlace("b.txt")
		}},
		{Name: "land --in-place: STOP PATH_PARTIALLY_STAGED", Want: "STOP PATH_PARTIALLY_STAGED", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			f.write(f.Proj, "a.txt", "staged\n")
			f.git(f.Proj, "add", "a.txt")
			f.write(f.Proj, "a.txt", "edited again\n")
			return inPlace("a.txt")
		}},
		{Name: "land --in-place: STOP BRANCH_TOUCHES_BOARD", Want: "STOP BRANCH_TOUCHES_BOARD", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			f.write(f.Proj, ".agent-kanban/board.json", "{}\n")
			return inPlace(".agent-kanban/board.json")
		}},
		{Name: "land --in-place: STOP HARNESS_FAILED", Want: "STOP HARNESS_FAILED", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			f.write(f.Proj, "a.txt", "FAIL\n")
			return inPlace("a.txt")
		}},
		{Name: "land --in-place: STOP COMMIT_FAILED", Want: "STOP COMMIT_FAILED", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			f.write(f.Proj, "a.txt", "v2 in place\n")
			f.write(filepath.Join(f.Proj, ".git", "hooks"), "pre-commit", "#!/bin/sh\nexit 1\n")
			os.Chmod(filepath.Join(f.Proj, ".git", "hooks", "pre-commit"), 0o755)
			return inPlace("a.txt")
		}},
		{Name: "land --in-place: STOP MAIN_BEHIND_DIVERGED", Want: "STOP MAIN_BEHIND_DIVERGED", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			f.ownCommit("docs/BACKLOG.md", f.read(f.Proj, "docs/BACKLOG.md")+"- sweep item\n")
			f.matePush("notes.txt", "mate\n")
			f.write(f.Proj, "a.txt", "v2 in place\n")
			return inPlace("a.txt")
		}},
		{Name: "land --in-place: STOP MAIN_DIRTY_OVERLAP", Want: "STOP MAIN_DIRTY_OVERLAP", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			f.matePush("a.txt", "mate\n")
			f.write(f.Proj, "a.txt", "v2 in place\n")
			return inPlace("a.txt")
		}},
		{Name: "land --in-place: HELD PUSH_REJECTED", Want: "HELD PUSH_REJECTED", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			f.write(f.Proj, "a.txt", "v2 in place\n")
			rejectPushes(f)
			return inPlace("a.txt")
		}},
		{Name: "land --in-place: HELD PUSH_FAILED", Want: "HELD PUSH_FAILED", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			f.write(f.Proj, "a.txt", "v2 in place\n")
			f.hooks.beforePush = func(int) error {
				if err := os.Rename(f.Remote, f.Remote+".gone"); err != nil {
					f.fail("%v", err)
				}
				return nil
			}
			return inPlace("a.txt")
		}},

		// knowledge learn.
		{Name: "knowledge learn: adds a line", Want: "LEARNED", Run: func(f *Fixture) []string {
			return []string{"knowledge-learn", "t1: a.txt holds the value"}
		}},
		{Name: "knowledge learn: --commit", Want: "LEARNED", Run: func(f *Fixture) []string {
			return []string{"knowledge-learn", "t1: a.txt holds the value", "--commit"}
		}},
		{Name: "knowledge learn: STOP CONFIG_AUTHORIZATION", Want: "STOP CONFIG_AUTHORIZATION", Run: func(f *Fixture) []string {
			f.Committing = false
			return []string{"knowledge-learn", "t1: a fact", "--commit"}
		}},
		{Name: "knowledge learn: STOP LOCKED", Want: "STOP LOCKED", Run: func(f *Fixture) []string {
			f.lock(os.Getpid(), time.Now())
			return []string{"knowledge-learn", "t1: a fact", "--commit"}
		}},
		{Name: "knowledge learn: NOTE KNOWLEDGE_UNKNOWN", Want: "LEARNED", Lines: []string{"NOTE KNOWLEDGE_UNKNOWN"}, Run: func(f *Fixture) []string {
			return []string{"knowledge-learn", "nobody: a fact"}
		}},
		{Name: "knowledge learn: NOTE KNOWLEDGE_FULL", Want: "LEARNED", Lines: []string{"NOTE KNOWLEDGE_FULL"}, Run: func(f *Fixture) []string {
			text := f.read(f.Proj, "docs/agents/t1.md")
			for n := strings.Count(text, "\n"); n < knowledge.MaxLines; n++ {
				text += "- filler fact.\n"
			}
			f.write(f.Proj, "docs/agents/t1.md", text)
			return []string{"knowledge-learn", "t1: one line too many"}
		}},
		{Name: "knowledge learn: NOTE LEARNED_SKIPPED", Want: "LEARNED", Lines: []string{"NOTE LEARNED_SKIPPED"}, Run: func(f *Fixture) []string {
			appendTo(f, f.Proj, "docs/agents/t1.md", "- a human's edit\n")
			return []string{"knowledge-learn", "t1: a fact", "--commit"}
		}},

		// init: a fresh repository, or the fixture's own scaffold.
		{Name: "init: a fresh project", Want: "INITIALIZED", Lines: []string{"NOTE BOARD_AVAILABLE"}, Templates: true, Run: func(f *Fixture) []string {
			fresh(f)
			return initCaseArgs("--harness", "sh verify.sh")
		}},
		{Name: "init: NOTE HARNESS_UNSET", Want: "INITIALIZED", Lines: []string{"NOTE HARNESS_UNSET"}, Templates: true, Run: func(f *Fixture) []string {
			fresh(f)
			return initCaseArgs()
		}},
		{Name: "init: NOTE AUDIT_NOT_COPIED", Want: "INITIALIZED", Lines: []string{"NOTE AUDIT_NOT_COPIED"}, Templates: true, Run: func(f *Fixture) []string {
			fresh(f)
			f.adjust = func(p *Project) { p.BundleDir = "" }
			return initCaseArgs("--harness", "sh verify.sh")
		}},
		{Name: "init: ASK EXISTS over an existing scaffold", Want: "INITIALIZED", Lines: []string{"ASK EXISTS"}, Templates: true, Run: func(f *Fixture) []string {
			return initCaseArgs("--harness", "sh verify.sh")
		}},
		{Name: "init: --dry-run", Want: "DRY-RUN", Templates: true, Run: func(f *Fixture) []string {
			fresh(f)
			return initCaseArgs("--harness", "sh verify.sh", "--dry-run")
		}},
		{Name: "init: STOP CONFIG_INVALID", Want: "STOP CONFIG_INVALID", Templates: true, Run: func(f *Fixture) []string {
			fresh(f)
			return []string{"init", "--committing", "yes", "--pushing", "no", "--branch", "main", "--worktrees", "isolation"}
		}},

		// render: raw template text, no keyword lines.
		{Name: "render: operating-model", Lines: []string{"## Operating model"}, Templates: true, Run: func(f *Fixture) []string {
			return []string{"render", "operating-model", "--committing", "yes", "--pushing", "no"}
		}},
		{Name: "render: landing", Lines: []string{"# Landing runbook"}, Templates: true, Run: func(f *Fixture) []string {
			return []string{"render", "landing"}
		}},
		{Name: "render: an unknown kind is a usage error", Lines: []string{"usage error"}, Run: func(f *Fixture) []string {
			return []string{"render", "nothing"}
		}},

		// hooks install.
		{Name: "hooks install: installs the sweep hook", Want: "INSTALLED", Lines: []string{"NOTE HOOK_CHANGED"}, Templates: true, Run: func(f *Fixture) []string {
			return []string{"hooks-install", "--sweep"}
		}},
		{Name: "hooks install: rerun", Want: "NOTHING", Templates: true, Run: func(f *Fixture) []string {
			if out, code := f.run("hooks-install", "--sweep"); code != 0 {
				f.fail("the first install: exit %d\n%s", code, out)
			}
			return []string{"hooks-install", "--sweep"}
		}},
		{Name: "hooks install: --dry-run", Want: "DRY-RUN", Templates: true, Run: func(f *Fixture) []string {
			return []string{"hooks-install", "--sweep", "--dry-run"}
		}},
		{Name: "hooks install: STOP SETTINGS_INVALID", Want: "STOP SETTINGS_INVALID", Templates: true, Run: func(f *Fixture) []string {
			f.write(f.Proj, ".claude/settings.json", "[]\n")
			f.write(f.Proj, ".codex/hooks.json", "[]\n")
			return []string{"hooks-install", "--sweep"}
		}},
		{Name: "hooks install: STOP LOCKED", Want: "STOP LOCKED", Templates: true, Run: func(f *Fixture) []string {
			f.lock(os.Getpid(), time.Now())
			return []string{"hooks-install", "--sweep"}
		}},

		// probe.
		{Name: "probe hygiene: PASS", Want: "PROBE hygiene: PASS", Run: func(f *Fixture) []string { return probeHygiene("FAIL") }},
		{Name: "probe hygiene: FAIL NOT_IGNORED", Want: "PROBE hygiene: FAIL NOT_IGNORED", Run: func(f *Fixture) []string {
			f.write(f.Proj, ".gitignore", ".scratch/\n.env\n")
			return probeHygiene("FAIL")
		}},
		{Name: "probe hygiene: FAIL BASELINE_FAILED", Want: "PROBE hygiene: FAIL BASELINE_FAILED", Run: func(f *Fixture) []string {
			f.write(f.Proj, "a.txt", "FAIL\n")
			f.commitAll(f.Proj, "break main")
			return probeHygiene("FAIL")
		}},
		{Name: "probe hygiene: FAIL PROBE_NOT_FAILING", Want: "PROBE hygiene: FAIL PROBE_NOT_FAILING", Run: func(f *Fixture) []string {
			return probeHygiene("all good")
		}},
		{Name: "probe hygiene: FAIL HARNESS_SEES_WORKTREES", Want: "PROBE hygiene: FAIL HARNESS_SEES_WORKTREES", Run: func(f *Fixture) []string {
			// A harness that reads every x.txt under .worktrees/, as a recursive tool would.
			f.Manifest["harness_command"] = `sh verify.sh && test -z "$(cat .worktrees/*/x.txt 2>/dev/null)"`
			return probeHygiene("FAIL")
		}},
		{Name: "probe build-dirty: CLEAN", Want: "PROBE build-dirty: CLEAN", Run: func(f *Fixture) []string { return []string{"probe", "build-dirty"} }},
		{Name: "probe build-dirty: DIRTY", Want: "PROBE build-dirty: DIRTY", Lines: []string{"NOTE BUILD_DIRTIES"}, Run: func(f *Fixture) []string {
			f.Manifest["harness_command"] = "sh verify.sh && echo log > out.log"
			return []string{"probe", "build-dirty"}
		}},
		{Name: "probe build-dirty: NOTE PROBE_HARNESS_FAILED", Want: "PROBE build-dirty", Lines: []string{"NOTE PROBE_HARNESS_FAILED"}, Run: func(f *Fixture) []string {
			f.Manifest["harness_command"] = "exit 1"
			return []string{"probe", "build-dirty"}
		}},
		{Name: "probe sandbox: WORKTREES OK", Want: "PROBE sandbox: WORKTREES OK", Run: func(f *Fixture) []string { return []string{"probe", "sandbox"} }},

		// fresh-clone.
		{Name: "fresh-clone: PASS", Want: "FRESH-CLONE: PASS", Run: func(f *Fixture) []string { return []string{"fresh-clone"} }},
		{Name: "fresh-clone: FAIL on a harness that needs an untracked file", Want: "FRESH-CLONE: FAIL", Run: func(f *Fixture) []string {
			f.Manifest["harness_command"] = "test -f local.cfg && sh verify.sh"
			f.write(f.Proj, "local.cfg", "only here\n")
			return []string{"fresh-clone"}
		}},
		{Name: "fresh-clone: NOTE WORKING_COPY", Want: "FRESH-CLONE: PASS", Lines: []string{"NOTE WORKING_COPY"}, Run: func(f *Fixture) []string {
			return []string{"fresh-clone", "--working-copy"}
		}},
		{Name: "fresh-clone: NOTE KEPT", Want: "FRESH-CLONE: PASS", Lines: []string{"NOTE KEPT"}, Run: func(f *Fixture) []string {
			return []string{"fresh-clone", "--keep"}
		}},
		{Name: "fresh-clone: STOP NOT_IGNORED", Want: "STOP NOT_IGNORED", Run: func(f *Fixture) []string {
			f.write(f.Proj, ".gitignore", ".worktrees/\n.env\n")
			return []string{"fresh-clone"}
		}},

		// knowledge diff and knowledge reviewed.
		{Name: "knowledge diff: the owned paths' history", Want: "DIFF t1", Run: func(f *Fixture) []string {
			f.ownCommit("docs/BACKLOG.md", f.read(f.Proj, "docs/BACKLOG.md")+"- moved\n")
			f.write(f.Proj, "a.txt", "v2\n")
			f.commitAll(f.Proj, "change a")
			return []string{"knowledge-diff", "t1"}
		}},
		{Name: "knowledge diff: STOP KNOWLEDGE_UNKNOWN", Want: "STOP KNOWLEDGE_UNKNOWN", Run: func(f *Fixture) []string {
			return []string{"knowledge-diff", "nobody"}
		}},
		{Name: "knowledge diff: STOP NO_OWNS", Want: "STOP NO_OWNS", Run: func(f *Fixture) []string {
			f.write(f.Proj, "docs/agents/t1.md", strings.Replace(f.read(f.Proj, "docs/agents/t1.md"), "Owns: `a.txt`", "Owns a.txt.", 1))
			f.commitAll(f.Proj, "drop Owns")
			return []string{"knowledge-diff", "t1"}
		}},
		{Name: "knowledge diff: STOP NOT_COMMITTED", Want: "STOP NOT_COMMITTED", Run: func(f *Fixture) []string {
			f.write(f.Proj, "docs/agents/t2.md", strings.ReplaceAll(f.read(f.Proj, "docs/agents/t1.md"), "t1", "t2"))
			return []string{"knowledge-diff", "t2"}
		}},
		{Name: "knowledge reviewed: stamps the file", Want: "REVIEWED t1", Run: func(f *Fixture) []string {
			return []string{"knowledge-reviewed", "t1"}
		}},
		{Name: "knowledge reviewed: --commit", Want: "REVIEWED t1", Run: func(f *Fixture) []string {
			return []string{"knowledge-reviewed", "t1", "--commit"}
		}},
		{Name: "knowledge reviewed: STOP CONFIG_AUTHORIZATION", Want: "STOP CONFIG_AUTHORIZATION", Run: func(f *Fixture) []string {
			f.Committing = false
			return []string{"knowledge-reviewed", "t1", "--commit"}
		}},
		{Name: "knowledge reviewed: STOP LOCKED", Want: "STOP LOCKED", Run: func(f *Fixture) []string {
			f.lock(os.Getpid(), time.Now())
			return []string{"knowledge-reviewed", "t1", "--commit"}
		}},
		{Name: "knowledge reviewed: STOP FILE_DIRTY", Want: "STOP FILE_DIRTY", Run: func(f *Fixture) []string {
			appendTo(f, f.Proj, "docs/agents/t1.md", "- a human's edit\n")
			return []string{"knowledge-reviewed", "t1", "--commit"}
		}},
		{Name: "knowledge reviewed: STOP COMMIT_FAILED", Want: "STOP COMMIT_FAILED", Run: func(f *Fixture) []string {
			f.write(filepath.Join(f.Proj, ".git", "hooks"), "pre-commit", "#!/bin/sh\nexit 1\n")
			os.Chmod(filepath.Join(f.Proj, ".git", "hooks", "pre-commit"), 0o755)
			return []string{"knowledge-reviewed", "t1", "--commit"}
		}},

		// migrate refreshes the committed audit copy from the installed skill.
		{Name: "migrate: refreshes the committed audit copy", Want: "MIGRATED", Lines: []string{"STEP migrate refreshed"}, Run: func(f *Fixture) []string {
			bundleCase(f, true)
			return []string{"migrate"}
		}},
		{Name: "migrate: ASK BUNDLE_CORRUPT", Lines: []string{"ASK BUNDLE_CORRUPT"}, Run: func(f *Fixture) []string {
			bundleCase(f, false)
			return []string{"migrate"}
		}},
		{Name: "migrate: NOTE BIN_COMMITTED_OLD without a known bundle", Lines: []string{"NOTE BIN_COMMITTED_OLD"}, Run: func(f *Fixture) []string {
			dir, _ := auditDirFor(f)
			name := "scaffold-audit-" + runtime.GOOS + "-" + runtime.GOARCH
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			f.write(filepath.Join(f.Proj, filepath.FromSlash(dir), "bin"), name, "an older binary\n")
			f.write(filepath.Join(f.Proj, filepath.FromSlash(dir), "bin"), strings.Replace(name, "scaffold-", "codex-", 1), "an older binary\n")
			f.commitAll(f.Proj, "commit the audit copy")
			f.adjust = func(p *Project) { p.BundleDir = "" }
			return []string{"migrate"}
		}},

		// scaffold-commit after init leaves a human's earlier change out unless named.
		{Name: "scaffold-commit: ASK PREEXISTING_CHANGE", Want: "COMMITTED", Lines: []string{"ASK PREEXISTING_CHANGE"}, Templates: true, Run: func(f *Fixture) []string {
			preexisting(f)
			return []string{"scaffold-commit"}
		}},
		{Name: "scaffold-commit: --include a preexisting change", Want: "COMMITTED", NoLines: []string{"ASK PREEXISTING_CHANGE"}, Templates: true, Run: func(f *Fixture) []string {
			preexisting(f)
			return []string{"scaffold-commit", "--include", ".gitignore"}
		}},

		// A file init found absent is the bootstrap's to commit until the first commit takes it.
		{Name: "scaffold-commit: a file init found absent is committed", Want: "COMMITTED", NoLines: []string{"ASK PREEXISTING_CHANGE"}, Templates: true, Run: func(f *Fixture) []string {
			fresh(f)
			initThen(f)
			for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
				f.write(f.root, rel, selftestSeed[rel]+"\nDrafted by the bootstrap.\n")
			}
			return []string{"scaffold-commit"}
		}},
		{Name: "scaffold-commit: ASK PREEXISTING_CHANGE on a file that existed before init", Lines: []string{"ASK PREEXISTING_CHANGE"}, Templates: true, Run: func(f *Fixture) []string {
			fresh(f)
			for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
				f.write(f.root, rel, selftestSeed[rel])
			}
			f.commitAll(f.root, "the answers")
			initThen(f)
			// Both clients' instruction files, so either adapter's scaffold set holds the edit.
			for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
				appendTo(f, f.root, rel, "A human's line.\n")
			}
			return []string{"scaffold-commit"}
		}},
		{Name: "scaffold-commit: ASK PREEXISTING_CHANGE on a new file after the first commit", Lines: []string{"ASK PREEXISTING_CHANGE"}, Templates: true, Run: func(f *Fixture) []string {
			fresh(f)
			for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
				f.write(f.root, rel, selftestSeed[rel])
			}
			f.commitAll(f.root, "the answers")
			initThen(f)
			f.write(f.root, ".claude/agents/a.md", "---\nname: a\n---\n")
			f.write(f.root, ".codex/agents/a.toml", "name = \"a\"\n")
			if out, code := f.run("scaffold-commit"); code != 0 {
				f.fail("the first scaffold-commit: exit %d\n%s", code, out)
			}
			f.write(f.root, ".claude/agents/b.md", "---\nname: b\n---\n")
			f.write(f.root, ".codex/agents/b.toml", "name = \"b\"\n")
			return []string{"scaffold-commit"}
		}},

		// land: an ignored file in the main checkout where the landing writes.
		{Name: "land: STOP MAIN_DIRTY_OVERLAP on an ignored file", Want: "STOP MAIN_DIRTY_OVERLAP", Has: "ignored", Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(filepath.Join(f.Proj, ".git", "info"), "exclude", "local.cfg\n")
			f.write(t1Dir(f), "local.cfg", "the writer's\n")
			f.git(t1Dir(f), "add", "-f", "local.cfg")
			f.git(t1Dir(f), "commit", "-q", "-m", "add local.cfg")
			f.write(f.Proj, "local.cfg", "the human's\n")
			return land(b)
		}},
		// land drops the In flight item that names the branch it landed.
		{Name: "land: reconciles the backlog's In flight item", Want: "LANDED", Lines: []string{"STEP backlog"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(f.Proj, "docs/BACKLOG.md", "# Backlog\n\n## In flight\n- t1. Branch: "+b+"\n")
			return land(b)
		}},
		{Name: "sweep: an In flight item whose branch landed", Want: "SWEEP", Lines: []string{"INFLIGHT item 1"}, Run: func(f *Fixture) []string {
			b := t1(f)
			if out, code := f.run(land(b)...); code != 0 {
				f.fail("the land: exit %d\n%s", code, out)
			}
			f.write(f.Proj, "docs/BACKLOG.md", "# Backlog\n\n## In flight\n- t1. Branch: "+b+"\n")
			return []string{"sweep"}
		}},
		{Name: "land: HELD PUSH_REJECTED names the remote's reason", Want: "HELD PUSH_REJECTED", Has: "denied by policy", Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(filepath.Join(f.Remote, "hooks"), "pre-receive", "#!/bin/sh\necho denied by policy >&2\nexit 1\n")
			os.Chmod(filepath.Join(f.Remote, "hooks", "pre-receive"), 0o755)
			return land(b)
		}},
		{Name: "sweep: --no-fetch never pushes", Want: "SWEEP", NoLines: []string{"STEP push"}, Run: func(f *Fixture) []string {
			f.ownCommit("docs/BACKLOG.md", f.read(f.Proj, "docs/BACKLOG.md")+"- queued\n")
			return []string{"sweep", "--no-fetch"}
		}},

		{Name: "migrate: NOTE LEGACY_FILE", Lines: []string{"NOTE LEGACY_FILE"}, Run: func(f *Fixture) []string {
			f.write(f.Proj, ".codex/scaffold-audit.py", "print('old audit')\n")
			f.commitAll(f.Proj, "the old Python audit")
			return []string{"migrate"}
		}},

		// migrate: the cases that do not depend on the adapter's templates.
		{Name: "migrate: STOP LOCKED", Want: "STOP LOCKED", Run: func(f *Fixture) []string {
			f.lock(os.Getpid(), time.Now())
			return []string{"migrate"}
		}},
		{Name: "migrate: STOP CONFIG_MISSING", Want: "STOP CONFIG_MISSING", Run: func(f *Fixture) []string {
			f.Manifest = nil
			for _, rel := range []string{".claude/scaffold.json", ".codex/scaffold.json"} {
				if err := os.Remove(filepath.Join(f.Proj, filepath.FromSlash(rel))); err != nil {
					f.fail("%v", err)
				}
			}
			return []string{"migrate"}
		}},

		// Fix pass 3, rule 1: a path init found absent is the bootstrap's only until the first
		// scaffold-commit. After it, a new file there is a human's, and the sweep and
		// scaffold-commit say so together.
		{Name: "scaffold-commit: ASK PREEXISTING_CHANGE on a hand-added file where init found nothing", Want: "NOTHING", Lines: []string{"ASK PREEXISTING_CHANGE"}, Templates: true, Run: func(f *Fixture) []string {
			firstScaffoldCommitted(f)
			handAdd(f)
			return []string{"scaffold-commit"}
		}, Check: func(f *Fixture, out string) string {
			if !anyLine(out, "ASK PREEXISTING_CHANGE", "agents/mine.") {
				return "no ASK PREEXISTING_CHANGE names the hand-added agent file"
			}
			return untrackedAll(f, handAdded...)
		}},
		{Name: "scaffold-commit: --include a hand-added file where init found nothing", Want: "COMMITTED", NoLines: []string{"ASK PREEXISTING_CHANGE"}, Templates: true, Run: func(f *Fixture) []string {
			firstScaffoldCommitted(f)
			handAdd(f)
			args := []string{"scaffold-commit"}
			for _, rel := range handAdded {
				args = append(args, "--include", rel)
			}
			return args
		}, Check: func(f *Fixture, out string) string {
			if !isTracked(f, ".claude/agents/mine.md") && !isTracked(f, ".codex/agents/mine.toml") {
				return "--include did not commit the client's hand-added agent file"
			}
			return ""
		}},
		{Name: "sweep: NOTE SCAFFOLD_CHANGED for a hand-added file where init found nothing", Want: "SWEEP: ATTENTION", Lines: []string{"NOTE SCAFFOLD_CHANGED"}, NoLines: []string{"NOTE SCAFFOLD_UNCOMMITTED"}, Templates: true, Run: func(f *Fixture) []string {
			firstScaffoldCommitted(f)
			handAdd(f)
			return []string{"sweep"}
		}, Check: func(f *Fixture, out string) string {
			if !anyLine(out, "NOTE SCAFFOLD_CHANGED", "agents/mine.") {
				return "NOTE SCAFFOLD_CHANGED does not name the hand-added agent file"
			}
			if a := caseNext(out, "NOTE SCAFFOLD_CHANGED"); a != actAskUser {
				return "NEXT " + a + " after NOTE SCAFFOLD_CHANGED, want " + actAskUser
			}
			return ""
		}},
		// Before the first scaffold-commit the same files are the bootstrap's drafts: committed
		// with no ASK, and the sweep does not call them someone else's.
		{Name: "scaffold-commit: a draft where init found nothing, before the first commit", Want: "COMMITTED", NoLines: []string{"ASK PREEXISTING_CHANGE"}, Templates: true, Run: func(f *Fixture) []string {
			answersThenInit(f)
			handAdd(f)
			return []string{"scaffold-commit"}
		}, Check: func(f *Fixture, out string) string {
			if !isTracked(f, ".claude/agents/mine.md") && !isTracked(f, ".codex/agents/mine.toml") {
				return "the client's drafted agent file was not committed"
			}
			return ""
		}},
		{Name: "sweep: a draft where init found nothing is not SCAFFOLD_CHANGED before the first commit", Want: "SWEEP", Lines: []string{"NOTE SCAFFOLD_UNCOMMITTED"}, NoLines: []string{"NOTE SCAFFOLD_CHANGED"}, Templates: true, Run: func(f *Fixture) []string {
			answersThenInit(f)
			handAdd(f)
			return []string{"sweep"}
		}},

		// Rule 2: a CRLF checkout (core.autocrlf=true), or a file that differs only in line
		// endings or stat information, is not a change.
		{Name: "sweep: CLEAN on a CRLF checkout whose scaffold differs only in line endings or stat", Want: "SWEEP: CLEAN", NoLines: []string{"NOTE SCAFFOLD_UNCOMMITTED", "NOTE SCAFFOLD_CHANGED"}, Run: func(f *Fixture) []string {
			f.ownCommit("docs/BACKLOG.md", "# Backlog\n\n## In flight\n")
			eolOnly(f, true)
			return []string{"sweep"}
		}},
		{Name: "scaffold-commit: NOTHING for scaffold files that differ only in line endings or stat", Want: "NOTHING", Run: func(f *Fixture) []string {
			eolOnly(f, true)
			return scaffoldCommit()
		}, Check: func(f *Fixture, out string) string { return ownStatusClean(f) }},
		// With autocrlf off a CRLF file is a real git difference, so status may show it; the
		// tools still treat it as no change.
		{Name: "scaffold-commit: NOTHING for scaffold files that differ only in line endings, autocrlf off", Want: "NOTHING", Run: func(f *Fixture) []string {
			eolOnly(f, false)
			return scaffoldCommit()
		}},
		{Name: "sweep: CLEAN for scaffold files that differ only in line endings, autocrlf off", Want: "SWEEP: CLEAN", NoLines: []string{"NOTE SCAFFOLD_UNCOMMITTED", "NOTE SCAFFOLD_CHANGED"}, Run: func(f *Fixture) []string {
			f.ownCommit("docs/BACKLOG.md", "# Backlog\n\n## In flight\n")
			eolOnly(f, false)
			return []string{"sweep"}
		}},
		{Name: "scaffold-commit: a CRLF checkout with a real edit is committed", Want: "COMMITTED", Run: func(f *Fixture) []string {
			eolOnly(f, true)
			editInstructions(f)
			return scaffoldCommit()
		}},
		{Name: "migrate: nothing to change on a CRLF checkout leaves git status empty", Templates: true, Run: func(f *Fixture) []string {
			crlfClone(f)
			return []string{"migrate"}
		}, Check: func(f *Fixture, out string) string { return statusClean(f) }},
		{Name: "sweep: nothing uncommitted after a migrate with nothing to change on a CRLF checkout", Want: "SWEEP", NoLines: []string{"NOTE SCAFFOLD_UNCOMMITTED", "NOTE SCAFFOLD_CHANGED"}, Templates: true, Run: func(f *Fixture) []string {
			crlfClone(f)
			setupRun(f, "", "migrate")
			return []string{"sweep"}
		}},
		{Name: "scaffold-commit: NOTHING after a migrate with nothing to change on a CRLF checkout", Want: "NOTHING", Templates: true, Run: func(f *Fixture) []string {
			crlfClone(f)
			setupRun(f, "", "migrate")
			return []string{"scaffold-commit"}
		}},

		// Rule 3: land forgets a branch's fork record, so an In flight item for a reused name is
		// never taken for the older landing. A sweep that drops an item says so.
		{Name: "sweep: a fresh writer with no commits yet is kept", Want: "SWEEP: ATTENTION", Lines: []string{"INFLIGHT item 1 agent/t2: no commits yet"}, Run: func(f *Fixture) []string {
			newWriter(f, "t2", false)
			inflight(f, "agent/t2")
			return []string{"sweep"}
		}, Check: keptWithDecide("agent/t2")},
		{Name: "sweep: a reused name with a fresh worktree after a landing is kept", Want: "SWEEP: ATTENTION", Lines: []string{"INFLIGHT item 1 agent/t2: no commits yet"}, Run: func(f *Fixture) []string {
			b, _ := newWriter(f, "t2", true)
			setupRun(f, "LANDED", "land", b, "--task", "the task")
			newWriter(f, "t2", false)
			inflight(f, b)
			return []string{"sweep"}
		}, Check: keptWithDecide("agent/t2")},
		{Name: "sweep: a reused name with a fresh worktree after land --discard is kept", Want: "SWEEP: ATTENTION", Lines: []string{"INFLIGHT item 1 agent/t2: no commits yet"}, Run: func(f *Fixture) []string {
			b, _ := newWriter(f, "t2", true)
			setupRun(f, "DISCARDED", "land", b, "--task", "the task", "--discard")
			newWriter(f, "t2", false)
			inflight(f, b)
			return []string{"sweep"}
		}, Check: keptWithDecide("agent/t2")},
		{Name: "sweep: a reused name's item written before worktrees new is kept", Want: "SWEEP: ATTENTION", Lines: []string{"INFLIGHT item 1 agent/t2: branch gone"}, Run: func(f *Fixture) []string {
			b, _ := newWriter(f, "t2", true)
			setupRun(f, "LANDED", "land", b, "--task", "the task")
			inflight(f, b)
			return []string{"sweep"}
		}, Check: keptWithDecide("agent/t2")},
		{Name: "sweep: a reused name's item written before worktrees new, after land --discard, is kept", Want: "SWEEP: ATTENTION", Lines: []string{"INFLIGHT item 1 agent/t2: branch gone"}, Run: func(f *Fixture) []string {
			b, _ := newWriter(f, "t2", true)
			setupRun(f, "DISCARDED", "land", b, "--task", "the task", "--discard")
			inflight(f, b)
			return []string{"sweep"}
		}, Check: keptWithDecide("agent/t2")},
		{Name: "sweep: a reused name's item written before worktrees new, after land --cleanup-only, is kept", Want: "SWEEP: ATTENTION", Lines: []string{"INFLIGHT item 1 agent/t2: branch gone"}, Run: func(f *Fixture) []string {
			b, dir := newWriter(f, "t2", true)
			f.write(dir, ".env", "KEY=1\n")
			setupRun(f, "LANDED", "land", b, "--task", "the task")
			if err := os.Remove(filepath.Join(dir, ".env")); err != nil {
				f.fail("%v", err)
			}
			setupRun(f, "", "land", b, "--task", "the task", "--cleanup-only")
			inflight(f, b)
			return []string{"sweep"}
		}, Check: keptWithDecide("agent/t2")},
		{Name: "sweep: a reused name's item kept after worktrees new failed", Want: "SWEEP: ATTENTION", Lines: []string{"INFLIGHT item 1 agent/t2: branch gone"}, Run: func(f *Fixture) []string {
			b, dir := newWriter(f, "t2", true)
			setupRun(f, "LANDED", "land", b, "--task", "the task")
			inflight(f, b)
			f.write(dir, "keep.txt", "the user's\n")
			setupRun(f, "STOP PATH_EXISTS", "worktrees-new", "t2")
			return []string{"sweep"}
		}, Check: keptWithDecide("agent/t2")},
		// The sweep, not land, removes a landed writer's branch (land left it for a kept file):
		// the sweep forgets its fork record too, so a reused name's item is not the old landing.
		{Name: "sweep: a reused name's item kept after the sweep removed the landed branch", Want: "SWEEP: ATTENTION", Lines: []string{"INFLIGHT item 1 agent/t2: branch gone"}, Run: func(f *Fixture) []string {
			b, dir := newWriter(f, "t2", true)
			f.write(dir, ".env", "KEY=1\n")
			setupRun(f, "LANDED", "land", b, "--task", "the task")
			if f.err == nil && f.git(f.Proj, "rev-parse", "--verify", "--quiet", "refs/heads/"+b) == "" {
				f.fail("fixture: land removed %s; it must leave it for the sweep", b)
			}
			if err := os.Remove(filepath.Join(dir, ".env")); err != nil {
				f.fail("%v", err)
			}
			idle(f, dir)
			noInflight(f)
			swept := setupRun(f, "SWEEP", "sweep")
			if out, err := exec.Command("git", "-C", f.Proj, "rev-parse", "--verify", "--quiet", "refs/heads/"+b).Output(); err == nil && len(out) > 0 {
				f.fail("fixture: the sweep did not remove %s\n%s", b, swept)
			}
			inflight(f, b)
			return []string{"sweep"}
		}, Check: keptWithDecide("agent/t2")},
		// A landed branch kept with no worktree is the one item a sweep may still drop.
		{Name: "sweep: an item it drops ends ATTENTION with a NOTE naming it", Want: "SWEEP: ATTENTION", Run: func(f *Fixture) []string {
			landedFeature(f)
			inflight(f, "feature")
			return []string{"sweep"}
		}, Check: droppedSaysSo("feature")},

		// Rule 4: a prepare-commit-msg hook that appends a paragraph leaves the tool commit's
		// Agent-Land trailer in its last trailer block, so the next land does not take it for
		// a human's.
		{Name: "land: after a scaffold commit whose prepare-commit-msg hook added a paragraph", Want: "LANDED", Run: func(f *Fixture) []string {
			b := t1(f)
			editInstructions(f)
			paragraphHook(f)
			setupRun(f, "COMMITTED", scaffoldCommit()...)
			wantTrailer(f, kindScaffold)
			return land(b)
		}},
		{Name: "land: after a knowledge commit whose prepare-commit-msg hook added a paragraph", Want: "LANDED", Run: func(f *Fixture) []string {
			b := t1(f)
			paragraphHook(f)
			setupRun(f, "LEARNED", "knowledge-learn", "t1: a.txt holds the value", "--commit")
			wantTrailer(f, kindKnowledge)
			return land(b)
		}},

		// Rule 5: a passed main harness is cached for that main, so a second failing land on the
		// same main does not run it again; a new main runs it again. A failed main harness is
		// never reused: each land reruns it, so a fixed environment is seen at once.
		{Name: "land: HARNESS_FAILED_ON_MAIN twice reruns main's harness and names the worktree", Want: "STOP HARNESS_FAILED_ON_MAIN", Run: func(f *Fixture) []string {
			countHarness(f, envGate(f)+"sh verify.sh")
			b := t1(f)
			setupRun(f, "STOP HARNESS_FAILED_ON_MAIN", land(b)...)
			return land(b)
		}, Check: func(f *Fixture, out string) string {
			if why := harnessRuns(f, f.git(f.Proj, "rev-parse", "main"), 2); why != "" {
				return why
			}
			dir := t1Dir(f)
			if last := resultOf(out); !strings.Contains(last, filepath.ToSlash(dir)) && !strings.Contains(last, dir) {
				return "the STOP does not name the writer's worktree " + filepath.ToSlash(dir)
			}
			return ""
		}},
		{Name: "land: two HARNESS_FAILED on one main run main's harness once", Want: "STOP HARNESS_FAILED", Run: func(f *Fixture) []string {
			countHarness(f, "sh verify.sh")
			b := t1(f)
			f.write(t1Dir(f), "a.txt", "FAIL\n")
			f.commitAll(t1Dir(f), "break it")
			setupRun(f, "STOP HARNESS_FAILED", land(b)...)
			return land(b)
		}, Check: func(f *Fixture, out string) string { return harnessRuns(f, f.git(f.Proj, "rev-parse", "main"), 1) }},
		{Name: "land: a main that moved between two failing lands runs its harness again", Want: "STOP HARNESS_FAILED", Run: func(f *Fixture) []string {
			countHarness(f, "sh verify.sh")
			b := t1(f)
			f.write(t1Dir(f), "a.txt", "FAIL\n")
			f.commitAll(t1Dir(f), "break it")
			setupRun(f, "STOP HARNESS_FAILED", land(b)...)
			f.matePush("m.txt", "mate\n")
			return land(b)
		}, Check: func(f *Fixture, out string) string {
			if why := harnessRuns(f, f.git(f.Proj, "rev-parse", "main"), 1); why != "" {
				return "the first main: " + why
			}
			return harnessRuns(f, f.git(f.Mate, "rev-parse", "HEAD"), 1)
		}},
		// The environment (a file outside the repository) is fixed after HARNESS_FAILED_ON_MAIN
		// on the same main: no stale failure stands in the way.
		{Name: "land: HARNESS_FAILED, not a stale ON_MAIN, once the environment is fixed", Want: "STOP HARNESS_FAILED", NoLines: []string{"STOP HARNESS_FAILED_ON_MAIN"}, Run: func(f *Fixture) []string {
			countHarness(f, envGate(f)+"sh verify.sh")
			b := t1(f)
			f.write(t1Dir(f), "a.txt", "FAIL\n")
			f.commitAll(t1Dir(f), "break it")
			setupRun(f, "STOP HARNESS_FAILED_ON_MAIN", land(b)...)
			f.write(f.Dir, "env.ok", "installed\n")
			return land(b)
		}},
		{Name: "land: LANDED once the environment is fixed after HARNESS_FAILED_ON_MAIN", Want: "LANDED", Run: func(f *Fixture) []string {
			countHarness(f, envGate(f)+"sh verify.sh")
			b := t1(f)
			setupRun(f, "STOP HARNESS_FAILED_ON_MAIN", land(b)...)
			f.write(f.Dir, "env.ok", "installed\n")
			return land(b)
		}},
		{Name: "land: a main fixed after HARNESS_FAILED_ON_MAIN lands", Want: "LANDED", Run: func(f *Fixture) []string {
			countHarness(f, "test -f ok.flag && sh verify.sh")
			b := t1(f)
			setupRun(f, "STOP HARNESS_FAILED_ON_MAIN", land(b)...)
			f.matePush("ok.flag", "ok\n")
			return land(b)
		}},

		// Rule 6: no doubled blank line where an In flight item was, and STEP commit counts what
		// COMMITTED counts.
		{Name: "land: dropping its In flight item leaves no double blank line", Want: "LANDED", Lines: []string{"STEP backlog"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(f.Proj, "docs/BACKLOG.md", "# Backlog\n\n## In flight\n\n- first, a read-only task\n\n- t1. Branch: "+b+"\n\n- last, a read-only task\n\n## Next\n\n- later\n")
			return land(b)
		}, Check: func(f *Fixture, out string) string {
			return backlogTidy(f, "first, a read-only task", "last, a read-only task", "## Next")
		}},
		{Name: "land: dropping the last In flight item leaves no double blank line", Want: "LANDED", Lines: []string{"STEP backlog"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(f.Proj, "docs/BACKLOG.md", "# Backlog\n\n## In flight\n\n- first, a read-only task\n\n- t1. Branch: "+b+"\n\n## Next\n\n- later\n")
			return land(b)
		}, Check: func(f *Fixture, out string) string { return backlogTidy(f, "first, a read-only task", "## Next") }},
		{Name: "sweep: dropping an In flight item leaves no double blank line", Want: "SWEEP", Run: func(f *Fixture) []string {
			landedFeature(f)
			f.write(f.Proj, "docs/BACKLOG.md", "# Backlog\n\n## In flight\n\n- first, a read-only task\n\n- feature work. Branch: feature\n\n- last, a read-only task\n\n## Next\n\n- later\n")
			return []string{"sweep"}
		}, Check: func(f *Fixture, out string) string {
			return backlogTidy(f, "first, a read-only task", "last, a read-only task", "## Next")
		}},
		{Name: "scaffold-commit: STEP commit counts the paths COMMITTED counts", Want: "COMMITTED", Run: func(f *Fixture) []string {
			editInstructions(f)
			return scaffoldCommit()
		}, Check: samePathCounts},
		{Name: "scaffold-commit: STEP commit counts a file the pre-commit hook staged as COMMITTED does", Want: "COMMITTED", Run: func(f *Fixture) []string {
			editInstructions(f)
			f.write(filepath.Join(f.Proj, ".git", "hooks"), "pre-commit", "#!/bin/sh\necho status > docs/STATUS.md\ngit add docs/STATUS.md\n")
			os.Chmod(filepath.Join(f.Proj, ".git", "hooks", "pre-commit"), 0o755)
			return scaffoldCommit()
		}, Check: samePathCounts},

		// Rule 7: a tracked legacy audit script in a nested project is noted; an untracked one is
		// nobody's business.
		{Name: "migrate: NOTE LEGACY_FILE for a tracked nested legacy script", Lines: []string{"NOTE LEGACY_FILE"}, Run: func(f *Fixture) []string {
			f.write(f.Proj, "dashboard/.codex/scaffold-audit.py", "print('old audit')\n")
			f.commitAll(f.Proj, "the dashboard's old Python audit")
			return []string{"migrate"}
		}, Check: func(f *Fixture, out string) string {
			if !anyLine(out, "NOTE LEGACY_FILE", "dashboard/.codex/scaffold-audit.py") {
				return "NOTE LEGACY_FILE does not name dashboard/.codex/scaffold-audit.py"
			}
			return ""
		}},
		{Name: "migrate: no NOTE LEGACY_FILE for an untracked nested legacy script", NoLines: []string{"NOTE LEGACY_FILE"}, Run: func(f *Fixture) []string {
			f.write(f.Proj, "dashboard/.codex/scaffold-audit.py", "print('old audit')\n")
			return []string{"migrate"}
		}},
	}, append(fixPass4Cases(), fixPass5Cases()...)...)
}

// Fix pass 3 helpers.

// handAdded are files a human adds where init found nothing: each client's agents folder and
// the knowledge folder.
var handAdded = []string{".claude/agents/mine.md", ".codex/agents/mine.toml", "docs/agents/mine.md"}

func handAdd(f *Fixture) {
	f.write(f.root, ".claude/agents/mine.md", "---\nname: mine\n---\n")
	f.write(f.root, ".codex/agents/mine.toml", "name = \"mine\"\n")
	f.write(f.root, "docs/agents/mine.md", "# mine: a human's notes\n")
}

// answersThenInit is a fresh repository with the Operating model answers committed, then init.
func answersThenInit(f *Fixture) {
	fresh(f)
	for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
		f.write(f.root, rel, selftestSeed[rel])
	}
	f.commitAll(f.root, "the answers")
	initThen(f)
}

// firstScaffoldCommitted is answersThenInit and the bootstrap's first scaffold-commit.
func firstScaffoldCommitted(f *Fixture) {
	answersThenInit(f)
	setupRun(f, "COMMITTED", "scaffold-commit")
}

// setupRun runs a command as part of a case's setup and records a failure unless its result
// line starts with want ("": unless it exits 0). It returns the output.
func setupRun(f *Fixture, want string, args ...string) string {
	if f.err != nil {
		return ""
	}
	out, code := f.run(args...)
	if (want == "" && code != 0) || (want != "" && !startsWith(resultOf(out), want)) {
		f.fail("setup %s: exit %d, want %q\n%s", strings.Join(args, " "), code, want, out)
	}
	return out
}

// resultOf is the output's last line.
func resultOf(out string) string {
	lines := outLines(out)
	if len(lines) == 0 {
		return ""
	}
	return lines[len(lines)-1]
}

func outLines(out string) []string {
	return strings.Split(strings.TrimRight(strings.ReplaceAll(out, "\r\n", "\n"), "\n"), "\n")
}

// anyLine reports whether a line starting with prefix contains s.
func anyLine(out, prefix, s string) bool {
	for _, l := range outLines(out) {
		if startsWith(l, prefix) && strings.Contains(l, s) {
			return true
		}
	}
	return false
}

// caseNext is the action of the NEXT line right after the first line starting with prefix.
func caseNext(out, prefix string) string {
	lines := outLines(out)
	for i, l := range lines {
		if startsWith(l, prefix) && i+1 < len(lines) {
			f := strings.Fields(lines[i+1])
			if len(f) > 1 && f[0] == "NEXT" {
				return strings.TrimSuffix(f[1], ":")
			}
			return "(none)"
		}
	}
	return "(no line " + prefix + ")"
}

// root is the folder the case's command acts on.
func (f *Fixture) caseRoot() string {
	if f.root != "" {
		return f.root
	}
	return f.Proj
}

func isTracked(f *Fixture, rel string) bool {
	cmd := exec.Command("git", "-C", f.caseRoot(), "ls-files", "--error-unmatch", "--", rel)
	return cmd.Run() == nil
}

func untrackedAll(f *Fixture, rels ...string) string {
	for _, rel := range rels {
		if isTracked(f, rel) {
			return rel + " was committed without --include"
		}
	}
	return ""
}

func statusClean(f *Fixture) string {
	if st := f.git(f.caseRoot(), "status", "--porcelain"); st != "" {
		return "git status --porcelain is not empty:\n" + st
	}
	return ""
}

// ownStatusClean is statusClean limited to the paths eolOnly touched that this client's
// scaffold owns: the other client's instruction file is not this tool's to re-add.
func ownStatusClean(f *Fixture) string {
	owned, err := f.project(f.Proj).ScaffoldPaths()
	if err != nil {
		return err.Error()
	}
	args := []string{"status", "--porcelain", "--"}
	for _, rel := range owned {
		switch rel {
		case "CLAUDE.md", "AGENTS.md", ".gitignore", "docs/BACKLOG.md":
			args = append(args, rel)
		}
	}
	if len(args) == 3 {
		return "the scaffold set holds none of the paths eolOnly touched"
	}
	if st := f.git(f.caseRoot(), args...); st != "" {
		return "git status --porcelain is not empty for the client's scaffold paths:\n" + st
	}
	return ""
}

// eolOnly leaves scaffold files that differ from the index only in line endings (CRLF in the
// working tree) or stat information; autocrlf sets core.autocrlf=true, as a CRLF checkout has.
func eolOnly(f *Fixture, autocrlf bool) {
	if autocrlf {
		f.git(f.Proj, "config", "core.autocrlf", "true")
	}
	rels := []string{"CLAUDE.md", "AGENTS.md", ".gitignore", "docs/BACKLOG.md"}
	for _, rel := range rels {
		f.write(f.Proj, rel, strings.ReplaceAll(f.read(f.Proj, rel), "\n", "\r\n"))
	}
	later := time.Now().Add(2 * time.Hour)
	for _, rel := range []string{".claude/scaffold.json", ".codex/scaffold.json"} {
		if err := os.Chtimes(filepath.Join(f.Proj, filepath.FromSlash(rel)), later, later); err != nil {
			f.fail("%v", err)
		}
	}
}

// crlfClone migrates the fixture's project, pushes the result, and points the case at a new
// clone of it checked out with core.autocrlf=true, where migrate has nothing to change.
func crlfClone(f *Fixture) {
	f.adjust = func(p *Project) { p.BundleDir = "" }
	setupRun(f, "", "migrate")
	f.git(f.Proj, "add", "-A")
	if f.git(f.Proj, "status", "--porcelain") != "" {
		f.git(f.Proj, "commit", "-q", "-m", "migrated")
	}
	f.git(f.Proj, "push", "-q", "origin", "main")
	f.root = filepath.Join(f.Dir, "crlf")
	f.git(f.Dir, "clone", "-q", "-c", "core.autocrlf=true", f.Remote, f.root)
	if !strings.Contains(f.read(f.root, "CLAUDE.md"), "\r\n") {
		f.fail("the clone did not check CLAUDE.md out with CRLF")
	}
}

// newWriter runs worktrees new for name, and with commit a task commit in its worktree, as a
// writer would. It returns the branch and the worktree's folder.
func newWriter(f *Fixture, name string, commit bool) (string, string) {
	out := setupRun(f, "WORKTREE", "worktrees-new", name)
	fields := strings.Fields(strings.TrimPrefix(resultOf(out), "WORKTREE "))
	if n := len(fields); n > 0 && fields[n-1] == "existing" {
		fields = fields[:n-1]
	}
	if len(fields) < 3 {
		f.fail("worktrees new %s: no WORKTREE line\n%s", name, out)
		return "", ""
	}
	branch, dir := fields[len(fields)-2], filepath.FromSlash(strings.Join(fields[:len(fields)-2], " "))
	if commit {
		f.write(dir, name+"-new.txt", "new\n")
		f.commitAll(dir, "task "+name)
	}
	return branch, dir
}

// inflight makes the backlog's In flight list one item on branch.
func inflight(f *Fixture, branch string) {
	f.write(f.Proj, "docs/BACKLOG.md", "# Backlog\n\n## In flight\n- the task. Branch: "+branch+"\n")
}

// keptWithDecide checks the sweep kept branch's item in the backlog and asked DECIDE for it.
func keptWithDecide(branch string) func(f *Fixture, out string) string {
	return func(f *Fixture, out string) string {
		if !strings.Contains(f.read(f.Proj, "docs/BACKLOG.md"), "Branch: "+branch) {
			return "the sweep dropped the In flight item for " + branch
		}
		if a := caseNext(out, "INFLIGHT item 1 "+branch); a != actDecide {
			return "NEXT " + a + " for the item, want " + actDecide
		}
		return ""
	}
}

// landedFeature lands a branch with no worktree, so the branch stays (NOTE BRANCH_KEPT) and
// its tip is the landing's.
func landedFeature(f *Fixture) {
	f.git(f.Proj, "switch", "-q", "-c", "feature")
	f.write(f.Proj, "c.txt", "c\n")
	f.commitAll(f.Proj, "feature work")
	f.git(f.Proj, "switch", "-q", "main")
	setupRun(f, "LANDED", "land", "feature", "--task", "the task")
}

// droppedSaysSo checks that a sweep that dropped branch's item names it on a NOTE line, and
// one that kept it asks DECIDE.
func droppedSaysSo(branch string) func(f *Fixture, out string) string {
	return func(f *Fixture, out string) string {
		if strings.Contains(f.read(f.Proj, "docs/BACKLOG.md"), "Branch: "+branch) {
			return keptWithDecide(branch)(f, out)
		}
		if !anyLine(out, "NOTE", branch) {
			return "the sweep dropped the item for " + branch + " and no NOTE names it"
		}
		return ""
	}
}

// backlogTidy checks the backlog has no doubled blank line and still holds each of keep.
func backlogTidy(f *Fixture, keep ...string) string {
	text := strings.ReplaceAll(f.read(f.Proj, "docs/BACKLOG.md"), "\r\n", "\n")
	if strings.Contains(text, "\n\n\n") {
		return "the backlog has a double blank line:\n" + text
	}
	for _, k := range keep {
		if !strings.Contains(text, k) {
			return "the backlog lost " + k + ":\n" + text
		}
	}
	return ""
}

// paragraphHook is a prepare-commit-msg hook that appends a plain paragraph to every message.
func paragraphHook(f *Fixture) {
	hook := filepath.Join(f.Proj, ".git", "hooks", "prepare-commit-msg")
	f.write(filepath.Dir(hook), "prepare-commit-msg", "#!/bin/sh\nprintf '\\nA paragraph the hook adds.\\n' >> \"$1\"\n")
	os.Chmod(hook, 0o755)
}

// wantTrailer records a failure unless HEAD's last trailer block holds Agent-Land: kind and
// the hook's paragraph is in the message.
func wantTrailer(f *Fixture, kind string) {
	msg := f.git(f.Proj, "log", "-1", "--format=%B", "HEAD")
	if !strings.Contains(msg, "A paragraph the hook adds.") {
		f.fail("the prepare-commit-msg hook did not run:\n%s", msg)
	}
	got := f.git(f.Proj, "log", "-1", "--format=%(trailers:key="+trailerKey+",valueonly)", "HEAD")
	if !strings.HasPrefix(strings.TrimSpace(got), kind) {
		f.fail("HEAD's trailers hold %q, want Agent-Land: %s:\n%s", got, kind, msg)
	}
	if why := oneTrailerLine(msg); why != "" {
		f.fail("%s", why)
	}
}

// countHarness sets the harness to command, logging each run's HEAD to harness-runs.log
// beside the fixture.
func countHarness(f *Fixture, command string) {
	log := filepath.ToSlash(filepath.Join(f.Dir, "harness-runs.log"))
	f.Manifest["harness_command"] = "git rev-parse HEAD >> '" + log + "'; " + command
}

// harnessRuns checks the harness ran on sha exactly n times.
func harnessRuns(f *Fixture, sha string, n int) string {
	data, _ := os.ReadFile(filepath.Join(f.Dir, "harness-runs.log"))
	got := 0
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) == sha {
			got++
		}
	}
	if got != n {
		return fmt.Sprintf("the harness ran %d times on %s, want %d; runs:\n%s", got, short(sha), n, data)
	}
	return ""
}

// samePathCounts checks STEP commit's path count is COMMITTED's.
func samePathCounts(f *Fixture, out string) string {
	step, committed := -1, -1
	for _, l := range outLines(out) {
		if strings.HasPrefix(l, "STEP commit ") {
			if i := strings.LastIndex(l, "("); i >= 0 {
				fmt.Sscanf(l[i:], "(%d paths", &step)
			}
		}
		if strings.HasPrefix(l, "COMMITTED ") {
			if fs := strings.Fields(l); len(fs) >= 3 {
				fmt.Sscanf(fs[2], "%d", &committed)
			}
		}
	}
	if step < 0 || committed < 0 || step != committed {
		return fmt.Sprintf("STEP commit counts %d paths, COMMITTED %d", step, committed)
	}
	return ""
}

// bumpSubmodule is t1's worktree with the lib submodule initialised in it and in the main
// checkout, its gitlink moved to a new lib commit, pushed to lib's remote when push is set.
func bumpSubmodule(f *Fixture, lib string, push bool) string {
	f.git(f.Proj, "submodule", "update", "-q", "--init")
	b := f.worktree("t1")
	dir := f.wtDir(".claude/worktrees/agent-t1")
	f.git(dir, "submodule", "update", "-q", "--init")
	sub := filepath.Join(dir, "lib")
	f.git(sub, "switch", "-q", "-c", "bump")
	f.write(sub, "lib.txt", "lib v2\n")
	f.commitAll(sub, "lib v2")
	if push {
		f.git(sub, "push", "-q", "origin", "bump")
	}
	f.git(dir, "add", "lib")
	f.git(dir, "commit", "-q", "-m", "bump lib")
	return b
}

// fresh makes an empty repository beside the fixture, with one commit on main, and points the
// command at it.
func fresh(f *Fixture) {
	f.root = filepath.Join(f.Dir, "fresh")
	f.git(f.Dir, "init", "-q", "-b", "main", f.root)
	f.write(f.root, "verify.sh", "#!/bin/sh\necho PASS\n")
	f.commitAll(f.root, "init")
}

func initCaseArgs(extra ...string) []string {
	return append([]string{"init", "--committing", "yes", "--pushing", "no", "--branch", "main"}, extra...)
}

func probeHygiene(content string) []string {
	return []string{"probe", "hygiene", "--fail-file", "x.txt", "--fail-content", content}
}

// auditDirFor is the adapter's audit folder and its binaries' prefix.
func auditDirFor(f *Fixture) (dir, prefix string) {
	p := f.project(f.Proj)
	if p.Client == "codex" {
		return auditDirOf(p), "codex"
	}
	return auditDirOf(p), "scaffold"
}

// bundleCase gives the project a committed audit copy whose linux binary differs from a
// skill bundle beside the fixture, listed in the bundle's SHA256SUMS correctly when good.
func bundleCase(f *Fixture, good bool) {
	dir, prefix := auditDirFor(f)
	name := prefix + "-audit-linux-amd64"
	f.write(filepath.Join(f.Proj, filepath.FromSlash(dir), "bin"), name, "an older binary\n")
	f.commitAll(f.Proj, "commit the audit copy")
	bundle := filepath.Join(f.Dir, "bundle")
	body := "the skill's binary\n"
	// The skill ships one binary; a Codex project may still hold it under the older name.
	name = "scaffold-audit-linux-amd64"
	f.write(filepath.Join(bundle, "bin"), name, body)
	sum := sha256.Sum256([]byte(body))
	if !good {
		sum = sha256.Sum256([]byte("something else"))
	}
	f.write(filepath.Join(bundle, "bin"), "SHA256SUMS", fmt.Sprintf("%x  %s\n", sum, name))
	f.adjust = func(p *Project) { p.BundleDir = bundle }
}

// preexisting runs init in a fresh repository whose .gitignore a human had already changed.
func preexisting(f *Fixture) {
	fresh(f)
	f.write(f.root, ".gitignore", "node_modules/\n")
	// The project already records its answers, which scaffold-commit reads.
	for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
		f.write(f.root, rel, selftestSeed[rel])
	}
	f.commitAll(f.root, "a gitignore and the answers")
	f.write(f.root, ".gitignore", "node_modules/\nhuman/\n")
	if out, code := f.run(initCaseArgs("--harness", "sh verify.sh")...); code != 0 {
		f.fail("init: exit %d\n%s", code, out)
	}
}

// initThen runs init in the fresh repository, as the bootstrap does before drafting files.
func initThen(f *Fixture) {
	if out, code := f.run(initCaseArgs("--harness", "sh verify.sh")...); code != 0 {
		f.fail("init: exit %d\n%s", code, out)
	}
}

// scaffoldCommit is scaffold-commit naming the instruction files editInstructions changed by
// hand, which it otherwise leaves out as a preexisting change.
func scaffoldCommit(extra ...string) []string {
	return append([]string{"scaffold-commit", "--include", "CLAUDE.md", "--include", "AGENTS.md"}, extra...)
}

// noInflight empties the fixture backlog's In flight list, as the sweep's clean shape.
func noInflight(f *Fixture) {
	f.write(f.Proj, "docs/BACKLOG.md", "# Backlog\n\n## In flight\n")
}

// inPlace is `land --in-place` for paths.
func inPlace(paths ...string) []string {
	return append([]string{"land", "--in-place", "--task", "the task", "--paths"}, paths...)
}

// envGate is a harness prefix that fails until env.ok exists beside the fixture: an
// environment outside the repository, such as an installed dependency.
func envGate(f *Fixture) string {
	return "test -f '" + filepath.ToSlash(filepath.Join(f.Dir, "env.ok")) + "' && "
}

// idle backdates a worktree's own git state (HEAD, index, reflog) by a day, so the worktree
// sweep takes it for idle rather than a running agent's.
func idle(f *Fixture, dir string) {
	data, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		f.fail("%v", err)
		return
	}
	admin := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:"))
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(dir, admin)
	}
	day := time.Now().Add(-24 * time.Hour)
	for _, name := range []string{"HEAD", "index", filepath.Join("logs", "HEAD")} {
		os.Chtimes(filepath.Join(admin, name), day, day)
	}
}

// fixPass4Cases are fix pass 4's controls. Every one acts on both clients' files, so either
// adapter's scaffold set holds the shape.
func fixPass4Cases() []Case {
	land := func(branch string, extra ...string) []string {
		return append([]string{"land", branch, "--task", "the task"}, extra...)
	}
	t1Dir := func(f *Fixture) string { return f.wtDir(".claude/worktrees/agent-t1") }
	t2Dir := func(f *Fixture) string { return f.wtDir(".claude/worktrees/agent-t2") }
	cases := []Case{
		// Rule 1: a passed main harness is cached for the worktree it ran in, not for the
		// project. A worktree that lacks the dependencies another had fails on main too.
		{Name: "land: HARNESS_FAILED_ON_MAIN in a worktree without the dependencies another worktree's cached pass had", Want: "STOP HARNESS_FAILED_ON_MAIN", Run: func(f *Fixture) []string {
			depsHarness(f)
			a := f.worktree("t1")
			f.write(t1Dir(f), "deps.ok", "installed\n")
			f.write(t1Dir(f), "a.txt", "FAIL\n")
			f.commitAll(t1Dir(f), "break it")
			setupRun(f, "STOP HARNESS_FAILED", land(a)...)
			if f.err == nil && harnessRuns(f, f.git(f.Proj, "rev-parse", "main"), 1) != "" {
				f.fail("fixture: main's harness did not run once in t1's worktree")
			}
			return land(f.worktree("t2"))
		}, Check: func(f *Fixture, out string) string {
			dir := t2Dir(f)
			if last := resultOf(out); !strings.Contains(last, filepath.ToSlash(dir)) && !strings.Contains(last, dir) {
				return "the STOP does not name t2's worktree " + filepath.ToSlash(dir)
			}
			if next := lineAboveResult(out); !strings.HasPrefix(next, "NEXT "+actAskUser) || !strings.Contains(next, "install") {
				return "the NEXT above the STOP is not ASK_USER with the install hint: " + next
			}
			return harnessRuns(f, f.git(f.Proj, "rev-parse", "main"), 2)
		}},
		{Name: "land: two HARNESS_FAILED in one worktree with its dependencies run main's harness once", Want: "STOP HARNESS_FAILED", NoLines: []string{"STOP HARNESS_FAILED_ON_MAIN"}, Run: func(f *Fixture) []string {
			depsHarness(f)
			a := f.worktree("t1")
			f.write(t1Dir(f), "deps.ok", "installed\n")
			f.write(t1Dir(f), "a.txt", "FAIL\n")
			f.commitAll(t1Dir(f), "break it")
			setupRun(f, "STOP HARNESS_FAILED", land(a)...)
			return land(a)
		}, Check: func(f *Fixture, out string) string { return harnessRuns(f, f.git(f.Proj, "rev-parse", "main"), 1) }},

		// Rule 2: under core.filemode=true a change of mode alone is a change. One that is not
		// the executable rule's 100644 to 100755 repair is someone's, and nothing stages it.
		{Name: "sweep: NOTE SCAFFOLD_CHANGED, nothing staged, for instruction files whose mode alone changed 100755 to 100644", Want: "SWEEP: ATTENTION", Lines: []string{"NOTE SCAFFOLD_CHANGED"}, Run: func(f *Fixture) []string {
			modeChanged(f, true)
			return []string{"sweep"}
		}, Check: modeChangeAsked("NOTE SCAFFOLD_CHANGED", "100755")},
		{Name: "scaffold-commit: ASK PREEXISTING_CHANGE, nothing staged, for instruction files whose mode alone changed 100755 to 100644", Lines: []string{"ASK PREEXISTING_CHANGE"}, Run: func(f *Fixture) []string {
			modeChanged(f, true)
			return []string{"scaffold-commit"}
		}, Check: modeChangeAsked("ASK PREEXISTING_CHANGE", "100755")},
		repairCase("scaffold-commit: commits the 100644 to 100755 repair of the audit's launcher and POSIX binary under core.filemode=true", true),
		repairCase("scaffold-commit: commits the repair of a launcher and POSIX binary committed 100644, nothing changed in the checkout, under core.filemode=true", false),

		// Rule 3: a branch with no commits of its own is EMPTY, whatever main holds, and pushes
		// nothing on its behalf. A genuine rerun after a landing is still LANDED.
		{Name: "land: EMPTY for a fresh worktrees new branch with no commits and an untracked file", Want: "EMPTY", Run: func(f *Fixture) []string {
			b, dir := newWriter(f, "t2", false)
			f.write(dir, "scratch.txt", "not committed\n")
			return land(b)
		}, Check: func(f *Fixture, out string) string { return remoteMainIs(f, f.git(f.Mate, "rev-parse", "HEAD")) }},
		{Name: "land: EMPTY for a fresh worktrees new branch while local main is ahead of origin, and main is not pushed", Want: "EMPTY", Run: func(f *Fixture) []string {
			f.ownCommit("docs/BACKLOG.md", f.read(f.Proj, "docs/BACKLOG.md")+"- queued\n")
			b, _ := newWriter(f, "t2", false)
			if why := remoteMainIs(f, f.git(f.Mate, "rev-parse", "HEAD")); why != "" {
				f.fail("fixture: %s before the land", why)
			}
			return land(b)
		}, Check: func(f *Fixture, out string) string { return remoteMainIs(f, f.git(f.Mate, "rev-parse", "HEAD")) }},
		// land records an isolation branch's landed tip as its fork; a branch kept for a file
		// then has tip == fork, and its rerun is still the landing, not EMPTY.
		{Name: "land: rerun after LANDED of an isolation branch kept for a file", Want: "LANDED", Has: "already", Run: func(f *Fixture) []string {
			b := f.worktree("t1")
			f.write(t1Dir(f), ".env", "KEY=1\n")
			setupRun(f, "LANDED", land(b)...)
			if f.err == nil && f.git(f.Proj, "rev-parse", "--verify", "--quiet", "refs/heads/"+b) == "" {
				f.fail("fixture: land removed %s; it must keep it for the .env", b)
			}
			return land(b)
		}},
		{Name: "land: rerun after LANDED on a worktrees new branch", Want: "LANDED", Has: "already", Run: func(f *Fixture) []string {
			b, _ := newWriter(f, "t2", true)
			setupRun(f, "LANDED", land(b)...)
			return land(b)
		}},

		// Rule 5: one Agent-Land line however a hook rewrites the message; a SCAFFOLD_CHANGED
		// path is not counted uncommitted; the audit copy keeps its launcher LF.
		{Name: "scaffold-commit: one Agent-Land line when a prepare-commit-msg hook adds a paragraph", Want: "COMMITTED", Run: func(f *Fixture) []string {
			editBoth(f)
			paragraphHook(f)
			return scaffoldCommit()
		}, Check: func(f *Fixture, out string) string { return trailerOnceAndLast(f, kindScaffold) }},
		{Name: "knowledge learn: one Agent-Land line when a prepare-commit-msg hook adds a paragraph", Want: "LEARNED", Run: func(f *Fixture) []string {
			paragraphHook(f)
			return []string{"knowledge-learn", "t1: a.txt holds the value", "--commit"}
		}, Check: func(f *Fixture, out string) string { return trailerOnceAndLast(f, kindKnowledge) }},
		{Name: "sweep: a SCAFFOLD_CHANGED path is not counted uncommitted", Want: "SWEEP: ATTENTION", Lines: []string{"NOTE SCAFFOLD_CHANGED"}, NoLines: []string{"NOTE SCAFFOLD_UNCOMMITTED"}, Run: func(f *Fixture) []string {
			f.ownCommit("docs/BACKLOG.md", "# Backlog\n\n## In flight\n")
			f.write(f.Proj, ".claude/agents/x.md", "---\nname: x\n---\n")
			f.write(f.Proj, ".codex/agents/x.toml", "name = \"x\"\n")
			return []string{"sweep", "--no-fetch"}
		}, Check: func(f *Fixture, out string) string {
			if n := countBefore(resultOf(out), "uncommitted"); n != 0 {
				return fmt.Sprintf("the summary counts %d uncommitted, want 0: %s", n, resultOf(out))
			}
			return ""
		}},
		{Name: "sweep: the uncommitted count is the SCAFFOLD_UNCOMMITTED paths alone", Want: "SWEEP: ATTENTION", Lines: []string{"NOTE SCAFFOLD_UNCOMMITTED", "NOTE SCAFFOLD_CHANGED"}, Templates: true, Run: func(f *Fixture) []string {
			firstScaffoldCommitted(f)
			setupRun(f, "INSTALLED", "hooks-install", "--sweep")
			handAdd(f)
			return []string{"sweep", "--no-fetch"}
		}, Check: func(f *Fixture, out string) string {
			ours := 0
			for _, l := range outLines(out) {
				if startsWith(l, "NOTE SCAFFOLD_UNCOMMITTED") {
					ours = len(strings.Fields(l)) - 2
				}
			}
			if n := countBefore(resultOf(out), "uncommitted"); n != ours {
				return fmt.Sprintf("the summary counts %d uncommitted, want the %d SCAFFOLD_UNCOMMITTED paths: %s", n, ours, resultOf(out))
			}
			return ""
		}},
		{Name: "init: the audit copy's .gitattributes keeps its launcher LF in a core.autocrlf=true clone", Want: "COMMITTED", Templates: true, Run: func(f *Fixture) []string {
			fresh(f)
			for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
				f.write(f.root, rel, selftestSeed[rel])
			}
			f.commitAll(f.root, "the answers")
			if f.project(f.root).BundleDir == "" {
				// go test's adapters run outside a skill bundle: stand one up as the skill ships it.
				bundle := filepath.Join(f.Dir, "bundle")
				f.write(bundle, "scaffold-audit", "#!/bin/sh\n# the launcher\nexec true\n")
				f.write(bundle, ".gitattributes", "scaffold-audit text eol=lf\n")
				f.adjust = func(p *Project) { p.BundleDir = bundle }
			}
			initThen(f)
			return []string{"scaffold-commit"}
		}, Check: func(f *Fixture, out string) string {
			dir, _ := auditDirFor(f)
			if !hasAttrLine(f.read(f.root, dir+"/.gitattributes")) {
				return dir + "/.gitattributes lacks `scaffold-audit text eol=lf`"
			}
			for _, rel := range []string{dir + "/.gitattributes", dir + "/scaffold-audit"} {
				if !isTracked(f, rel) {
					return rel + " was not committed"
				}
			}
			clone := filepath.Join(f.Dir, "crlf-clone")
			f.git(f.Dir, "clone", "-q", "-c", "core.autocrlf=true", f.root, clone)
			if strings.Contains(f.read(clone, dir+"/scaffold-audit"), "\r") {
				return "the launcher checked out with CRLF in a core.autocrlf=true clone"
			}
			if f.err != nil {
				return f.err.Error()
			}
			return ""
		}},
	}
	if runtime.GOOS != "windows" {
		// Toward the executable bit, but on files the rule leaves 100644. A Windows checkout
		// cannot hold the bit in its working tree, so only POSIX runs these.
		cases = append(cases,
			Case{Name: "sweep: NOTE SCAFFOLD_CHANGED, nothing staged, for instruction files whose mode alone changed 100644 to 100755", Want: "SWEEP: ATTENTION", Lines: []string{"NOTE SCAFFOLD_CHANGED"}, Run: func(f *Fixture) []string {
				modeChanged(f, false)
				return []string{"sweep"}
			}, Check: modeChangeAsked("NOTE SCAFFOLD_CHANGED", "100644")},
			Case{Name: "scaffold-commit: ASK PREEXISTING_CHANGE, nothing staged, for instruction files whose mode alone changed 100644 to 100755", Lines: []string{"ASK PREEXISTING_CHANGE"}, Run: func(f *Fixture) []string {
				modeChanged(f, false)
				return []string{"scaffold-commit"}
			}, Check: modeChangeAsked("ASK PREEXISTING_CHANGE", "100644")})
	}
	return cases
}

// Fix pass 4 helpers.

// editBoth dirties both clients' instruction files, as Cases' editInstructions does.
func editBoth(f *Fixture) {
	for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
		f.write(f.Proj, rel, f.read(f.Proj, rel)+"\nOne more line.\n")
	}
}

// depsHarness is a harness that needs deps.ok, an ignored file in the folder it runs in: a
// dependency installed in one worktree and not another. Runs are counted.
func depsHarness(f *Fixture) {
	f.write(filepath.Join(f.Proj, ".git", "info"), "exclude", "deps.ok\n")
	countHarness(f, "test -f deps.ok && sh verify.sh")
}

// lineAboveResult is the line right above the result line.
func lineAboveResult(out string) string {
	lines := outLines(out)
	if len(lines) < 2 {
		return ""
	}
	return lines[len(lines)-2]
}

// remoteMainIs checks origin's main is sha: nothing was pushed.
func remoteMainIs(f *Fixture, sha string) string {
	if got := f.git(f.Remote, "rev-parse", "main"); got != sha {
		return fmt.Sprintf("origin's main moved to %s, want %s: something was pushed", short(got), short(sha))
	}
	return ""
}

// headMode is rel's mode in the case root's HEAD.
func headMode(f *Fixture, rel string) string {
	if fs := strings.Fields(f.git(f.caseRoot(), "ls-tree", "HEAD", "--", rel)); len(fs) > 0 {
		return fs[0]
	}
	return "(absent)"
}

func nothingStaged(f *Fixture) string {
	if st := f.git(f.caseRoot(), "diff", "--cached", "--name-status"); st != "" {
		return "something is staged:\n" + st
	}
	return ""
}

// modeChanged commits both instruction files with mode 100755 (from100755) or 100644, sets
// core.filemode=true, and leaves the working tree with the other mode, content untouched.
// On Windows the working tree has no executable bit, so a file committed 100755 reads as
// 100644 there under core.filemode=true: the same mode-only change, made by the platform.
func modeChanged(f *Fixture, from100755 bool) {
	rels := []string{"CLAUDE.md", "AGENTS.md"}
	if from100755 {
		f.git(f.Proj, append([]string{"update-index", "--chmod=+x", "--"}, rels...)...)
		f.git(f.Proj, "commit", "-q", "-m", "the instructions as 100755")
		f.git(f.Proj, "push", "-q", "origin", "main")
	}
	f.git(f.Proj, "config", "core.filemode", "true")
	if runtime.GOOS != "windows" {
		mode := os.FileMode(0o755)
		if from100755 {
			mode = 0o644
		}
		for _, rel := range rels {
			if err := os.Chmod(filepath.Join(f.Proj, rel), mode); err != nil {
				f.fail("%v", err)
			}
		}
	}
	for _, rel := range rels {
		if st := f.git(f.Proj, "status", "--porcelain=v2", "--", rel); !modeOnlyLine(st) {
			f.fail("fixture: %s is not a mode-only change in git status: %q", rel, st)
		}
	}
}

// modeOnlyLine: a porcelain v2 line for a working-tree change whose index and working-tree
// modes differ and whose HEAD and index blobs match.
func modeOnlyLine(st string) bool {
	fs := strings.Fields(st)
	return len(fs) >= 9 && fs[0] == "1" && fs[1] == ".M" && fs[4] != fs[5] && fs[6] == fs[7]
}

// modeChangeAsked checks a mode-only change of the instruction files was reported on a line
// starting with prefix, nothing was staged or committed, HEAD still has the mode headWant,
// and (for the sweep) the NEXT is ASK_USER.
func modeChangeAsked(prefix, headWant string) func(f *Fixture, out string) string {
	return func(f *Fixture, out string) string {
		if !anyLine(out, prefix, "CLAUDE.md") && !anyLine(out, prefix, "AGENTS.md") {
			return "no " + prefix + " line names the instruction file"
		}
		if anyLine(out, "NOTE SCAFFOLD_UNCOMMITTED", ".md") {
			return "the sweep took the mode change for a tool's own write"
		}
		if prefix == "NOTE SCAFFOLD_CHANGED" {
			if a := caseNext(out, prefix); a != actAskUser {
				return "NEXT " + a + " after " + prefix + ", want " + actAskUser
			}
		}
		if why := nothingStaged(f); why != "" {
			return why
		}
		if why := remoteMainIs(f, f.git(f.Proj, "rev-parse", "HEAD")); why != "" {
			return "a commit was made: " + why
		}
		for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
			if m := headMode(f, rel); m != headWant {
				return rel + " is committed " + m + ", want " + headWant
			}
		}
		return ""
	}
}

// repairCase is scaffold-commit on launchers644: the executable rule's paths go in 100755,
// named on a STEP line, with no ASK about them and nothing of this client's left staged.
func repairCase(name string, touch bool) Case {
	return Case{Name: name, Want: "COMMITTED", NoLines: []string{"ASK PREEXISTING_CHANGE"}, Run: func(f *Fixture) []string {
		launchers644(f, touch)
		// go test's adapter names no audit folder; the audits' adapters do.
		f.adjust = func(p *Project) {
			if p.AuditDir == "" {
				p.AuditDir = auditDirOf(*p)
			}
		}
		return []string{"scaffold-commit"}
	}, Check: func(f *Fixture, out string) string {
		dir, prefix := auditDirFor(f)
		for _, rel := range []string{dir + "/scaffold-audit", dir + "/bin/" + prefix + "-audit-linux-amd64"} {
			if !anyLine(out, "STEP", rel) {
				return "no STEP line names " + rel
			}
			if m := headMode(f, rel); m != "100755" {
				return rel + " is committed " + m + ", want 100755"
			}
		}
		if st := f.git(f.Proj, "diff", "--cached", "--name-status", "--", dir); st != "" {
			return "left staged:\n" + st
		}
		return ""
	}}
}

// launchers644 commits both clients' audit launchers and a POSIX binary 100644, as a Windows
// commit records them, and sets core.filemode=true. With touch the change toward 100755 is
// made: on POSIX in the working tree; on Windows, which cannot hold the bit there, in the
// index (update-index --chmod=+x), so it is still a mode-only change git status reports.
func launchers644(f *Fixture, touch bool) {
	var rels []string
	for _, d := range []struct{ dir, prefix string }{{".claude/scaffold-audit", "scaffold"}, {".codex/scaffold-audit", "codex"}} {
		for _, rel := range []string{d.dir + "/scaffold-audit", d.dir + "/bin/" + d.prefix + "-audit-linux-amd64"} {
			f.write(f.Proj, rel, "#!/bin/sh\nexec true\n")
			rels = append(rels, rel)
		}
	}
	f.git(f.Proj, append([]string{"add", "--"}, rels...)...)
	f.git(f.Proj, append([]string{"update-index", "--chmod=-x", "--"}, rels...)...)
	f.git(f.Proj, "commit", "-q", "-m", "the audit copy, from Windows")
	f.git(f.Proj, "push", "-q", "origin", "main")
	f.git(f.Proj, "config", "core.filemode", "true")
	if !touch {
		return
	}
	if runtime.GOOS == "windows" {
		f.git(f.Proj, append([]string{"update-index", "--chmod=+x", "--"}, rels...)...)
		return
	}
	for _, rel := range rels {
		if err := os.Chmod(filepath.Join(f.Proj, filepath.FromSlash(rel)), 0o755); err != nil {
			f.fail("%v", err)
		}
	}
}

// oneTrailerLine checks msg holds exactly one Agent-Land line.
func oneTrailerLine(msg string) string {
	n := 0
	for _, l := range outLines(msg) {
		if strings.HasPrefix(strings.TrimSpace(l), trailerKey+":") {
			n++
		}
	}
	if n != 1 {
		return fmt.Sprintf("the message holds %d %s lines, want 1:\n%s", n, trailerKey, msg)
	}
	return ""
}

// trailerOnceAndLast checks HEAD's message holds one Agent-Land line, of kind, in its last
// trailer block, after the hook's paragraph.
func trailerOnceAndLast(f *Fixture, kind string) string {
	wantTrailer(f, kind)
	if f.err != nil {
		return f.err.Error()
	}
	return ""
}

// countBefore is the number right before word in line ("3 uncommitted"), or -1.
func countBefore(line, word string) int {
	fs := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == ',' || r == '(' || r == ')' })
	for i := 1; i < len(fs); i++ {
		if fs[i] == word {
			n := -1
			fmt.Sscanf(fs[i-1], "%d", &n)
			return n
		}
	}
	return -1
}

// hasAttrLine reports whether a .gitattributes text has the line `scaffold-audit text eol=lf`.
func hasAttrLine(text string) bool {
	for _, l := range outLines(text) {
		if strings.Join(strings.Fields(l), " ") == "scaffold-audit text eol=lf" {
			return true
		}
	}
	return false
}

// fixPass5Cases are fix pass 5's controls, run by both clients' selftests.
func fixPass5Cases() []Case {
	land := func(branch string, extra ...string) []string {
		return append([]string{"land", branch, "--task", "the task"}, extra...)
	}
	auditAdjust := func(f *Fixture) {
		// go test's adapter names no audit folder; the audits' adapters do.
		f.adjust = func(p *Project) {
			if p.AuditDir == "" {
				p.AuditDir = auditDirOf(*p)
			}
		}
	}
	// failingWriter is a worktrees new branch at t2 whose change fails the harness, with or
	// without the dependencies the harness needs in its worktree.
	failingWriter := func(f *Fixture, deps bool) (string, string) {
		b, dir := newWriter(f, "t2", false)
		if deps {
			f.write(dir, "deps.ok", "installed\n")
		}
		f.write(dir, "a.txt", "FAIL\n")
		f.commitAll(dir, "break it")
		return b, dir
	}
	mainHarnessRuns := func(f *Fixture, out string, runs int) string {
		if f.err != nil {
			return f.err.Error()
		}
		return harnessRuns(f, f.git(f.Proj, "rev-parse", "main"), runs)
	}
	// handFastForward moves main to the branch's tip by hand and pushes it, as a user would.
	handFastForward := func(f *Fixture, b string) {
		f.git(f.Proj, "merge", "-q", "--ff-only", b)
		f.git(f.Proj, "push", "-q", "origin", "main")
	}
	return []Case{
		// Item 1: the launchers scaffold-commit repairs stay the tools' own afterwards.
		{Name: "sweep: CLEAN after scaffold-commit repairs launchers committed 100644", Want: "SWEEP: CLEAN", NoLines: []string{"NOTE SCAFFOLD_CHANGED", "NOTE SCAFFOLD_UNCOMMITTED"}, Run: func(f *Fixture) []string {
			f.ownCommit("docs/BACKLOG.md", "# Backlog\n\n## In flight\n")
			launchers644(f, false)
			auditAdjust(f)
			setupRun(f, "COMMITTED", "scaffold-commit")
			return []string{"sweep", "--no-fetch"}
		}, Check: func(f *Fixture, out string) string {
			dir, _ := auditDirFor(f)
			if m := headMode(f, dir+"/scaffold-audit"); m != "100755" {
				return dir + "/scaffold-audit is committed " + m + ", want 100755"
			}
			if runtime.GOOS != "windows" {
				info, err := os.Stat(filepath.Join(f.Proj, filepath.FromSlash(dir+"/scaffold-audit")))
				if err != nil || info.Mode().Perm()&0o100 == 0 {
					return dir + "/scaffold-audit is not executable on disk after the repair"
				}
			}
			return nothingStaged(f)
		}},
		{Name: "scaffold-commit: NOTHING after its own repair of launchers committed 100644", Want: "NOTHING", NoLines: []string{"ASK PREEXISTING_CHANGE"}, Run: func(f *Fixture) []string {
			launchers644(f, false)
			auditAdjust(f)
			setupRun(f, "COMMITTED", "scaffold-commit")
			return []string{"scaffold-commit"}
		}},

		// Item 2: a cached main pass belongs to the worktree that ran it, never to a new one at
		// the same path.
		{Name: "land: HARNESS_FAILED_ON_MAIN in a worktree new made again at the path of a discarded worktree whose main pass was cached", Want: "STOP HARNESS_FAILED_ON_MAIN", Run: func(f *Fixture) []string {
			depsHarness(f)
			b, _ := failingWriter(f, true)
			setupRun(f, "STOP HARNESS_FAILED", land(b)...)
			setupRun(f, "DISCARDED", "land", b, "--discard")
			b, _ = failingWriter(f, false)
			return land(b)
		}, Check: func(f *Fixture, out string) string { return mainHarnessRuns(f, out, 2) }},
		{Name: "land: HARNESS_FAILED_ON_MAIN in a worktree recreated by hand at the path of one whose main pass was cached", Want: "STOP HARNESS_FAILED_ON_MAIN", Run: func(f *Fixture) []string {
			depsHarness(f)
			b, dir := failingWriter(f, true)
			setupRun(f, "STOP HARNESS_FAILED", land(b)...)
			f.git(f.Proj, "worktree", "remove", "--force", dir)
			f.git(f.Proj, "worktree", "add", "-q", "-B", b, dir, "origin/main")
			f.write(dir, "a.txt", "FAIL\n")
			f.commitAll(dir, "break it again")
			return land(b)
		}, Check: func(f *Fixture, out string) string { return mainHarnessRuns(f, out, 2) }},

		// Item 3: commits that reached main by hand are a landing; only a branch that added
		// nothing since its fork is EMPTY.
		{Name: "land: LANDED for a worktrees new branch fast-forwarded into main by hand", Want: "LANDED", Has: "already", Run: func(f *Fixture) []string {
			b, _ := newWriter(f, "t2", true)
			handFastForward(f, b)
			return land(b)
		}},
		{Name: "land: LANDED for an isolation branch fast-forwarded into main by hand", Want: "LANDED", Has: "already", Run: func(f *Fixture) []string {
			b := f.worktree("t1")
			handFastForward(f, b)
			return land(b)
		}},
		{Name: "land: EMPTY for a worktrees new branch that added nothing since its fork", Want: "EMPTY", Run: func(f *Fixture) []string {
			b, _ := newWriter(f, "t2", false)
			return land(b)
		}},
		{Name: "land: EMPTY for an isolation branch on main that never moved", Want: "EMPTY", Run: func(f *Fixture) []string {
			f.git(f.Proj, "worktree", "add", "-q", "-b", "worktree-agent-t3", f.wtDir(".claude/worktrees/agent-t3"), "origin/main")
			return land("worktree-agent-t3")
		}},

		// Item 4: only the trailer block is rewritten; a subject that reads like a trailer stays.
		{Name: "land --in-place: a task text that starts with Agent-Land: keeps its subject", Want: "LANDED in-place", Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			f.write(f.Proj, "a.txt", "v2 in place\n")
			return []string{"land", "--in-place", "--task", trailerKey + ": keep this subject", "--paths", "a.txt"}
		}, Check: func(f *Fixture, out string) string {
			subject := f.git(f.Proj, "log", "-1", "--format=%s", "--fixed-strings", "--grep="+trailer(kindMerge, "in-place"), "HEAD", "--")
			if subject != trailerKey+": keep this subject" {
				return "the in-place commit's subject is " + fmt.Sprintf("%q", subject) + ", want the task text"
			}
			return ""
		}},

		// Item 6: the project's .cmd launcher is CRLF on disk, whatever the bundle's copy has.
		{Name: "init: the audit copy's .cmd launcher has CRLF line endings on disk", Want: "INITIALIZED", Templates: true, Run: func(f *Fixture) []string {
			fresh(f)
			for _, rel := range []string{"CLAUDE.md", "AGENTS.md"} {
				f.write(f.root, rel, selftestSeed[rel])
			}
			f.commitAll(f.root, "the answers")
			if f.project(f.root).BundleDir == "" {
				// go test's adapters run outside a skill bundle: stand one up with an LF .cmd.
				bundle := filepath.Join(f.Dir, "bundle")
				f.write(bundle, "scaffold-audit", "#!/bin/sh\nexec true\n")
				f.write(bundle, "scaffold-audit.cmd", "@echo off\nexit /b 0\n")
				f.adjust = func(p *Project) { p.BundleDir = bundle }
			}
			return initCaseArgs("--harness", "sh verify.sh")
		}, Check: func(f *Fixture, out string) string {
			p := f.project(f.root)
			data := f.read(f.root, auditDirOf(p)+"/scaffold-audit.cmd")
			if data == "" {
				return "no .cmd launcher was copied"
			}
			if strings.Count(data, "\n") != strings.Count(data, "\r\n") {
				return "the .cmd launcher has LF-only line endings on disk"
			}
			return ""
		}},
	}
}
