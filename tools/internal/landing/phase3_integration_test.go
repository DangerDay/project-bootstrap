package landing

// Phase 3, from design.md 2.5 (knowledge diff and reviewed), 2.6 (init, render, hooks
// install, probe, fresh-clone), and the Phase 3 row of section 7, plus the migrate items and
// the landing.shell rule the lead added. Result-line shapes the design leaves open follow the
// implementation's announced API, named where they are used.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

var phase3Cases = []struct {
	id string
	fn func(t *testing.T)
}{
	{"IN1", testIN1}, {"IN2", testIN2}, {"IN3", testIN3}, {"IN4", testIN4}, {"IN5", testIN5},
	{"IN6", testIN6}, {"IN7", testIN7}, {"IN8", testIN8}, {"IN9", testIN9},
	{"RD1", testRD1}, {"RD2", testRD2}, {"RD3", testRD3}, {"RD4", testRD4}, {"RD5", testRD5},
	{"RD6", testRD6},
	{"HK1", testHK1}, {"HK2", testHK2}, {"HK3", testHK3}, {"HK4", testHK4}, {"HK5", testHK5},
	{"PR1", testPR1}, {"PR2", testPR2}, {"PR3", testPR3}, {"PR4", testPR4}, {"PR5", testPR5},
	{"PR6", testPR6}, {"PR7", testPR7}, {"PR8", testPR8},
	{"FC1", testFC1}, {"FC2", testFC2}, {"FC3", testFC3}, {"FC4", testFC4}, {"FC5", testFC5},
	{"KD1", testKD1}, {"KD2", testKD2}, {"KD3", testKD3},
	{"KR1", testKR1}, {"KR2", testKR2}, {"KR3", testKR3},
	{"MG12", testMG12}, {"MG13", testMG13}, {"MG14", testMG14}, {"MG15", testMG15},
	{"MG16", testMG16}, {"MG17", testMG17}, {"MG18", testMG18}, {"MG19", testMG19},
	{"SC1", testSC1},
	{"RD7", testRD7}, {"RD8", testRD8}, {"MG20", testMG20}, {"MG21", testMG21}, {"MG22", testMG22}, {"MG23", testMG23}, {"IN10", testIN10},
}

const launcher = ".claude/scaffold-audit/scaffold-audit"

// withTemplates gives the Project every template and client path the Phase 3 commands read,
// from testdata/new (design 5.1 and 5.2).
func (f *fx) withTemplates() {
	t := f.t
	landingT, operatingT := testdata(t, "new/landing.md"), testdata(t, "new/operating-model.md")
	noCommitT, boardT, statusT := testdata(t, "new/nocommit.md"), testdata(t, "new/board-queue.md"), testdata(t, "new/status.md")
	prev := f.adjust
	f.adjust = func(p *Project) {
		if prev != nil {
			prev(p)
		}
		p.LandingTemplate, p.OperatingTemplate = landingT, operatingT
		p.NoCommitTemplate, p.BoardQueueTemplate, p.StatusTemplate = noCommitT, boardT, statusT
		if p.SettingsRel == "" {
			p.SettingsRel = ".claude/settings.json"
		}
		if p.HookCommand == "" {
			p.HookCommand = hookCommand
		}
		if p.AuditDir == "" {
			p.AuditDir = ".claude/scaffold-audit"
		}
	}
}

func fill(s string) string { return strings.ReplaceAll(s, "<audit>", launcher) }

// noKeywordLines asserts raw template output: no STEP, NOTE, ASK, NEXT, or result line.
func noKeywordLines(t *testing.T, out string) {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		for _, k := range []string{"STEP ", "NOTE ", "ASK ", "NEXT ", "STOP ", "RENDERED"} {
			if strings.HasPrefix(l, k) {
				t.Errorf("render printed a keyword line: %q", l)
			}
		}
	}
}

// ---- init ----

// freshFx is a project with git, an origin, a harness, and nothing of the scaffold yet.
func freshFx(t *testing.T) *fx {
	dir := t.TempDir()
	f := &fx{t: t, dir: dir, remote: filepath.Join(dir, "remote.git"), proj: filepath.Join(dir, "proj"),
		mate: filepath.Join(dir, "mate"), committing: true, pushing: true}
	git(t, dir, "init", "-q", "--bare", "-b", "main", f.remote)
	sd := filepath.Join(dir, "seed")
	git(t, dir, "clone", "-q", f.remote, sd)
	writeFile(t, filepath.Join(sd, "a.txt"), "v1\n")
	writeFile(t, filepath.Join(sd, "verify.sh"), verifyScript)
	writeFile(t, filepath.Join(sd, ".gitignore"), "node_modules/\n")
	git(t, sd, "add", "-A")
	git(t, sd, "commit", "-q", "-m", "init")
	git(t, sd, "push", "-q", "origin", "main")
	git(t, dir, "clone", "-q", f.remote, f.proj)
	git(t, dir, "clone", "-q", f.remote, f.mate)
	git(t, f.proj, "remote", "set-head", "origin", "main")
	t.Cleanup(f.checkSafety)
	f.withTemplates()
	return f
}

// bundle is a stand-in for the skill's audit/ folder: launchers, a binary, a README.
func (f *fx) bundle() (string, map[string]string) {
	files := map[string]string{
		"scaffold-audit":                       "#!/bin/sh\necho launcher\n",
		"scaffold-audit.cmd":                   "@echo launcher\r\n",
		"bin/scaffold-audit-linux-amd64":       "\x7fELF fake\n",
		"bin/scaffold-audit-windows-amd64.exe": "MZ fake\n",
		"README.md":                            "# audit\n",
	}
	dir := filepath.Join(f.dir, "bundle", "audit")
	for rel, body := range files {
		writeFile(f.t, filepath.Join(dir, filepath.FromSlash(rel)), body)
	}
	return dir, files
}

func (f *fx) withBundle() map[string]string {
	dir, files := f.bundle()
	prev := f.adjust
	f.adjust = func(p *Project) {
		prev(p)
		p.BundleDir = dir
	}
	return files
}

var initArgs = []string{"init", "--committing", "yes", "--pushing", "yes", "--branch", "main", "--queue", "backlog", "--harness", "sh verify.sh"}

func (f *fx) readJSON(rel string) map[string]any {
	f.t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(f.t, filepath.Join(f.proj, filepath.FromSlash(rel)))), &m); err != nil {
		f.t.Fatalf("%s is not a JSON object: %v", rel, err)
	}
	return m
}

