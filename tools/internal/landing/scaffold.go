package landing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

// ScaffoldSet derives the scaffold set (design 2.4) from the manifest and the instruction
// files the audit loads (entrypoint first, then its in-project imports). Paths are
// project-relative with forward slashes; an entry ending in "/" is a folder. Nothing is
// guessed: every entry is named by the manifest, the client's layout, or the queue.
func ScaffoldSet(root string, manifest map[string]any, client string, instructionFiles []string) []string {
	dot := ".claude"
	if client == "codex" {
		dot = ".codex"
	}
	set := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(strings.ReplaceAll(p, `\`, "/"))
		if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") || (len(p) > 1 && p[1] == ':') {
			return
		}
		dir := strings.HasSuffix(p, "/")
		p = path.Clean(p)
		if p == "." || p == ".." || strings.HasPrefix(p, "../") {
			return
		}
		if dir {
			p += "/"
		}
		set[p] = true
	}
	str := func(m map[string]any, key string) string {
		s, _ := m[key].(string)
		return s
	}
	add(dot + "/scaffold.json")
	for _, f := range instructionFiles {
		add(f)
	}
	add(".gitignore")
	add(dot + "/agents/")
	add(dot + "/scaffold-audit/")
	queue := worktrees.QueueBacklog
	status := "docs/STATUS.md"
	if manifest != nil {
		if s := str(manifest, "status_file"); s != "" {
			status = s
		}
		if rb, ok := manifest["runbooks"].([]any); ok {
			for _, r := range rb {
				if s, ok := r.(string); ok {
					add(s)
				}
			}
		}
		add(str(manifest, "harness_entrypoint"))
		if sec, ok := manifest["security"].(map[string]any); ok {
			add(str(sec, "runbook"))
		}
		if hook, ok := manifest["hook"].(map[string]any); ok {
			add(str(hook, "script"))
			if client == "codex" {
				add(".codex/hooks.json")
			} else {
				add(".claude/settings.json")
			}
		}
		if d := str(manifest, "knowledge_dir"); d != "" {
			add(d + "/")
		}
		if q := str(manifest, "work_queue"); q != "" {
			queue = q
		}
	}
	add(status)
	// The client's hook file once it registers the session-start sweep (hooks install), so a
	// fresh clone and every teammate get the hook too.
	settings := ".claude/settings.json"
	if client == "codex" {
		settings = ".codex/hooks.json"
	}
	if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(settings))); err == nil && strings.Contains(string(data), " "+sweepHookArgs) {
		add(settings)
	}
	if queue == worktrees.QueueBoard {
		add(worktrees.BoardDir + "/")
	} else {
		add(worktrees.BacklogFile)
	}
	var out []string
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// runScaffoldCommit is `scaffold-commit [--exclude <path>]... [--include <path>]... [--push] [--dry-run]`: one
// commit, by path, of every scaffold-set file that is untracked or modified.
func runScaffoldCommit(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	var excludes, includes []string
	push, dry := false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--push":
			push = true
		case a == "--dry-run":
			dry = true
		case a == "--exclude" || strings.HasPrefix(a, "--exclude=") || a == "--include" || strings.HasPrefix(a, "--include="):
			name, v, inline := strings.Cut(a, "=")
			if !inline {
				if i+1 >= len(args) {
					return usage(o, name+" needs a path")
				}
				i++
				v = args[i]
			}
			v = path.Clean(strings.ReplaceAll(v, `\`, "/"))
			if name == "--exclude" {
				excludes = append(excludes, v)
			} else {
				includes = append(includes, v)
			}
		default:
			return usage(o, "unexpected argument "+a)
		}
	}
	const subject = "scaffold"
	if v, found, err := gitVersion(ctx); err != nil || versionBelow(v, minGit) {
		return o.stop("GIT_TOO_OLD", subject, "found git "+found, actTellUser, "git 2.38 or newer is needed")
	}
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return o.stop("CONFIG_INVALID", subject, err.Error(), actRepair, "run it from the project, or fix --root")
	}
	cfg, cerr := loadConfig(p, r.main, false)
	if cerr != nil {
		return o.stop(cerr.code, subject, cerr.detail, actRepair, "fix the manifest landing object or the Operating model's answers with a project-bootstrap targeted repair")
	}
	if !cfg.committing {
		return o.stop("CONFIG_AUTHORIZATION", subject, "Committing: is not authorized", actAskUser, "the scaffold stays uncommitted until the user authorizes commits")
	}
	if p.ScaffoldPaths == nil {
		return o.stop("INTERNAL", subject, "no scaffold set reader", actTellUser, "report this output")
	}
	set, err := p.ScaffoldPaths()
	if err != nil {
		return o.stop("CONFIG_INVALID", subject, err.Error(), actRepair, "fix the manifest")
	}
	l := &lander{ctx: ctx, p: p, o: o, r: r, cfg: cfg, opt: landOpts{branch: subject}}
	if !dry {
		lock, stale, err := takeLock(r.common, "scaffold-commit", cfg.harnessTimeout+lockGrace, time.Now())
		var locked *errLocked
		if errors.As(err, &locked) {
			return o.stop("LOCKED", subject, locked.Error(), actRetry, "another land or sweep is running; rerun when it ends")
		}
		if err != nil {
			return o.stop("INTERNAL", subject, err.Error(), actTellUser, "report this output")
		}
		defer lock.release()
		if stale != nil {
			o.note("LOCK_STALE", "took over a stale lock (pid %d on %s, started %s)", stale.PID, stale.Host, stale.Start)
		}
	}
	if code, stopped := l.checkMain(); stopped {
		return code
	}
	// The sweep's own classifier: what it reports SCAFFOLD_CHANGED is asked here, and what it
	// reports SCAFFOLD_UNCOMMITTED is committed.
	changes, err := r.scaffoldChanges(set, includes, p.AuditDir, !dry)
	if err != nil {
		return o.stop("INTERNAL", subject, err.Error(), actTellUser, "report this output")
	}
	var paths, partial, preexisting, repairs []string
	for _, c := range changes {
		e := c.statusEntry
		if excluded(e.path, excludes) {
			continue
		}
		if !c.own {
			// Not what a landing tool wrote: a human's or the orchestrator's edit, committed only on
			// a yes. The work queue is the exception, committed as land commits it.
			preexisting = append(preexisting, e.path)
			continue
		}
		if e.kind == 'u' {
			return o.stop("MAIN_BUSY", subject, e.path+" is unmerged", actAskUser, "the user resolves the conflict, then rerun")
		}
		if e.staged() && e.unstaged() && !c.repair {
			partial = append(partial, e.path)
			continue
		}
		if c.repair {
			repairs = append(repairs, e.path)
		}
		paths = append(paths, e.path)
		if e.orig != "" && !excluded(e.orig, excludes) {
			paths = append(paths, e.orig)
		}
	}
	if len(partial) > 0 {
		o.indented(partial)
		return o.stop("PATH_PARTIALLY_STAGED", subject, "these scaffold files are staged with content that differs from the working tree (listed above)", actAskUser,
			"ask the user whether the staged or the working copy is the one to commit, or pass --exclude for each")
	}
	for _, pth := range preexisting {
		o.ask("PREEXISTING_CHANGE", "%s changed, and not by a landing tool, so it is left out", pth)
		o.next(actAskUser, "ask the user to commit it themselves, or to say it may go with the scaffold (then rerun with --include "+pth+")")
	}
	// Committed launchers or binaries recorded without the executable bit get it now.
	for _, fix := range l.modeFixes(p.AuditDir) {
		if !containsPath(paths, fix) {
			paths = append(paths, fix)
		}
		if !containsPath(repairs, fix) {
			repairs = append(repairs, fix)
		}
	}
	if len(paths) == 0 {
		o.line("NOTHING")
		return 0
	}
	sort.Strings(paths)
	for _, pth := range paths {
		o.step("path", "%s", pth)
	}
	sort.Strings(repairs)
	for _, pth := range repairs {
		o.step("mode", "%s 100644 to 100755: the executable bit a POSIX checkout needs", pth)
	}
	if dry {
		o.line(fmt.Sprintf("DRY-RUN scaffold: would commit %d paths; nothing was written", len(paths)))
		return 0
	}
	commit, changed, err := l.commitScaffold(paths, p.AuditDir, message("Bootstrap scaffold", "", trailer(kindScaffold)))
	if err != nil {
		return o.stop("COMMIT_FAILED", subject, err.Error(), actAskUser, "a commit hook or the index refused the commit; look at the main checkout, then rerun")
	}
	if commit == "" {
		o.line("NOTHING")
		return 0
	}
	// Committed content counts as recorded from now on; a change no tool records is asked.
	r.recordWritten(paths...)
	r.forgetAbsent(paths)
	sha := commit
	if push && cfg.pushing && r.hasRemote(remote) {
		l.mbRef = "refs/heads/" + cfg.branch
		l.oRef = "refs/remotes/" + remote + "/" + cfg.branch
		l.cl = classifier{r: r, knowledgeDir: cfg.knowledgeDir, scaffold: set}
		l.pushOwn(true)
	}
	o.line(fmt.Sprintf("COMMITTED %s %d paths", short(sha), len(changed)))
	return 0
}

func excluded(p string, excludes []string) bool {
	for _, x := range excludes {
		if p == x || strings.HasPrefix(p, x+"/") {
			return true
		}
	}
	return false
}

// pushOwn pushes local main when every commit origin lacks is the tools' own. Anything else,
// and any failure, is only a NOTE: the next land pushes it. fetch refreshes origin first; the
// sweep has already fetched.
func (l *lander) pushOwn(fetch bool) {
	if fetch {
		if res := l.r.write("fetch", "--no-tags", remote, "+"+l.mbRef+":"+l.oRef); !res.ok() {
			l.o.note("PUSH_SKIPPED", "git fetch failed (%s); the next land pushes", res.detail())
			return
		}
	}
	if bad, err := l.cl.foreign(l.oRef, l.mbRef); err != nil || len(bad) > 0 {
		l.o.note("PUSH_SKIPPED", "local %s holds commits no tool made; the next land stops on them", l.cfg.branch)
		return
	}
	if !l.r.isAncestor(l.oRef, l.mbRef) {
		l.o.note("PUSH_SKIPPED", "origin/%s has commits local %s lacks; the next land merges and pushes", l.cfg.branch, l.cfg.branch)
		return
	}
	res := l.r.write("push", "--porcelain", remote, l.mbRef+":"+l.mbRef)
	if !res.ok() {
		if pushRejected(res.stdout) {
			l.o.note("PUSH_REJECTED", "origin refused the push (%s); the next land rebuilds and pushes", res.detail())
		} else {
			l.o.note("PUSH_SKIPPED", "git push failed (%s); the next land pushes", res.detail())
		}
		return
	}
	l.o.step("push", "%s pushed to %s", l.cfg.branch, remote)
}
