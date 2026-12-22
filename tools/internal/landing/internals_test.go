package landing

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseStatus(t *testing.T) {
	out := "1 .M N... 100644 100644 100644 aaa aaa a.txt\x00" +
		"1 M. N... 100644 100644 100644 aaa bbb dir with space/b.txt\x00" +
		"2 R. N... 100644 100644 100644 aaa aaa R100 new.txt\x00old.txt\x00" +
		"u UU N... 100644 100644 100644 100644 h1 h2 h3 conflict.txt\x00" +
		"? untracked é.txt\x00" +
		"! ignored.log\x00"
	got := parseStatus(out)
	if len(got) != 6 {
		t.Fatalf("got %d entries: %+v", len(got), got)
	}
	if got[0].path != "a.txt" || got[0].staged() || !got[0].unstaged() {
		t.Errorf("entry 0: %+v", got[0])
	}
	if got[1].path != "dir with space/b.txt" || !got[1].staged() || got[1].unstaged() {
		t.Errorf("entry 1: %+v", got[1])
	}
	if got[2].path != "new.txt" || got[2].orig != "old.txt" {
		t.Errorf("rename: %+v", got[2])
	}
	if got[3].kind != 'u' || got[3].path != "conflict.txt" {
		t.Errorf("unmerged: %+v", got[3])
	}
	if got[4].kind != '?' || got[4].path != "untracked é.txt" || got[4].staged() {
		t.Errorf("untracked: %+v", got[4])
	}
	if got[5].kind != '!' {
		t.Errorf("ignored: %+v", got[5])
	}
}

func TestParseLearned(t *testing.T) {
	cases := []struct {
		in      string
		want    learnedEntry
		wantErr bool
	}{
		{"t1: a  line", learnedEntry{"t1", "landmines", "a line"}, false},
		{"t1/Verify: run it", learnedEntry{"t1", "verify", "run it"}, false},
		{"t1/open: a: b", learnedEntry{"t1", "open", "a: b"}, false},
		{"t1/nowhere: x", learnedEntry{}, true},
		{"no colon", learnedEntry{}, true},
		{"../x: y", learnedEntry{}, true},
		{"t1:   ", learnedEntry{}, true},
	}
	for _, c := range cases {
		got, err := parseLearned(c.in)
		if (err != nil) != c.wantErr || (!c.wantErr && got != c.want) {
			t.Errorf("parseLearned(%q) = %+v, %v", c.in, got, err)
		}
	}
}

func TestAppendLearned(t *testing.T) {
	file := "# t1\n\n## Map\n\n- a\n\n## Landmines\n\n## Verify\n\n- v\n"
	got, ok := appendLearned(file, "Landmines", "new")
	want := "# t1\n\n## Map\n\n- a\n\n## Landmines\n\n- new\n\n## Verify\n\n- v\n"
	if !ok || got != want {
		t.Errorf("empty section:\n%q\nwant\n%q", got, want)
	}
	got2, ok := appendLearned(got, "Landmines", "second")
	want2 := "# t1\n\n## Map\n\n- a\n\n## Landmines\n\n- new\n- second\n\n## Verify\n\n- v\n"
	if !ok || got2 != want2 {
		t.Errorf("second line:\n%q\nwant\n%q", got2, want2)
	}
	if _, ok := appendLearned(got2, "Landmines", "new"); ok {
		t.Errorf("a line already present was added again")
	}
	got3, _ := appendLearned(file, "Verify", "end")
	if !strings.HasSuffix(got3, "- v\n- end\n") {
		t.Errorf("last section: %q", got3)
	}
	got4, _ := appendLearned(file, "Open", "q")
	if !strings.HasSuffix(got4, "- v\n\n## Open\n\n- q\n") {
		t.Errorf("missing section: %q", got4)
	}
	crlf := strings.ReplaceAll(file, "\n", "\r\n")
	got5, _ := appendLearned(crlf, "Landmines", "new")
	if got5 != strings.ReplaceAll(want, "\n", "\r\n") {
		t.Errorf("CRLF not kept: %q", got5)
	}
}

