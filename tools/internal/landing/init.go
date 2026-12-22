package landing

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/auditclient"
)

// runInit is `init --committing yes|no --pushing yes|no --branch B [--squash] [--queue
// backlog|agent-kanban] [--harness CMD] [--worktrees new|isolation|in-place] [--dry-run]`:
// the mechanical part of a bootstrap. It copies the audit folder in, writes the manifest
// skeleton with its landing object, renders the landing runbook, and adds the ignore lines.
// It never overwrites a file: an existing one is an ASK EXISTS for the orchestrator.
func runInit(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	flags, err := parseFlags(args,
		map[string]bool{"--committing": true, "--pushing": true, "--branch": true, "--queue": true, "--harness": true, "--worktrees": true},
		map[string]bool{"--squash": true, "--dry-run": true})
	if err != nil {
		return usage(o, err.Error())
	}
	for _, k := range []string{"--committing", "--pushing"} {
		if v := flags[k]; v != "yes" && v != "no" {
			return usage(o, k+" yes|no is required: the user's answer")
		}
	}
	committing, pushing := flags["--committing"] == "yes", flags["--pushing"] == "yes"
	branch := flags["--branch"]
	if !validBranchName(branch) {
		return usage(o, "--branch must name the branch work lands on")
	}
	queue := flags["--queue"]
	switch queue {
	case "":
		queue = "backlog"
	case "backlog", "agent-kanban":
	default:
		return usage(o, "--queue must be backlog or agent-kanban")
	}
	wt := flags["--worktrees"]
	switch wt {
	case "":
		wt = worktreesNew
	case worktreesNew, worktreesInPlace, worktreesIsolation:
	default:
		return usage(o, "--worktrees must be new, isolation, or in-place")
	}
	dry := flags["--dry-run"] == "yes"
	const subject = "init"
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return o.stop("CONFIG_INVALID", subject, err.Error(), actRepair, "run git init (or clone the project) first, then rerun init")
	}
	if wt == worktreesIsolation && p.Client != "claude" {
		// A known value this client does not support, as the manifest check rejects it.
		return o.stop("CONFIG_INVALID", subject, "worktrees isolation is Claude Code's; use new or in-place", actDecide,
			"use --worktrees new, or in-place where the sandbox blocks worktrees")
	}
	if wt == worktreesIsolation {
		head := strings.TrimPrefix(r.line("symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"), "origin/")
		if !pushing || !r.hasRemote(remote) || head != branch {
			return o.stop("CONFIG_INVALID", subject, `worktrees isolation needs pushing authorized and `+branch+` as origin's default branch`, actDecide,
				"use --worktrees new; writers then get their worktree from worktrees new")
		}
	}
	if !dry {
		// Where nothing exists yet, a new file later can only be this bootstrap's draft.
		var set []string
		if p.ScaffoldPaths != nil {
			set, _ = p.ScaffoldPaths()
		}
		r.recordAbsent(set)
	}
	written := 0
	write := func(rel string, data []byte) {
		abs := filepath.Join(r.main, filepath.FromSlash(rel))
		if _, err := os.Lstat(abs); err == nil {
			o.ask("EXISTS", "%s", rel)
			o.next(actDecide, "keep it, or merge what init would write into it by hand (render prints the templates)")
			return
		}
		written++
		if dry {
			o.step("would", "write %s", rel)
			return
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err == nil {
			err = os.WriteFile(abs, data, 0o644)
		}
		if err != nil {
			written--
			o.note("WRITE_FAILED", "%s: %v", rel, err)
			o.next(actTellUser, "the file could not be written; report this output")
			return
		}
		r.recordWritten(rel)
		o.step("wrote", "%s", rel)
	}

	// The audit folder, so the project's launcher and CI find the binary.
	if p.BundleDir == "" || p.AuditDir == "" {
		o.note("AUDIT_NOT_COPIED", "the running binary is not inside a skill's audit/ folder, so nothing was copied")
		o.next(actDecide, "copy the project-bootstrap skill's audit/ folder to the project's audit folder by hand")
	} else {
		copied, existing, err := copyBundle(p.BundleDir, filepath.Join(r.main, filepath.FromSlash(p.AuditDir)), p.Client, dry)
		n := len(copied)
		if !dry {
			for _, c := range copied {
				r.recordWritten(p.AuditDir + "/" + c)
			}
		}
		for _, e := range existing {
			o.ask("EXISTS", "%s/%s", p.AuditDir, e)
			o.next(actDecide, "keep it; replace it with the skill's copy only if it is older")
		}
		if err != nil {
			o.note("WRITE_FAILED", "%s: %v", p.AuditDir, err)
			o.next(actTellUser, "the audit folder could not be copied; report this output")
		} else if n > 0 {
			written += n
			verb := "wrote"
			if dry {
				verb = "would"
			}
			o.step(verb, "%s/ (%d files from %s)", p.AuditDir, n, filepath.ToSlash(p.BundleDir))
		}
	}

	// The manifest skeleton, with the landing object.
	harness := strings.TrimSpace(flags["--harness"])
	if harness == "" {
		harness = "<harness command>"
		o.note("HARNESS_UNSET", "harness_command is a fill-in; the audit fails it until the baseline check is recorded")
		o.next(actDecide, "set harness_command to the project's verification command once Phase 0 settles it")
	}
	man := &jnode{obj: true}
	man.set("harness_command", scalar(harness))
	man.set("work_queue", scalar(queue))
	man.set("status_file", scalar("docs/STATUS.md"))
	rb := &jnode{arr: true}
	verify := harness != "<harness command>"
	if verify {
		// The verify runbook carries the harness command, which the audit asks of the runbooks.
		rb.vals = append(rb.vals, scalar(verifyRunbook))
	}
	if committing {
		rb.vals = append(rb.vals, scalar(defaultRunbook))
	}
	man.set("runbooks", rb)
	land := &jnode{obj: true}
	land.set("branch", scalar(branch))
	land.set("squash", scalar(flags["--squash"] == "yes"))
	land.set("worktrees", scalar(wt))
	if shellFor(harness) == "sh" {
		land.set("shell", scalar("sh"))
	}
	man.set("landing", land)
	write(p.ManifestRel, man.encode())
	if verify {
		write(verifyRunbook, []byte(verifySkeleton(harness)))
		o.next(actDecide, "fill "+verifyRunbook+": working directory, every tool and login a new machine needs, the expected verdict, and the baseline failures")
	}

	if committing {
		if strings.TrimSpace(p.LandingTemplate) == "" {
			o.note("RUNBOOK_TEMPLATE_MISSING", "this binary carries no landing runbook template")
			o.next(actRepair, "update the project-bootstrap skill, then rerun init")
		} else {
			write(defaultRunbook, []byte(renderLanding(p, wt == worktreesInPlace, sharedProject(p, r.main))))
		}
	}

	// Ignore lines for agent worktrees and scratch copies.
	ignores := []string{".worktrees/", ".scratch/"}
	if p.Client == "claude" {
		ignores = append([]string{".claude/worktrees/"}, ignores...)
	}
	var missing []string
	for _, ig := range ignores {
		if !r.read("check-ignore", "-q", "--no-index", ig+"x").ok() {
			missing = append(missing, ig)
		}
	}
	if len(missing) > 0 {
		written++
		if dry {
			o.step("would", "add %s to .gitignore", strings.Join(missing, " "))
		} else {
			abs := filepath.Join(r.main, ".gitignore")
			ownable := r.ownable(".gitignore")
			old, _ := os.ReadFile(abs)
			text := string(old)
			eol := "\n"
			if strings.Contains(text, "\r\n") {
				eol = "\r\n"
			}
			if text != "" && !strings.HasSuffix(text, "\n") {
				text += eol
			}
			text += strings.Join(missing, eol) + eol
			if err := os.WriteFile(abs, []byte(text), 0o644); err != nil {
				written--
				o.note("WRITE_FAILED", ".gitignore: %v", err)
				o.next(actTellUser, "the ignore lines could not be added; report this output")
			} else {
				if ownable {
					r.recordWritten(".gitignore")
				}
				o.step("wrote", ".gitignore (added %s)", strings.Join(missing, " "))
			}
		}
	}

	if p.BoardInstalled != nil && p.BoardInstalled() {
		o.note("BOARD_AVAILABLE", "yes")
		o.next(actAskUser, "offer the agent-kanban board as the work queue, once; on a yes, run agent-kanban init in the main checkout and rerun with --queue agent-kanban")
	} else {
		o.note("BOARD_AVAILABLE", "no")
	}
	o.next(actDecide, fmt.Sprintf("write the instruction file's Operating model from %s render operating-model, and docs/STATUS.md from %s render status; adapt both to the project", p.Launcher, p.Launcher))
	if dry {
		o.line(fmt.Sprintf("DRY-RUN init: would write %d file(s); nothing was written", written))
		return 0
	}
	o.line(fmt.Sprintf("INITIALIZED %d file(s)", written))
	return 0
}

