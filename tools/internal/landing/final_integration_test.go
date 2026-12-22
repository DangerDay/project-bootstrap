package landing

// The final fix pass, written from the final review (scratchpad final/final-review-opus.txt):
// Majors 1 to 4 and Minors 5, 6, 8, 9, plus init's runbook passing the audit and the
// `worktrees: new` path through the landing cases (FN*). Majors 1 and 7 run the real
// scaffold-audit binary, built from this tree, through the project's own launcher.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
)

var finalCases = []struct {
	id string
	fn func(t *testing.T)
}{
	{"F1", testF1}, {"F1b", testF1b}, {"F1c", testF1c}, {"F4b", testF4b}, {"F2", testF2}, {"F3", testF3}, {"F4", testF4}, {"F5", testF5},
	{"F6", testF6}, {"F6b", testF6b}, {"F7", testF7}, {"F8", testF8}, {"F9", testF9},
	{"FN1", testFN1}, {"FN2", testFN2}, {"FN3", testFN3}, {"FN4", testFN4}, {"FN5", testFN5},
	{"FN6", testFN6},
}

// ---- the real audit binary and bundle ----

func hostBinName() string {
	n := "scaffold-audit-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		n += ".exe"
	}
	return n
}

// repoRoot is the agent-skills checkout these tests live in.
func repoRoot() string { return filepath.Join("..", "..", "..") }

var auditBundle = sync.OnceValues(func() (string, error) {
	dir := filepath.Join(testBase, "bundle-real", "audit")
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return "", err
	}
	gobin := filepath.Join(runtime.GOROOT(), "bin", "go")
	cmd := exec.Command(gobin, "build", "-o", filepath.Join(bin, hostBinName()), "github.com/DangerDay/agent-skills/tools/cmd/scaffold-audit")
	cmd.Dir = filepath.Join("..", "..")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("building scaffold-audit: %v\n%s", err, out)
	}
	for _, l := range []string{"scaffold-audit", "scaffold-audit.cmd"} {
		b, err := os.ReadFile(filepath.Join(repoRoot(), "project-bootstrap", "audit", l))
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dir, l), b, 0o755); err != nil {
			return "", err
		}
	}
	// Stand-ins for the other platforms, as a bundle ships them, and the checksums.
	for _, other := range []string{"scaffold-audit-linux-amd64", "scaffold-audit-darwin-arm64", "scaffold-audit-windows-arm64.exe"} {
		if other == hostBinName() {
			continue
		}
		os.WriteFile(filepath.Join(bin, other), []byte("stand-in for "+other+"\n"), 0o755)
	}
	ents, _ := os.ReadDir(bin)
	var sums []string
	for _, e := range ents {
		b, _ := os.ReadFile(filepath.Join(bin, e.Name()))
		s := sha256.Sum256(b)
		sums = append(sums, hex.EncodeToString(s[:])+"  "+e.Name())
	}
	sort.Strings(sums)
	return dir, os.WriteFile(filepath.Join(bin, "SHA256SUMS"), []byte(strings.Join(sums, "\n")+"\n"), 0o644)
})

func realBundle(t *testing.T) string {
	t.Helper()
	dir, err := auditBundle()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func (f *fx) withRealBundle() string {
	dir := realBundle(f.t)
	prev := f.adjust
	f.adjust = func(p *Project) {
		if prev != nil {
			prev(p)
		}
		p.BundleDir = dir
	}
	return dir
}

// launch runs the project's own launcher through git's sh, from proj: what a hook, the
// runbook, or a teammate runs.
func (f *fx) launch(args ...string) result {
	f.t.Helper()
	return f.launchEnv(nil, args...)
}

// launchEnv is launch with extra environment entries (CLAUDE_CONFIG_DIR, say), per command.
func (f *fx) launchEnv(env []string, args ...string) result {
	f.t.Helper()
	sh, err := gitSh()
	if err != nil {
		f.t.Fatal(err)
	}
	cmd := exec.Command(sh, append([]string{filepath.ToSlash(filepath.Join(f.proj, ".claude", "scaffold-audit", "scaffold-audit"))}, args...)...)
	cmd.Dir = f.proj
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		f.t.Fatal(err)
	}
	f.t.Logf("$ launcher %s -> exit %d\n%s", strings.Join(args, " "), code, out)
	return newResult(string(out), code)
}

