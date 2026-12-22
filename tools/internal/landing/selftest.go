package landing

// The landing commands' controls, run by both audits' selftest and by go test from the same
// table (cases.go). Each case gets a copy of one seeded template, built once per run:
// remote.git (bare, main), proj (the clone the commands act on), and mate (a teammate's clone
// on another machine). Commands run through Run with the audit's own Project adapter, so the
// shipped binary's in-process entry is what is tested. Git is isolated for the run: HOME and
// GIT_CONFIG_GLOBAL point into the temporary folder, system config is off, and author and
// committer are fixed.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Case is one control: Run sets the fixture up and returns the command's arguments, as Run
// takes them ("land", "worktrees-new", ...). Want is how the result line (the last) starts,
// "" for a command with none (render), and Lines are lines that must also appear, each by its
// start ("NOTE LOCK_STALE"). Has is text the result line must contain, and NoLines are line
// starts that must not appear. Client limits a case to one client's adapter, and Templates to
// an adapter that carries the bootstrap templates (both audits do; go test's in-package
// adapter does not). Alone marks a case that changes the process (PATH), run after the
// others, one at a time.
type Case struct {
	Name      string
	Want      string
	Has       string
	Lines     []string
	NoLines   []string
	Client    string
	Templates bool
	Alone     bool
	Run       func(f *Fixture) []string
	// Check, when set, inspects the command's output and the fixture after the command (and
	// f.after) ran; a non-empty return fails the case with that reason.
	Check func(f *Fixture, out string) string
}

// Fixture is one case's copy of the template. Manifest is what the commands read, in memory;
// Committing and Pushing are the Operating model's answers, both authorized as the fixture's
// instruction files say, unless a case changes one.
type Fixture struct {
	Dir, Remote, Proj, Mate string
	Manifest                map[string]any
	Committing, Pushing     bool
	hooks                   hooks
	project                 func(root string) Project
	after                   []func() // run once the command has, in order
	root                    string   // the folder the command acts on; "" is Proj
	adjust                  func(p *Project)
	err                     error
}

// fail records the first setup error; the case then fails with it.
func (f *Fixture) fail(format string, a ...any) {
	if f.err == nil {
		f.err = fmt.Errorf(format, a...)
	}
}

// git runs git -C dir and returns stdout trimmed; a failure is recorded.
func (f *Fixture) git(dir string, args ...string) string {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Run(); err != nil {
		f.fail("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(se.String()))
	}
	return strings.TrimSpace(so.String())
}

// write writes text at rel inside dir, making folders.
func (f *Fixture) write(dir, rel, text string) {
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.fail("%v", err)
		return
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		f.fail("%v", err)
	}
}

func (f *Fixture) read(dir, rel string) string {
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		f.fail("%v", err)
	}
	return string(b)
}

// landing is the manifest's landing object, for a case to change.
func (f *Fixture) landing() map[string]any { return f.Manifest["landing"].(map[string]any) }

// worktree is a writer's worktree from origin's main with one task commit (a.txt changed and
// a new file): Claude isolation's shape, branch worktree-agent-<name> under .claude/worktrees.
func (f *Fixture) worktree(name string) string {
	return f.worktreeAt("worktree-agent-"+name, ".claude/worktrees/agent-"+name, name)
}

// worktreeAt is worktree with a chosen branch and project-relative path.
func (f *Fixture) worktreeAt(branch, rel, name string) string {
	dir := f.wtDir(rel)
	f.git(f.Proj, "worktree", "add", "-q", "-b", branch, dir, "origin/main")
	f.write(dir, "a.txt", "v2 from "+name+"\n")
	f.write(dir, name+"-new.txt", "new\n")
	f.commitAll(dir, "task "+name)
	return branch
}

func (f *Fixture) wtDir(rel string) string { return filepath.Join(f.Proj, filepath.FromSlash(rel)) }

func (f *Fixture) commitAll(dir, subject string) string {
	f.git(dir, "add", "-A")
	f.git(dir, "commit", "-q", "-m", subject)
	return f.git(dir, "rev-parse", "HEAD")
}

// matePush is a teammate's commit of rel pushed from the other clone.
func (f *Fixture) matePush(rel, text string) string {
	f.git(f.Mate, "pull", "-q", "--ff-only")
	f.write(f.Mate, rel, text)
	return f.matePushAll("teammate: " + rel)
}

