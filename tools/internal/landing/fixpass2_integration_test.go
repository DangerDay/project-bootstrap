package landing

// Fix pass 2, written from the regrade findings (scratchpad regrade-findings.txt), not the
// code: a fresh or reused writer branch is never "landed" (finding 1), human edits to
// scaffold files after the first scaffold-commit (finding 2), git's commit hook semantics
// (finding 3), the board launcher's exec bit (finding 4), a harness that fails on main too
// (finding 5), and the Codex audit's --quiet (nit 8).

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

var fixpass2Cases = []struct {
	id string
	fn func(t *testing.T)
}{
	{"G1", testG1}, {"G1b", testG1b}, {"G1c", testG1c}, {"G1d", testG1d},
	{"G2", testG2}, {"G2b", testG2b}, {"G2c", testG2c}, {"G2d", testG2d},
	{"G3", testG3}, {"G4", testG4}, {"G4b", testG4b},
	{"G5", testG5}, {"G5b", testG5b}, {"G6", testG6},
}

// inflightFor is the INFLIGHT line naming branch, and the NEXT action under it.
func inflightFor(r result, branch string) (string, string) {
	for _, l := range r.lines {
		if strings.HasPrefix(l, "INFLIGHT ") && strings.Contains(l, " "+branch+":") {
			return l, nextAfter(r, l)
		}
	}
	return "", ""
}

func (f *fx) inFlightSection() string {
	f.t.Helper()
	return section(readFile(f.t, filepath.Join(f.proj, "docs", "BACKLOG.md")), "In flight")
}

// wantStillInFlight asserts the sweep kept the item, reported it unsettled, and asked.
func (f *fx) wantStillInFlight(r result, branch string) { f.wantKept(r, branch, true) }

// wantKept is wantStillInFlight; noMerged also forbids "merged", for a branch with no work.
func (f *fx) wantKept(r result, branch string, noMerged bool) {
	f.t.Helper()
	line, next := inflightFor(r, branch)
	if line == "" {
		f.t.Fatalf("no INFLIGHT line for %s:\n%s", branch, r.out)
	}
	if (noMerged && strings.Contains(line, ": merged")) || strings.Contains(line, ": landed") {
		f.t.Errorf("a branch with no landed work is reported settled: %s", line)
	}
	if next != "DECIDE" {
		f.t.Errorf("%s: NEXT %s, want DECIDE", line, next)
	}
	if !strings.Contains(f.inFlightSection(), branch) {
		f.t.Errorf("the sweep dropped %s from In flight:\n%s", branch, f.inFlightSection())
	}
}

// G1 (finding 1): a fresh `worktrees new` branch, no commits yet, listed In flight: the
// sweep keeps it and never says merged or landed.
func testG1(t *testing.T) {
	f := newFx(t)
	w, r := f.newWT("brand-new", 0)
	f.want(r, "WORKTREE")
	f.setBacklog("# Backlog\n\n## In flight\n- brand new task. Branch: " + w.branch + "\n")
	s := f.sweep()
	f.wantStillInFlight(s, w.branch)
	if !exists(w.path) {
		t.Errorf("the sweep removed a running writer's worktree")
	}
	f.wantSweep(s, "ATTENTION")
}

// G1b (finding 1, reused name): agent/t1 landed earlier (its Agent-Land trailer is on main);
// a new task reuses the name with a fresh worktree. The sweep must not take the old landing
// for the new task.
func testG1b(t *testing.T) {
	f := newFx(t)
	old := f.newTask("t1")
	f.wantLanded(f.land(old.branch, "--task", task), old.branch, "pushed", "removed")
	w, r := f.newWT("t1", 0)
	f.want(r, "WORKTREE")
	if w.branch != old.branch {
		t.Fatalf("fixture: the reused name made %s", w.branch)
	}
	f.setBacklog("# Backlog\n\n## In flight\n- t1 again. Branch: " + w.branch + "\n")
	s := f.sweep()
	f.wantStillInFlight(s, w.branch)
}

// G1c (finding 1, reused name, branch gone): agent/t1 landed; a new task reuses the name
// through worktrees new, and that new branch is then discarded (worktree and branch gone)
// before it landed anything. The old landing of the same name is not this item's: it is
// neither dropped nor reported landed.
func testG1c(t *testing.T) {
	f := newFx(t)
	old := f.newTask("t1")
	f.wantLanded(f.land(old.branch, "--task", task), old.branch, "pushed", "removed")
	re, r := f.newWT("t1", 0)
	f.want(r, "WORKTREE")
	git(t, f.proj, "worktree", "remove", "--force", re.path)
	git(t, f.proj, "branch", "-D", re.branch)
	f.setBacklog("# Backlog\n\n## In flight\n- t1 again, a new task. Branch: " + old.branch + "\n")
	s := f.sweep()
	line, next := inflightFor(s, old.branch)
	if strings.Contains(line, ": landed") || !strings.Contains(f.inFlightSection(), old.branch) {
		t.Errorf("the old landing was taken for a newer In flight item: %q\n%s", line, f.inFlightSection())
	}
	if line != "" && next != "DECIDE" {
		t.Errorf("%s: NEXT %s, want DECIDE", line, next)
	}
}