// ---- Major 1: a committed old bin/ ----

// F1: a project that committed the 3604f56 audit (launcher and binary, which know no `sweep`
// or `land`) migrates, and afterwards the hook's `sweep --hook` and the runbook's `land` run
// through the project's own launcher.
func testF1(t *testing.T) {
	bundle := realBundle(t)
	old, err := exec.Command("git", "-C", repoRoot(), "show", "3604f56:project-bootstrap/audit/bin/"+hostBinName()).Output()
	if err != nil {
		t.Skipf("no 3604f56 binary for %s in history: %v", hostBinName(), err)
	}
	oldLauncher, _ := exec.Command("git", "-C", repoRoot(), "show", "3604f56:project-bootstrap/audit/scaffold-audit").Output()
	f := legacyFx(t, func(o *legacyOpts) {
		o.files = map[string]string{
			".claude/scaffold-audit/scaffold-audit":       string(oldLauncher),
			".claude/scaffold-audit/bin/" + hostBinName(): string(old),
		}
	})
	f.withTemplates()
	prev := f.adjust
	f.adjust = func(p *Project) { prev(p); p.BundleDir = bundle }
	if r := f.launch("sweep", "--hook", "--quiet", "--exit-zero"); sweepVerdict(r) != "" {
		t.Fatalf("fixture: the old committed binary already knows sweep:\n%s", r.out)
	}
	m := f.migrate()
	if m.exit != 0 {
		t.Fatalf("migrate: %q", m.last())
	}
	r := f.launch("sweep", "--hook", "--quiet", "--exit-zero")
	if r.exit != 0 || sweepVerdict(r) == "" {
		t.Fatalf("after migrate the project's launcher cannot run sweep --hook: exit %d\n%s", r.exit, r.out)
	}
	f.want(f.run("scaffold-commit"), "COMMITTED")
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	lr := f.launch("land", w.branch, "--task", task)
	f.wantLanded(lr, w.branch, "pushed", "")
	f.wantMergedOnce(tip)
	// The refreshed binary is the bundle's, and it is what a fresh clone gets.
	want, _ := os.ReadFile(filepath.Join(bundle, "bin", hostBinName()))
	if got, _ := os.ReadFile(filepath.Join(f.proj, ".claude", "scaffold-audit", "bin", hostBinName())); string(got) != string(want) {
		t.Errorf("the committed binary was not refreshed from the bundle")
	}
	if blob, err := gitOut(f.remote, "show", "main:.claude/scaffold-audit/bin/"+hostBinName()); err != nil || blob != string(want) {
		t.Errorf("the remote does not carry the refreshed binary: %v", err)
	}
}

// ---- Major 2: file modes ----

// modeOf is a path's mode in HEAD's tree.
func (f *fx) modeOf(rel string) string {
	f.t.Helper()
	out := git(f.t, f.proj, "ls-tree", "HEAD", "--", rel)
	if out == "" {
		return "(absent)"
	}
	return strings.Fields(out)[0]
}

// F2: with core.filemode=false (Windows), scaffold-commit still records the POSIX launcher
// and every non-.exe binary as 100755, after init copies the bundle.
func testF2(t *testing.T) {
	f := freshFx(t)
	bundle := f.withRealBundle()
	git(t, f.proj, "config", "core.filemode", "false")
	f.run(initArgs...)
	writeFile(t, filepath.Join(f.proj, "CLAUDE.md"), "# fresh\n\n## Operating model\n\n- Committing: authorized\n- Pushing: authorized\n")
	f.want(f.run("scaffold-commit"), "COMMITTED")
	if m := f.modeOf(".claude/scaffold-audit/scaffold-audit"); m != "100755" {
		t.Errorf("launcher committed as %s, want 100755", m)
	}
	ents, _ := os.ReadDir(filepath.Join(bundle, "bin"))
	for _, e := range ents {
		n := e.Name()
		if !strings.HasPrefix(n, "scaffold-audit-") || strings.HasSuffix(n, ".exe") {
			continue
		}
		if m := f.modeOf(".claude/scaffold-audit/bin/" + n); m != "100755" {
			t.Errorf("bin/%s committed as %s, want 100755", n, m)
		}
	}
}