func (f *Fixture) matePushAll(subject string) string {
	sha := f.commitAll(f.Mate, subject)
	f.git(f.Mate, "push", "-q", "origin", "main")
	return sha
}

// ownCommit commits rel on local main the way land's queue commit does, so it is the tools'
// own and not foreign.
func (f *Fixture) ownCommit(rel, text string) {
	f.write(f.Proj, rel, text)
	f.git(f.Proj, "commit", "-q", "-m", legacyBacklog, "--trailer", "Agent-Land=queue", "--", rel)
}

// lock writes the landing lock as another process holding it would.
func (f *Fixture) lock(pid int, start time.Time) {
	host, _ := os.Hostname()
	data, _ := json.Marshal(lockInfo{PID: pid, Host: host, Command: "land other", Start: start.UTC().Format(time.RFC3339)})
	f.write(filepath.Join(f.Proj, ".git"), lockFile, string(data)+"\n")
}

// board writes a board whose card 1 is In flight on branch, as agent-kanban keeps it, and
// switches the project to the board queue. The board launcher is the hook's: exit is what it
// returns for every command.
func (f *Fixture) board(branch string, exit int) {
	f.Manifest["work_queue"] = "agent-kanban"
	f.write(f.Proj, ".agent-kanban/board.json", `{"schema": 1, "lanes": {"in_flight": [1]}}`+"\n")
	f.write(f.Proj, ".agent-kanban/cards/0001.json", `{"id": 1, "branch": "`+branch+`"}`+"\n")
	f.hooks.board = func(string, []string) (string, int) { return "board says no", exit }
}

// run runs one command through the adapter with this case's manifest, answers, and hooks,
// and returns its output and exit status.
func (f *Fixture) run(args ...string) (string, int) {
	root := f.Proj
	if f.root != "" {
		root = f.root
	}
	p := f.project(root)
	if f.root == "" {
		p.Manifest = f.Manifest
	}
	p.hooks = f.hooks
	if f.adjust != nil {
		f.adjust(&p)
	}
	if !f.Committing || !f.Pushing {
		answers := map[string]bool{"Committing": f.Committing, "Pushing": f.Pushing}
		p.Authorization = func(label string) (bool, bool, string) { return answers[label], !answers[label], "the fixture" }
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var out bytes.Buffer
	code := Run(ctx, p, args, &out)
	return out.String(), code
}

// The seeded template's files. verify.sh fails when a top-level .txt file says FAIL.
var selftestSeed = map[string]string{
	"a.txt":             "v1\n",
	"b.txt":             "b1\n",
	"notes.txt":         "n1\n",
	"verify.sh":         "#!/bin/sh\nif grep -l FAIL *.txt >/dev/null 2>&1; then echo FAIL; exit 1; fi; echo PASS\n",
	"docs/BACKLOG.md":   "# Backlog\n\n## In flight\n- t1\n",
	"docs/agents/t1.md": "# t1: the fixture area\n\nOwns: `a.txt`\n\n## Map\n\n- `a.txt`: the value.\n\n## Invariants\n\n## Landmines\n\n## Verify\n\n- `sh verify.sh`: the whole fixture.\n",
	".gitignore":        ".claude/worktrees/\n.worktrees/\n.scratch/\n.env\n",
	"CLAUDE.md":         "# fixture\n\n## Operating model\n\n- Committing: authorized\n- Pushing: authorized\n",
	"AGENTS.md":         "# fixture\n\n## Operating model\n\n- Committing: authorized\n- Pushing: authorized\n",
}

func selftestManifest() map[string]any {
	return map[string]any{
		"harness_command": "sh verify.sh",
		"work_queue":      "backlog",
		"knowledge_dir":   "docs/agents",
		"runbooks":        []any{},
		"landing":         map[string]any{"branch": "main", "shell": "sh", "harness_timeout": "120s"},
	}
}

// buildTemplate seeds dir with remote.git, proj, and mate.
func buildTemplate(dir string) error {
	f := &Fixture{}
	remote, sd := filepath.Join(dir, "remote.git"), filepath.Join(dir, "seed")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f.git(dir, "init", "-q", "--bare", "-b", "main", remote)
	f.git(dir, "clone", "-q", remote, sd)
	for rel, text := range selftestSeed {
		f.write(sd, rel, text)
	}
	m, _ := json.MarshalIndent(selftestManifest(), "", "  ")
	f.write(sd, ".claude/scaffold.json", string(m)+"\n")
	f.write(sd, ".codex/scaffold.json", string(m)+"\n")
	f.git(sd, "add", "-A")
	f.git(sd, "commit", "-q", "-m", "init")
	f.git(sd, "push", "-q", "origin", "main")
	f.git(dir, "clone", "-q", remote, filepath.Join(dir, "proj"))
	f.git(dir, "clone", "-q", remote, filepath.Join(dir, "mate"))
	f.git(filepath.Join(dir, "proj"), "remote", "set-head", "origin", "main")
	return f.err
}

// copyDir copies the tree at src to dst, keeping file modes.
func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, info.Mode().Perm())
	})
}