// bootstrapped is a fresh project after init and its first scaffold-commit, pushed.
func bootstrapped(t *testing.T) *fx {
	f := freshFx(t)
	f.withBundle()
	f.run(initArgs...)
	writeFile(t, filepath.Join(f.proj, "CLAUDE.md"), "# fresh\n\n## Operating model\n\n- Committing: authorized\n- Pushing: authorized\n")
	writeFile(t, filepath.Join(f.proj, "docs", "BACKLOG.md"), "# Backlog\n\n## In flight\n")
	// The model drafted CLAUDE.md and the backlog, so the orchestrator declares them.
	f.want(f.run("scaffold-commit", "--include", "CLAUDE.md", "--include", "docs/BACKLOG.md"), "COMMITTED")
	git(t, f.proj, "push", "-q", "origin", "main")
	return f
}

// G2 (finding 2): after the first scaffold-commit, a human appends to CLAUDE.md and
// .gitignore. scaffold-commit does not commit them, ASKs PREEXISTING_CHANGE for each, and
// commits one only with --include. The sweep's NEXT for them is ASK_USER.
func testG2(t *testing.T) {
	f := bootstrapped(t)
	f.appendFile("CLAUDE.md", "- a half-written rule\n")
	f.appendFile(".gitignore", "my-local-dir/\n")
	h := f.humanState()
	before := f.sha(f.proj, "main")
	r := f.run("scaffold-commit")
	for _, p := range []string{"CLAUDE.md", ".gitignore"} {
		if _, ok := r.lineWith("ASK PREEXISTING_CHANGE " + p); !ok {
			t.Errorf("no ASK PREEXISTING_CHANGE %s:\n%s", p, r.out)
		}
	}
	f.wantUnchanged("local", f.proj, before)
	f.wantHumanSame(h)
	s := f.sweep()
	l, ok := s.lineWith("NOTE SCAFFOLD_CHANGED")
	if !ok || !strings.Contains(l, "CLAUDE.md") || !strings.Contains(l, ".gitignore") {
		t.Errorf("sweep: want NOTE SCAFFOLD_CHANGED naming CLAUDE.md and .gitignore:\n%s", s.out)
	}
	if a := nextAfter(s, "NOTE SCAFFOLD_CHANGED"); a != "ASK_USER" {
		t.Errorf("sweep: NEXT %s for a human's scaffold edits, want ASK_USER", a)
	}
	if u, ok := s.lineWith("NOTE SCAFFOLD_UNCOMMITTED"); ok && (strings.Contains(u, "CLAUDE.md") || strings.Contains(u, ".gitignore")) {
		t.Errorf("a human's edits are offered to scaffold-commit: %s", u)
	}
	r = f.run("scaffold-commit", "--include", "CLAUDE.md")
	f.want(r, "COMMITTED")
	cs := f.commitsSince(before)
	if len(cs) != 1 || !eqStrings(f.pathsOf(cs[0]), []string{"CLAUDE.md"}) {
		t.Errorf("--include CLAUDE.md committed %v", f.pathsOf(cs[0]))
	}
	if st := git(t, f.proj, "status", "--porcelain", "--", ".gitignore"); st == "" {
		t.Errorf(".gitignore was committed without --include")
	}
}

// G2b (finding 2): a file the tools rewrote after the first commit is still auto-committed:
// hooks install's settings file.
func testG2b(t *testing.T) {
	f := bootstrapped(t)
	if r := f.hooksInstall(); !strings.HasPrefix(r.last(), "INSTALLED") {
		t.Fatalf("%q", r.last())
	}
	before := f.sha(f.proj, "main")
	r := f.run("scaffold-commit")
	f.want(r, "COMMITTED")
	if _, ok := r.lineWith("ASK PREEXISTING_CHANGE"); ok {
		t.Errorf("a tool-written file was asked about:\n%s", r.out)
	}
	cs := f.commitsSince(before)
	if len(cs) != 1 || !containsStr(f.pathsOf(cs[0]), ".claude/settings.json") {
		t.Errorf("the settings file hooks install wrote was not committed")
	}
}

func writeHook(t *testing.T, f *fx, name, body string) {
	p := filepath.Join(f.proj, ".git", "hooks", name)
	writeFile(t, p, "#!/bin/sh\n"+body)
	os.Chmod(p, 0o755)
}