// ---- Major 3: the hook gets committed ----

// F3: hooks install --sweep, then scaffold-commit commits the settings file, and a fresh
// clone has the hook.
func testF3(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	r := f.hooksInstall()
	if !strings.HasPrefix(r.last(), "INSTALLED") {
		t.Fatalf("%q", r.last())
	}
	f.wantOutputMentions(r, "scaffold-commit")
	c := f.run("scaffold-commit")
	f.want(c, "COMMITTED")
	if !strings.Contains(git(t, f.proj, "show", "--name-only", "--format=", "HEAD"), ".claude/settings.json") {
		t.Errorf("scaffold-commit did not take .claude/settings.json:\n%s", c.out)
	}
	git(t, f.proj, "push", "-q", "origin", "main")
	fresh := filepath.Join(f.dir, "fresh")
	git(t, f.dir, "clone", "-q", f.remote, fresh)
	if raw, err := os.ReadFile(filepath.Join(fresh, ".claude", "settings.json")); err != nil || sweepEntries(t, string(raw)) != 1 {
		t.Errorf("a fresh clone has no sweep hook: %v", err)
	}
}

// ---- Major 4: human dirt in scaffold paths ----

// F4: scaffold paths a human had dirty before init or migrate are never committed by
// scaffold-commit; each is an ASK, and its bytes and status stay.
func testF4(t *testing.T) {
	t.Run("init", func(t *testing.T) {
		t.Parallel()
		f := freshFx(t)
		f.withBundle()
		writeFile(t, filepath.Join(f.proj, ".gitignore"), "node_modules/\nhalf-written-rule/\n")
		writeFile(t, filepath.Join(f.proj, "verify.sh"), verifyScript+"# a human's harness edit in progress\n")
		writeFile(t, filepath.Join(f.proj, "CLAUDE.md"), "# human's draft instructions\n")
		git(t, f.proj, "add", "CLAUDE.md")
		f.run(initArgs...)
		m := f.readJSON(".claude/scaffold.json")
		m["harness_entrypoint"] = "verify.sh"
		writeFile(t, filepath.Join(f.proj, ".claude", "scaffold.json"), mustJSON(m)+"\n")
		gi, vs, cl := readFile(t, filepath.Join(f.proj, ".gitignore")), readFile(t, filepath.Join(f.proj, "verify.sh")), readFile(t, filepath.Join(f.proj, "CLAUDE.md"))
		before := f.sha(f.proj, "main")
		r := f.run("scaffold-commit")
		f.wantHumanDirtKept(r, before, map[string]string{".gitignore": gi, "verify.sh": vs, "CLAUDE.md": cl})
	})
	t.Run("migrate", func(t *testing.T) {
		t.Parallel()
		f := legacyFx(t, nil)
		f.withTemplates()
		f.appendFile(".gitignore", "half-written-rule/\n")
		f.appendFile("CLAUDE.md", "\n- a human's own note, unfinished\n")
		f.migrate()
		gi, cl := readFile(t, filepath.Join(f.proj, ".gitignore")), readFile(t, filepath.Join(f.proj, "CLAUDE.md"))
		before := f.sha(f.proj, "main")
		r := f.run("scaffold-commit")
		f.wantHumanDirtKept(r, before, map[string]string{".gitignore": gi, "CLAUDE.md": cl})
	})
}

func (f *fx) wantHumanDirtKept(r result, before string, kept map[string]string) {
	f.t.Helper()
	for rel, body := range kept {
		for _, c := range f.commitsSince(before) {
			if containsStr(f.pathsOf(c), rel) {
				f.t.Errorf("scaffold-commit committed %s, which a human had dirty before:\n%s", rel, r.out)
			}
		}
		if got := readFile(f.t, filepath.Join(f.proj, filepath.FromSlash(rel))); got != body {
			f.t.Errorf("%s changed", rel)
		}
		found := false
		for _, l := range r.lines {
			if strings.HasPrefix(l, "ASK ") && strings.Contains(l, rel) {
				found = true
			}
		}
		if !found {
			f.t.Errorf("no ASK names %s:\n%s", rel, r.out)
		}
	}
}