// IN1: init on a fresh project writes the audit copy, manifest, runbook, and ignore lines;
// commits nothing.
func testIN1(t *testing.T) {
	f := freshFx(t)
	files := f.withBundle()
	before := f.sha(f.proj, "main")
	r := f.run(initArgs...)
	if !strings.HasPrefix(r.last(), "INITIALIZED ") || r.exit != 0 {
		t.Fatalf("init: exit %d, %q\n%s", r.exit, r.last(), r.out)
	}
	f.wantUnchanged("local", f.proj, before)
	for rel, body := range files {
		p := filepath.Join(f.proj, ".claude", "scaffold-audit", filepath.FromSlash(rel))
		if got, err := os.ReadFile(p); err != nil || string(got) != body {
			t.Errorf("audit copy %s: %v, %q", rel, err, got)
		}
	}
	m := f.readJSON(".claude/scaffold.json")
	l, _ := m["landing"].(map[string]any)
	if l == nil || l["branch"] != "main" || l["squash"] != false || l["worktrees"] != "new" || l["shell"] != "sh" {
		t.Errorf("manifest landing %v", l)
	}
	if m["harness_command"] != "sh verify.sh" || m["work_queue"] != "backlog" {
		t.Errorf("manifest %v", m)
	}
	if rb, _ := m["runbooks"].([]any); !containsAny(rb, "docs/runbooks/landing.md") {
		t.Errorf("runbooks %v lack the landing runbook", m["runbooks"])
	}
	if got := readFile(t, filepath.Join(f.proj, "docs", "runbooks", "landing.md")); strings.TrimSpace(got) != strings.TrimSpace(fill(testdata(t, "new/landing.md"))) {
		t.Errorf("runbook is not the filled template:\n%s", got)
	}
	gi := readFile(t, filepath.Join(f.proj, ".gitignore"))
	if !strings.HasPrefix(gi, "node_modules/\n") {
		t.Errorf(".gitignore was rewritten, not appended:\n%s", gi)
	}
	for _, line := range []string{".worktrees/", ".scratch/", ".claude/worktrees/"} {
		if countLines(gi, line) != 1 {
			t.Errorf(".gitignore has %q %d times", line, countLines(gi, line))
		}
	}
	if l, ok := r.lineWith("NOTE BOARD_AVAILABLE"); !ok || !strings.Contains(l, "no") {
		t.Errorf("want NOTE BOARD_AVAILABLE no: %q", l)
	}
	f.wantOutputMentions(r, "render operating-model")
}

func containsAny(list []any, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// IN2: init never overwrites: every existing file is an ASK EXISTS and keeps its bytes;
// .gitignore only gains the lines it lacks.
func testIN2(t *testing.T) {
	f := freshFx(t)
	f.withBundle()
	existing := map[string]string{
		".claude/scaffold.json":            "{\"harness_command\": \"make test\"}\n",
		"docs/runbooks/landing.md":         "# our own landing notes\n",
		".claude/scaffold-audit/README.md": "# a local edit\n",
	}
	for rel, body := range existing {
		writeFile(t, filepath.Join(f.proj, filepath.FromSlash(rel)), body)
	}
	writeFile(t, filepath.Join(f.proj, ".gitignore"), "node_modules/\n.worktrees/\n")
	r := f.run(initArgs...)
	for rel, body := range existing {
		if got := readFile(t, filepath.Join(f.proj, filepath.FromSlash(rel))); got != body {
			t.Errorf("init overwrote %s", rel)
		}
		if !strings.Contains(r.out, "ASK EXISTS "+rel) {
			t.Errorf("no ASK EXISTS %s\n%s", rel, r.out)
		}
	}
	f.wantNext(r, "DECIDE")
	gi := readFile(t, filepath.Join(f.proj, ".gitignore"))
	if !strings.HasPrefix(gi, "node_modules/\n.worktrees/\n") || countLines(gi, ".worktrees/") != 1 || countLines(gi, ".scratch/") != 1 {
		t.Errorf(".gitignore after init:\n%s", gi)
	}
}

// IN3: without commit authorization there is no landing runbook to write.
func testIN3(t *testing.T) {
	f := freshFx(t)
	f.committing = false
	args := append([]string{}, initArgs...)
	args[2] = "no"
	r := f.run(args...)
	if r.exit != 0 {
		t.Fatalf("init: %q", r.last())
	}
	if exists(filepath.Join(f.proj, "docs", "runbooks", "landing.md")) {
		t.Errorf("init wrote a landing runbook without commit authorization")
	}
	if rb, _ := f.readJSON(".claude/scaffold.json")["runbooks"].([]any); containsAny(rb, "docs/runbooks/landing.md") {
		t.Errorf("manifest lists a landing runbook without commit authorization")
	}
}

// IN4: with the board skill installed, BOARD_AVAILABLE yes.
func testIN4(t *testing.T) {
	f := freshFx(t)
	prev := f.adjust
	f.adjust = func(p *Project) { prev(p); p.BoardInstalled = func() bool { return true } }
	r := f.run(initArgs...)
	if l, ok := r.lineWith("NOTE BOARD_AVAILABLE"); !ok || !strings.Contains(l, "yes") {
		t.Errorf("want NOTE BOARD_AVAILABLE yes: %q\n%s", l, r.out)
	}
}

// IN5: --dry-run writes nothing.
func testIN5(t *testing.T) {
	f := freshFx(t)
	f.withBundle()
	tree := f.snapshotTree()
	r := f.run(append(append([]string{}, initArgs...), "--dry-run")...)
	if !strings.HasPrefix(r.last(), "DRY-RUN") || r.exit != 0 {
		t.Errorf("dry run: %q", r.last())
	}
	f.wantTreeSame(tree)
}

// IN6: a missing required flag is a usage error that writes nothing.
func testIN6(t *testing.T) {
	f := freshFx(t)
	tree := f.snapshotTree()
	r := f.run("init", "--committing", "yes", "--pushing", "yes")
	if r.exit != 2 {
		t.Errorf("init without --branch: exit %d, want 2", r.exit)
	}
	f.wantTreeSame(tree)
}

// IN7: a second init writes nothing and asks about every file.
func testIN7(t *testing.T) {
	f := freshFx(t)
	f.withBundle()
	f.run(initArgs...)
	tree := f.snapshotTree()
	r := f.run(initArgs...)
	f.wantTreeSame(tree)
	if _, ok := r.lineWith("ASK EXISTS"); !ok {
		t.Errorf("a rerun printed no ASK EXISTS:\n%s", r.out)
	}
	if _, ok := r.lineWith("STEP wrote"); ok {
		t.Errorf("a rerun wrote a file:\n%s", r.out)
	}
}

// IN8: with no bundle to copy, init says so.
func testIN8(t *testing.T) {
	f := freshFx(t)
	r := f.run(initArgs...)
	f.wantNote(r, "AUDIT_NOT_COPIED")
}

// IN9: an initialised project lands: init, scaffold-commit, worktrees new, land.
func testIN9(t *testing.T) {
	f := freshFx(t)
	f.withBundle()
	f.run(initArgs...)
	writeFile(t, filepath.Join(f.proj, "CLAUDE.md"), "# fresh\n\n## Operating model\n\n- Committing: authorized\n- Pushing: authorized\n")
	writeFile(t, filepath.Join(f.proj, "docs", "BACKLOG.md"), "# Backlog\n\n## In flight\n")
	f.want(f.run("scaffold-commit"), "COMMITTED")
	w, r := f.newWT("t1", 0)
	f.want(r, "WORKTREE")
	f.taskCommit(w, "t1")
	tip := f.sha(f.proj, w.branch)
	lr := f.land(w.branch, "--task", task)
	f.wantLanded(lr, w.branch, "pushed", "")
	f.wantMergedOnce(tip)
}

// ---- render ----

func (f *fx) render(args ...string) result {
	f.t.Helper()
	return f.run(append([]string{"render"}, args...)...)
}

// RD1: render landing prints the filled runbook template, nothing else.
func testRD1(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	r := f.render("landing")
	if r.exit != 0 {
		t.Fatalf("exit %d", r.exit)
	}
	if strings.TrimSpace(r.out) != strings.TrimSpace(fill(testdata(t, "new/landing.md"))) {
		t.Errorf("render landing:\n%s", r.out)
	}
	noKeywordLines(t, r.out)
}

// RD2: render operating-model fills the answers and the hook from the flags.
func testRD2(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	r := f.render("operating-model", "--committing", "yes", "--pushing", "no", "--hook", "installed")
	for _, want := range []string{"Committing: authorized. Pushing: not authorized.", "Session-start hook: installed and observed."} {
		if !strings.Contains(r.out, want) {
			t.Errorf("render lacks %q:\n%s", want, r.out)
		}
	}
	if strings.Contains(r.out, "<audit>") || strings.Contains(r.out, "<authorized") || strings.Contains(r.out, "<installed") {
		t.Errorf("unfilled placeholders:\n%s", r.out)
	}
	if !strings.Contains(r.out, launcher+" worktrees new") {
		t.Errorf("<audit> is not the launcher:\n%s", r.out)
	}
	noKeywordLines(t, r.out)
	// Without flags, the answers are the Operating model's (here: the Project's Authorization).
	f.pushing = false
	if r := f.render("operating-model"); !strings.Contains(r.out, "Committing: authorized. Pushing: not authorized.") {
		t.Errorf("render without flags does not take the current answers:\n%s", r.out)
	}
}

// RD3: --committing no replaces the Writers and landing-owner items with the no-commit item.
func testRD3(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	r := f.render("operating-model", "--committing", "no", "--pushing", "no", "--hook", "instruction-only")
	nc := strings.Replace(fill(testdata(t, "new/nocommit.md")), "<installed and observed / not installed: instruction-only>", "not installed: instruction-only", 1)
	if !strings.Contains(r.out, strings.TrimRight(nc, "\n")) {
		t.Errorf("no-commit item missing:\n%s\nwant\n%s", r.out, nc)
	}
	for _, gone := range []string{"- Writers each get a worktree", "- One landing owner agent"} {
		if strings.Contains(r.out, gone) {
			t.Errorf("--committing no kept %q", gone)
		}
	}
}

// RD4: --queue agent-kanban swaps in the board's Work queue item.
func testRD4(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	r := f.render("operating-model", "--queue", "agent-kanban")
	if !strings.Contains(r.out, strings.TrimRight(testdata(t, "new/board-queue.md"), "\n")) {
		t.Errorf("board Work queue item missing:\n%s", r.out)
	}
	if strings.Contains(r.out, "- Work queue: docs/BACKLOG.md") {
		t.Errorf("the backlog Work queue item is still there")
	}
}

// RD5: render status prints the filled status template.
func testRD5(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	r := f.render("status")
	if strings.TrimSpace(r.out) != strings.TrimSpace(fill(testdata(t, "new/status.md"))) || r.exit != 0 {
		t.Errorf("render status: exit %d\n%s", r.exit, r.out)
	}
}

// RD6: render writes nothing.
func testRD6(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	tree, refs := f.snapshotTree(), f.refsOf(f.proj)
	for _, what := range []string{"landing", "operating-model", "status"} {
		f.render(what)
	}
	f.wantTreeSame(tree)
	if f.refsOf(f.proj) != refs {
		t.Errorf("render changed refs")
	}
}

// ---- hooks install --sweep ----

func (f *fx) hooksInstall(args ...string) result {
	f.t.Helper()
	return f.run(append([]string{"hooks-install", "--sweep"}, args...)...)
}

func (f *fx) settingsPath() string { return filepath.Join(f.proj, ".claude", "settings.json") }

// sweepEntries counts the HookCommand entries in the settings file.
func sweepEntries(t *testing.T, raw string) int {
	var s map[string]any
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatalf("settings not JSON: %v\n%s", err, raw)
	}
	return strings.Count(mustJSON(s), mustJSON(hookCommand))
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// HK1: no settings file: one is created with the startup group.
func testHK1(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	r := f.hooksInstall()
	if !strings.HasPrefix(r.last(), "INSTALLED") || r.exit != 0 {
		t.Fatalf("hooks install: %q\n%s", r.last(), r.out)
	}
	f.wantNote(r, "HOOK_CHANGED")
	f.wantNext(r, "TELL_USER")
	raw := readFile(t, f.settingsPath())
	var s struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct{ Type, Command string }
		}
	}
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	g := s.Hooks["SessionStart"]
	if len(g) != 1 || g[0].Matcher != "startup" || len(g[0].Hooks) != 1 || g[0].Hooks[0].Command != hookCommand || g[0].Hooks[0].Type != "command" {
		t.Errorf("SessionStart %+v", g)
	}
}