func TestValidBranchName(t *testing.T) {
	for _, b := range []string{"main", "agent/k3-task", "worktree-agent-abc", "codex/x.y"} {
		if !validBranchName(b) {
			t.Errorf("%q refused", b)
		}
	}
	for _, b := range []string{"", "-x", "a..b", "a b", "a~1", "x.lock", "a/", "@", "HEAD", "a:b", "a\\b"} {
		if validBranchName(b) {
			t.Errorf("%q accepted", b)
		}
	}
}

func TestVersionBelow(t *testing.T) {
	if !versionBelow([3]int{2, 37, 9}, minGit) || versionBelow([3]int{2, 38, 0}, minGit) || versionBelow([3]int{3, 0, 0}, minGit) {
		t.Errorf("version comparison wrong")
	}
}

func TestPushRejected(t *testing.T) {
	if !pushRejected("To ../remote.git\n!\trefs/heads/main:refs/heads/main\t[rejected] (fetch first)\nDone\n") {
		t.Errorf("rejected flag missed")
	}
	if pushRejected("To ../remote.git\n=\trefs/heads/main:refs/heads/main\t[up to date]\nDone\n") || pushRejected("") {
		t.Errorf("rejected flag invented")
	}
}

func TestConflictCode(t *testing.T) {
	if conflictCode([]string{"docs/BACKLOG.md", ".agent-kanban/board.json"}) != "QUEUE_CONFLICT" {
		t.Errorf("queue-only conflict misread")
	}
	if conflictCode([]string{"docs/BACKLOG.md", "a.txt"}) != "MERGE_CONFLICT" {
		t.Errorf("mixed conflict misread")
	}
}

