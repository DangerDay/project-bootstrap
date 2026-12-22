package landing

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// checkCases are the controls for check, its hook, and per-worktree test databases.
func checkCases() []Case {
	land := func(branch string) []string { return []string{"land", branch, "--task", "the task"} }
	t1 := func(f *Fixture) string { return f.worktree("t1") }
	t1Dir := func(f *Fixture) string { return f.wtDir(".claude/worktrees/agent-t1") }
	landT1 := func(f *Fixture) []string { return land(t1(f)) }
	worktreesNew := func() []string { return []string{"worktrees-new", "t2"} }
	breakIt := func(f *Fixture, text string) {
		f.write(t1Dir(f), "a.txt", "FAIL "+text+"\n")
		f.commitAll(t1Dir(f), "try "+text)
	}
	// must runs a setup command and fails the case unless its output holds want.
	must := func(f *Fixture, want string, args ...string) string {
		out, _ := f.run(args...)
		if !strings.Contains(out, want) {
			f.fail("%s: no %q in:\n%s", strings.Join(args, " "), want, out)
		}
		return out
	}
	// spend fails the first check and then n fixes.
	spend := func(f *Fixture, b string, n int) {
		for i := 0; i <= n; i++ {
			breakIt(f, fmt.Sprint(i))
			f.run("check", b)
		}
	}
	// lock commits a failing test and locks it, as the test writer does.
	lock := func(f *Fixture) string {
		b := t1(f)
		f.write(t1Dir(f), "tests/new.txt", "wants v3\n")
		f.write(t1Dir(f), "b.txt", "FAIL\n") // the harness's failing assertion
		f.commitAll(t1Dir(f), "failing test")
		must(f, "TESTS "+b+": LOCKED 1 file(s)", "check", b, "--tests", "tests")
		f.write(t1Dir(f), "b.txt", "b2\n")
		f.commitAll(t1Dir(f), "the change")
		return b
	}
	dbFolder := func(f *Fixture) string { return filepath.ToSlash(filepath.Join(f.Dir, "server")) }
	useDB := func(f *Fixture) {
		f.write(f.Dir, "server/shared/keep", "the user's own\n")
		f.landing()["test_db"] = map[string]any{
			"env":    map[string]any{"DB": dbFolder(f) + "/{id}"},
			"create": `mkdir "` + dbFolder(f) + `/{id}"`,
			"drop":   `rm -rf "` + dbFolder(f) + `/{id}"`,
		}
		// The main checkout keeps its own database; a worktree must have an empty one it can fill.
		f.Manifest["harness_command"] = `if test -d .git; then test -z "$DB"; else test -d "$DB" && echo row >> "$DB/rows"; fi && sh verify.sh`
	}
	databases := func(f *Fixture) []string {
		entries, _ := os.ReadDir(filepath.Join(f.Dir, "server"))
		var names []string
		for _, e := range entries {
			if e.Name() != "shared" {
				names = append(names, e.Name())
			}
		}
		if _, err := os.Stat(filepath.Join(f.Dir, "server", "shared", "keep")); err != nil {
			f.fail("the shared database was touched")
		}
		return names
	}
	noDatabases := func(f *Fixture, _ string) string {
		if left := databases(f); len(left) > 0 {
			return "test databases left: " + strings.Join(left, " ")
		}
		return ""
	}
	// hook makes the next run's stdin the event of an agent that edited t1 and ended with last.
	hook := func(f *Fixture, last string) []string {
		entry, _ := json.Marshal(map[string]any{"type": "assistant", "cwd": f.Proj, "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(t1Dir(f), "a.txt")}}}}})
		f.write(f.Dir, "transcript.jsonl", string(entry)+"\n")
		event, _ := json.Marshal(map[string]any{"cwd": f.Proj, "agent_transcript_path": filepath.Join(f.Dir, "transcript.jsonl"), "last_assistant_message": last})
		f.adjust = func(p *Project) { p.Stdin = strings.NewReader(string(event)) }
		return []string{"check", "--hook"}
	}
	blocks := func(want string) func(*Fixture, string) string {
		return func(_ *Fixture, out string) string {
			var got struct{ Decision, Reason string }
			if json.Unmarshal([]byte(out), &got) != nil || got.Decision != "block" || !strings.Contains(got.Reason, want) {
				return "want a block naming " + want + ", got: " + out
			}
			return ""
		}
	}
	silent := func(_ *Fixture, out string) string {
		if out != "" {
			return "want no output, got: " + out
		}
		return ""
	}

	return []Case{
		{Name: "check: PASS", Want: "CHECK", Has: ": PASS", Run: func(f *Fixture) []string { return []string{"check", t1(f)} }},
		{Name: "check: finds the worktree the launcher runs from", Want: "CHECK", Has: ": PASS", Run: func(f *Fixture) []string {
			t1(f)
			f.adjust = func(p *Project) { p.From = filepath.Join(t1Dir(f), "docs") }
			return []string{"check"}
		}},
		{Name: "check: STOP CHECK_FAILED", Want: "STOP CHECK_FAILED", Has: "3 of 3 fixes left", Run: func(f *Fixture) []string {
			b := t1(f)
			breakIt(f, "x")
			return []string{"check", b}
		}},
		{Name: "check: the same content failing again is not another fix", Want: "STOP CHECK_FAILED", Has: "3 of 3 fixes left", Run: func(f *Fixture) []string {
			b := t1(f)
			breakIt(f, "x")
			must(f, "3 of 3 fixes left", "check", b)
			return []string{"check", b}
		}},
		{Name: "check: STOP FIX_LIMIT after three failed fixes", Want: "STOP FIX_LIMIT", Lines: []string{"NEXT ASK_USER"}, Run: func(f *Fixture) []string {
			b := t1(f)
			spend(f, b, 2)
			breakIt(f, "last")
			return []string{"check", b}
		}},
		{Name: "check: STOP FIX_LIMIT holds even once fixed", Want: "STOP FIX_LIMIT", NoLines: []string{"STEP test"}, Run: func(f *Fixture) []string {
			b := t1(f)
			spend(f, b, 3)
			f.write(t1Dir(f), "a.txt", "good\n")
			return []string{"check", b}
		}},
		{Name: "check: --reset gives the task its fixes back", Want: "STOP CHECK_FAILED", Has: "3 of 3 fixes left", Run: func(f *Fixture) []string {
			b := t1(f)
			spend(f, b, 3)
			must(f, ": RESET", "check", b, "--reset")
			return []string{"check", b}
		}},
		{Name: "check: a pass clears the count", Want: "STOP CHECK_FAILED", Has: "3 of 3 fixes left", Run: func(f *Fixture) []string {
			b := t1(f)
			spend(f, b, 1)
			f.write(t1Dir(f), "a.txt", "good\n")
			must(f, ": PASS", "check", b)
			breakIt(f, "again")
			return []string{"check", b}
		}},
		{Name: "check: STOP NOT_A_WORKTREE", Want: "STOP NOT_A_WORKTREE", Run: func(f *Fixture) []string { return []string{"check", "main"} }},
		{Name: "check --run: one command, nothing counted", Want: "RAN", Has: "exit 3", Run: func(f *Fixture) []string {
			return []string{"check", t1(f), "--run", "exit 3"}
		}, Check: func(f *Fixture, _ string) string {
			if s := readCheck(filepath.Join(f.Proj, ".git"), "worktree-agent-t1"); s.Failures != 0 {
				return "--run counted a failure"
			}
			return ""
		}},
		{Name: "check --tests: NOTE TESTS_ALREADY_PASS", Want: "TESTS", Lines: []string{"NOTE TESTS_ALREADY_PASS"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(t1Dir(f), "tests/new.txt", "x\n")
			f.commitAll(t1Dir(f), "a test that proves nothing")
			return []string{"check", b, "--tests", "tests/new.txt"}
		}},
		{Name: "check --tests: STOP TESTS_NOT_COMMITTED", Want: "STOP TESTS_NOT_COMMITTED", Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(t1Dir(f), "tests/new.txt", "x\n")
			return []string{"check", b, "--tests", "tests"}
		}},
		{Name: "check: passes with the locked tests untouched", Want: "CHECK", Has: ": PASS", Run: func(f *Fixture) []string { return []string{"check", lock(f)} }},
		{Name: "check: STOP TESTS_CHANGED", Want: "STOP TESTS_CHANGED", Run: func(f *Fixture) []string {
			b := lock(f)
			f.write(t1Dir(f), "tests/new.txt", "wants whatever it does\n")
			return []string{"check", b}
		}},
		{Name: "land: STOP TESTS_CHANGED", Want: "STOP TESTS_CHANGED", Run: func(f *Fixture) []string {
			b := lock(f)
			f.git(t1Dir(f), "rm", "-q", "tests/new.txt")
			f.git(t1Dir(f), "commit", "-q", "-m", "drop the test")
			return land(b)
		}},
		{Name: "land: locked tests untouched land", Want: "LANDED", Run: func(f *Fixture) []string { return land(lock(f)) }},
		{Name: "land: NOTE TESTS_RELOCKED", Want: "LANDED", Lines: []string{"NOTE TESTS_RELOCKED"}, Run: func(f *Fixture) []string {
			b := lock(f)
			f.write(t1Dir(f), "tests/new.txt", "corrected\n")
			f.commitAll(t1Dir(f), "correct the test")
			must(f, "LOCKED 1", "check", b, "--tests", "tests")
			return land(b)
		}},
		{Name: "land: STOP FIX_LIMIT", Want: "STOP FIX_LIMIT", Run: func(f *Fixture) []string {
			b := t1(f)
			spend(f, b, 3)
			f.write(t1Dir(f), "a.txt", "good\n")
			f.commitAll(t1Dir(f), "one more")
			return land(b)
		}},
		{Name: "land: a detached worktree does not lift the fix limit", Want: "STOP FIX_LIMIT", Run: func(f *Fixture) []string {
			b := t1(f)
			spend(f, b, 3)
			f.git(t1Dir(f), "switch", "-q", "--detach")
			return land(b)
		}},
		{Name: "land: a removed worktree does not unlock the tests", Want: "STOP TESTS_CHANGED", Run: func(f *Fixture) []string {
			b := lock(f)
			f.write(t1Dir(f), "tests/new.txt", "weaker\n")
			f.commitAll(t1Dir(f), "weaken the test")
			f.git(f.Proj, "worktree", "remove", "--force", t1Dir(f))
			return land(b)
		}},
		{Name: "check: --reset works once the worktree is gone", Want: "CHECK", Has: ": RESET", Run: func(f *Fixture) []string {
			b := t1(f)
			spend(f, b, 3)
			f.git(f.Proj, "worktree", "remove", "--force", t1Dir(f))
			return []string{"check", b, "--reset"}
		}},
		{Name: "land: a new branch name does not lift the fix limit", Want: "STOP FIX_LIMIT", Run: func(f *Fixture) []string {
			spend(f, t1(f), 3)
			f.git(t1Dir(f), "switch", "-q", "-c", "agent/other")
			return land("agent/other")
		}},
		{Name: "land: names the locked tests", Want: "LANDED", Lines: []string{"STEP tests 1 locked file(s), unchanged: tests/new.txt"}, NoLines: []string{"NOTE TESTS_RELOCKED"}, Run: func(f *Fixture) []string { return land(lock(f)) }},
		{Name: "land --discard: STOP WORKTREE_BUSY while a command uses the database", Want: "STOP WORKTREE_BUSY", Run: func(f *Fixture) []string {
			useDB(f)
			b := t1(f)
			f.holdRun(b)
			return []string{"land", b, "--discard"}
		}},
		{Name: "check: STOP WORKTREE_BUSY while another check runs", Want: "STOP WORKTREE_BUSY", Lines: []string{"NEXT RETRY"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.hold(b, "check")
			return []string{"check", b}
		}},
		{Name: "land: STOP WORKTREE_BUSY while a check runs", Want: "STOP WORKTREE_BUSY", Lines: []string{"NEXT RETRY"}, Run: func(f *Fixture) []string {
			b := t1(f)
			f.hold(b, "check")
			return land(b)
		}},

		// The hook.
		{Name: "check --hook: lets a passing writer stop", Run: func(f *Fixture) []string { t1(f); return hook(f, "done") }, Check: silent},
		{Name: "check --hook: sends a failing writer back", Run: func(f *Fixture) []string {
			t1(f)
			breakIt(f, "x")
			return hook(f, "done")
		}, Check: blocks("scaffold-audit check worktree-agent-t1")},
		{Name: "check --hook: a board writer's VERIFY line does not excuse it", Run: func(f *Fixture) []string {
			t1(f)
			breakIt(f, "x")
			return hook(f, "Done.\nVERIFY: pass verify.sh: PASS")
		}, Check: blocks("3 of 3 fixes left")},
		{Name: "check --hook: leaves a blocked writer alone", Run: func(f *Fixture) []string {
			t1(f)
			breakIt(f, "x")
			return hook(f, "BLOCKED: needs the user's API key")
		}, Check: silent},
		{Name: "check --hook: stopping without a change uses up a fix", Run: func(f *Fixture) []string {
			b := t1(f)
			breakIt(f, "x")
			f.run("check", b)
			return hook(f, "done")
		}, Check: blocks("2 of 3 fixes left")},
		{Name: "check --hook: past the limit it says stop and report", Run: func(f *Fixture) []string {
			spend(f, t1(f), 3)
			return hook(f, "done")
		}, Check: blocks("FIX_LIMIT:")},
		{Name: "check --hook: says so once, then lets go", Run: func(f *Fixture) []string {
			spend(f, t1(f), 3)
			hook(f, "done")
			f.run("check", "--hook")
			return hook(f, "done")
		}, Check: silent},
		{Name: "check --hook: lets go when the database fails after a failed check", Run: func(f *Fixture) []string {
			b := t1(f)
			breakIt(f, "x")
			must(f, "STOP CHECK_FAILED", "check", b)
			f.landing()["test_db"] = map[string]any{"env": map[string]any{"DB": "{id}"}, "create": "echo {id}; exit 1", "drop": "echo {id}"}
			breakIt(f, "y")
			return hook(f, "done")
		}, Check: silent},
		{Name: "check --hook: leaves the test writer's failing tests alone", Run: func(f *Fixture) []string {
			b := t1(f)
			f.write(t1Dir(f), "tests/new.txt", "x\n")
			breakIt(f, "test")
			must(f, "LOCKED", "check", b, "--tests", "tests")
			return hook(f, "tests written")
		}, Check: silent},
		{Name: "check --hook: leaves personas alone", Run: func(f *Fixture) []string {
			t1(f)
			breakIt(f, "x")
			return hook(f, "It breaks on an empty name.\n\n**PERSONA: fail**")
		}, Check: silent},

		// Test databases.
		{Name: "test_db: each worktree's own, dropped after landing", Want: "LANDED", Run: func(f *Fixture) []string {
			useDB(f)
			b := t1(f)
			f.worktree("t9")
			must(f, ": PASS", "check", b)
			must(f, ": PASS", "check", "worktree-agent-t9")
			if n := len(databases(f)); n != 2 {
				f.fail("want 2 test databases, found %d", n)
			}
			f.after = append(f.after, func() {
				if n := len(databases(f)); n != 1 {
					f.fail("want only t9's test database left, found %d", n)
				}
			})
			return land(b)
		}},
		{Name: "test_db: land tests on a fresh database", Want: "LANDED", Run: func(f *Fixture) []string {
			useDB(f)
			f.Manifest["harness_command"] = f.Manifest["harness_command"].(string) + ` && if test -n "$DB"; then test "$(wc -l < "$DB/rows")" -eq 1; fi`
			b := t1(f)
			must(f, ": PASS", "check", b)
			return land(b)
		}, Check: noDatabases},
		{Name: "test_db: every check starts on a fresh database", Want: "CHECK", Has: ": PASS", Run: func(f *Fixture) []string {
			useDB(f)
			f.Manifest["harness_command"] = f.Manifest["harness_command"].(string) + ` && if test -n "$DB"; then test "$(wc -l < "$DB/rows")" -eq 1; fi`
			b := t1(f)
			must(f, ": PASS", "check", b)
			return []string{"check", b}
		}},
		{Name: "test_db: --run keeps the last check's database", Want: "RAN", Has: "exit 0", Run: func(f *Fixture) []string {
			useDB(f)
			b := t1(f)
			must(f, ": PASS", "check", b)
			return []string{"check", b, "--run", `test -f "$DB/rows"`}
		}},
		{Name: "test_db: --run --fresh starts it over", Want: "RAN", Has: "exit 0", Run: func(f *Fixture) []string {
			useDB(f)
			b := t1(f)
			must(f, ": PASS", "check", b)
			return []string{"check", b, "--fresh", "--run", `test ! -f "$DB/rows"`}
		}},
		{Name: "test_db: land never drops a database a command is using", Want: "STOP WORKTREE_BUSY", Run: func(f *Fixture) []string {
			useDB(f)
			b := t1(f)
			must(f, ": PASS", "check", b)
			f.holdRun(b)
			return land(b)
		}, Check: func(f *Fixture, _ string) string {
			if len(databases(f)) != 1 {
				return "the database in use was dropped"
			}
			return ""
		}},
		{Name: "test_db: the sweep drops a removed worktree's", Want: "SWEEP:", Run: func(f *Fixture) []string {
			useDB(f)
			b := t1(f)
			must(f, ": PASS", "check", b)
			f.git(f.Proj, "worktree", "remove", "--force", t1Dir(f))
			return []string{"sweep"}
		}, Check: noDatabases},
		{Name: "test_db: the main checkout keeps its own", Want: "PROBE hygiene: PASS", Run: func(f *Fixture) []string {
			useDB(f)
			return []string{"probe", "hygiene", "--fail-file", "x.txt", "--fail-content", "FAIL"}
		}, Check: noDatabases},
		{Name: "test_db: worktrees new makes it", Want: "WORKTREE", Lines: []string{"STEP testdb"}, Run: func(f *Fixture) []string {
			useDB(f)
			return worktreesNew()
		}, Check: func(f *Fixture, _ string) string {
			if n := len(databases(f)); n != 1 {
				return fmt.Sprintf("want 1 test database, found %d", n)
			}
			return ""
		}},
		{Name: "test_db: a file database in {dir}", Want: "LANDED", Run: func(f *Fixture) []string {
			f.landing()["test_db"] = map[string]any{"env": map[string]any{"DB": "{dir}/test.sqlite"}}
			f.Manifest["harness_command"] = `if test -d .git; then test -z "$DB"; else echo row > "$DB"; fi && sh verify.sh`
			b := t1(f)
			must(f, ": PASS", "check", b)
			return land(b)
		}, Check: func(f *Fixture, _ string) string {
			if left, _ := os.ReadDir(testDBRoot(filepath.Join(f.Proj, ".git"))); len(left) > 0 {
				return "the database folder is left"
			}
			return ""
		}},
		{Name: "check: STOP TESTDB_FAILED counts no fix", Want: "STOP TESTDB_FAILED", Lines: []string{"NEXT ASK_USER"}, Run: func(f *Fixture) []string {
			f.landing()["test_db"] = map[string]any{"env": map[string]any{"DB": "{id}"}, "create": "echo no server for {id}; exit 1", "drop": "echo {id}"}
			return []string{"check", t1(f)}
		}},
		{Name: "land: STOP TESTDB_FAILED", Want: "STOP TESTDB_FAILED", Lines: []string{"NEXT ASK_USER"}, Run: func(f *Fixture) []string {
			f.landing()["test_db"] = map[string]any{"env": map[string]any{"DB": "{id}"}, "create": "echo {id}; exit 1", "drop": "echo {id}"}
			return landT1(f)
		}},
		{Name: "worktrees new: NOTE TESTDB_FAILED", Want: "WORKTREE", Lines: []string{"NOTE TESTDB_FAILED"}, Run: func(f *Fixture) []string {
			f.landing()["test_db"] = map[string]any{"env": map[string]any{"DB": "{id}"}, "create": "echo {id}; exit 1", "drop": "echo {id}"}
			return worktreesNew()
		}},
		{Name: "sweep: NOTE TESTDB_DROP_FAILED", Want: "SWEEP:", Lines: []string{"NOTE TESTDB_DROP_FAILED"}, Run: func(f *Fixture) []string {
			f.landing()["test_db"] = map[string]any{"env": map[string]any{"DB": "{id}"}, "create": "echo {id}", "drop": "echo {id}; exit 1"}
			must(f, ": PASS", "check", t1(f))
			f.git(f.Proj, "worktree", "remove", "--force", t1Dir(f))
			return []string{"sweep"}
		}},
		{Name: "land: STOP CONFIG_INVALID for a drop that could hit a shared database", Want: "STOP CONFIG_INVALID", Has: "{id}", Run: func(f *Fixture) []string {
			f.landing()["test_db"] = map[string]any{"env": map[string]any{"DB": "{id}"}, "create": "createdb {id}", "drop": "dropdb app"}
			return landT1(f)
		}},

		// hooks install --check.
		{Name: "hooks install --check: installs once, keeping the sweep", Want: "NOTHING", Templates: true, Run: func(f *Fixture) []string {
			must(f, "INSTALLED", "hooks-install", "--sweep")
			must(f, "INSTALLED", "hooks-install", "--check")
			return []string{"hooks-install", "--check"}
		}, Check: func(f *Fixture, _ string) string {
			rel := f.project(f.Proj).SettingsRel
			text := f.read(f.Proj, rel)
			if strings.Count(text, checkHookArgs) != 1 || strings.Count(text, sweepHookArgs) != 1 || !strings.Contains(text, `"timeout": 420`) {
				return rel + " is wrong:\n" + text
			}
			return ""
		}},
		{Name: "hooks install --check: STOP NO_WRITER_WORKTREES", Want: "STOP NO_WRITER_WORKTREES", Templates: true, Run: func(f *Fixture) []string {
			f.landing()["worktrees"] = "in-place"
			return []string{"hooks-install", "--check"}
		}},
	}
}

// hold and holdRun stand for a check, or a --run command, of another live process.
func (f *Fixture) hold(branch, command string) {
	lock, err := holdBranch(filepath.Join(f.Proj, ".git"), branch, command, time.Hour, false)
	if err != nil {
		f.fail("%v", err)
		return
	}
	f.after = append(f.after, lock.release)
}

func (f *Fixture) holdRun(branch string) {
	os.MkdirAll(checkRoot(filepath.Join(f.Proj, ".git")), 0o755)
	mark, err := markRun(filepath.Join(f.Proj, ".git"), branch, "check --run serve", time.Hour)
	if err != nil {
		f.fail("%v", err)
		return
	}
	f.after = append(f.after, mark.release)
}