const richSettings = `{
  "permissions": { "allow": ["Bash(git status)"], "deny": ["Read(.env)"] },
  "env": { "FOO": "1" },
  "model": "sonnet",
  "hooks": {
    "SessionStart": [
      { "matcher": "resume", "hooks": [ { "type": "command", "command": "echo resumed" } ] },
      { "matcher": "startup", "hooks": [ { "type": "command", "command": "echo hello", "timeout": 5 } ] }
    ],
    "PreToolUse": [ { "matcher": "Bash", "hooks": [ { "type": "command", "command": "echo pre" } ] } ],
    "Stop": [ { "hooks": [ { "type": "command", "command": "echo stop" } ] } ]
  },
  "statusLine": { "type": "command", "command": "echo status" }
}
`

// stripSweep removes the HookCommand entries from parsed settings, for comparing the rest.
func stripSweep(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = stripSweep(e)
		}
		return out
	case []any:
		var out []any
		for _, e := range x {
			if m, ok := e.(map[string]any); ok && m["command"] == hookCommand {
				continue
			}
			out = append(out, stripSweep(e))
		}
		return out
	}
	return v
}

// HK2: every other key is kept; the entry joins the existing startup group; a rerun is
// NOTHING with identical bytes.
func testHK2(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	writeFile(t, f.settingsPath(), richSettings)
	r := f.hooksInstall()
	if !strings.HasPrefix(r.last(), "INSTALLED") {
		t.Fatalf("%q\n%s", r.last(), r.out)
	}
	raw := readFile(t, f.settingsPath())
	var before, after any
	json.Unmarshal([]byte(richSettings), &before)
	if err := json.Unmarshal([]byte(raw), &after); err != nil {
		t.Fatalf("settings not JSON: %v", err)
	}
	if mustJSON(stripSweep(after)) != mustJSON(before) {
		t.Errorf("hooks install changed other settings:\n before %s\n after  %s", mustJSON(before), mustJSON(stripSweep(after)))
	}
	if n := sweepEntries(t, raw); n != 1 {
		t.Errorf("%d sweep entries, want 1", n)
	}
	ss := after.(map[string]any)["hooks"].(map[string]any)["SessionStart"].([]any)
	if len(ss) != 2 {
		t.Errorf("SessionStart has %d groups, want the 2 it had (the entry joins startup)", len(ss))
	}
	order := []string{`"permissions"`, `"env"`, `"model"`, `"hooks"`, `"statusLine"`}
	last := -1
	for _, k := range order {
		if i := strings.Index(raw, k); i <= last {
			t.Errorf("top-level key %s moved", k)
		} else {
			last = i
		}
	}
	r = f.hooksInstall()
	if r.code() != "NOTHING" {
		t.Errorf("rerun: %q, want NOTHING", r.last())
	}
	if got := readFile(t, f.settingsPath()); got != raw {
		t.Errorf("rerun changed the file")
	}
}

