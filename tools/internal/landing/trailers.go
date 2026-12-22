package landing

import (
	"errors"
	"path"
	"strings"
)

// trailerKey marks every commit the tools make: `Agent-Land: <kind> [<name>]`.
const trailerKey = "Agent-Land"

// Commit kinds the trailer names.
const (
	kindMerge     = "merge"
	kindSquash    = "squash"
	kindRebuild   = "rebuild"
	kindQueue     = "queue"
	kindKnowledge = "knowledge"
	kindScaffold  = "scaffold"
)

// Legacy own commits, from projects that landed with the prose runbook before these tools.
const (
	legacyBacklog = "Update backlog"
	legacyBoard   = "Update board"
)

func trailer(kind string, args ...string) string {
	return trailerKey + ": " + strings.Join(append([]string{kind}, args...), " ")
}

// message is a commit message: subject, optional body, then the trailer as its own
// paragraph, which is where git's trailer parser looks.
func message(subject, body, trailerLine string) string {
	m := strings.TrimSpace(subject) + "\n\n"
	if b := strings.TrimSpace(body); b != "" {
		m += b + "\n\n"
	}
	return m + trailerLine + "\n"
}

type commitInfo struct {
	sha      string
	parents  []string
	subject  string
	trailers []string // Agent-Land values, in order
}

// kind is the commit's first Agent-Land trailer split into its kind and arguments.
func (c commitInfo) kind() (string, []string) {
	if len(c.trailers) == 0 {
		return "", nil
	}
	f := strings.Fields(c.trailers[0])
	if len(f) == 0 {
		return "", nil
	}
	return f[0], f[1:]
}

const logFormat = "--format=%H%x1f%P%x1f%s%x1f%(trailers:key=" + trailerKey + ",valueonly,separator=%x1e)"

// commits lists commits with `git log -z`; args are revisions and options.
func (r *repo) commits(args ...string) ([]commitInfo, error) {
	res := r.read(append([]string{"log", "-z", logFormat}, args...)...)
	if !res.ok() {
		return nil, errors.New("git log failed: " + res.detail())
	}
	var list []commitInfo
	for _, rec := range strings.Split(res.stdout, "\x00") {
		rec = strings.TrimLeft(rec, "\n")
		if rec == "" {
			continue
		}
		f := strings.SplitN(rec, "\x1f", 4)
		if len(f) < 4 {
			continue
		}
		c := commitInfo{sha: f[0], parents: strings.Fields(f[1]), subject: f[2]}
		for _, t := range strings.Split(strings.TrimRight(f[3], "\n"), "\x1e") {
			if t = strings.TrimSpace(t); t != "" {
				c.trailers = append(c.trailers, t)
			}
		}
		list = append(list, c)
	}
	return list, nil
}

// commitPaths lists the paths a commit changes (against each parent for a merge).
func (r *repo) commitPaths(sha string) ([]string, error) {
	res := r.read("diff-tree", "--no-commit-id", "-r", "--name-only", "-z", "-m", "--root", sha)
	if !res.ok() {
		return nil, errors.New("git diff-tree failed: " + res.detail())
	}
	return zList(res.stdout), nil
}

// classifier decides which unpushed commits on local main the tools made.
type classifier struct {
	r            *repo
	knowledgeDir string
	scaffold     []string // the scaffold set; entries ending in / are folders
}

// own reports whether c is an own commit: a trailer kind whose allowed paths cover every
// path it changes, or a legacy queue or knowledge commit.
func (cl classifier) own(c commitInfo) (bool, error) {
	kind, args := c.kind()
	allowed := func(ok func(string) bool) (bool, error) {
		paths, err := cl.r.commitPaths(c.sha)
		if err != nil {
			return false, err
		}
		for _, p := range paths {
			if !ok(p) {
				return false, nil
			}
		}
		return true, nil
	}
	switch kind {
	case kindMerge, kindSquash, kindRebuild:
		return true, nil
	case kindQueue:
		return allowed(isQueuePath)
	case kindKnowledge:
		if len(args) != 1 || cl.knowledgeDir == "" {
			return false, nil
		}
		file := path.Join(cl.knowledgeDir, args[0]+".md")
		return allowed(func(p string) bool { return p == file })
	case kindScaffold:
		return allowed(cl.inScaffold)
	case "":
		switch {
		case c.subject == legacyBacklog || c.subject == legacyBoard:
			return allowed(isQueuePath)
		case cl.knowledgeDir != "" && strings.Contains(c.subject, " knowledge: "):
			name := c.subject[:strings.Index(c.subject, " knowledge: ")]
			if name == "" || strings.ContainsAny(name, " /\\") {
				return false, nil
			}
			file := path.Join(cl.knowledgeDir, name+".md")
			return allowed(func(p string) bool { return p == file })
		}
	}
	return false, nil
}