// ---- Minor 5: ignored files in the main checkout ----

// F5: land never overwrites an ignored file in the main checkout with the branch's tracked
// version; it stops MAIN_DIRTY_OVERLAP and the file keeps its bytes.
func testF5(t *testing.T) {
	for _, squash := range []bool{false, true} {
		t.Run(fmt.Sprintf("squash=%v", squash), func(t *testing.T) {
			t.Parallel()
			f := newFx(t)
			f.landing()["squash"] = squash
			f.appendFile(".gitignore", "local.cfg\n")
			git(t, f.proj, "commit", "-q", "-am", "ignore local.cfg")
			git(t, f.proj, "push", "-q", "origin", "main")
			writeFile(t, filepath.Join(f.proj, "local.cfg"), "secret-local\n")
			w := f.claudeWT("t1")
			writeFile(t, filepath.Join(w.path, "local.cfg"), "tracked default\n")
			git(t, w.path, "add", "-f", "local.cfg")
			tip := f.commitAll(w, "track local.cfg")
			before := f.sha(f.proj, "main")
			r := f.land(w.branch, "--task", task)
			f.want(r, "STOP MAIN_DIRTY_OVERLAP")
			f.wantNext(r, "ASK_USER")
			f.wantOutputMentions(r, "local.cfg")
			if got := readFile(t, filepath.Join(f.proj, "local.cfg")); got != "secret-local\n" {
				t.Errorf("the ignored local.cfg was overwritten: %q", got)
			}
			f.wantUnchanged("local", f.proj, before)
			f.wantWTOnBranchClean(w, tip)
		})
	}
}

// ---- Minor 6: In flight reconciliation ----

// F6: after a landing, the backlog's In flight entry for the branch is reconciled by land
// itself. An entry naming the same branch that comes back afterwards is a reused name (fix
// pass 3, rule 3): land forgot the branch's fork record, so the sweep keeps it with DECIDE
// "branch gone", never "landed" and never dropped.
func testF6(t *testing.T) {
	for _, squash := range []bool{false, true} {
		t.Run(fmt.Sprintf("squash=%v", squash), func(t *testing.T) {
			t.Parallel()
			f := newFx(t)
			f.landing()["squash"] = squash
			w := f.claudeWT("t1")
			f.setBacklog("# Backlog\n\n## In flight\n- t1 task. Branch: " + w.branch + "\n- t2 other. Branch: agent/other\n")
			r := f.land(w.branch, "--task", task)
			f.wantLanded(r, w.branch, "pushed", "removed")
			// land drops the branch's In flight item and pushes that with the landing.
			for where, doc := range map[string]string{"local": readFile(t, filepath.Join(f.proj, "docs", "BACKLOG.md")), "remote": f.remoteFile("docs/BACKLOG.md")} {
				in := section(doc, "In flight")
				if strings.Contains(in, w.branch) || !strings.Contains(in, "agent/other") {
					t.Errorf("%s In flight after land, want only the other item:\n%s", where, in)
				}
			}
			p := filepath.Join(f.proj, "docs", "BACKLOG.md")
			writeFile(t, p, strings.Replace(readFile(t, p), "## In flight\n", "## In flight\n- t1 again. Branch: "+w.branch+"\n", 1))
			git(t, f.proj, "commit", "-q", "-m", "backlog by hand", "--", "docs/BACKLOG.md")
			s := f.sweep()
			line, _ := inflightFor(s, w.branch)
			if !strings.Contains(line, ": branch gone") {
				t.Errorf("sweep: %q, want `branch gone` for a reused name\n%s", line, s.out)
			}
			f.wantKept(s, w.branch, true)
			if _, ok := s.lineWith("NOTE INFLIGHT_DROPPED"); ok {
				t.Errorf("the sweep dropped an item:\n%s", s.out)
			}
		})
	}
}