// copyBundle copies every regular file under src to dst, keeping modes, never over an
// existing file; it returns how many it copied and which it left (relative paths).
func copyBundle(src, dst, client string, dry bool) ([]string, []string, error) {
	var copied []string
	var existing []string
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if dry {
				return nil
			}
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), legacyCodexBinary) {
			return nil
		}
		if platform, ok := strings.CutPrefix(d.Name(), currentBinary); ok {
			// The project may already have this platform's binary under its older name.
			legacy := legacyCodexBinary + platform
			if _, err := os.Lstat(filepath.Join(filepath.Dir(target), legacy)); err == nil {
				existing = append(existing, filepath.ToSlash(filepath.Join(filepath.Dir(rel), legacy)))
				return nil
			}
		}
		if _, err := os.Lstat(target); err == nil {
			existing = append(existing, filepath.ToSlash(rel))
			return nil
		}
		copied = append(copied, filepath.ToSlash(rel))
		if dry {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		data = bundleBytes(d.Name(), client, data)
		return os.WriteFile(target, data, info.Mode().Perm())
	})
	return copied, existing, err
}

// legacyCodexBinary starts the audit binary's name from when Codex had its own. The installed
// skill still offers it to launchers committed before then; new project copies do not need it.
const (
	legacyCodexBinary = "codex-audit-"
	currentBinary     = "scaffold-audit-"
)

