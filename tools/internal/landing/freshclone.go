package landing

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

// runFreshClone is `fresh-clone [--working-copy] [--keep]`: Milestone 0's fresh-clone
// rerun. It clones the committed tree into .scratch/, runs the harness there in a fresh
// process, and deletes the clone, so a check that passes only on this machine's untracked or
// ignored files fails here. --working-copy also brings the uncommitted tracked changes and
// untracked unignored files, for a check before committing.
func runFreshClone(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	flags, err := parseFlags(args, nil, map[string]bool{"--working-copy": true, "--keep": true})
	if err != nil {
		return usage(o, err.Error())
	}
	const subject = "fresh-clone"
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return o.stop("CONFIG_INVALID", subject, err.Error(), actRepair, "run it from the project, or fix --root")
	}
	cfg := config{shell: defaultShell(), harnessTimeout: defaultHarnessTimeout}
	if c, cerr := loadConfig(p, r.main, true); cerr == nil {
		cfg = c
	} else {
		h, _ := manifestOf(p, r)["harness_command"].(string)
		if strings.TrimSpace(h) == "" || fillIn.MatchString(h) {
			return o.stop("CONFIG_INVALID", subject, "harness_command is not set", actRepair, "set harness_command in "+p.ManifestRel+", then rerun")
		}
		cfg.harness = strings.TrimSpace(h)
		if shellFor(cfg.harness) == "sh" {
			cfg.shell = "sh"
		}
	}
	if !r.read("check-ignore", "-q", "--no-index", worktrees.ScratchDir+"/x").ok() {
		return o.stop("NOT_IGNORED", subject, worktrees.ScratchDir+"/ is not ignored by git", actRepair,
			"add "+worktrees.ScratchDir+"/ to the root .gitignore, then rerun")
	}
	dest := filepath.Join(r.main, worktrees.ScratchDir, "fresh-clone-"+time.Now().UTC().Format("20060102T150405Z"))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return o.stop("INTERNAL", subject, err.Error(), actTellUser, "report this output")
	}
	keep := flags["--keep"] == "yes"
	defer func() {
		if !keep {
			removeWritable(dest)
			pruneTestDBs(ctx, r, o)
		}
	}()
	res := gitRun(ctx, r.main, false, nil, nil, "clone", "--quiet", "--no-hardlinks", "--recurse-submodules", "--", r.main, dest)
	if !res.ok() {
		return o.stop("CLONE_FAILED", subject, "git clone failed ("+res.detail()+")", actTellUser, "report this output")
	}
	o.step("clone", "%s at %s", filepath.ToSlash(dest), short(r.revParse("HEAD")))
	if flags["--working-copy"] == "yes" {
		entries, err := r.status(r.main, true)
		if err != nil {
			return o.stop("INTERNAL", subject, err.Error(), actTellUser, "report this output")
		}
		copied := 0
		for _, e := range entries {
			if e.kind == '!' || e.isSub || strings.HasPrefix(e.path, worktrees.ScratchDir+"/") {
				continue
			}
			src := filepath.Join(r.main, filepath.FromSlash(e.path))
			dst := filepath.Join(dest, filepath.FromSlash(e.path))
			data, err := os.ReadFile(src)
			if os.IsNotExist(err) {
				os.Remove(dst) // deleted in the working copy
				copied++
				continue
			}
			if err != nil {
				continue
			}
			os.MkdirAll(filepath.Dir(dst), 0o755)
			if os.WriteFile(dst, data, 0o644) == nil {
				copied++
			}
		}
		o.note("WORKING_COPY", "%d file(s) from the working copy over the committed tree", copied)
	}
	o.step("test", "%s in %s", cfg.harness, filepath.ToSlash(dest))
	hr, err := harnessIn(ctx, r, cfg, dest, "fresh-clone", true)
	if err != nil {
		return o.stop("INTERNAL", subject, "the harness could not run: "+err.Error(), actTellUser, "report this output")
	}
	if keep {
		o.note("KEPT", "%s", filepath.ToSlash(dest))
	}
	if !hr.passed {
		o.indented(hr.tail)
		o.next(actDecide, "the check depends on something the committed tree lacks (a gitignored config, a local tool); document creating it in the verify runbook, or make the check stop needing it")
		verdict := fmt.Sprintf("exit %d", hr.exit)
		if hr.timedOut {
			verdict = "timed out after " + cfg.harnessTimeout.String()
		}
		o.line(fmt.Sprintf("FRESH-CLONE: FAIL %s; log %s", verdict, filepath.ToSlash(hr.log)))
		return 1
	}
	o.line("FRESH-CLONE: PASS")
	return 0
}

// removeWritable deletes a folder this command made; git marks pack files read-only, which
// Windows will not delete, so a second pass makes everything writable first.
func removeWritable(dir string) {
	if os.RemoveAll(dir) == nil {
		return
	}
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil {
			os.Chmod(p, 0o777)
		}
		return nil
	})
	os.RemoveAll(dir)
}