// F6b (rule 3, the sweep's drop): land keeps the branch (a kept .env blocks cleanup), so its
// fork record stays; the user then removes the worktree and branch by hand, and the item
// comes back from another clone's backlog. That is this branch's own landing: the sweep
// reports it landed, drops it, names it on NOTE INFLIGHT_DROPPED, and ends ATTENTION.
func testF6b(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	writeFile(t, filepath.Join(w.path, ".env"), "SECRET=1\n")
	f.wantLanded(f.land(w.branch, "--task", task), w.branch, "pushed", "ask")
	git(t, f.proj, "worktree", "remove", "--force", w.path)
	git(t, f.proj, "branch", "-D", w.branch)
	f.setBacklog("# Backlog\n\n## In flight\n- t1, landed. Branch: " + w.branch + "\n")
	s := f.sweep()
	line, _ := inflightFor(s, w.branch)
	if !strings.Contains(line, ": landed ") {
		t.Errorf("sweep: %q, want `landed <sha7>`\n%s", line, s.out)
	}
	if strings.Contains(f.inFlightSection(), w.branch) {
		t.Errorf("the sweep kept the landed item:\n%s", f.inFlightSection())
	}
	if l, ok := s.lineWith("NOTE INFLIGHT_DROPPED"); !ok || !strings.Contains(l, w.branch) {
		t.Errorf("no NOTE INFLIGHT_DROPPED names %s:\n%s", w.branch, s.out)
	}
	f.wantSweep(s, "ATTENTION")
}

// ---- Nit 9: sweep --no-fetch ----

// F7: sweep --no-fetch does not push either.
func testF7(t *testing.T) {
	f := newFx(t)
	f.appendFile("docs/BACKLOG.md", "- own\n")
	git(t, f.proj, "commit", "-q", "-m", "Update backlog", "--trailer", "Agent-Land: queue", "--", "docs/BACKLOG.md")
	remote := f.refsOf(f.remote)
	f.sweep("--no-fetch")
	if f.refsOf(f.remote) != remote {
		t.Errorf("sweep --no-fetch pushed")
	}
}

// ---- Minor 8: the remote's reason ----

// F8: HELD PUSH_REJECTED carries the server's reason.
func testF8(t *testing.T) {
	f := newFx(t)
	hook := filepath.Join(f.remote, "hooks", "pre-receive")
	writeFile(t, hook, "#!/bin/sh\necho 'denied by policy' >&2\nexit 1\n")
	os.Chmod(hook, 0o755)
	w := f.claudeWT("t1")
	r := f.land(w.branch, "--task", task)
	f.want(r, "HELD PUSH_REJECTED")
	f.wantOutputMentions(r, "denied by policy")
}

// ---- Minor 7: init's runbook passes the audit ----

// F9: after init, the real audit (the project's launcher) reports nothing against the
// landing runbook: no RUNBOOK_NO_HARNESS, no LANDING_RUNBOOK_* code.
func testF9(t *testing.T) {
	f := freshFx(t)
	f.withRealBundle()
	f.run(initArgs...)
	r := f.launch()
	for _, l := range r.lines {
		if strings.Contains(l, "RUNBOOK_NO_HARNESS") || strings.Contains(l, "LANDING_RUNBOOK_") || strings.Contains(l, "LANDING_CONFIG_") {
			t.Errorf("the audit flags init's output: %s", l)
		}
	}
	if !strings.Contains(r.out, "SCAFFOLD:") {
		t.Fatalf("the project's launcher did not run the audit:\n%s", r.out)
	}
}

// ---- `worktrees: new` through the landing paths (FN*) ----

// newTask is a writer's worktree from `worktrees new`, with the task committed.
func (f *fx) newTask(name string) wt {
	f.t.Helper()
	w, r := f.newWT(name, 0)
	f.want(r, "WORKTREE")
	f.taskCommit(w, name)
	return w
}

// FN1 (A2 with new): local main behind origin; the worktree bases on origin; LANDED pushed,
// the teammate's commit on the remote's first parent.
func testFN1(t *testing.T) {
	f := newFx(t)
	f.mateCommitPush("b.txt", "mate-b\n")
	git(t, f.proj, "fetch", "-q", "origin")
	w := f.newTask("t1")
	tip := f.sha(f.proj, w.branch)
	h := f.humanState()
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "removed")
	f.wantFP("remote", f.remoteFP(), "Merge agent/t1: "+task, "teammate: b.txt", "init")
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	f.wantHumanSame(h)
	f.wantRemoved(w)
}