func (cl classifier) inScaffold(p string) bool {
	for _, s := range cl.scaffold {
		if p == s || (strings.HasSuffix(s, "/") && strings.HasPrefix(p, s)) {
			return true
		}
	}
	return false
}

// foreign lists the commits on tip not reachable from base that no tool made. It walks the
// first-parent chain; a rebuild's second parent is the local main it merged, so its chain is
// walked too, while a landing merge's second parent is the landed branch and is not.
func (cl classifier) foreign(base, tip string) ([]commitInfo, error) {
	var bad []commitInfo
	seen := map[string]bool{}
	starts := []string{tip}
	for len(starts) > 0 {
		start := starts[0]
		starts = starts[1:]
		list, err := cl.r.commits("--first-parent", start, "--not", base, "--")
		if err != nil {
			return nil, err
		}
		for _, c := range list {
			if seen[c.sha] {
				break
			}
			seen[c.sha] = true
			ok, err := cl.own(c)
			if err != nil {
				return nil, err
			}
			if !ok {
				bad = append(bad, c)
				continue
			}
			if kind, _ := c.kind(); kind == kindRebuild && len(c.parents) > 1 {
				starts = append(starts, c.parents[1])
			}
		}
	}
	return bad, nil
}

// findLanding finds the newest commit on main's first-parent chain whose trailer records
// landing branch, for a rerun after the branch was removed with its worktree.
func (r *repo) findLanding(mainRef, branch string) (string, error) {
	for _, kind := range []string{kindMerge, kindSquash} {
		list, err := r.commits("--first-parent", "--fixed-strings", "--grep="+trailer(kind, branch), mainRef, "--")
		if err != nil {
			return "", err
		}
		for _, c := range list {
			for _, t := range c.trailers {
				f := strings.Fields(t)
				if len(f) >= 2 && f[0] == kind && f[1] == branch {
					return c.sha, nil
				}
			}
		}
	}
	return "", nil
}

// findLandingTip is findLanding with the tip that landing took: a merge's second parent, or
// the tip a squash trailer names.
func (r *repo) findLandingTip(mainRef, branch string) (sha, tip string) {
	for _, kind := range []string{kindMerge, kindSquash} {
		list, err := r.commits("--first-parent", "--fixed-strings", "--grep="+trailer(kind, branch), mainRef, "--")
		if err != nil {
			return "", ""
		}
		for _, c := range list {
			for _, t := range c.trailers {
				f := strings.Fields(t)
				if len(f) < 2 || f[0] != kind || f[1] != branch {
					continue
				}
				switch {
				case kind == kindMerge && len(c.parents) > 1:
					return c.sha, c.parents[1]
				case kind == kindSquash && len(f) >= 3:
					return c.sha, f[2]
				}
				return c.sha, ""
			}
		}
	}
	return "", ""
}

// unmoved reports whether branch still points at the commit it was created at: every entry
// in its reflog names tip. Without a reflog it cannot tell, and says no.
func (r *repo) unmoved(branch, tip string) bool {
	res := r.read("reflog", "show", "--format=%H", "refs/heads/"+branch, "--")
	if !res.ok() {
		return false
	}
	lines := nonEmpty(strings.Split(strings.ReplaceAll(res.stdout, "\r\n", "\n"), "\n"))
	if len(lines) == 0 {
		return false
	}
	for _, l := range lines {
		if strings.TrimSpace(l) != tip {
			return false
		}
	}
	return true
}