// isolateGit points git's global config and HOME into dir and fixes the identity, returning
// what puts the environment back.
func isolateGit(dir string) (func(), error) {
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		return nil, err
	}
	global := filepath.Join(home, ".gitconfig")
	cfg := "[user]\n\tname = t\n\temail = t@x\n[init]\n\tdefaultBranch = main\n[core]\n\tautocrlf = false\n" +
		"[protocol \"file\"]\n\tallow = always\n[advice]\n\tdetachedHead = false\n[commit]\n\tgpgsign = false\n" +
		"[safe]\n\tdirectory = *\n"
	if err := os.WriteFile(global, []byte(cfg), 0o644); err != nil {
		return nil, err
	}
	set := map[string]string{
		"HOME": home, "USERPROFILE": home, "GIT_CONFIG_GLOBAL": global, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@x", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@x",
		"GIT_TERMINAL_PROMPT": "0", "GIT_CEILING_DIRECTORIES": dir, "LANG": "C", "AGENT_KANBAN_NO_SERVER": "1",
	}
	unset := []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
		"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "XDG_CONFIG_HOME", "AGENT_LAND", "LANGUAGE", "LC_ALL"}
	type saved struct {
		value string
		had   bool
	}
	old := map[string]saved{}
	for k := range set {
		v, had := os.LookupEnv(k)
		old[k] = saved{v, had}
	}
	for _, k := range unset {
		v, had := os.LookupEnv(k)
		old[k] = saved{v, had}
	}
	for k, v := range set {
		os.Setenv(k, v)
	}
	for _, k := range unset {
		os.Unsetenv(k)
	}
	return func() {
		for k, s := range old {
			if s.had {
				os.Setenv(k, s.value)
			} else {
				os.Unsetenv(k)
			}
		}
	}, nil
}

// Selftest runs Cases against fresh copies of the template through project, the audit's
// adapter, printing one line per case. It returns the number that failed.
func Selftest(stdout io.Writer, project func(root string) Project) int {
	return selftest(stdout, project, selftestOpts{})
}

// selftestOpts tune a run for go test. onFail gets each failing case's name and explanation
// (what was wrong, the result line, exit, command, full output, and how long it took).
// shared is a run beside other tests in the same process: it leaves the process environment
// and package settings alone (TestMain has isolated git already) and skips Alone cases.
// alone runs only the Alone cases.
type selftestOpts struct {
	onFail        func(name, why string)
	shared, alone bool
}