func TestScaffoldSet(t *testing.T) {
	man := map[string]any{
		"runbooks": []any{"docs/runbooks/landing.md", "../outside.md"}, "harness_entrypoint": "verify.sh",
		"hook": map[string]any{"script": ".claude/hooks/h.ps1"}, "knowledge_dir": "docs/agents",
		"security": map[string]any{"runbook": "docs/runbooks/sec.md"}, "work_queue": "agent-kanban",
	}
	got := ScaffoldSet(".", man, "claude", []string{"CLAUDE.md", "docs/rules.md"})
	want := []string{".agent-kanban/", ".claude/agents/", ".claude/hooks/h.ps1", ".claude/scaffold-audit/", ".claude/scaffold.json",
		".claude/settings.json", ".gitignore", "CLAUDE.md", "docs/STATUS.md", "docs/agents/", "docs/rules.md",
		"docs/runbooks/landing.md", "docs/runbooks/sec.md", "verify.sh"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	codex := ScaffoldSet(".", nil, "codex", []string{"AGENTS.md"})
	if !reflect.DeepEqual(codex, []string{".codex/agents/", ".codex/scaffold-audit/", ".codex/scaffold.json", ".gitignore", "AGENTS.md", "docs/BACKLOG.md", "docs/STATUS.md"}) {
		t.Errorf("codex: %q", codex)
	}
}

func TestLock(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	l, stale, err := takeLock(dir, "land a", time.Hour, now)
	if err != nil || stale != nil {
		t.Fatalf("first take: %v %v", err, stale)
	}
	if _, _, err := takeLock(dir, "land b", time.Hour, now); err == nil {
		t.Fatalf("second take succeeded while held")
	} else if _, ok := err.(*errLocked); !ok {
		t.Fatalf("second take: %v", err)
	}
	// Past maxAge the lock is stale and taken over.
	l2, stale, err := takeLock(dir, "land c", time.Hour, now.Add(2*time.Hour))
	if err != nil || stale == nil || stale.Command != "land a" {
		t.Fatalf("stale takeover: %v %+v", err, stale)
	}
	// The first holder's release must not remove the new holder's lock.
	l.release()
	if _, err := os.Stat(filepath.Join(dir, lockFile)); err != nil {
		t.Fatalf("an old holder removed the new lock")
	}
	l2.release()
	if _, err := os.Stat(filepath.Join(dir, lockFile)); !os.IsNotExist(err) {
		t.Fatalf("release left the lock")
	}
}

func TestConfig(t *testing.T) {
	auth := func(c, p bool) func(string) (bool, bool, string) {
		return func(label string) (bool, bool, string) {
			v := map[string]bool{"Committing": c, "Pushing": p}[label]
			return v, !v, "CLAUDE.md"
		}
	}
	base := func(landing map[string]any) Project {
		return Project{ManifestRel: ".claude/scaffold.json", Client: "claude", Authorization: auth(true, false),
			Manifest: map[string]any{"harness_command": "sh verify.sh", "landing": landing}}
	}
	cfg, err := loadConfig(base(map[string]any{"branch": "main"}), ".", true)
	if err != nil || cfg.branch != "main" || cfg.squash || cfg.worktrees != worktreesNew || cfg.harnessTimeout != defaultHarnessTimeout || !cfg.committing || cfg.pushing {
		t.Errorf("defaults: %+v %v", cfg, err)
	}
	for _, bad := range []map[string]any{
		{"branch": ""}, {"branch": "a b"}, {"branch": "main", "squash": "yes"}, {"branch": "main", "worktrees": "x"},
		{"branch": "main", "shell": "bash"}, {"branch": "main", "harness_timeout": "soon"},
	} {
		if _, err := loadConfig(base(bad), ".", true); err == nil || err.code != "CONFIG_INVALID" {
			t.Errorf("%v: %v", bad, err)
		}
	}
	p := base(map[string]any{"branch": "main", "worktrees": "isolation"})
	p.Client = "codex"
	if _, err := loadConfig(p, ".", true); err == nil || err.code != "CONFIG_INVALID" {
		t.Errorf("codex isolation accepted")
	}
	p = base(map[string]any{"branch": "main"})
	p.Manifest = map[string]any{"harness_command": "x"}
	if _, err := loadConfig(p, ".", true); err == nil || err.code != "CONFIG_MISSING" {
		t.Errorf("missing landing: %v", err)
	}
	p = base(map[string]any{"branch": "main"})
	p.Authorization = func(string) (bool, bool, string) { return false, false, "" }
	if _, err := loadConfig(p, ".", true); err == nil || err.code != "CONFIG_AUTHORIZATION" {
		t.Errorf("placeholder answer: %v", err)
	}
}

// gitT runs git for a unit fixture with a fixed identity and no user config.
func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(dir, ".no-global"),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestMergeTreeAndClassifier(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(dir, ".no-global"))
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@x", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@x"} {
		t.Setenv(k, v)
	}
	gitT(t, dir, "init", "-q", "-b", "main")
	write := func(rel, text string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(text), 0o644)
	}
	write("a.txt", "1\n")
	write("docs/BACKLOG.md", "# Backlog\n")
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "init")
	base := gitT(t, dir, "rev-parse", "HEAD")
	gitT(t, dir, "switch", "-q", "-c", "side")
	write("a.txt", "side\n")
	gitT(t, dir, "commit", "-q", "-am", "side")
	gitT(t, dir, "switch", "-q", "main")
	write("a.txt", "main\n")
	gitT(t, dir, "commit", "-q", "-am", "main")
	r, err := openRepo(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, conflicts, err := r.mergeTree("", "main", "side"); err != nil || !reflect.DeepEqual(conflicts, []string{"a.txt"}) {
		t.Errorf("conflicts: %v %v", conflicts, err)
	}
	tree, conflicts, err := r.mergeTree("", base, "side")
	if err != nil || len(conflicts) > 0 || len(tree) < 40 {
		t.Errorf("clean merge: %q %v %v", tree, conflicts, err)
	}

	// Own and foreign commits on main past base.
	write("docs/BACKLOG.md", "# Backlog\n- one\n")
	gitT(t, dir, "commit", "-q", "-am", "Update backlog")
	write("docs/BACKLOG.md", "# Backlog\n- two\n")
	gitT(t, dir, "commit", "-q", "-am", "anything", "--trailer", "Agent-Land: queue")
	cl := classifier{r: r}
	bad, err := cl.foreign(base, "main")
	if err != nil || len(bad) != 1 || bad[0].subject != "main" {
		t.Errorf("foreign: %+v %v", bad, err)
	}
	write("a.txt", "queue claims this\n")
	gitT(t, dir, "commit", "-q", "-am", "Update backlog")
	if bad, _ := cl.foreign(base, "main"); len(bad) != 2 {
		t.Errorf("a queue subject touching a.txt counted as own: %+v", bad)
	}
}