// HK3: the old worktrees and knowledge entries become the one sweep entry; others stay.
func testHK3(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	writeFile(t, f.settingsPath(), legacySettings)
	f.hooksInstall()
	raw := readFile(t, f.settingsPath())
	if strings.Contains(raw, "worktrees --clean") || strings.Contains(raw, "scaffold-audit knowledge") {
		t.Errorf("old entries left:\n%s", raw)
	}
	if n := sweepEntries(t, raw); n != 1 {
		t.Errorf("%d sweep entries, want 1", n)
	}
	for _, keep := range []string{"echo resumed", "echo pre", "Bash(git status)"} {
		if !strings.Contains(raw, keep) {
			t.Errorf("lost %q", keep)
		}
	}
}

// HK4: a settings file that is not a JSON object stops, untouched.
func testHK4(t *testing.T) {
	for name, body := range map[string]string{"array": "[1, 2]\n", "broken": "{ \"hooks\": \n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFx(t)
			f.withTemplates()
			writeFile(t, f.settingsPath(), body)
			r := f.hooksInstall()
			f.want(r, "STOP SETTINGS_INVALID")
			if readFile(t, f.settingsPath()) != body {
				t.Errorf("the invalid file was changed")
			}
		})
	}
}

// HK5: --dry-run writes nothing.
func testHK5(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	writeFile(t, f.settingsPath(), richSettings)
	r := f.hooksInstall("--dry-run")
	if !strings.HasPrefix(r.last(), "DRY-RUN") {
		t.Errorf("%q", r.last())
	}
	if readFile(t, f.settingsPath()) != richSettings {
		t.Errorf("--dry-run wrote")
	}
}

// ---- probe ----

func (f *fx) probe(args ...string) result {
	f.t.Helper()
	return f.run(append([]string{"probe"}, args...)...)
}

// wantProbeGone asserts no probe worktree, folder, or ref is left, and refs are as before.
func (f *fx) wantProbeGone(refs string) {
	f.t.Helper()
	list := git(f.t, f.proj, "worktree", "list", "--porcelain")
	if n := strings.Count(list, "worktree "); n != 1 {
		f.t.Errorf("%d worktrees registered after the probe, want only main:\n%s", n, list)
	}
	if m, _ := filepath.Glob(filepath.Join(f.proj, ".worktrees", "*probe*")); len(m) > 0 {
		f.t.Errorf("probe folders left: %v", m)
	}
	if got := f.refsOf(f.proj); got != refs {
		f.t.Errorf("refs changed by the probe:\n before %s\n after  %s", refs, got)
	}
	if out := git(f.t, f.proj, "worktree", "prune", "--dry-run", "-v"); out != "" {
		f.t.Errorf("stale worktree metadata left: %s", out)
	}
}

func (f *fx) probeStart() (string, map[string]humanEntry) {
	f.t.Helper()
	writeFile(f.t, filepath.Join(f.proj, "notes.txt"), "human staged\n")
	git(f.t, f.proj, "add", "notes.txt")
	writeFile(f.t, filepath.Join(f.proj, "b.txt"), "human unstaged\n")
	return f.refsOf(f.proj), f.humanState()
}

func (f *fx) wantProbe(r result, want string) {
	f.t.Helper()
	if r.last() != want && !strings.HasPrefix(r.last(), want+" ") {
		f.t.Fatalf("probe result %q, want %q\n%s", r.last(), want, r.out)
	}
	exit := 0
	if strings.Contains(want, ": FAIL") || strings.HasSuffix(want, "BLOCKED") {
		exit = 1
	}
	if strings.Contains(want, "hygiene") && r.exit != exit {
		f.t.Errorf("exit %d, want %d", r.exit, exit)
	}
}

// PR1: hygiene passes on the fixture and removes its probe; human work untouched.
func testPR1(t *testing.T) {
	f := newFx(t)
	refs, h := f.probeStart()
	r := f.probe("hygiene", "--fail-file", "fail.txt", "--fail-content", "FAIL")
	f.wantProbe(r, "PROBE hygiene: PASS")
	f.wantProbeGone(refs)
	f.wantHumanSame(h)
	if exists(filepath.Join(f.proj, "fail.txt")) {
		t.Errorf("the fail file reached the main checkout")
	}
}

// PR2: hygiene with .worktrees/ not ignored fails NOT_IGNORED; no probe left.
func testPR2(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.proj, ".gitignore"), ".claude/worktrees/\n.scratch/\n")
	refs := f.refsOf(f.proj)
	r := f.probe("hygiene", "--fail-file", "fail.txt", "--fail-content", "FAIL")
	f.wantProbe(r, "PROBE hygiene: FAIL NOT_IGNORED")
	f.wantProbeGone(refs)
}

// PR3: a fail file that does not fail the harness is PROBE_NOT_FAILING.
func testPR3(t *testing.T) {
	f := newFx(t)
	refs := f.refsOf(f.proj)
	r := f.probe("hygiene", "--fail-file", "fail.txt", "--fail-content", "all good")
	f.wantProbe(r, "PROBE hygiene: FAIL PROBE_NOT_FAILING")
	f.wantProbeGone(refs)
}

// PR4: a harness that walks into .worktrees/ is HARNESS_SEES_WORKTREES; the probe goes.
func testPR4(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.proj, "verify.sh"),
		"#!/bin/sh\nif grep -rl --include='*.txt' FAIL . >/dev/null 2>&1; then echo FAIL; exit 1; fi; echo PASS\n")
	git(t, f.proj, "commit", "-q", "-am", "recursive harness")
	refs := f.refsOf(f.proj)
	r := f.probe("hygiene", "--fail-file", "fail.txt", "--fail-content", "FAIL")
	f.wantProbe(r, "PROBE hygiene: FAIL HARNESS_SEES_WORKTREES")
	f.wantProbeGone(refs)
}

// PR5: a failing baseline is BASELINE_FAILED.
func testPR5(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.proj, "broken.txt"), "FAIL\n")
	refs := f.refsOf(f.proj)
	r := f.probe("hygiene", "--fail-file", "fail.txt", "--fail-content", "FAIL")
	f.wantProbe(r, "PROBE hygiene: FAIL BASELINE_FAILED")
	f.wantProbeGone(refs)
}

// PR6: build-dirty on a clean build is CLEAN; the probe goes; human work untouched.
func testPR6(t *testing.T) {
	f := newFx(t)
	refs, h := f.probeStart()
	r := f.probe("build-dirty")
	f.wantProbe(r, "PROBE build-dirty: CLEAN")
	f.wantProbeGone(refs)
	f.wantHumanSame(h)
}

