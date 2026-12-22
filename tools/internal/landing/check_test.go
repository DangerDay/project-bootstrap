package landing

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestWroteIn(t *testing.T) {
	main := t.TempDir()
	at := func(name string) worktree {
		return worktree{path: filepath.Join(main, ".worktrees", name), branch: "agent/" + name}
	}
	fix, fixTwo := at("fix"), at("fix-two")
	claude := func(cwd, tool string, input map[string]any) string {
		b, _ := json.Marshal(map[string]any{"type": "assistant", "cwd": cwd, "message": map[string]any{"content": []any{
			map[string]any{"type": "text", "text": "git commit in " + fixTwo.path},
			map[string]any{"type": "tool_use", "name": tool, "input": input}}}})
		return string(b)
	}
	codex := func(kind, name, key, input string) string {
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": kind, "name": name, key: input}})
		return string(b)
	}
	args, _ := json.Marshal(map[string]any{"cmd": "git commit -m x", "workdir": fix.path})
	for _, tc := range []struct{ name, line, want string }{
		{"edit by path", claude(main, "Edit", map[string]any{"file_path": filepath.Join(fix.path, "a.go"), "new_string": fixTwo.path}), "agent/fix"},
		{"write", claude(main, "Write", map[string]any{"file_path": filepath.Join(fix.path, "a.go")}), "agent/fix"},
		{"commit by -C", claude(main, "Bash", map[string]any{"command": "git -C .worktrees/fix commit -m done"}), "agent/fix"},
		{"commit after cd", claude(main, "Bash", map[string]any{"command": "cd .worktrees/fix-two && git commit -m done"}), "agent/fix-two"},
		{"commit from inside", claude(fix.path, "Bash", map[string]any{"command": "git commit -m done"}), "agent/fix"},
		{"edit in the main checkout", claude(main, "Edit", map[string]any{"file_path": filepath.Join(main, "a.go")}), ""},
		{"reading only", claude(fix.path, "Bash", map[string]any{"command": "git -C .worktrees/fix log"}), ""},
		{"commit then another command's path", claude(main, "Bash", map[string]any{"command": "git log; echo commit"}), ""},
		{"commit named in a description", claude(main, "Bash", map[string]any{"command": "git -C .worktrees/fix log -3", "description": "Show git commit history"}), ""},
		{"commit in a search pattern", claude(fix.path, "Grep", map[string]any{"pattern": "git commit"}), ""},
		{"commit in a log option", claude(fix.path, "Bash", map[string]any{"command": "git log --grep commit; echo git commit"}), ""},
		{"commit with options", claude(main, "Bash", map[string]any{"command": "A=1 git -c user.name=x -C \".worktrees/fix\" commit -m done"}), "agent/fix"},
		{"commit with a quoted value", claude(fix.path, "Bash", map[string]any{"command": "git -c user.name=\"A B\" -c user.email=a@b commit -m done"}), "agent/fix"},
		{"commit in a condition", claude(fix.path, "Bash", map[string]any{"command": "if true; then git commit -m done; fi"}), "agent/fix"},
		{"commit in a nested shell", claude(fix.path, "Bash", map[string]any{"command": "bash -lc \"git commit -m done\""}), "agent/fix"},
		{"commit with a quoted variable", claude(fix.path, "Bash", map[string]any{"command": "GIT_AUTHOR_DATE=\"1 Jan\" git commit -m done"}), "agent/fix"},
		{"cherry-pick", claude(fix.path, "Bash", map[string]any{"command": "git cherry-pick abc"}), "agent/fix"},
		{"merge-base only reads", claude(fix.path, "Bash", map[string]any{"command": "git merge-base main HEAD"}), ""},
		{"searching for the words", claude(fix.path, "Bash", map[string]any{"command": "grep -rn \"git commit\" ."}), ""},
		{"codex commit inside a script", codex("custom_tool_call", "exec", "input", "await exec_command({cmd:\"git commit -m x\", workdir:\".worktrees/fix\"})"), "agent/fix"},
		{"commit by git's full path", claude(fix.path, "PowerShell", map[string]any{"command": "& \"C:\\Program Files\\Git\\cmd\\git.exe\" commit -m done"}), "agent/fix"},
		{"edit elsewhere from inside", claude(fix.path, "Write", map[string]any{"file_path": filepath.Join(main, "notes.md")}), ""},
		{"codex commit by argument list", codex("local_shell_call", "", "action", "") + "\n" + `{"payload":{"type":"local_shell_call","action":{"command":["bash","-lc","git commit -m x"],"workdir":".worktrees/fix"}}}`, "agent/fix"},
		{"codex commit by workdir", codex("function_call", "exec_command", "arguments", string(args)), "agent/fix"},
		{"codex patch", codex("custom_tool_call", "apply_patch", "input", "*** Begin Patch\n*** Update File: "+filepath.Join(fixTwo.path, "a.go")+"\n"), "agent/fix-two"},
		{"codex patch inside a script", codex("custom_tool_call", "exec", "input", "tools.apply_patch(`*** Begin Patch\n*** Update File: .worktrees/fix/a.go`)"), "agent/fix"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, wt := range wroteIn(strings.NewReader("not json\n"+tc.line), main, main, []worktree{fix, fixTwo}) {
				got = append(got, wt.branch)
			}
			if strings.Join(got, " ") != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseTestDB(t *testing.T) {
	env := `"env":{"DB":"app_{id}"}`
	for body, ok := range map[string]bool{
		`{` + env + `}`: true,
		`{` + env + `,"create":"createdb app_{id}","drop":"dropdb --if-exists app_{id}"}`: true,
		`{"env":{"DB":"file:{dir}/t.db","MODE":"test"}}`:                                  true,
		`{"env":{"DB":"app_test"}}`:                                                       false,
		`{"env":{}}`:                                                                      false,
		`{"env":{"BAD-NAME":"{id}"}}`:                                                     false,
		`{"env":{"DB":7}}`:                                                                false,
		`{` + env + `,"create":"createdb {id}"}`:                                          false,
		`{` + env + `,"create":"createdb {id}","drop":"dropdb app"}`:                      false,
		`{` + env + `,"teardown":"x {id}"}`:                                               false,
		`"yes"`:                                                                           false,
	} {
		var v any
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(err)
		}
		if _, err := parseTestDB(v); (err == nil) != ok {
			t.Errorf("%s: err %v, want ok %v", body, err, ok)
		}
	}
}

func TestTestID(t *testing.T) {
	a, b := testID("c", "/x/one/.worktrees/a-very-long-task-name-that-goes-on-and-on"), testID("c", "/x/two/.worktrees/a-very-long-task-name-that-goes-on-and-on")
	if a == b || len(a) > 40 || strings.Trim(a, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" {
		t.Errorf("ids %q and %q", a, b)
	}
	if testID("other", "/x/one/t") == testID("c", "/x/one/t") {
		t.Error("two clones at the same path share an id")
	}
}

func TestVerdictLine(t *testing.T) {
	for text, want := range map[string]bool{
		"x\nVERIFY: pass": false, "`PERSONA: fail`": true, "**BLOCKED:** no key": true, "BLOCKED: x": true,
		"I was BLOCKED: by this": false, "done": false, "Unblocked: yes": false,
	} {
		if verdictLine.MatchString(text) != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
}

// An interrupted git must not read as "the branch is gone" and erase its count and locks.
func TestPruneChecksInterrupted(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	if res := gitRun(ctx, dir, false, nil, nil, "init", "-q"); !res.ok() {
		t.Fatal(res.detail())
	}
	r, err := openRepo(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := (checkState{Branch: "agent/x", Failures: 4}).save(r.common); err != nil {
		t.Fatal(err)
	}
	cancel()
	r.ctx = ctx
	pruneChecks(r)
	if readCheck(r.common, "agent/x").Failures != 4 {
		t.Error("an interrupted sweep erased the count")
	}
	r.ctx = context.Background()
	pruneChecks(r)
	if readCheck(r.common, "agent/x").Failures != 0 {
		t.Error("a missing branch kept its count")
	}
}