// G3 (finding 3): a pre-commit hook that rewrites and re-stages a scaffold file: the commit
// holds the hook's change and the real index is clean for it afterwards. prepare-commit-msg
// runs. A human's staged file stays staged and out of the commit.
func testG3(t *testing.T) {
	f := freshFx(t)
	f.withBundle()
	f.run(initArgs...)
	writeFile(t, filepath.Join(f.proj, "CLAUDE.md"), "# fresh\n\n## Operating model\n\n- Committing: authorized\n- Pushing: authorized\n")
	writeHook(t, f, "pre-commit", "echo FORMATTED >> docs/runbooks/landing.md\ngit add docs/runbooks/landing.md\n")
	writeHook(t, f, "prepare-commit-msg", "echo 'PCM-RAN' >> \"$1\"\n")
	writeFile(t, filepath.Join(f.proj, "human.txt"), "staged by a human\n")
	git(t, f.proj, "add", "human.txt")
	r := f.run("scaffold-commit")
	f.want(r, "COMMITTED")
	if blob := git(t, f.proj, "show", "HEAD:docs/runbooks/landing.md"); !strings.Contains(blob, "FORMATTED") {
		t.Errorf("the pre-commit hook's re-staged change is not in the commit")
	}
	if st := git(t, f.proj, "status", "--porcelain", "--", "docs/runbooks/landing.md"); st != "" {
		t.Errorf("after the commit the hook's file is not clean: %q", st)
	}
	if msg := f.message(f.proj, "HEAD"); !strings.Contains(msg, "PCM-RAN") {
		t.Errorf("prepare-commit-msg did not run:\n%s", msg)
	}
	if st := git(t, f.proj, "status", "--porcelain", "--", "human.txt"); st != "A  human.txt" {
		t.Errorf("the human's staged file: %q, want still staged", st)
	}
	if containsStr(f.pathsOf("HEAD"), "human.txt") {
		t.Errorf("the human's staged file went into the scaffold commit")
	}
}

// boardOnDisk puts the board queue in the manifest on disk, where ScaffoldSet reads it.
func (f *fx) boardOnDisk() {
	f.t.Helper()
	m, _ := jsonIndent(f.manifest)
	writeFile(f.t, filepath.Join(f.proj, ".claude", "scaffold.json"), m)
}

// G4 (finding 4): with core.filemode=false, scaffold-commit records the board launcher
// .agent-kanban/agent-kanban as 100755.
func testG4(t *testing.T) {
	f := newFx(t)
	git(t, f.proj, "config", "core.filemode", "false")
	f.initBoard()
	f.boardOnDisk()
	f.want(f.run("scaffold-commit"), "COMMITTED")
	if m := f.modeOf(".agent-kanban/agent-kanban"); m != "100755" {
		t.Errorf("board launcher committed as %s, want 100755", m)
	}
}

// G4b (finding 4): a board launcher already committed 100644 is repaired by the
// next scaffold-commit.
func testG4b(t *testing.T) {
	f := newFx(t)
	git(t, f.proj, "config", "core.filemode", "false")
	f.initBoard()
	f.boardOnDisk()
	git(t, f.proj, "add", "-A")
	git(t, f.proj, "update-index", "--chmod=-x", ".agent-kanban/agent-kanban")
	git(t, f.proj, "commit", "-q", "-m", "board, committed from Windows")
	if m := f.modeOf(".agent-kanban/agent-kanban"); m != "100644" {
		t.Fatalf("fixture: board launcher is %s", m)
	}
	f.run("scaffold-commit")
	if m := f.modeOf(".agent-kanban/agent-kanban"); m != "100755" {
		t.Errorf("board launcher still %s after scaffold-commit, want 100755", m)
	}
}

// missingPrereq is a harness that needs an ignored, uninstalled dependency folder.
const missingPrereq = "#!/bin/sh\n[ -f node_modules/ok ] || { echo 'node_modules is missing; run npm ci'; exit 1; }\necho PASS\n"

// G5 (finding 5): the harness fails on main too (a missing prerequisite): STOP
// HARNESS_FAILED_ON_MAIN, and the NEXT is not REDISPATCH, since a fresh writer from the
// same main fails the same way.
func testG5(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.proj, "verify.sh"), missingPrereq)
	f.appendFile(".gitignore", "node_modules/\n")
	git(t, f.proj, "commit", "-q", "-am", "harness needs node_modules")
	git(t, f.proj, "push", "-q", "origin", "main")
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	before := f.sha(f.proj, "main")
	r := f.land(w.branch, "--task", task)
	f.want(r, "STOP HARNESS_FAILED_ON_MAIN")
	if r.hasNext("REDISPATCH") {
		t.Errorf("a harness that fails on main says REDISPATCH:\n%s", r.out)
	}
	if !r.hasNext("REPAIR") && !r.hasNext("ASK_USER") {
		t.Errorf("NEXT %q, want REPAIR or ASK_USER", r.next())
	}
	f.wantUnchanged("local", f.proj, before)
	f.wantWTOnBranchClean(w, tip)
}