// PR7: a build that rewrites a tracked file and leaves an unignored file is DIRTY, naming
// both; the main checkout is not touched.
func testPR7(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.proj, "verify.sh"), "#!/bin/sh\necho dirt >> notes.txt\necho log > build.log\necho PASS\n")
	git(t, f.proj, "commit", "-q", "-am", "dirty build")
	refs := f.refsOf(f.proj)
	r := f.probe("build-dirty")
	f.wantProbe(r, "PROBE build-dirty: DIRTY")
	l, ok := r.lineWith("NOTE BUILD_DIRTIES")
	if !ok || !strings.Contains(l, "notes.txt") || !strings.Contains(l, "build.log") {
		t.Errorf("BUILD_DIRTIES %q, want notes.txt and build.log", l)
	}
	f.wantNext(r, "DECIDE")
	if readFile(t, filepath.Join(f.proj, "notes.txt")) != "n1\n" || exists(filepath.Join(f.proj, "build.log")) {
		t.Errorf("the probe's build reached the main checkout")
	}
	f.wantProbeGone(refs)
}

// PR8: sandbox makes a worktree, a branch, and a commit, then removes all of it.
func testPR8(t *testing.T) {
	f := newFx(t)
	refs, h := f.probeStart()
	r := f.probe("sandbox")
	f.wantProbe(r, "PROBE sandbox: WORKTREES OK")
	f.wantProbeGone(refs)
	f.wantHumanSame(h)
}

// ---- fresh-clone ----

func (f *fx) freshClone(args ...string) result {
	f.t.Helper()
	return f.run(append([]string{"fresh-clone"}, args...)...)
}

func (f *fx) scratchClones() []string {
	m, _ := filepath.Glob(filepath.Join(f.proj, ".scratch", "fresh-clone-*"))
	return m
}

// FC1: the committed tree passes in a fresh clone, which is removed.
func testFC1(t *testing.T) {
	f := newFx(t)
	refs, h := f.probeStart()
	r := f.freshClone()
	if r.last() != "FRESH-CLONE: PASS" || r.exit != 0 {
		t.Fatalf("%q exit %d\n%s", r.last(), r.exit, r.out)
	}
	if c := f.scratchClones(); len(c) != 0 {
		t.Errorf("clone left: %v", c)
	}
	if f.refsOf(f.proj) != refs {
		t.Errorf("refs changed")
	}
	f.wantHumanSame(h)
}

// needsFile is a harness that needs needed.txt and refuses to find .env.
const needsFile = "#!/bin/sh\n[ -f needed.txt ] || { echo FAIL missing needed.txt; exit 1; }\n[ -f .env ] && { echo FAIL secret copied; exit 3; }\necho PASS\n"

// FC2: a harness that passes only on uncommitted work fails in the fresh clone: it tests
// the committed tree.
func testFC2(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.proj, "verify.sh"), needsFile)
	git(t, f.proj, "commit", "-q", "-am", "harness needs a file")
	writeFile(t, filepath.Join(f.proj, "needed.txt"), "here, untracked\n")
	r := f.freshClone()
	if !strings.HasPrefix(r.last(), "FRESH-CLONE: FAIL exit 1") || r.exit != 1 {
		t.Fatalf("%q exit %d\n%s", r.last(), r.exit, r.out)
	}
	f.wantNext(r, "DECIDE")
	if m := regexp.MustCompile(`log (\S.*)$`).FindStringSubmatch(r.last()); m == nil || !exists(m[1]) {
		t.Errorf("the log path in %q does not exist", r.last())
	}
	if c := f.scratchClones(); len(c) != 0 {
		t.Errorf("clone left after a failure: %v", c)
	}
}

// FC3: --working-copy overlays the working files but never ignored ones (.env).
func testFC3(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.proj, "verify.sh"), needsFile)
	git(t, f.proj, "commit", "-q", "-am", "harness needs a file")
	writeFile(t, filepath.Join(f.proj, "needed.txt"), "here, untracked\n")
	writeFile(t, filepath.Join(f.proj, ".env"), "SECRET=1\n")
	r := f.freshClone("--working-copy")
	if r.last() != "FRESH-CLONE: PASS" {
		t.Fatalf("%q\n%s", r.last(), r.out)
	}
	f.wantNote(r, "WORKING_COPY")
}

// FC4: --keep keeps the clone.
func testFC4(t *testing.T) {
	f := newFx(t)
	r := f.freshClone("--keep")
	if r.last() != "FRESH-CLONE: PASS" {
		t.Fatalf("%q", r.last())
	}
	c := f.scratchClones()
	if len(c) != 1 || !exists(filepath.Join(c[0], "verify.sh")) {
		t.Errorf("--keep: clones %v", c)
	}
}

// FC5: .scratch/ not ignored stops before cloning.
func testFC5(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.proj, ".gitignore"), ".claude/worktrees/\n.worktrees/\n")
	r := f.freshClone()
	f.want(r, "STOP NOT_IGNORED")
	if exists(filepath.Join(f.proj, ".scratch")) {
		t.Errorf("a clone was made anyway")
	}
}

// ---- knowledge diff and reviewed ----

// knowledgeHistory commits an owned change (a.txt) and an unowned one (b.txt) after t1.md.
func (f *fx) knowledgeHistory(aText string) string {
	f.t.Helper()
	base := f.sha(f.proj, "main")
	writeFile(f.t, filepath.Join(f.proj, "a.txt"), aText)
	git(f.t, f.proj, "commit", "-q", "-am", "owned change")
	writeFile(f.t, filepath.Join(f.proj, "b.txt"), "unowned change\n")
	git(f.t, f.proj, "commit", "-q", "-am", "unowned change")
	return base
}

// KD1: the diff covers only the owned paths since the file last changed, indented.
func testKD1(t *testing.T) {
	f := newFx(t)
	base := f.knowledgeHistory("an owned line\n")
	tree := f.snapshotTree()
	r := f.run("knowledge-diff", "t1")
	want := fmt.Sprintf("DIFF t1 %s..HEAD: 1 commit(s), ", base[:7])
	if !strings.HasPrefix(r.last(), want) || strings.Contains(r.last(), "truncated") {
		t.Fatalf("%q, want %q...\n%s", r.last(), want, r.out)
	}
	if !strings.Contains(r.out, "    +an owned line") {
		t.Errorf("the owned change is not in the diff, indented:\n%s", r.out)
	}
	if strings.Contains(r.out, "unowned change") {
		t.Errorf("an unowned path is in the diff")
	}
	f.wantTreeSame(tree)
}

// KD2: --max-bytes cuts the diff and says so.
func testKD2(t *testing.T) {
	f := newFx(t)
	f.knowledgeHistory(strings.Repeat("a long owned line of text\n", 400))
	r := f.run("knowledge-diff", "t1", "--max-bytes", "300")
	if !strings.Contains(r.last(), "truncated") {
		t.Errorf("not marked truncated: %q", r.last())
	}
	body := 0
	for _, l := range r.lines {
		if strings.HasPrefix(l, "    ") {
			body += len(l) + 1
		}
	}
	if body > 300+200 {
		t.Errorf("%d diff bytes printed with --max-bytes 300", body)
	}
}