// TestDryRunWritesNothing: land --dry-run and scaffold-commit --dry-run print a plan and
// leave every ref, the worktree, and the main checkout as they were.
func TestDryRunWritesNothing(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	before := f.refsOf(f.proj)
	h := f.humanState()
	r := f.land(w.branch, "--task", "t1 task", "--dry-run")
	if r.exit != 0 || !strings.HasPrefix(r.last(), "DRY-RUN "+w.branch+": would merge") {
		t.Fatalf("land --dry-run: exit %d\n%s", r.exit, r.out)
	}
	if got := f.refsOf(f.proj); got != before {
		t.Errorf("refs changed:\n%s\nwant\n%s", got, before)
	}
	f.wantHumanSame(h)
	writeFile(t, filepath.Join(f.proj, "docs", "STATUS.md"), "# Status\n")
	r = f.run("scaffold-commit", "--dry-run", "--include", "docs/STATUS.md")
	if r.exit != 0 || !strings.HasPrefix(r.last(), "DRY-RUN scaffold: would commit") {
		t.Fatalf("scaffold-commit --dry-run: exit %d\n%s", r.exit, r.out)
	}
	if got := f.refsOf(f.proj); got != before {
		t.Errorf("scaffold-commit --dry-run changed refs")
	}
}

func TestBacklogInFlight(t *testing.T) {
	text := "# Backlog\n\n## Ready\n- not this. Branch: agent/no\n\n## In flight\n" +
		"- Add flag. Done when: tests pass. Branch: `agent/flag`.\n" +
		"- Long item that wraps\n  onto a second line. Branch: agent/wrap\n" +
		"- Read-only review, no branch\n\n## Waiting\n- later. Branch: agent/later\n"
	got := backlogInFlight(text)
	want := []string{"agent/flag", "agent/wrap", ""}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestOrderedJSONRoundTrip(t *testing.T) {
	in := `{"z": 1, "a": {"y": [true, null, "x<y"], "b": 2.50}, "m": "é"}`
	n, err := parseOrdered([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	n.set("landing", &jnode{obj: true})
	n.get("landing").set("branch", scalar("main"))
	got := string(n.encode())
	want := "{\n  \"z\": 1,\n  \"a\": {\n    \"y\": [\n      true,\n      null,\n      \"x<y\"\n    ],\n    \"b\": 2.50\n  },\n  \"m\": \"é\",\n  \"landing\": {\n    \"branch\": \"main\"\n  }\n}\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestTemplatePatternAndWords(t *testing.T) {
	re := templatePattern("- Specialists: <name> (<area>); <name> (<area>). Dispatch work.")
	if !re.MatchString("- Specialists: t1 (the fixture area). Dispatch work.") {
		t.Errorf("a one-specialist list did not match the list fill-in")
	}
	if re.MatchString("- Specialists: t1 (area). Dispatch all work.") {
		t.Errorf("changed text matched")
	}
	if got := words("14. **Publish docs.** Run `make docs`"); !reflect.DeepEqual(got, []string{"publish", "docs", "run", "make", "docs"}) {
		t.Errorf("words: %q", got)
	}
}

func TestFillItem(t *testing.T) {
	m := &migration{l: &lander{p: Project{Launcher: ".claude/scaffold-audit/scaffold-audit"}}, branch: "develop"}
	lines := []string{"- One landing owner runs `<audit> land <branch>` on <main branch>.", "  Session-start hook: <installed and observed / not installed: instruction-only>."}
	got, unanswered := m.fillItem(lines, "- old item. Session-start hook: installed and observed.")
	ok := len(unanswered) == 0
	want := []string{"- One landing owner runs `.claude/scaffold-audit/scaffold-audit land <branch>` on develop.", "  Session-start hook: installed and observed."}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("got %q %v", got, ok)
	}
	if _, unanswered := m.fillItem([]string{"- Tier: <tier>."}, "- something else entirely"); len(unanswered) == 0 {
		t.Errorf("an unanswerable fill-in was filled")
	}
}

// TestMigrateWritesMissingRunbook: a committing project that lists no landing runbook gets
// one from the template, listed in runbooks; a rerun changes nothing.
func TestMigrateWritesMissingRunbook(t *testing.T) {
	f := legacyFx(t, func(o *legacyOpts) {
		o.runbook = ""
		o.manifest = strings.Replace(o.manifest, `["docs/runbooks/landing.md"]`, `[]`, 1)
	})
	f.want(f.migrate(), "MIGRATED")
	rb := readFile(t, filepath.Join(f.proj, "docs", "runbooks", "landing.md"))
	if !strings.Contains(rb, "scaffold-audit land <branch>") {
		t.Errorf("runbook not written from the template:\n%s", rb)
	}
	if man := readManifest(f.proj, ".claude/scaffold.json"); runbookPath(man) != "docs/runbooks/landing.md" {
		t.Errorf("runbook not listed: %v", man["runbooks"])
	}
	f.want(f.migrate(), "NOTHING")
}

func TestDropLearnedSentence(t *testing.T) {
	item := "- Specialists: a (x). Dispatch work in an area to its specialist;\n  each reads docs/agents/<name>.md first. Pass the `Learned:` lines that hold up, each with\n  its section, to the landing owner. Have each `STALE` file refreshed.\n"
	got := dropLearnedSentence(item)
	want := "- Specialists: a (x). Dispatch work in an area to its specialist;\n  each reads docs/agents/<name>.md first. Have each `STALE` file refreshed.\n"
	if got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
	old := "  first. Pass the `Learned:` lines that hold up to the\n  landing owner; writers never edit knowledge files. Next."
	if got := dropLearnedSentence(old); got != "  first. Next." {
		t.Errorf("old wording: %q", got)
	}
}

// TestScaffoldCommitModesAndSnapshot: launchers and POSIX binaries are committed 100755
// whatever core.filemode says; a path dirty before the bootstrap (the snapshot) is left out
// with an ASK until --include; other staged work stays staged.
func TestScaffoldCommitModesAndSnapshot(t *testing.T) {
	f := newFx(t)
	f.adjust = func(p *Project) { p.AuditDir = ".claude/scaffold-audit" }
	git(t, f.proj, "config", "core.filemode", "false")
	// A human's edit to a scaffold file, before the bootstrap.
	writeFile(t, filepath.Join(f.proj, ".gitignore"), readFile(t, filepath.Join(f.proj, ".gitignore"))+"human-line/\n")
	writeFile(t, filepath.Join(f.proj, "notes.txt"), "staged by a human\n")
	git(t, f.proj, "add", "notes.txt")
	r, err := openRepo(context.Background(), f.proj)
	if err != nil {
		t.Fatal(err)
	}
	_ = testProject
	for rel, body := range map[string]string{
		".claude/scaffold-audit/scaffold-audit":                       "#!/bin/sh\n",
		".claude/scaffold-audit/scaffold-audit.cmd":                   "@echo off\n",
		".claude/scaffold-audit/bin/scaffold-audit-linux-amd64":       "elf\n",
		".claude/scaffold-audit/bin/scaffold-audit-windows-amd64.exe": "pe\n",
	} {
		writeFile(t, filepath.Join(f.proj, filepath.FromSlash(rel)), body)
	}
	for _, rel := range []string{".claude/scaffold-audit/scaffold-audit", ".claude/scaffold-audit/scaffold-audit.cmd", ".claude/scaffold-audit/bin/scaffold-audit-linux-amd64", ".claude/scaffold-audit/bin/scaffold-audit-windows-amd64.exe"} {
		r.recordWritten(rel) // as init records its copy of the audit folder
	}
	res := f.run("scaffold-commit")
	if !strings.HasPrefix(res.last(), "COMMITTED") {
		t.Fatalf("%s", res.out)
	}
	if !strings.Contains(res.out, "ASK PREEXISTING_CHANGE .gitignore") {
		t.Errorf("no ASK for the human's .gitignore edit:\n%s", res.out)
	}
	modes := git(t, f.proj, "ls-tree", "-r", "HEAD", "--", ".claude/scaffold-audit/", ".gitignore")
	for _, line := range strings.Split(modes, "\n") {
		switch {
		case strings.HasSuffix(line, "/scaffold-audit") || strings.HasSuffix(line, "-linux-amd64"):
			if !strings.HasPrefix(line, "100755 ") {
				t.Errorf("not executable: %s", line)
			}
		case strings.HasSuffix(line, ".cmd") || strings.HasSuffix(line, ".exe"):
			if !strings.HasPrefix(line, "100644 ") {
				t.Errorf("should not be executable: %s", line)
			}
		}
	}
	if !strings.Contains(git(t, f.proj, "diff", "HEAD", "--", ".gitignore"), "human-line/") {
		t.Errorf("the human's .gitignore edit was committed")
	}
	if got := git(t, f.proj, "diff", "--cached", "--name-only"); got != "notes.txt" {
		t.Errorf("staged files after scaffold-commit: %q, want notes.txt", got)
	}
	res = f.run("scaffold-commit", "--include", ".gitignore")
	if !strings.HasPrefix(res.last(), "COMMITTED") || !strings.Contains(git(t, f.proj, "show", "HEAD", "--", ".gitignore"), "human-line/") {
		t.Errorf("--include did not commit .gitignore:\n%s", res.out)
	}
}

// TestAbsentDraftsCommitted: a file created where nothing existed at init or migrate is the
// bootstrap's draft and goes in without --include; an edit to a file that existed is asked.
func TestAbsentDraftsCommitted(t *testing.T) {
	f := newFx(t)
	if _, err := os.Stat(filepath.Join(f.proj, ".claude", "agents")); err == nil {
		t.Skip("fixture already has .claude/agents")
	}
	r, err := openRepo(context.Background(), f.proj)
	if err != nil {
		t.Fatal(err)
	}
	r.recordAbsent(nil) // as init does before it writes
	writeFile(t, filepath.Join(f.proj, ".claude", "agents", "area.md"), "# area\n")
	f.appendFile(".gitignore", "human-line/\n")
	res := f.run("scaffold-commit")
	if !strings.HasPrefix(res.last(), "COMMITTED") || !strings.Contains(git(t, f.proj, "ls-tree", "-r", "--name-only", "HEAD"), ".claude/agents/area.md") {
		t.Fatalf("the drafted agent file was not committed:\n%s", res.out)
	}
	if !strings.Contains(res.out, "ASK PREEXISTING_CHANGE .gitignore") {
		t.Errorf("an edit to an existing file was not asked about:\n%s", res.out)
	}
	// After the commit the folder is no longer the bootstrap's: a later new file is asked.
	writeFile(t, filepath.Join(f.proj, ".claude", "agents", "later.md"), "# later\n")
	res = f.run("scaffold-commit")
	if !strings.Contains(res.out, "ASK PREEXISTING_CHANGE .claude/agents/later.md") {
		t.Errorf("a file added after the first scaffold-commit was not asked about:\n%s", res.out)
	}
}