// bundleBytes is what a bundle file holds once written into a project: a .cmd launcher gets
// CRLF line endings whatever the installed copy has (an LF checkout or install of it), since
// cmd.exe misparses labels in an LF-only batch file.
func bundleBytes(name, client string, data []byte) []byte {
	if name == auditclient.Marker {
		return []byte(client + "\n") // the project's client, whichever client's skill is running
	}
	if !strings.EqualFold(filepath.Ext(name), ".cmd") {
		return data
	}
	lf := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	return bytes.ReplaceAll(lf, []byte("\n"), []byte("\r\n"))
}

// bundleAuditDir is the skill's audit/ folder when exe sits in its bin/ (audit/bin/<exe>).
func bundleAuditDir(exe string) string {
	dir := filepath.Dir(exe)
	if !strings.EqualFold(filepath.Base(dir), "bin") {
		return ""
	}
	audit := filepath.Dir(dir)
	for _, launcher := range []string{"scaffold-audit", "scaffold-audit.cmd"} {
		if _, err := os.Stat(filepath.Join(audit, launcher)); err == nil {
			return audit
		}
	}
	return ""
}

// BundleDir is the audit/ folder the running binary ships in, or "" when it is not in one
// (a test binary, a build in a scratch folder).
func BundleDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return bundleAuditDir(exe)
}

// SkillInstalled reports whether a skill's SKILL.md is under any of the skill roots.
func SkillInstalled(name string, roots ...string) bool {
	for _, r := range roots {
		if r == "" {
			continue
		}
		if info, err := os.Stat(filepath.Join(r, name, "SKILL.md")); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// ClientSkillRoots are where a client finds skills: the project's own, then the user's.
func ClientSkillRoots(root, client string) []string {
	home, _ := os.UserHomeDir()
	at := func(base string, parts ...string) string {
		if base == "" {
			return ""
		}
		return filepath.Join(append([]string{base}, parts...)...)
	}
	if client == "codex" {
		codexHome := os.Getenv("CODEX_HOME")
		if codexHome == "" {
			codexHome = at(home, ".codex")
		}
		return []string{at(root, ".agents", "skills"), at(home, ".agents", "skills"), at(codexHome, "skills")}
	}
	claudeHome := os.Getenv("CLAUDE_CONFIG_DIR")
	if claudeHome == "" {
		claudeHome = at(home, ".claude")
	}
	return []string{at(root, ".claude", "skills"), at(claudeHome, "skills")}
}

// verifyRunbook is where bootstrap puts the verify runbook.
const verifyRunbook = "docs/runbooks/verify.md"

// verifySkeleton is the verify runbook init starts: the harness command, which init knows,
// and fill-ins for what only the survey can answer (the audit fails them until filled).
func verifySkeleton(harness string) string {
	return "# Verify\n\n" +
		"Run from the project root:\n\n" +
		"    " + harness + "\n\n" +
		"- Prerequisites: <every tool and login a new machine needs>\n" +
		"- Expected: <the exit status and the verdict it prints>\n" +
		"- Baseline failures: <none, or the known ones>\n" +
		"- Troubleshooting: <what usually goes wrong and the fix>\n"
}