// KD3: the stops.
func testKD3(t *testing.T) {
	f := newFx(t)
	f.want(f.run("knowledge-diff", "nobody"), "STOP KNOWLEDGE_UNKNOWN")
	writeFile(t, filepath.Join(f.proj, "docs", "agents", "noowns.md"), strings.Replace(knowledgeFile, "Owns: `a.txt`\n\n", "", 1))
	git(t, f.proj, "add", "docs/agents/noowns.md")
	git(t, f.proj, "commit", "-q", "-m", "noowns")
	f.want(f.run("knowledge-diff", "noowns"), "STOP NO_OWNS")
	writeFile(t, filepath.Join(f.proj, "docs", "agents", "fresh.md"), strings.Replace(knowledgeFile, "t1", "fresh", 1))
	f.want(f.run("knowledge-diff", "fresh"), "STOP NOT_COMMITTED")
}

var reviewedLine = regexp.MustCompile("^Reviewed: \\d{4}-\\d{2}-\\d{2} at `([0-9a-f]{7})`$")

// KR1: reviewed puts the line under the title and replaces it on a rerun; no commit.
func testKR1(t *testing.T) {
	f := newFx(t)
	before := f.sha(f.proj, "main")
	r := f.run("knowledge-reviewed", "t1")
	if !strings.HasPrefix(r.last(), "REVIEWED t1 "+before[:7]) {
		t.Fatalf("%q", r.last())
	}
	lines := strings.Split(f.t1(), "\n")
	if lines[0] != "# t1: the fixture area" || !reviewedLine.MatchString(lines[1]) {
		t.Fatalf("Reviewed line not under the title:\n%s", f.t1())
	}
	if m := reviewedLine.FindStringSubmatch(lines[1]); m[1] != before[:7] {
		t.Errorf("Reviewed names %s, HEAD is %s", m[1], before[:7])
	}
	f.wantUnchanged("local", f.proj, before)
	rest := strings.Join(lines[2:], "\n")
	if rest != strings.TrimPrefix(knowledgeFile, "# t1: the fixture area\n") {
		t.Errorf("the rest of the file changed:\n%s", f.t1())
	}
	f.run("knowledge-reviewed", "t1")
	if n := strings.Count(f.t1(), "Reviewed: "); n != 1 {
		t.Errorf("%d Reviewed lines after a rerun", n)
	}
}

// KR2: --commit commits by path with the trailer; the next diff starts there.
func testKR2(t *testing.T) {
	f := newFx(t)
	f.knowledgeHistory("an owned line\n")
	writeFile(t, filepath.Join(f.proj, "notes.txt"), "human staged\n")
	git(t, f.proj, "add", "notes.txt")
	h := f.humanState()
	before := f.sha(f.proj, "main")
	r := f.run("knowledge-reviewed", "t1", "--commit")
	if !strings.HasPrefix(r.last(), "REVIEWED t1") {
		t.Fatalf("%q", r.last())
	}
	cs := f.commitsSince(before)
	if len(cs) != 1 || !eqStrings(f.pathsOf(cs[0]), []string{t1rel}) {
		t.Fatalf("commits %v", cs)
	}
	if !strings.Contains(f.message(f.proj, cs[0]), "Agent-Land: knowledge t1") {
		t.Errorf("no trailer")
	}
	f.wantHumanSame(h)
	if d := f.run("knowledge-diff", "t1"); !strings.Contains(d.last(), ": 0 commit(s)") {
		t.Errorf("after the review commit the diff is %q, want 0 commits", d.last())
	}
}

// KR3: --commit stops: a dirty file, no commit authorization, a held lock.
func testKR3(t *testing.T) {
	t.Run("dirty", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.appendFile(t1rel, "- human draft\n")
		h, before := f.humanState(), f.sha(f.proj, "main")
		f.want(f.run("knowledge-reviewed", "t1", "--commit"), "STOP FILE_DIRTY")
		f.wantHumanSame(h)
		f.wantUnchanged("local", f.proj, before)
	})
	t.Run("unauthorized", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.committing = false
		f.want(f.run("knowledge-reviewed", "t1", "--commit"), "STOP CONFIG_AUTHORIZATION")
		if f.t1() != knowledgeFile {
			t.Errorf("file changed on a stop")
		}
	})
	t.Run("locked", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		liveLock(t, f)
		f.want(f.run("knowledge-reviewed", "t1", "--commit"), "STOP LOCKED")
		if f.t1() != knowledgeFile {
			t.Errorf("file changed on a stop")
		}
	})
}

// ---- migrate: the board Work queue line and the no-commit Writers item ----

func filled(s, hook string) string {
	s = fill(s)
	if hook != "" {
		// The fill-in may wrap across lines (9b6944f); bootstrap filled it wherever it fell.
		s = hookFillIn.ReplaceAllLiteralString(s, hook)
	}
	return s
}

var hookFillIn = regexp.MustCompile(`<installed\s+and\s+observed\s+/\s+not\s+installed:\s+instruction-only>`)

// boardLegacy is the legacy fixture with its Work queue item replaced by item.
func boardLegacy(t *testing.T, item string) *fx {
	f := legacyFx(t, func(o *legacyOpts) {
		start := strings.Index(o.operating, "- Work queue: docs/BACKLOG.md.")
		end := strings.Index(o.operating[start:], "\n- ") + start + 1
		o.operating = o.operating[:start] + item + o.operating[end:]
		o.manifest = strings.Replace(o.manifest, `"work_queue": "backlog"`, `"work_queue": "agent-kanban"`, 1)
	})
	f.withTemplates()
	return f
}

func testMG12(t *testing.T) { testBoardMigrated(t, testdata(t, "legacy/board-3604f56.md")) }
func testMG13(t *testing.T) { testBoardMigrated(t, testdata(t, "legacy/board-9b6944f.md")) }
func testMG23(t *testing.T) { testBoardMigrated(t, testdata(t, "legacy/board-a3352b7.md")) }

func testBoardMigrated(t *testing.T, item string) {
	f := boardLegacy(t, item)
	r := f.migrate()
	f.want(r, "MIGRATED")
	cl := readFile(t, filepath.Join(f.proj, "CLAUDE.md"))
	if !strings.Contains(cl, testdata(t, "new/board-queue.md")) {
		t.Errorf("the board Work queue item was not replaced:\n%s", cl)
	}
	if strings.Contains(cl, "A card starts\n  with its agent") || strings.Contains(cl, "A card starts") {
		t.Errorf("the old board line is still there")
	}
	if _, ok := r.lineWith("ASK OPERATING_MODEL_CUSTOMIZED"); ok {
		t.Errorf("a template board line was reported customized:\n%s", r.out)
	}
}

// MG14: a customized board line is an ASK and stays.
func testMG14(t *testing.T) {
	item := strings.Replace(testdata(t, "legacy/board-3604f56.md"), "ask the user with `decide`.", "ask the user with `decide`, and ping #ops.", 1)
	f := boardLegacy(t, item)
	r := f.migrate()
	if _, ok := r.lineWith("ASK OPERATING_MODEL_CUSTOMIZED"); !ok {
		t.Errorf("no ASK for a customized board line:\n%s", r.out)
	}
	if cl := readFile(t, filepath.Join(f.proj, "CLAUDE.md")); !strings.Contains(cl, item) {
		t.Errorf("the customized board line was rewritten")
	}
}

