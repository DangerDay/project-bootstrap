package landing

// Fix pass 3, written from the lead's rulings, not the code. The shipped cases (cases.go)
// cover every rule on both clients; these add what needs the Claude templates in go test
// (init and migrate) or more than a result line: the absent-path rule after the first
// scaffold-commit with the sweep and scaffold-commit agreeing path by path (rule 1), and a
// migrate with nothing to change on a CRLF checkout (rule 2).

import (
	"path/filepath"
	"strings"
	"testing"
)

var fixpass3Cases = []struct {
	id string
	fn func(t *testing.T)
}{
	{"P1", testP1}, {"P1b", testP1b}, {"P1c", testP1c}, {"P2", testP2}, {"P2b", testP2b},
}

// scaffoldNamed is every path a line starting with prefix names, as a set.
func scaffoldNamed(r result, prefix string) map[string]bool {
	set := map[string]bool{}
	for _, l := range r.lines {
		if strings.HasPrefix(l, prefix+" ") {
			for _, w := range strings.Fields(strings.TrimPrefix(l, prefix+" ")) {
				set[w] = true
			}
		}
	}
	return set
}

// asked reports whether an ASK PREEXISTING_CHANGE line names rel.
func asked(r result, rel string) bool {
	_, ok := r.lineWith("ASK PREEXISTING_CHANGE " + rel + " ")
	return ok
}

// P1 (rule 1): after the first scaffold-commit, a file a human adds where init found nothing
// (.claude/agents/mine.md) is theirs: scaffold-commit ASKs, commits nothing, and commits it
// only with --include; the sweep calls it SCAFFOLD_CHANGED with ASK_USER, never uncommitted.
func testP1(t *testing.T) {
	f := bootstrapped(t)
	const mine = ".claude/agents/mine.md"
	writeFile(t, filepath.Join(f.proj, filepath.FromSlash(mine)), "---\nname: mine\n---\n")
	before := f.sha(f.proj, "main")

	s := f.sweep()
	if !scaffoldNamed(s, "NOTE SCAFFOLD_CHANGED")[mine] {
		t.Errorf("the sweep does not call %s SCAFFOLD_CHANGED:\n%s", mine, s.out)
	}
	if scaffoldNamed(s, "NOTE SCAFFOLD_UNCOMMITTED")[mine] {
		t.Errorf("the sweep offers %s to scaffold-commit:\n%s", mine, s.out)
	}
	if a := nextAfter(s, "NOTE SCAFFOLD_CHANGED"); a != "ASK_USER" {
		t.Errorf("NEXT %s after NOTE SCAFFOLD_CHANGED, want ASK_USER", a)
	}

	r := f.run("scaffold-commit")
	f.want(r, "NOTHING")
	if !asked(r, mine) {
		t.Errorf("no ASK PREEXISTING_CHANGE %s:\n%s", mine, r.out)
	}
	f.wantUnchanged("local", f.proj, before)
	if gitOK(f.proj, "ls-files", "--error-unmatch", "--", mine) {
		t.Errorf("%s was committed without --include", mine)
	}

	r = f.run("scaffold-commit", "--include", mine)
	f.want(r, "COMMITTED")
	cs := f.commitsSince(before)
	if len(cs) != 1 || !eqStrings(f.pathsOf(cs[0]), []string{mine}) {
		t.Errorf("--include %s made commits %v", mine, cs)
	}
}

// P1b (rule 1): the sweep and scaffold-commit agree path by path after the first commit: every
// path the sweep calls SCAFFOLD_CHANGED, scaffold-commit ASKs about and leaves out, across a
// hand-added agent file, an edited instruction file, and an edited .gitignore.
func testP1b(t *testing.T) {
	f := bootstrapped(t)
	writeFile(t, filepath.Join(f.proj, ".claude", "agents", "mine.md"), "---\nname: mine\n---\n")
	f.appendFile("CLAUDE.md", "- a human's rule\n")
	f.appendFile(".gitignore", "my-dir/\n")
	s := f.sweep()
	changed := scaffoldNamed(s, "NOTE SCAFFOLD_CHANGED")
	for _, p := range []string{".claude/agents/mine.md", "CLAUDE.md", ".gitignore"} {
		if !changed[p] {
			t.Errorf("the sweep does not call %s SCAFFOLD_CHANGED:\n%s", p, s.out)
		}
	}
	before := f.sha(f.proj, "main")
	r := f.run("scaffold-commit")
	for p := range changed {
		if !asked(r, p) {
			t.Errorf("the sweep says %s is SCAFFOLD_CHANGED, and scaffold-commit does not ask:\n%s", p, r.out)
		}
	}
	for _, c := range f.commitsSince(before) {
		for _, p := range f.pathsOf(c) {
			if changed[p] {
				t.Errorf("scaffold-commit committed %s, which the sweep calls someone else's", p)
			}
		}
	}
}