// FN2 (M1 with new): the other clone pushed Update backlog, ours dirty in another hunk.
func testFN2(t *testing.T) {
	f := newFx(t)
	w := f.newTask("t1")
	tip := f.sha(f.proj, w.branch)
	f.mateEditPush("Update backlog", func(dir string) {
		p := filepath.Join(dir, "docs", "BACKLOG.md")
		writeFile(t, p, strings.Replace(readFile(t, p), "# Backlog\n", "# Backlog (shared)\n", 1))
	})
	f.appendFile("docs/BACKLOG.md", "- our orchestrator item\n")
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "removed")
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	b := f.remoteFile("docs/BACKLOG.md")
	if !strings.Contains(b, "(shared)") || !strings.Contains(b, "our orchestrator item") {
		t.Errorf("remote BACKLOG.md:\n%s", b)
	}
}

// FN3 (J4 with new): a rejected push, no conflict; merged once, origin first parent.
func testFN3(t *testing.T) {
	f := newFx(t)
	w := f.newTask("t1")
	tip := f.sha(f.proj, w.branch)
	var mate string
	f.hooks.beforePush = func(int) error {
		if mate == "" {
			mate = f.mateCommitPush("b.txt", "mate-b\n")
		}
		return nil
	}
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
	f.wantMergedOnce(tip)
	if f.sha(f.remote, "main^1") != mate {
		t.Errorf("the rebuild's first parent is not origin's")
	}
}

// FN4 (J11 with new): human staged, staged-then-edited, unstaged, and untracked work.
func testFN4(t *testing.T) {
	f := newFx(t)
	f.humanMess()
	h := f.humanState()
	w := f.newTask("t2")
	writeFile(t, filepath.Join(w.path, "a.txt"), "v1\n") // leave the human's a.txt edit alone
	git(t, w.path, "commit", "-q", "-am", "keep a.txt")
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
	f.wantHumanSame(h)
}

// FN5 (M6 with new): squash with an own queue commit unpushed; no merges on the remote.
func testFN5(t *testing.T) {
	f := newFx(t)
	f.landing()["squash"] = true
	f.appendFile("docs/BACKLOG.md", "- sweep edit\n")
	git(t, f.proj, "commit", "-q", "-m", "Update backlog", "--trailer", "Agent-Land: queue", "--", "docs/BACKLOG.md")
	w := f.newTask("t1")
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "removed")
	if merges := git(t, f.remote, "rev-list", "--merges", "main"); merges != "" {
		t.Errorf("merges on the remote after a squash")
	}
	f.wantFP("remote", f.remoteFP(), task, "Update backlog", "init")
}

// FN6 (J7 with new): a crash before the fast-forward; the rerun lands once.
func testFN6(t *testing.T) {
	f := newFx(t)
	w := f.newTask("t1")
	tip := f.sha(f.proj, w.branch)
	before := f.sha(f.proj, "main")
	f.hooks.beforeFF = func() error { return fmt.Errorf("simulated crash") }
	if r := f.land(w.branch, "--task", task); r.exit != 3 {
		t.Fatalf("crash: exit %d", r.exit)
	}
	f.wantUnchanged("local", f.proj, before)
	f.hooks = hooks{}
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
	f.wantMergedOnce(tip)
}

// namesLanding reports whether line names a commit on main that the tools made to land
// branch (its message carries an Agent-Land merge or squash trailer).
func (f *fx) namesLanding(line, branch string) bool {
	for _, tok := range strings.FieldsFunc(line, func(r rune) bool { return !strings.ContainsRune("0123456789abcdef", r) }) {
		if len(tok) < 7 {
			continue
		}
		sha, err := gitOut(f.proj, "rev-parse", "--verify", "-q", tok+"^{commit}")
		if err != nil {
			continue
		}
		sha = strings.TrimSpace(sha)
		msg := f.message(f.proj, sha)
		if f.isAncestor(f.proj, sha, "main") && strings.Contains(msg, "Agent-Land:") && strings.Contains(msg, branch) {
			return true
		}
	}
	return false
}