// noCommitLegacy is a no-commit project: the Writers and landing-owner items replaced by the
// no-commit item, the answers not authorized, no landing runbook.
func noCommitLegacy(t *testing.T, item string, mod func(o *legacyOpts)) *fx {
	f := legacyFx(t, func(o *legacyOpts) {
		start := strings.Index(o.operating, "- Writers each get a worktree;")
		end := strings.Index(o.operating, "- Specialists:")
		o.operating = o.operating[:start] + item + o.operating[end:]
		o.operating = strings.Replace(o.operating, "Committing: authorized. Pushing: authorized.", "Committing: not authorized. Pushing: not authorized.", 1)
		o.operating = strings.Replace(o.operating, " Pass the `Learned:` lines that hold up to the\n  landing owner; writers never edit knowledge files.", "", 1)
		o.runbook = ""
		o.manifest = strings.Replace(o.manifest, `["docs/runbooks/landing.md"]`, `[]`, 1)
		if mod != nil {
			mod(o)
		}
	})
	f.committing, f.pushing = false, false
	f.withTemplates()
	return f
}

const instructionOnly = "not installed: instruction-only"

func testMG15(t *testing.T) {
	testNoCommitMigrated(t, filled(testdata(t, "legacy/nocommit-3604f56.md"), instructionOnly), true)
}

func testMG16(t *testing.T) {
	testNoCommitMigrated(t, filled(testdata(t, "legacy/nocommit-9b6944f.md"), instructionOnly), true)
}

// MG17: ceda0dd's item has no hook fill-in to carry over: replaced, with the hook answered
// or an ASK OPERATING_MODEL_FILL.
func testMG17(t *testing.T) {
	testNoCommitMigrated(t, filled(testdata(t, "legacy/nocommit-ceda0dd.md"), ""), false)
}

func testNoCommitMigrated(t *testing.T, item string, hookKnown bool) {
	f := noCommitLegacy(t, item, nil)
	r := f.migrate()
	if r.exit != 0 {
		t.Fatalf("%q", r.last())
	}
	cl := readFile(t, filepath.Join(f.proj, "CLAUDE.md"))
	if strings.Contains(cl, launcher+" worktrees` and `") || strings.Contains(cl, "No agent writes to Git") {
		t.Errorf("the old no-commit item is still there:\n%s", cl)
	}
	if hookKnown {
		if want := filled(testdata(t, "new/nocommit.md"), instructionOnly); !strings.Contains(cl, want) {
			t.Errorf("the no-commit item is not the template's, hook answer kept:\n%s\nwant\n%s", cl, want)
		}
	} else {
		_, asked := r.lineWith("ASK OPERATING_MODEL_FILL")
		if !strings.Contains(cl, launcher+" knowledge learn") {
			t.Errorf("the no-commit item was not replaced:\n%s", cl)
		}
		if strings.Contains(cl, "<installed and observed") && !asked {
			t.Errorf("a placeholder was written without an ASK OPERATING_MODEL_FILL")
		}
	}
	if !strings.Contains(cl, "Committing: not authorized. Pushing: not authorized.") {
		t.Errorf("answers changed")
	}
	if _, ok := r.lineWith("ASK OPERATING_MODEL_CUSTOMIZED"); ok {
		t.Errorf("a template no-commit item was reported customized:\n%s", r.out)
	}
}

// MG18: a customized no-commit item is an ASK and stays.
func testMG18(t *testing.T) {
	item := strings.Replace(filled(testdata(t, "legacy/nocommit-3604f56.md"), instructionOnly), "report the diff.", "report the diff to #dev.", 1)
	f := noCommitLegacy(t, item, nil)
	r := f.migrate()
	if _, ok := r.lineWith("ASK OPERATING_MODEL_CUSTOMIZED"); !ok {
		t.Errorf("no ASK for a customized no-commit item:\n%s", r.out)
	}
	if cl := readFile(t, filepath.Join(f.proj, "CLAUDE.md")); !strings.Contains(cl, item) {
		t.Errorf("the customized item was rewritten")
	}
}

// MG19: a Codex no-commit project (AGENTS.md, the .codex launcher) migrates the same way.
func testMG19(t *testing.T) {
	const cx = ".codex/scaffold-audit/scaffold-audit"
	item := strings.ReplaceAll(filled(testdata(t, "legacy/nocommit-3604f56.md"), instructionOnly), launcher, cx)
	f := noCommitLegacy(t, item, nil)
	agents := readFile(t, filepath.Join(f.proj, "CLAUDE.md"))
	agents = strings.Replace(agents, "(Claude Code: `name` `<short-task>-<model>`, `description`\n  starting `[<model>]`).",
		"(Codex: `task_name` `<short_task>_<model>` with `fork_turns \"none\"`).", 1)
	writeFile(t, filepath.Join(f.proj, "AGENTS.md"), agents)
	writeFile(t, filepath.Join(f.proj, ".codex", "scaffold.json"), legacyManifest)
	git(t, f.proj, "add", "-A")
	git(t, f.proj, "commit", "-q", "-m", "codex scaffold")
	prev := f.adjust
	f.adjust = func(p *Project) {
		prev(p)
		p.Client, p.ManifestRel, p.Launcher = "codex", ".codex/scaffold.json", cx
		p.SettingsRel, p.AuditDir = ".codex/hooks.json", ".codex/scaffold-audit"
		p.HookCommand = cx + " sweep --hook --quiet --exit-zero"
		p.Instructions = func() []string { return []string{"AGENTS.md"} }
	}
	r := f.migrate()
	got := readFile(t, filepath.Join(f.proj, "AGENTS.md"))
	want := strings.ReplaceAll(filled(testdata(t, "new/nocommit.md"), instructionOnly), launcher, cx)
	if !strings.Contains(got, want) {
		t.Errorf("Codex no-commit item not migrated:\n%s\nwant\n%s\n%s", got, want, r.out)
	}
	if _, ok := r.lineWith("ASK OPERATING_MODEL_CUSTOMIZED"); ok {
		t.Errorf("a Codex-trimmed template item was reported customized:\n%s", r.out)
	}
}

// ---- landing.shell ----

// SC1: `cmd` is a Windows shell: elsewhere the manifest is invalid; on Windows it runs.
func testSC1(t *testing.T) {
	f := newFx(t)
	f.landing()["shell"] = "cmd"
	w := f.claudeWT("t1")
	if runtime.GOOS != "windows" {
		f.manifest["harness_command"] = "sh verify.sh"
		before := f.sha(f.proj, "main")
		r := f.land(w.branch, "--task", task)
		f.want(r, "STOP CONFIG_INVALID")
		f.wantNext(r, "REPAIR")
		f.wantOutputMentions(r, "shell")
		f.wantUnchanged("local", f.proj, before)
		return
	}
	f.manifest["harness_command"] = "exit 0"
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
}

// ---- added after the impl's Phase 3 rulings ----

var spaces = regexp.MustCompile(`\s+`)

func squash(s string) string { return strings.TrimSpace(spaces.ReplaceAllString(s, " ")) }

// itemOf is the Operating model item of doc starting with lead, through its last line.
func itemOf(doc, lead string) string {
	i := strings.Index(doc, lead)
	if i < 0 {
		return ""
	}
	rest := doc[i:]
	if j := strings.Index(rest[1:], "\n- "); j >= 0 {
		return rest[:j+2]
	}
	if j := strings.Index(rest, "\n```"); j >= 0 {
		return rest[:j+1]
	}
	return rest
}

