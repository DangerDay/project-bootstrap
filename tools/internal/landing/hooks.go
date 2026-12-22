package landing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// runHooksInstall is `hooks install --sweep|--check [--dry-run]`. --check adds the SubagentStop
// entry that checks a finishing writer's worktree. --sweep puts the one session-start sweep
// entry into the client's hook file, keeping every other key and hook. An old worktrees entry
// becomes the sweep and an old knowledge entry goes, as migrate does them; a sweep entry
// already there is left alone.
func runHooksInstall(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	flags, err := parseFlags(args, nil, map[string]bool{"--sweep": true, "--check": true, "--dry-run": true})
	if err != nil {
		return usage(o, err.Error())
	}
	check := flags["--check"] == "yes"
	if check == (flags["--sweep"] == "yes") {
		return usage(o, "hooks install takes --sweep or --check, one per run")
	}
	dry := flags["--dry-run"] == "yes"
	const subject = "hooks"
	if p.SettingsRel == "" || (check && p.CheckCommand == "") || (!check && p.HookCommand == "") {
		return o.stop("INTERNAL", subject, "no hook file or command for this client", actTellUser, "report this output")
	}
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return o.stop("CONFIG_INVALID", subject, err.Error(), actRepair, "run it from the project, or fix --root")
	}
	if !dry {
		lock, stale, err := takeLock(r.common, "hooks install", defaultHarnessTimeout+lockGrace, time.Now())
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
	abs := filepath.Join(r.main, filepath.FromSlash(p.SettingsRel))
	ownable := r.ownable(p.SettingsRel)
	data, err := os.ReadFile(abs)
	root := &jnode{obj: true}
	if err == nil {
		root, err = parseOrdered(data)
		if err != nil || !root.obj {
			return o.stop("SETTINGS_INVALID", subject, p.SettingsRel+" is not a JSON object", actAskUser, "ask the user to fix the file, then rerun")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return o.stop("SETTINGS_INVALID", subject, p.SettingsRel+": "+err.Error(), actAskUser, "ask the user to fix the file, then rerun")
	}
	changed := false
	if check {
		cfg, cerr := loadConfig(p, r.main, true)
		if cerr != nil {
			return o.stop(cerr.code, subject, cerr.detail, actRepair, "the check hook runs the harness: fix the manifest or the Operating model's answers, then rerun")
		}
		if cfg.worktrees == worktreesInPlace || !cfg.committing {
			return o.stop("NO_WRITER_WORKTREES", subject, "writers have no worktrees of their own here, and the check hook checks only those", actDecide,
				"leave the hook out; writers run the harness themselves")
		}
		// Room for the harness and making the database, so the client does not cut it short.
		changed = installCheck(root, p.CheckCommand, int((cfg.harnessTimeout + testDBTimeout).Seconds()))
	} else {
		changed = installSweep(root, p.HookCommand)
	}
	if !changed {
		o.line("NOTHING")
		return 0
	}
	out := root.encode()
	if bytes.Contains(data, []byte("\r\n")) {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n"))
	}
	if r.unchangedWrite(p.SettingsRel, out) {
		o.line("NOTHING")
		return 0
	}
	if dry {
		o.line(fmt.Sprintf("DRY-RUN hooks: would update %s; nothing was written", p.SettingsRel))
		return 0
	}
	err = os.MkdirAll(filepath.Dir(abs), 0o755)
	if err == nil {
		err = os.WriteFile(abs, out, 0o644)
	}
	if err != nil {
		return o.stop("INTERNAL", subject, err.Error(), actTellUser, "report this output")
	}
	if ownable {
		r.recordWritten(p.SettingsRel)
	}
	what, observe := "session-start sweep", "observe the hook fire in a fresh session (its SWEEP: line in context) before calling it automatic"
	if check {
		what, observe = "check for finishing writers", "observe a writer with a failing check being sent back in a fresh session before calling it automatic"
	}
	o.note("HOOK_CHANGED", "%s registers the %s; a client that records hook hashes asks the user to trust it", p.SettingsRel, what)
	o.next(actTellUser, "%s", observe)
	o.next(actDecide, "dispatch the landing owner for "+p.Launcher+" scaffold-commit, so the hook registration is committed")
	o.line("INSTALLED " + p.SettingsRel)
	return 0
}

// installSweep makes root's hooks.SessionStart run command once, under the "startup"
// matcher: old worktrees entries become it, old knowledge entries go, and a group is added
// when no entry runs the sweep. It reports whether anything changed.
func installSweep(root *jnode, command string) bool {
	hooks := root.get("hooks")
	if hooks == nil || !hooks.obj {
		hooks = &jnode{obj: true}
		root.set("hooks", hooks)
	}
	groups := hooks.get("SessionStart")
	if groups == nil || !groups.arr {
		groups = &jnode{arr: true}
		hooks.set("SessionStart", groups)
	}
	changed, present := false, false
	for _, g := range groups.vals {
		list := g.get("hooks")
		if list == nil || !list.arr {
			continue
		}
		var kept []*jnode
		for _, h := range list.vals {
			cmd := h.get("command").str()
			switch {
			case knowledgeHook.MatchString(cmd):
				changed = true
				continue
			case oldHookCommand.MatchString(cmd):
				if present {
					changed = true
					continue
				}
				h.set("command", scalar(command))
				changed, present = true, true
			case strings.Contains(cmd, " "+sweepHookArgs) || cmd == command:
				present = true
			}
			kept = append(kept, h)
		}
		list.vals = kept
	}
	if present {
		return changed
	}
	entry := &jnode{obj: true}
	entry.set("type", scalar("command"))
	entry.set("command", scalar(command))
	// Join an existing startup group, else add one.
	for _, g := range groups.vals {
		if g.get("matcher").str() == "startup" {
			list := g.get("hooks")
			if list == nil || !list.arr {
				list = &jnode{arr: true}
				g.set("hooks", list)
			}
			list.vals = append(list.vals, entry)
			return true
		}
	}
	group := &jnode{obj: true}
	group.set("matcher", scalar("startup"))
	group.set("hooks", &jnode{arr: true, vals: []*jnode{entry}})
	groups.vals = append(groups.vals, group)
	return true
}

// checkHookArgs marks an entry as the check hook, whatever launcher path it uses.
const checkHookArgs = "check --hook"

// installCheck makes root's hooks.SubagentStop run command once, for every agent type, with
// timeout in seconds. It reports whether anything changed.
func installCheck(root *jnode, command string, timeout int) bool {
	hooks := root.get("hooks")
	if hooks == nil || !hooks.obj {
		hooks = &jnode{obj: true}
		root.set("hooks", hooks)
	}
	groups := hooks.get("SubagentStop")
	if groups == nil || !groups.arr {
		groups = &jnode{arr: true}
		hooks.set("SubagentStop", groups)
	}
	for _, g := range groups.vals {
		if list := g.get("hooks"); list != nil && list.arr {
			for _, h := range list.vals {
				if strings.Contains(h.get("command").str(), " "+checkHookArgs) {
					return false
				}
			}
		}
	}
	entry := &jnode{obj: true}
	entry.set("type", scalar("command"))
	entry.set("command", scalar(command))
	entry.set("timeout", scalar(timeout))
	group := &jnode{obj: true}
	group.set("hooks", &jnode{arr: true, vals: []*jnode{entry}})
	groups.vals = append(groups.vals, group)
	return true
}