func selftest(stdout io.Writer, project func(root string) Project, opts selftestOpts) int {
	onFail := opts.onFail
	const label = "landing commands"
	if _, err := exec.LookPath("git"); err != nil {
		fmt.Fprintf(stdout, "ok   %-58s not exercised: git not available\n", label)
		return 0
	}
	tmp, err := os.MkdirTemp("", "landing-selftest-")
	if err != nil {
		fmt.Fprintf(stdout, "FAIL %s: %v\n", label, err)
		return 1
	}
	defer os.RemoveAll(tmp)
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	if !opts.shared {
		restore, err := isolateGit(tmp)
		if err != nil {
			fmt.Fprintf(stdout, "FAIL %s: %v\n", label, err)
			return 1
		}
		defer restore()
		// An index.lock case waits out land's retries; a short wait keeps the run quick.
		tries, wait := mainLockTries, mainLockWait
		mainLockTries, mainLockWait = 2, 50*time.Millisecond
		defer func() { mainLockTries, mainLockWait = tries, wait }()
	}

	template := filepath.Join(tmp, "template")
	if err := buildTemplate(template); err != nil {
		fmt.Fprintf(stdout, "FAIL %s: building the fixture: %v\n", label, err)
		return 1
	}
	sample := project(filepath.Join(template, "proj"))
	cases := Cases()
	failures := make([]string, len(cases))
	skipped := make([]bool, len(cases))
	run := func(i int) {
		c := cases[i]
		if (c.Client != "" && c.Client != sample.Client) || (c.Templates && sample.OperatingTemplate == "") ||
			(opts.shared && c.Alone) || (opts.alone && !c.Alone) {
			skipped[i] = true
			return
		}
		start := time.Now()
		if why := runCase(filepath.Join(tmp, fmt.Sprint(i)), template, c, project); why != "" {
			failures[i] = fmt.Sprintf("%s\ntook: %s", why, time.Since(start).Round(time.Millisecond))
		}
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				run(i)
			}
		}()
	}
	for i, c := range cases {
		if !c.Alone {
			jobs <- i
		}
	}
	close(jobs)
	wg.Wait()
	for i, c := range cases {
		if c.Alone {
			run(i)
		}
	}
	failed, ran := 0, 0
	for i, c := range cases {
		if skipped[i] {
			continue
		}
		ran++
		if failures[i] == "" {
			fmt.Fprintf(stdout, "ok   landing: %s\n", c.Name)
			continue
		}
		failed++
		fmt.Fprintf(stdout, "FAIL landing: %s\n%s\n", c.Name, indentLines(failures[i]))
		if onFail != nil {
			onFail(c.Name, failures[i])
		}
	}
	fmt.Fprintf(stdout, "%d landing cases, %d failed\n", ran, failed)
	return failed
}

// runCase copies the template to dir, runs c there, and returns "" when it holds, else why not.
func runCase(dir, template string, c Case, project func(root string) Project) string {
	for _, part := range []string{"remote.git", "proj", "mate"} {
		if err := copyDir(filepath.Join(template, part), filepath.Join(dir, part)); err != nil {
			return "copying the fixture: " + err.Error()
		}
	}
	f := &Fixture{Dir: dir, Remote: filepath.Join(dir, "remote.git"), Proj: filepath.Join(dir, "proj"), Mate: filepath.Join(dir, "mate"),
		Manifest: selftestManifest(), Committing: true, Pushing: true, project: project}
	f.git(f.Proj, "remote", "set-url", "origin", f.Remote)
	f.git(f.Mate, "remote", "set-url", "origin", f.Remote)
	if f.err != nil {
		return "setup: " + f.err.Error()
	}
	args := c.Run(f)
	if f.err != nil {
		return "setup: " + f.err.Error()
	}
	out, code := f.run(args...)
	for _, fn := range f.after {
		fn()
	}
	if f.err != nil {
		return "a hook: " + f.err.Error() + "\n" + out
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(out, "\r\n", "\n"), "\n"), "\n")
	last := lines[len(lines)-1]
	var why []string
	if c.Want != "" && !startsWith(last, c.Want) {
		why = append(why, fmt.Sprintf("result %q, want %s (exit %d)", last, c.Want, code))
	}
	for _, want := range c.Lines {
		found := false
		for _, l := range lines {
			found = found || startsWith(l, want)
		}
		if !found {
			why = append(why, "no line "+want)
		}
	}
	if c.Has != "" && !strings.Contains(last, c.Has) {
		why = append(why, fmt.Sprintf("result line lacks %q", c.Has))
	}
	for _, unwanted := range c.NoLines {
		for _, l := range lines {
			if startsWith(l, unwanted) {
				why = append(why, "unexpected line "+l)
			}
		}
	}
	if c.Check != nil {
		if s := c.Check(f, out); s != "" {
			why = append(why, s)
		}
	}
	if len(why) == 0 {
		return ""
	}
	return strings.Join(why, "; ") + fmt.Sprintf("\nresult line: %s\nexit: %d\ncommand: %s\noutput:\n%s", last, code, strings.Join(args, " "), out)
}

// startsWith: line is want, or want followed by a space, a colon, or a comma.
func startsWith(line, want string) bool {
	if !strings.HasPrefix(line, want) {
		return false
	}
	rest := line[len(want):]
	return rest == "" || rest[0] == ' ' || rest[0] == ':' || rest[0] == ','
}

func indentLines(s string) string {
	return "    " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n    ")
}