// P1c (rule 1, the other side): before the first scaffold-commit, a draft where init found
// nothing is the bootstrap's: the sweep never calls it SCAFFOLD_CHANGED, and scaffold-commit
// commits it with no ASK.
func testP1c(t *testing.T) {
	f := freshFx(t)
	f.withBundle()
	f.run(initArgs...)
	writeFile(t, filepath.Join(f.proj, "CLAUDE.md"), "# fresh\n\n## Operating model\n\n- Committing: authorized\n- Pushing: authorized\n")
	const draft = ".claude/agents/drafted.md"
	writeFile(t, filepath.Join(f.proj, filepath.FromSlash(draft)), "---\nname: drafted\n---\n")
	s := f.sweep()
	if scaffoldNamed(s, "NOTE SCAFFOLD_CHANGED")[draft] {
		t.Errorf("the sweep calls the bootstrap's draft %s someone else's:\n%s", draft, s.out)
	}
	before := f.sha(f.proj, "main")
	r := f.run("scaffold-commit")
	f.want(r, "COMMITTED")
	if asked(r, draft) {
		t.Errorf("scaffold-commit asks about the bootstrap's draft %s:\n%s", draft, r.out)
	}
	cs := f.commitsSince(before)
	if len(cs) != 1 || !containsStr(f.pathsOf(cs[0]), draft) {
		t.Errorf("the draft %s was not committed", draft)
	}
}

// P2 (rule 2): a migrated project checked out again with core.autocrlf=true, its scaffold
// files CRLF in the working tree. migrate has nothing to change and leaves git status empty;
// the sweep reports nothing uncommitted and scaffold-commit says NOTHING.
func testP2(t *testing.T) {
	f := legacyFx(t, nil)
	f.withTemplates()
	if r := f.migrate(); r.exit != 0 {
		t.Fatalf("the first migrate: exit %d\n%s", r.exit, r.out)
	}
	git(t, f.proj, "add", "-A")
	git(t, f.proj, "commit", "-q", "-m", "migrated")
	git(t, f.proj, "push", "-q", "origin", "main")

	clone := filepath.Join(f.dir, "crlf")
	git(t, f.dir, "clone", "-q", "-c", "core.autocrlf=true", f.remote, clone)
	if !strings.Contains(readFile(t, filepath.Join(clone, "CLAUDE.md")), "\r\n") {
		t.Fatalf("fixture: CLAUDE.md is not CRLF in the autocrlf clone")
	}
	f.proj = clone

	r := f.migrate()
	if r.exit != 0 {
		t.Fatalf("migrate on the CRLF checkout: exit %d\n%s", r.exit, r.out)
	}
	if st := git(t, clone, "status", "--porcelain"); st != "" {
		t.Errorf("migrate with nothing to change left git status:\n%s\n%s", st, r.out)
	}
	s := f.sweep()
	if s.note("SCAFFOLD_UNCOMMITTED") || s.note("SCAFFOLD_CHANGED") {
		t.Errorf("the sweep reports scaffold changes on a CRLF checkout:\n%s", s.out)
	}
	f.want(f.run("scaffold-commit"), "NOTHING")
}

// P2b (rule 2): a bootstrapped project whose committed audit copy (launcher, README, and
// binaries) is checked out CRLF by core.autocrlf=true, where the skill's bundle is LF. The
// audit refresh in migrate sees only line endings differ: git status stays empty, and
// migrate says NOTHING.
func testP2b(t *testing.T) {
	f := bootstrapped(t)
	clone := filepath.Join(f.dir, "crlf")
	git(t, f.dir, "clone", "-q", "-c", "core.autocrlf=true", f.remote, clone)
	if !strings.Contains(readFile(t, filepath.Join(clone, ".claude", "scaffold-audit", "README.md")), "\r\n") {
		t.Fatalf("fixture: the audit README is not CRLF in the autocrlf clone")
	}
	f.proj = clone
	r := f.migrate()
	if r.exit != 0 {
		t.Fatalf("migrate on the CRLF checkout: exit %d\n%s", r.exit, r.out)
	}
	if st := git(t, clone, "status", "--porcelain"); st != "" {
		t.Errorf("migrate left git status on a CRLF checkout:\n%s\n%s", st, r.out)
	}
	if r.last() != "NOTHING" {
		t.Errorf("migrate on a CRLF checkout with nothing to change: %q, want NOTHING\n%s", r.last(), r.out)
	}
}