// oldAuditFx is the legacy project with the 3604f56 launcher and binary committed.
// With currentLauncher, the launcher is this tree's (a project whose bin/ lags its launcher).
func oldAuditFx(t *testing.T, currentLauncher bool) *fx {
	old, err := exec.Command("git", "-C", repoRoot(), "show", "3604f56:project-bootstrap/audit/bin/"+hostBinName()).Output()
	if err != nil {
		t.Skipf("no 3604f56 binary for %s in history: %v", hostBinName(), err)
	}
	oldLauncher, _ := exec.Command("git", "-C", repoRoot(), "show", "3604f56:project-bootstrap/audit/scaffold-audit").Output()
	if currentLauncher {
		oldLauncher, _ = os.ReadFile(filepath.Join(repoRoot(), "project-bootstrap", "audit", "scaffold-audit"))
	}
	f := legacyFx(t, func(o *legacyOpts) {
		o.files = map[string]string{
			".claude/scaffold-audit/scaffold-audit":       string(oldLauncher),
			".claude/scaffold-audit/bin/" + hostBinName(): string(old),
		}
	})
	f.withTemplates()
	return f
}

// F1b: a bundle whose binaries fail their checksums is never copied in.
func testF1b(t *testing.T) {
	src := realBundle(t)
	bad := filepath.Join(t.TempDir(), "audit")
	if err := copyFixtureTree(src, bad); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(bad, "bin", hostBinName()), "tampered\n")
	f := oldAuditFx(t, false)
	prev := f.adjust
	f.adjust = func(p *Project) { prev(p); p.BundleDir = bad }
	committed := readFile(t, filepath.Join(f.proj, ".claude", "scaffold-audit", "bin", hostBinName()))
	r := f.migrate()
	if _, ok := r.lineWith("ASK BUNDLE_CORRUPT"); !ok {
		t.Errorf("no ASK BUNDLE_CORRUPT:\n%s", r.out)
	}
	if readFile(t, filepath.Join(f.proj, ".claude", "scaffold-audit", "bin", hostBinName())) != committed {
		t.Errorf("a tampered binary was copied over the committed one")
	}
}

// F1c: the launcher's version handshake. With the current launcher, an old committed bin/, and no
// migrate, a
// command the old binary lacks falls through to the installed skill; with no installed
// skill it exits 2 naming migrate, rather than running the old binary.
func testF1c(t *testing.T) {
	bundle := realBundle(t)
	f := oldAuditFx(t, true)
	cfg := filepath.Join(f.dir, "claude-config")
	if err := copyFixtureTree(bundle, filepath.Join(cfg, "skills", "project-bootstrap", "audit")); err != nil {
		t.Fatal(err)
	}
	r := f.launchEnv([]string{"CLAUDE_CONFIG_DIR=" + cfg}, "sweep", "--hook", "--quiet", "--exit-zero")
	if r.exit != 0 || sweepVerdict(r) == "" {
		t.Errorf("the launcher did not fall through to the installed skill for sweep: exit %d\n%s", r.exit, r.out)
	}
	r = f.launchEnv([]string{"CLAUDE_CONFIG_DIR=" + filepath.Join(f.dir, "no-skill")}, "sweep", "--hook", "--quiet", "--exit-zero")
	if r.exit != 2 || !strings.Contains(r.out, "migrate") || !strings.Contains(r.out, "predates") || !strings.Contains(r.out, "REPAIR") {
		t.Errorf("no binary supports sweep: exit %d, want 2 naming migrate\n%s", r.exit, r.out)
	}
}

// F4b: --include takes a pre-existing change once the user says so.
func testF4b(t *testing.T) {
	f := legacyFx(t, nil)
	f.withTemplates()
	f.appendFile(".gitignore", "half-written-rule/\n")
	f.migrate()
	r := f.run("scaffold-commit")
	if _, ok := r.lineWith("ASK PREEXISTING_CHANGE .gitignore"); !ok {
		t.Fatalf("no ASK PREEXISTING_CHANGE .gitignore:\n%s", r.out)
	}
	f.wantNext(r, "ASK_USER")
	mid := f.sha(f.proj, "main")
	r = f.run("scaffold-commit", "--include", ".gitignore")
	f.want(r, "COMMITTED")
	took := false
	for _, c := range f.commitsSince(mid) {
		took = took || containsStr(f.pathsOf(c), ".gitignore")
	}
	if !took {
		t.Errorf("--include .gitignore did not commit it")
	}
}