const specialistsLearned = "Pass the `Learned:` lines that hold up, with the section each belongs in, to the landing owner."

// RD7: --committing no also drops the Specialists item's Learned sentence (the no-commit
// item covers it); the rest of that item is unchanged.
func testRD7(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	r := f.render("operating-model", "--committing", "no", "--pushing", "no", "--hook", "instruction-only")
	got := squash(itemOf(r.out, "- Specialists:"))
	tplItem := squash(itemOf(testdata(t, "new/operating-model.md"), "- Specialists:"))
	if !strings.Contains(tplItem, specialistsLearned) {
		t.Fatalf("fixture: the template's Specialists item lacks the sentence: %s", tplItem)
	}
	want := squash(strings.Replace(tplItem, " "+specialistsLearned, "", 1))
	if got != want {
		t.Errorf("Specialists item with --committing no:\n got  %s\n want %s", got, want)
	}
	// With commits, the sentence stays.
	if r := f.render("operating-model", "--committing", "yes"); !strings.Contains(squash(r.out), specialistsLearned) {
		t.Errorf("--committing yes dropped the Learned sentence")
	}
}

// MG20: in a no-commit project the Specialists item without the Learned sentence is template
// text: no CUSTOMIZED ask, the sentence never comes back, the specialist list is kept.
func testMG20(t *testing.T) {
	f := noCommitLegacy(t, filled(testdata(t, "legacy/nocommit-3604f56.md"), instructionOnly), nil)
	before := itemOf(readFile(t, filepath.Join(f.proj, "CLAUDE.md")), "- Specialists:")
	r := f.migrate()
	if r.exit != 0 {
		t.Fatalf("%q", r.last())
	}
	after := itemOf(readFile(t, filepath.Join(f.proj, "CLAUDE.md")), "- Specialists:")
	if l, ok := r.lineWith("ASK OPERATING_MODEL_CUSTOMIZED"); ok && strings.Contains(l, "Specialists") {
		t.Errorf("the no-commit Specialists item was reported customized: %s", l)
	}
	if strings.Contains(squash(after), "to the landing owner") {
		t.Errorf("migrate put a landing-owner sentence into a no-commit project:\n%s", after)
	}
	if !strings.HasPrefix(after, "- Specialists: t1 (the fixture area).") || strings.Contains(after, "<name> (<area>)") {
		t.Errorf("the specialist list was not kept:\n%s", after)
	}
	if _, asked := r.lineWith("ASK OPERATING_MODEL_FILL"); asked && after != before && strings.Contains(r.out, "Specialists") {
		t.Errorf("an item behind an ASK OPERATING_MODEL_FILL was rewritten anyway")
	}
}

// MG21: an item whose new version has fill-ins migrate cannot carry (the Specialists list)
// is never written with a placeholder: either the old item is kept with ASK
// OPERATING_MODEL_FILL, or the values are carried over.
func testMG21(t *testing.T) {
	f := legacyFx(t, nil)
	f.withTemplates()
	before := itemOf(readFile(t, filepath.Join(f.proj, "CLAUDE.md")), "- Specialists:")
	r := f.migrate()
	after := itemOf(readFile(t, filepath.Join(f.proj, "CLAUDE.md")), "- Specialists:")
	for _, bad := range []string{"<name> (<area>)", "(<area>)"} {
		if strings.Contains(after, bad) {
			t.Errorf("migrate wrote the placeholder %q:\n%s", bad, after)
		}
	}
	if !strings.HasPrefix(after, "- Specialists: t1 (the fixture area).") {
		t.Errorf("the specialist list was lost:\n%s", after)
	}
	if _, asked := r.lineWith("ASK OPERATING_MODEL_FILL"); asked {
		if after != before {
			t.Errorf("ASK OPERATING_MODEL_FILL, but the item was rewritten:\n before %s\n after  %s", before, after)
		}
	}
}

// dualAuditLine opens a landing runbook both clients share (the lead's dual-client ruling).
const dualAuditLine = "With `<audit>` = `.claude/scaffold-audit/scaffold-audit` (Claude Code) or `.codex/scaffold-audit/scaffold-audit` (Codex):"

func sharedRunbook(t *testing.T) string {
	// The legend sits under the H1 (final review, nit 11).
	tpl := testdata(t, "new/landing.md")
	i := strings.Index(tpl, "\n")
	return tpl[:i+1] + "\n" + dualAuditLine + "\n" + tpl[i+1:]
}

// MG22: with both clients' manifests, migrate writes the shared runbook (<audit> kept, the
// opening line defines it), and the second client's migrate finds it current.
func testMG22(t *testing.T) {
	f := legacyFx(t, func(o *legacyOpts) {
		o.files = map[string]string{".codex/scaffold.json": legacyManifest}
	})
	f.withTemplates()
	f.want(f.migrate(), "MIGRATED")
	rb := filepath.Join(f.proj, "docs", "runbooks", "landing.md")
	got := readFile(t, rb)
	if strings.TrimSpace(got) != strings.TrimSpace(sharedRunbook(t)) {
		t.Errorf("dual-client runbook:\n%s\nwant\n%s", got, sharedRunbook(t))
	}
	const cx = ".codex/scaffold-audit/scaffold-audit"
	writeFile(t, filepath.Join(f.proj, "AGENTS.md"), readFile(t, filepath.Join(f.proj, "CLAUDE.md")))
	prev := f.adjust
	f.adjust = func(p *Project) {
		prev(p)
		p.Client, p.ManifestRel, p.Launcher = "codex", ".codex/scaffold.json", cx
		p.SettingsRel, p.AuditDir = ".codex/hooks.json", ".codex/scaffold-audit"
		p.HookCommand = cx + " sweep --hook --quiet --exit-zero"
		p.Instructions = func() []string { return []string{"AGENTS.md"} }
	}
	r := f.migrate()
	if readFile(t, rb) != got {
		t.Errorf("the Codex migrate rewrote the shared runbook:\n%s", readFile(t, rb))
	}
	if l, ok := r.lineWith("STEP"); ok && strings.Contains(l, "landing.md") {
		t.Errorf("the Codex migrate touched the runbook: %s", l)
	}
	if strings.Contains(r.out, "RUNBOOK_CUSTOMIZED") {
		t.Errorf("the shared runbook read as customized:\n%s", r.out)
	}
}

// IN10: init with the other client's manifest present writes the shared runbook.
func testIN10(t *testing.T) {
	f := freshFx(t)
	writeFile(t, filepath.Join(f.proj, ".codex", "scaffold.json"), legacyManifest)
	f.run(initArgs...)
	if got := readFile(t, filepath.Join(f.proj, "docs", "runbooks", "landing.md")); strings.TrimSpace(got) != strings.TrimSpace(sharedRunbook(t)) {
		t.Errorf("init's dual-client runbook:\n%s", got)
	}
}

// RD8: render landing with both manifests prints the shared runbook; with one, the filled one.
func testRD8(t *testing.T) {
	f := newFx(t)
	f.withTemplates()
	writeFile(t, filepath.Join(f.proj, ".codex", "scaffold.json"), legacyManifest)
	if r := f.render("landing"); strings.TrimSpace(r.out) != strings.TrimSpace(sharedRunbook(t)) {
		t.Errorf("render landing, two clients:\n%s", r.out)
	}
}