// G5b (finding 5): a failure the branch alone causes is still HARNESS_FAILED with REDISPATCH.
func testG5b(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	writeFile(t, filepath.Join(w.path, "fail.txt"), "FAIL\n")
	f.commitAll(w, "break the harness")
	r := f.land(w.branch, "--task", task)
	f.want(r, "STOP HARNESS_FAILED")
	f.wantNext(r, "REDISPATCH")
}

// ---- the Codex audit ----

var codexAuditBin = sync.OnceValues(func() (string, error) {
	out := filepath.Join(testBase, "bin", "codex", "scaffold-audit")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", out, "github.com/DangerDay/agent-skills/tools/cmd/scaffold-audit")
	cmd.Dir = filepath.Join("..", "..")
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%v: %s", err, b)
	}
	return out, nil
})

// G6 (nit 8): the Codex audit accepts --quiet, as the Claude audit does.
func testG6(t *testing.T) {
	bin, err := codexAuditBin()
	if err != nil {
		t.Fatalf("building the audit: %v", err)
	}
	f := newFx(t)
	cmd := exec.Command(bin, "--root", f.proj, "--quiet")
	cmd.Env = append(os.Environ(), "SCAFFOLD_AUDIT_CLIENT=codex")
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	}
	if code == 2 || strings.Contains(string(out), "flag provided but not defined") {
		t.Errorf("Codex audit --quiet: exit %d\n%s", code, out)
	}
}

// G1d (finding 1): a recorded landing whose worktree is still there (cleanup asked about a
// kept .env) is not settled: the item stays In flight with DECIDE until the worktree goes.
func testG1d(t *testing.T) {
	f := newFx(t)
	w := f.newTask("t1")
	writeFile(t, filepath.Join(w.path, ".env"), "SECRET=1\n")
	f.wantLanded(f.land(w.branch, "--task", task), w.branch, "pushed", "ask")
	f.setBacklog("# Backlog\n\n## In flight\n- t1, its worktree kept. Branch: " + w.branch + "\n")
	s := f.sweep()
	f.wantKept(s, w.branch, false)
}

// G2c (the lead's ruling on finding 2): a CLAUDE.md drafted at a path that was absent at
// init is committed with no --include and no ASK; a later edit to it is a human's and ASKs.
func testG2c(t *testing.T) {
	f := freshFx(t)
	f.withBundle()
	f.run(initArgs...)
	writeFile(t, filepath.Join(f.proj, "CLAUDE.md"), "# fresh\n\n## Operating model\n\n- Committing: authorized\n- Pushing: authorized\n")
	before := f.sha(f.proj, "main")
	r := f.run("scaffold-commit")
	f.want(r, "COMMITTED")
	if _, ok := r.lineWith("ASK PREEXISTING_CHANGE CLAUDE.md"); ok {
		t.Errorf("a draft at a path absent at init was asked about:\n%s", r.out)
	}
	cs := f.commitsSince(before)
	if len(cs) != 1 || !containsStr(f.pathsOf(cs[0]), "CLAUDE.md") {
		t.Errorf("the drafted CLAUDE.md was not committed")
	}
	f.appendFile("CLAUDE.md", "- a human's later edit\n")
	r = f.run("scaffold-commit")
	if _, ok := r.lineWith("ASK PREEXISTING_CHANGE CLAUDE.md"); !ok {
		t.Errorf("a later edit to the committed draft was not asked about:\n%s", r.out)
	}
}

// G2d: a CLAUDE.md that existed (committed) before init and is edited after it is a human's:
// ASK PREEXISTING_CHANGE, not committed.
func testG2d(t *testing.T) {
	f := freshFx(t)
	f.withBundle()
	writeFile(t, filepath.Join(f.proj, "CLAUDE.md"), "# the project's own instructions\n")
	git(t, f.proj, "add", "CLAUDE.md")
	git(t, f.proj, "commit", "-q", "-m", "instructions")
	f.run(initArgs...)
	f.appendFile("CLAUDE.md", "- an edit after init\n")
	before := f.sha(f.proj, "main")
	r := f.run("scaffold-commit")
	if _, ok := r.lineWith("ASK PREEXISTING_CHANGE CLAUDE.md"); !ok {
		t.Errorf("no ASK for a pre-existing CLAUDE.md edited after init:\n%s", r.out)
	}
	for _, c := range f.commitsSince(before) {
		if containsStr(f.pathsOf(c), "CLAUDE.md") {
			t.Errorf("the pre-existing CLAUDE.md was committed")
		}
	}
}
