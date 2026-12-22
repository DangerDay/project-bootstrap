package landing

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// The probes turn bootstrap's throwaway-worktree proofs into commands. Each makes its own
// detached worktree under .worktrees/, and removes it (and any probe branch) before it ends.

// runProbe is `probe hygiene --fail-file PATH [--fail-content TEXT] | probe build-dirty |
// probe sandbox`.
func runProbe(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	if len(args) == 0 {
		return usage(o, "probe needs hygiene, build-dirty, or sandbox")
	}
	kind := args[0]
	var flags map[string]string
	var err error
	switch kind {
	case "hygiene":
		flags, err = parseFlags(args[1:], map[string]bool{"--fail-file": true, "--fail-content": true}, nil)
		if err == nil && flags["--fail-file"] == "" {
			err = fmt.Errorf("probe hygiene needs --fail-file PATH: a file whose presence fails the harness")
		}
	case "build-dirty", "sandbox":
		flags, err = parseFlags(args[1:], nil, nil)
	default:
		return usage(o, "probe needs hygiene, build-dirty, or sandbox")
	}
	if err != nil {
		return usage(o, err.Error())
	}
	subject := "probe " + kind
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return o.stop("CONFIG_INVALID", subject, err.Error(), actRepair, "run it from the project, or fix --root")
	}
	l := &lander{ctx: ctx, p: p, o: o, r: r}
	cfg := config{shell: defaultShell(), harnessTimeout: defaultHarnessTimeout}
	if c, cerr := loadConfig(p, r.main, kind != "sandbox"); cerr == nil {
		cfg = c
	} else if kind != "sandbox" {
		// The probes need only the harness; a project mid-bootstrap may have no landing object.
		man := manifestOf(p, r)
		h, _ := man["harness_command"].(string)
		if strings.TrimSpace(h) == "" || fillIn.MatchString(h) {
			return o.stop("CONFIG_INVALID", subject, "harness_command is not set", actRepair, "set harness_command in "+p.ManifestRel+", then rerun")
		}
		cfg.harness = strings.TrimSpace(h)
		if shellFor(cfg.harness) == "sh" {
			cfg.shell = "sh"
		}
	}
	l.cfg = cfg
	result := func(verdict string, code int) int {
		o.line(fmt.Sprintf("PROBE %s: %s", kind, verdict))
		return code
	}
	if !r.read("check-ignore", "-q", "--no-index", worktreesDir+"/x").ok() {
		o.next(actRepair, "add "+worktreesDir+"/ to the root .gitignore, then rerun")
		return result("FAIL NOT_IGNORED", 1)
	}
	probe := filepath.Join(r.main, worktreesDir, fmt.Sprintf("agent-probe-%d", os.Getpid()))
	branch := ""
	defer func() {
		r.write("worktree", "remove", "--force", probe)
		r.write("worktree", "prune")
		pruneTestDBs(ctx, r, o)
		if branch != "" {
			if sha := r.revParse("refs/heads/" + branch); sha != "" {
				r.write("update-ref", "-d", "refs/heads/"+branch, sha)
			}
		}
	}()
	switch kind {
	case "sandbox":
		branch = fmt.Sprintf("agent/probe-%d", os.Getpid())
		res := r.write("worktree", "add", "-b", branch, probe, "HEAD")
		if !res.ok() {
			o.note("SANDBOX_GIT_WRITE", "git worktree add failed (%s)", res.detail())
			o.next(actDecide, "writers cannot make worktrees here: set landing.worktrees to in-place and use the No worktrees Writers item")
			return result("BLOCKED", 1)
		}
		f := filepath.Join(probe, "agent-probe.txt")
		if err := os.WriteFile(f, []byte("probe\n"), 0o644); err != nil {
			o.note("SANDBOX_FILE_WRITE", "%v", err)
			o.next(actDecide, "writers cannot write in a worktree here: set landing.worktrees to in-place")
			return result("BLOCKED", 1)
		}
		r.in(probe, false, "add", "--", "agent-probe.txt")
		if res := r.in(probe, false, "-c", "user.name=agent-probe", "-c", "user.email=agent-probe@invalid", "commit", "-q", "--no-verify", "-m", "agent probe"); !res.ok() {
			o.note("SANDBOX_GIT_WRITE", "git commit in the probe worktree failed (%s)", res.detail())
			o.next(actDecide, "writers cannot commit in a worktree here: set landing.worktrees to in-place and use the No worktrees Writers item")
			return result("BLOCKED", 1)
		}
		return result("WORKTREES OK", 0)
	}
	if res := r.write("worktree", "add", "--detach", probe, "HEAD"); !res.ok() {
		return o.stop("INTERNAL", subject, "git worktree add failed ("+res.detail()+")", actTellUser, "report this output")
	}
	if r.read("cat-file", "-e", "HEAD:.gitmodules").ok() {
		r.in(probe, false, "submodule", "update", "--init", "--recursive")
	}
	harness := func(dir, label string) (harnessResult, error) {
		o.step("test", "%s in %s", cfg.harness, filepath.ToSlash(dir))
		return harnessIn(ctx, r, cfg, dir, label, false)
	}
	if kind == "build-dirty" {
		hr, err := harness(probe, "probe-build")
		if err != nil {
			return o.stop("INTERNAL", subject, "the harness could not run: "+err.Error(), actTellUser, "report this output")
		}
		if !hr.passed {
			o.note("PROBE_HARNESS_FAILED", "the harness exited %d in the probe worktree; log %s", hr.exit, filepath.ToSlash(hr.log))
			o.next(actDecide, "a fresh worktree may lack dependencies; the dirt below is still what the run wrote")
		}
		entries, _ := l.r.status(probe, true)
		var dirt []string
		for _, e := range entries {
			if e.kind != '!' && !strings.HasPrefix(e.path, ".worktrees/") {
				dirt = append(dirt, e.path)
			}
		}
		if len(dirt) == 0 {
			return result("CLEAN", 0)
		}
		o.note("BUILD_DIRTIES", "%s", strings.Join(dirt, " "))
		o.next(actDecide, "builds must write only ignored paths: ignore these, or move the output; record a landmine until then")
		return result("DIRTY", 1)
	}

	// hygiene: a baseline in main, the fail file failing in the probe, then main again with
	// the probe present: tools must not see into .worktrees/.
	for _, d := range []string{".scratch/", ".claude/worktrees/"} {
		if d == ".claude/worktrees/" && p.Client != "claude" {
			continue
		}
		if !r.read("check-ignore", "-q", "--no-index", d+"x").ok() {
			o.next(actRepair, "add "+d+" to the root .gitignore, then rerun")
			return result("FAIL NOT_IGNORED", 1)
		}
	}
	base, err := harness(r.main, "probe-baseline")
	if err != nil {
		return o.stop("INTERNAL", subject, "the harness could not run: "+err.Error(), actTellUser, "report this output")
	}
	if !base.passed {
		o.indented(base.tail)
		o.next(actDecide, "the harness fails in the main checkout without the probe; fix the baseline first (log "+filepath.ToSlash(base.log)+")")
		return result("FAIL BASELINE_FAILED", 1)
	}
	rel := path.Clean(strings.ReplaceAll(flags["--fail-file"], `\`, "/"))
	if strings.HasPrefix(rel, "../") || rel == ".." || strings.HasPrefix(rel, "/") {
		return usage(o, "--fail-file must be a path inside the project")
	}
	content := flags["--fail-content"]
	if content == "" {
		content = "agent probe: this file must make the harness fail\n"
	}
	fail := filepath.Join(probe, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(fail), 0o755)
	if err := os.WriteFile(fail, []byte(content), 0o644); err != nil {
		return o.stop("INTERNAL", subject, err.Error(), actTellUser, "report this output")
	}
	inProbe, err := harness(probe, "probe-break")
	if err != nil {
		return o.stop("INTERNAL", subject, "the harness could not run: "+err.Error(), actTellUser, "report this output")
	}
	if inProbe.passed {
		o.next(actDecide, "the harness passed with "+rel+" in the probe worktree, so the probe proves nothing; pick a file that breaks it")
		return result("FAIL PROBE_NOT_FAILING", 1)
	}
	if entries, err := l.r.status(r.main, true, worktreesDir); err == nil && len(entries) > 0 {
		o.next(actRepair, "git status in the main checkout shows the probe; ignore "+worktreesDir+"/")
		return result("FAIL STATUS_SEES_WORKTREES", 1)
	}
	again, err := harness(r.main, "probe-main")
	if err != nil {
		return o.stop("INTERNAL", subject, "the harness could not run: "+err.Error(), actTellUser, "report this output")
	}
	if !again.passed {
		o.indented(again.tail)
		o.next(actRepair, "a tool the harness runs reads into "+worktreesDir+"/; exclude it there (orchestration.md, Parallel work and landing), then rerun")
		return result("FAIL HARNESS_SEES_WORKTREES", 1)
	}
	return result("PASS", 0)
}

// defaultShell is landing.shell's default on this machine.
func defaultShell() string {
	if os.PathSeparator == '\\' {
		return "cmd"
	}
	return "sh"
}
