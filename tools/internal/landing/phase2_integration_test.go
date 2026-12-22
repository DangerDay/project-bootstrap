package landing

// Phase 2, from design.md 2.1 (the --in-place paragraph), 2.3 (sweep), 2.5 (knowledge learn),
// and 6 (migrate): J14, J18, sweep --hook safety (SH*), knowledge learn (KL*), and migrate (MG*),
// as more subtests of TestLand. Output shapes the design leaves open (learn's and migrate's
// result lines, the backlog's Branch: field) follow the implementation's announced API, and
// each such reading is named where it is used.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

var phase2Cases = []struct {
	id string
	fn func(t *testing.T)
}{
	{"SH1", testSH1}, {"SH1b", testSH1b}, {"SH2", testSH2}, {"SH3", testSH3}, {"SH4", testSH4}, {"SH5", testSH5},
	{"SH6", testSH6}, {"SH7", testSH7},
	{"KL1", testKL1}, {"KL2", testKL2}, {"KL3", testKL3}, {"KL4", testKL4}, {"KL5", testKL5},
	{"KL6", testKL6}, {"KL7", testKL7}, {"KL8", testKL8}, {"KL9", testKL9}, {"KL10", testKL10},
	{"KL11", testKL11},
	{"MG1", testMG1}, {"MG2", testMG2}, {"MG3", testMG3}, {"MG4", testMG4}, {"MG5", testMG5},
	{"MG6", testMG6}, {"MG7", testMG7}, {"MG8", testMG8}, {"MG9", testMG9}, {"MG10", testMG10},
	{"MG11", testMG11},
}

// ---- shared helpers ----

// liveLock is a lock a running land holds: this process's pid, this host, started now.
func liveLock(t *testing.T, f *fx) string {
	host, _ := os.Hostname()
	body, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "host": host, "command": "land",
		"start": time.Now().UTC().Format(time.RFC3339)})
	p := filepath.Join(f.proj, ".git", "agent-land.lock")
	writeFile(t, p, string(body)+"\n")
	return p
}

// sweepVerdict is "CLEAN" or "ATTENTION" from the sweep's last line.
func sweepVerdict(r result) string {
	l := r.last()
	switch {
	case strings.HasPrefix(l, "SWEEP: CLEAN"):
		return "CLEAN"
	case strings.HasPrefix(l, "SWEEP: ATTENTION"):
		return "ATTENTION"
	}
	return ""
}

func (f *fx) wantSweep(r result, verdict string) {
	f.t.Helper()
	if got := sweepVerdict(r); got != verdict {
		f.t.Fatalf("sweep result %q, want SWEEP: %s\n%s", r.last(), verdict, r.out)
	}
}

// commitsSince is the commits on main after before, newest first.
func (f *fx) commitsSince(before string) []string {
	f.t.Helper()
	out := git(f.t, f.proj, "rev-list", before+"..main")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// pathsOf is every path commit c changes.
func (f *fx) pathsOf(c string) []string {
	f.t.Helper()
	out := git(f.t, f.proj, "-c", "core.quotePath=false", "diff-tree", "--no-commit-id", "-r", "--name-only", "-m", c)
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

func (f *fx) message(dir, c string) string {
	f.t.Helper()
	return git(f.t, dir, "log", "-1", "--format=%B", c)
}

// wantOnlyPaths asserts every commit after before changes only paths matching ok.
func (f *fx) wantOnlyPaths(before string, ok func(string) bool) {
	f.t.Helper()
	for _, c := range f.commitsSince(before) {
		for _, p := range f.pathsOf(c) {
			if !ok(p) {
				f.t.Errorf("commit %s changed %s, which it must not:\n%s", c[:7], p, f.message(f.proj, c))
			}
		}
	}
}

func (f *fx) appendFile(rel, text string) {
	f.t.Helper()
	p := filepath.Join(f.proj, filepath.FromSlash(rel))
	writeFile(f.t, p, readFile(f.t, p)+text)
}

// ---- J14: land --in-place (Codex No worktrees) ----

// inPlaceFx is a Codex project whose writers share the main checkout (landing.worktrees
// in-place); the writer's work is a.txt changed and new.txt added, uncommitted.
func inPlaceFx(t *testing.T) *fx {
	f := newFx(t)
	f.landing()["worktrees"] = "in-place"
	f.adjust = func(p *Project) {
		p.Client = "codex"
		p.ManifestRel = ".codex/scaffold.json"
		p.Launcher = ".codex/scaffold-audit/scaffold-audit"
	}
	writeFile(t, filepath.Join(f.proj, "a.txt"), "v2 in place\n")
	writeFile(t, filepath.Join(f.proj, "new.txt"), "new\n")
	return f
}

func (f *fx) landInPlace(args ...string) result {
	f.t.Helper()
	return f.run(append([]string{"land", "--in-place", "--task", task}, args...)...)
}

// wantInPlaceLanded asserts `LANDED in-place <sha7> pushed|unpushed` (the API's shape; the
// design names no result line for --in-place).
func (f *fx) wantInPlaceLanded(r result, how string) {
	f.t.Helper()
	f.want(r, "LANDED")
	fields := strings.Fields(r.last())
	if len(fields) < 4 || fields[1] != "in-place" || fields[3] != how {
		f.t.Fatalf("result %q, want LANDED in-place <sha7> %s", r.last(), how)
	}
	if !strings.HasPrefix(f.sha(f.proj, "main"), fields[2]) {
		f.t.Errorf("LANDED names %s, local main is %s", fields[2], f.sha(f.proj, "main"))
	}
}

func testJ14(t *testing.T) {
	t.Run("normal", func(t *testing.T) {
		t.Parallel()
		f := inPlaceFx(t)
		writeFile(t, filepath.Join(f.proj, "notes.txt"), "human staged\n")
		git(t, f.proj, "add", "notes.txt")
		writeFile(t, filepath.Join(f.proj, "b.txt"), "human unstaged\n")
		h := f.humanState()
		delete(h, "a.txt")
		delete(h, "new.txt")
		before := f.sha(f.proj, "main")
		r := f.landInPlace("--paths", "a.txt", "new.txt")
		f.wantInPlaceLanded(r, "pushed")
		f.wantNote(r, "HARNESS_SAW_HUMAN_WORK")
		f.wantPushedEqual()
		f.wantFP("remote", f.remoteFP(), task, "init")
		c := f.sha(f.proj, "main")
		if got := f.pathsOf(c); !eqStrings(got, []string{"a.txt", "new.txt"}) {
			t.Errorf("the in-place commit changed %q, want exactly a.txt and new.txt", got)
		}
		if f.sha(f.proj, "main^") != before {
			t.Errorf("in-place landed more than one commit")
		}
		if msg := f.message(f.proj, c); !strings.Contains(msg, "Agent-Land: merge in-place") {
			t.Errorf("in-place commit lacks its trailer:\n%s", msg)
		}
		f.wantHumanSame(h)
		if st := git(t, f.proj, "status", "--porcelain", "--", "a.txt", "new.txt"); st != "" {
			t.Errorf("the task's paths are still dirty: %s", st)
		}
	})
	t.Run("behind-origin", func(t *testing.T) {
		t.Parallel()
		f := inPlaceFx(t)
		f.mateCommitPush("c.txt", "mate-c\n")
		r := f.landInPlace("--paths", "a.txt", "new.txt")
		f.wantInPlaceLanded(r, "pushed")
		f.wantPushedEqual()
		f.wantFP("remote", f.remoteFP(), task, "teammate: c.txt", "init")
	})
	t.Run("diverged", func(t *testing.T) {
		t.Parallel()
		f := inPlaceFx(t)
		f.appendFile("docs/BACKLOG.md", "- own queue edit\n")
		git(t, f.proj, "commit", "-q", "-m", "Update backlog", "--trailer", "Agent-Land: queue", "--", "docs/BACKLOG.md")
		mate := f.mateCommitPush("c.txt", "mate-c\n")
		before := f.sha(f.proj, "main")
		h := f.humanState()
		r := f.landInPlace("--paths", "a.txt", "new.txt")
		f.want(r, "STOP MAIN_BEHIND_DIVERGED")
		f.wantNext(r, "ASK_USER")
		f.wantUnchanged("local", f.proj, before)
		if f.sha(f.remote, "main") != mate {
			t.Errorf("remote moved on a stop")
		}
		f.wantHumanSame(h)
	})
	t.Run("partially-staged", func(t *testing.T) {
		t.Parallel()
		f := inPlaceFx(t)
		git(t, f.proj, "add", "a.txt")
		writeFile(t, filepath.Join(f.proj, "a.txt"), "v3 after staging\n")
		h := f.humanState()
		index, before := f.indexListing(), f.sha(f.proj, "main")
		r := f.landInPlace("--paths", "a.txt", "new.txt")
		f.want(r, "STOP PATH_PARTIALLY_STAGED")
		f.wantNext(r, "ASK_USER")
		f.wantOutputMentions(r, "a.txt")
		f.wantUnchanged("local", f.proj, before)
		if got := f.indexListing(); got != index {
			t.Errorf("the index changed on a stop")
		}
		f.wantHumanSame(h)
	})
	t.Run("rejected-push", func(t *testing.T) {
		t.Parallel()
		f := inPlaceFx(t)
		var mate string
		f.hooks.beforePush = func(int) error {
			if mate == "" {
				mate = f.mateCommitPush("c.txt", "mate-c\n")
			}
			return nil
		}
		r := f.landInPlace("--paths", "a.txt", "new.txt")
		f.want(r, "HELD PUSH_REJECTED")
		f.wantNext(r, "ASK_USER")
		if f.sha(f.remote, "main") != mate {
			t.Errorf("remote main is not the teammate's")
		}
		f.wantFP("local", f.localFP(), task, "init")
	})
	t.Run("unpushed", func(t *testing.T) {
		t.Parallel()
		f := inPlaceFx(t)
		f.pushing = false
		remote := f.refsOf(f.remote)
		r := f.landInPlace("--paths", "a.txt", "new.txt")
		f.wantInPlaceLanded(r, "unpushed")
		if f.refsOf(f.remote) != remote {
			t.Errorf("the remote changed with pushing not authorized")
		}
		f.wantFP("local", f.localFP(), task, "init")
	})
	t.Run("unchanged-path", func(t *testing.T) {
		t.Parallel()
		f := inPlaceFx(t)
		before := f.sha(f.proj, "main")
		r := f.landInPlace("--paths", "a.txt", "notes.txt")
		if r.code() == "LANDED" || !strings.HasPrefix(r.code(), "STOP ") {
			t.Fatalf("a --paths entry with no change: %q, want a STOP (every --paths entry is changed)", r.last())
		}
		f.wantOutputMentions(r, "notes.txt")
		f.wantUnchanged("local", f.proj, before)
	})
	t.Run("board-path", func(t *testing.T) {
		t.Parallel()
		f := inPlaceFx(t)
		writeFile(t, filepath.Join(f.proj, ".agent-kanban", "x.json"), "{}\n")
		before := f.sha(f.proj, "main")
		r := f.landInPlace("--paths", "a.txt", ".agent-kanban/x.json")
		f.want(r, "STOP BRANCH_TOUCHES_BOARD")
		f.wantUnchanged("local", f.proj, before)
	})
	t.Run("harness-failed", func(t *testing.T) {
		t.Parallel()
		f := inPlaceFx(t)
		writeFile(t, filepath.Join(f.proj, "a.txt"), "FAIL\n")
		h := f.humanState()
		before := f.sha(f.proj, "main")
		r := f.landInPlace("--paths", "a.txt", "new.txt")
		f.want(r, "STOP HARNESS_FAILED")
		// The design's code table says REDISPATCH; with no worktree the writer's work is in the
		// main checkout, so the API's RESUME_WRITER is accepted too.
		if !r.hasNext("REDISPATCH") && !r.hasNext("RESUME_WRITER") {
			t.Errorf("NEXT %q, want REDISPATCH or RESUME_WRITER", r.next())
		}
		f.wantUnchanged("local", f.proj, before)
		f.wantHumanSame(h) // the writer's uncommitted work is untouched
	})
}

// ---- J18: sweep ----

func (f *fx) sweep(args ...string) result {
	f.t.Helper()
	return f.run(append([]string{"sweep"}, args...)...)
}

// setInFlight rewrites the backlog's In flight section and commits it, so the sweep has no
// queue edit of its own to commit.
func (f *fx) setBacklog(body string) {
	f.t.Helper()
	writeFile(f.t, filepath.Join(f.proj, "docs", "BACKLOG.md"), body)
	git(f.t, f.proj, "commit", "-q", "-m", "backlog by hand", "--", "docs/BACKLOG.md")
	git(f.t, f.proj, "push", "-q", "origin", "main")
}

// nextAfter is the NEXT action printed right after the line that starts with prefix.
func nextAfter(r result, prefix string) string {
	for i, l := range r.lines {
		if strings.HasPrefix(l, prefix) && i+1 < len(r.lines) && strings.HasPrefix(r.lines[i+1], "NEXT ") {
			return strings.TrimSuffix(strings.Fields(r.lines[i+1])[1], ":")
		}
	}
	return ""
}

func inflightLines(r result) []string {
	var out []string
	for i, l := range r.lines {
		if strings.HasPrefix(l, "INFLIGHT ") {
			out = append(out, l)
			if i+1 >= len(r.lines) || !strings.HasPrefix(r.lines[i+1], "NEXT ") {
				out = append(out, "MISSING NEXT after: "+l)
			}
		}
	}
	return out
}

func testJ18(t *testing.T) {
	t.Run("queue-commit-and-push", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.setBacklog("# Backlog\n\n## In flight\n\n## Ready\n- t1\n")
		f.appendFile("docs/BACKLOG.md", "- added by the orchestrator\n")
		before := f.sha(f.proj, "main")
		r := f.sweep()
		f.wantSweep(r, "CLEAN")
		if r.exit != 0 {
			t.Errorf("SWEEP: CLEAN exit %d", r.exit)
		}
		cs := f.commitsSince(before)
		if len(cs) != 1 {
			t.Fatalf("sweep made %d commits, want 1 queue commit", len(cs))
		}
		if got := f.pathsOf(cs[0]); !eqStrings(got, []string{"docs/BACKLOG.md"}) {
			t.Errorf("queue commit changed %q", got)
		}
		if msg := f.message(f.proj, cs[0]); !strings.Contains(msg, "Agent-Land: queue") {
			t.Errorf("queue commit lacks its trailer:\n%s", msg)
		}
		f.wantPushedEqual()
		if !strings.Contains(f.remoteFile("docs/BACKLOG.md"), "added by the orchestrator") {
			t.Errorf("the queue commit did not reach the remote")
		}
	})
	t.Run("foreign-pending-not-pushed", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		writeFile(t, filepath.Join(f.proj, "notes.txt"), "human commit\n")
		git(t, f.proj, "commit", "-q", "-am", "human work")
		remote := f.refsOf(f.remote)
		f.appendFile("docs/BACKLOG.md", "- queue edit\n")
		r := f.sweep()
		if r.exit == 2 || sweepVerdict(r) == "" {
			t.Fatalf("sweep: %q", r.last())
		}
		if strings.HasPrefix(r.code(), "STOP") || strings.HasPrefix(r.code(), "HELD") {
			t.Errorf("a push the sweep skips is never a stop: %q", r.last())
		}
		if f.refsOf(f.remote) != remote {
			t.Errorf("the sweep pushed local main with a foreign commit pending")
		}
	})
	t.Run("fetches-unless-no-fetch", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.setBacklog("# Backlog\n\n## In flight\n")
		mate := f.mateCommitPush("c.txt", "mate-c\n")
		f.sweep("--no-fetch")
		if f.sha(f.proj, "refs/remotes/origin/main") == mate {
			t.Errorf("--no-fetch fetched")
		}
		f.sweep()
		if f.sha(f.proj, "refs/remotes/origin/main") != mate {
			t.Errorf("sweep did not fetch origin")
		}
	})
	t.Run("held-lock", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.appendFile("docs/BACKLOG.md", "- queue edit\n")
		lock := liveLock(t, f)
		before, remote := f.sha(f.proj, "main"), f.refsOf(f.remote)
		edited := readFile(t, filepath.Join(f.proj, "docs", "BACKLOG.md"))
		r := f.sweep()
		f.wantNote(r, "LANDING_IN_PROGRESS")
		f.wantUnchanged("local", f.proj, before)
		if f.refsOf(f.remote) != remote {
			t.Errorf("sweep pushed under a held lock")
		}
		if got := readFile(t, filepath.Join(f.proj, "docs", "BACKLOG.md")); got != edited {
			t.Errorf("the queue edit changed")
		}
		if !exists(lock) {
			t.Errorf("sweep removed a live landing's lock")
		}
		if _, ok := r.lineWith("REMOVED "); ok {
			t.Errorf("sweep removed something under a held lock:\n%s", r.out)
		}
	})
	t.Run("inflight-states", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		// merged: a branch with its own commit, merged into main by hand (no Agent-Land
		// trailer), with a non-agent name so the worktree sweep never deletes it.
		mg := wt{"feat/merged", filepath.Join(f.proj, ".worktrees", "merged")}
		git(t, f.proj, "worktree", "add", "-q", "-b", mg.branch, mg.path, "main")
		f.taskCommit(mg, "merged")
		git(t, f.proj, "worktree", "remove", mg.path)
		git(t, f.proj, "merge", "-q", "--no-ff", "-m", "merge by hand", mg.branch)
		// no commits yet: a branch still at the commit it was created at.
		git(t, f.proj, "branch", "feat/fresh", "main")
		// unmerged, worktree: an agent worktree with its own commit.
		wip := wt{"agent/wip", filepath.Join(f.proj, ".worktrees", "wip")}
		git(t, f.proj, "worktree", "add", "-q", "-b", wip.branch, wip.path, "main")
		f.taskCommit(wip, "wip")
		// unmerged, no worktree: a branch with its own commit and no worktree.
		nowt := wt{"agent/nowt", filepath.Join(f.proj, ".worktrees", "nowt")}
		git(t, f.proj, "worktree", "add", "-q", "-b", nowt.branch, nowt.path, "main")
		f.taskCommit(nowt, "nowt")
		git(t, f.proj, "worktree", "remove", nowt.path)
		f.setBacklog("# Backlog\n\n## In flight\n" +
			"- t1 merged by hand. Branch: feat/merged\n" +
			"- t0 just started. Branch: feat/fresh\n" +
			"- t2 running. Branch: agent/wip\n" +
			"- t3 left over. Branch: agent/nowt\n" +
			"- t4 read-only\n" +
			"- t5 lost. Branch: agent/gone\n" +
			"\n## Ready\n- t6 later. Branch: agent/ready\n")
		r := f.sweep()
		f.wantSweep(r, "ATTENTION")
		if r.exit != 1 {
			t.Errorf("SWEEP: ATTENTION exit %d, want 1", r.exit)
		}
		got := inflightLines(r)
		want := []string{
			"INFLIGHT item 1 feat/merged: merged",
			"INFLIGHT item 2 feat/fresh: no commits yet",
			"INFLIGHT item 3 agent/wip: unmerged, worktree ",
			"INFLIGHT item 4 agent/nowt: unmerged, no worktree",
			"INFLIGHT item 5 -: no branch",
			"INFLIGHT item 6 agent/gone: branch gone",
		}
		if len(got) != len(want) {
			t.Fatalf("INFLIGHT lines:\n%s\nwant %d lines, each followed by a NEXT\n%s", strings.Join(got, "\n"), len(want), r.out)
		}
		for i := range want {
			if !strings.HasPrefix(got[i], want[i]) {
				t.Errorf("INFLIGHT line %d: %q, want %q", i+1, got[i], want[i])
			}
		}
		if p := strings.TrimPrefix(got[2], want[2]); !sameFile(p, wip.path) {
			t.Errorf("INFLIGHT item 3 worktree %q, want %s", p, wip.path)
		}
		if strings.Contains(r.out, "agent/ready") {
			t.Errorf("a Ready item was reported as in flight")
		}
		// None of these is a landing the tools recorded, so every one waits on a decision and
		// stays in In flight (a trailer-recorded landing is dropped: F6).
		for _, w := range want {
			if a := nextAfter(r, w); a != "DECIDE" {
				t.Errorf("%s: NEXT %s, want DECIDE", w, a)
			}
		}
		in := section(readFile(t, filepath.Join(f.proj, "docs", "BACKLOG.md")), "In flight")
		for _, b := range []string{"feat/merged", "feat/fresh", "agent/wip", "agent/nowt", "t4 read-only", "agent/gone"} {
			if !strings.Contains(in, b) {
				t.Errorf("the sweep dropped %s from In flight:\n%s", b, in)
			}
		}
		if !strings.Contains(r.last(), "6 in flight") {
			t.Errorf("verdict %q does not count 6 in flight", r.last())
		}
		if r2 := f.sweep("--exit-zero"); r2.exit != 0 || sweepVerdict(r2) != "ATTENTION" {
			t.Errorf("--exit-zero: exit %d, %q", r2.exit, r2.last())
		}
	})
	t.Run("inflight-card", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.boardFixture()
		f.addCard("task t1")
		w := f.claudeWT("t1")
		f.startCard(1, w.branch)
		git(t, f.proj, "add", "-A", "--", ".agent-kanban")
		git(t, f.proj, "commit", "-q", "-m", "board by hand", "--", ".agent-kanban")
		git(t, f.proj, "push", "-q", "origin", "main")
		r := f.sweep()
		got := inflightLines(r)
		if len(got) != 1 || !strings.HasPrefix(got[0], "INFLIGHT card 1 "+w.branch+": unmerged, worktree ") {
			t.Errorf("INFLIGHT lines %q, want one for card 1 unmerged with its worktree\n%s", got, r.out)
		}
	})
	t.Run("scaffold-uncommitted", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.setBacklog("# Backlog\n\n## In flight\n")
		// A hand edit is SCAFFOLD_CHANGED for the user; a file a tool wrote (hooks install's
		// settings) is SCAFFOLD_UNCOMMITTED for scaffold-commit (regrade finding 2).
		f.appendFile("CLAUDE.md", "- a scaffold edit\n")
		f.withTemplates()
		if hr := f.hooksInstall(); !strings.HasPrefix(hr.last(), "INSTALLED") {
			t.Fatalf("%q", hr.last())
		}
		before := f.sha(f.proj, "main")
		r := f.sweep()
		if l, ok := r.lineWith("NOTE SCAFFOLD_CHANGED"); !ok || !strings.Contains(l, "CLAUDE.md") {
			t.Errorf("want NOTE SCAFFOLD_CHANGED naming CLAUDE.md\n%s", r.out)
		}
		if a := nextAfter(r, "NOTE SCAFFOLD_CHANGED"); a != "ASK_USER" {
			t.Errorf("SCAFFOLD_CHANGED: NEXT %s, want ASK_USER", a)
		}
		l, ok := r.lineWith("NOTE SCAFFOLD_UNCOMMITTED")
		if !ok || !strings.Contains(l, ".claude/settings.json") || strings.Contains(l, "CLAUDE.md") {
			t.Errorf("want NOTE SCAFFOLD_UNCOMMITTED naming only the tool-written settings file: %q\n%s", l, r.out)
		}
		if a := nextAfter(r, "NOTE SCAFFOLD_UNCOMMITTED"); a != "DECIDE" {
			t.Errorf("SCAFFOLD_UNCOMMITTED: NEXT %s, want DECIDE", a)
		}
		f.wantSweep(r, "ATTENTION")
		f.wantOnlyPaths(before, queuePath)
		if st := git(t, f.proj, "status", "--porcelain", "--", "CLAUDE.md"); st == "" {
			t.Errorf("the sweep committed a scaffold file")
		}
	})
	t.Run("clean", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.setBacklog("# Backlog\n\n## In flight\n\n## Ready\n- t1\n")
		r := f.sweep()
		f.wantSweep(r, "CLEAN")
		if !strings.HasPrefix(r.last(), "SWEEP: CLEAN (0 removed, 0 kept)") {
			t.Errorf("verdict %q", r.last())
		}
		if r.exit != 0 {
			t.Errorf("exit %d", r.exit)
		}
	})
	t.Run("read-only-without-commit-authorization", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.committing = false
		f.appendFile("docs/BACKLOG.md", "- queue edit\n")
		before, remote := f.sha(f.proj, "main"), f.refsOf(f.remote)
		f.sweep()
		f.wantUnchanged("local", f.proj, before)
		if f.refsOf(f.remote) != remote {
			t.Errorf("a read-only sweep changed the remote")
		}
	})
}

// ---- sweep --hook safety ----

func (f *fx) hookSweep() result {
	f.t.Helper()
	return f.sweep("--hook", "--quiet", "--exit-zero")
}

// SH1: --hook never fetches and never pushes, even with own commits pending and origin ahead.
func testSH1(t *testing.T) {
	f := newFx(t)
	f.appendFile("docs/BACKLOG.md", "- own\n")
	git(t, f.proj, "commit", "-q", "-m", "Update backlog", "--trailer", "Agent-Land: queue", "--", "docs/BACKLOG.md")
	f.mateCommitPush("c.txt", "mate-c\n")
	f.appendFile("docs/BACKLOG.md", "- dirty\n")
	tracking, remote := f.sha(f.proj, "refs/remotes/origin/main"), f.refsOf(f.remote)
	r := f.hookSweep()
	if r.exit != 0 {
		t.Errorf("--exit-zero: exit %d", r.exit)
	}
	if f.sha(f.proj, "refs/remotes/origin/main") != tracking {
		t.Errorf("sweep --hook fetched")
	}
	if f.refsOf(f.remote) != remote {
		t.Errorf("sweep --hook pushed")
	}
	if sweepVerdict(r) == "" {
		t.Errorf("no SWEEP line:\n%s", r.out)
	}
}

// SH1b: --hook never pushes even where a push would succeed (origin unchanged, only own
// commits pending), which SH1's moved origin cannot show.
func testSH1b(t *testing.T) {
	f := newFx(t)
	f.appendFile("docs/BACKLOG.md", "- own\n")
	git(t, f.proj, "commit", "-q", "-m", "Update backlog", "--trailer", "Agent-Land: queue", "--", "docs/BACKLOG.md")
	f.appendFile("docs/BACKLOG.md", "- dirty\n")
	remote := f.refsOf(f.remote)
	f.hookSweep()
	if f.refsOf(f.remote) != remote {
		t.Errorf("sweep --hook pushed")
	}
	// The same state without --hook does push: the check above is not vacuous.
	r := f.sweep()
	if f.refsOf(f.remote) == remote {
		t.Errorf("a plain sweep did not push own commits either:\n%s", r.out)
	}
}

// SH2: --hook with the lock held never waits and changes nothing.
func testSH2(t *testing.T) {
	f := newFx(t)
	f.appendFile("docs/BACKLOG.md", "- dirty\n")
	liveLock(t, f)
	before := f.sha(f.proj, "main")
	h := f.humanState()
	edited := readFile(t, filepath.Join(f.proj, "docs", "BACKLOG.md"))
	start := time.Now()
	r := f.hookSweep()
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("sweep --hook took %v under a held lock; it must not wait", d)
	}
	f.wantNote(r, "LANDING_IN_PROGRESS")
	if r.exit != 0 {
		t.Errorf("--exit-zero: exit %d", r.exit)
	}
	f.wantUnchanged("local", f.proj, before)
	f.wantHumanSame(h)
	if got := readFile(t, filepath.Join(f.proj, "docs", "BACKLOG.md")); got != edited {
		t.Errorf("the queue edit changed under a held lock")
	}
}

// humanMess is human work of every kind beside the queue: staged, staged-then-edited,
// unstaged, untracked, a knowledge file, and a scaffold file.
func (f *fx) humanMess() {
	f.t.Helper()
	writeFile(f.t, filepath.Join(f.proj, "notes.txt"), "human staged\n")
	git(f.t, f.proj, "add", "notes.txt")
	writeFile(f.t, filepath.Join(f.proj, "b.txt"), "staged b\n")
	git(f.t, f.proj, "add", "b.txt")
	writeFile(f.t, filepath.Join(f.proj, "b.txt"), "staged b, edited\n")
	writeFile(f.t, filepath.Join(f.proj, "a.txt"), "human unstaged\n")
	writeFile(f.t, filepath.Join(f.proj, "untracked.txt"), "mine\n")
	f.appendFile("docs/agents/t1.md", "- a human draft\n")
	f.appendFile("CLAUDE.md", "- a human note\n")
}

// SH3: --hook commits only queue paths: a backlog commit by path, with the trailer, while
// every other dirty path stays exactly as it was.
func testSH3(t *testing.T) {
	f := newFx(t)
	f.humanMess()
	h := f.humanState()
	f.appendFile("docs/BACKLOG.md", "- orchestrator edit\n")
	before := f.sha(f.proj, "main")
	f.hookSweep()
	cs := f.commitsSince(before)
	if len(cs) != 1 {
		t.Fatalf("sweep --hook made %d commits, want the one queue commit", len(cs))
	}
	if got := f.pathsOf(cs[0]); !eqStrings(got, []string{"docs/BACKLOG.md"}) {
		t.Errorf("the hook's commit changed %q, want only docs/BACKLOG.md", got)
	}
	if msg := f.message(f.proj, cs[0]); !strings.Contains(msg, "Agent-Land: queue") {
		t.Errorf("the hook's commit lacks Agent-Land: queue:\n%s", msg)
	}
	f.wantHumanSame(h)
}

// SH4: the board: the hook commits .agent-kanban/ only, beside staged human work.
func testSH4(t *testing.T) {
	f := newFx(t)
	f.boardFixture()
	f.addCard("task t1")
	f.humanMess()
	h := f.humanState()
	before := f.sha(f.proj, "main")
	f.hookSweep()
	cs := f.commitsSince(before)
	if len(cs) != 1 {
		t.Fatalf("sweep --hook made %d commits, want the one board commit", len(cs))
	}
	for _, p := range f.pathsOf(cs[0]) {
		if !strings.HasPrefix(p, ".agent-kanban/") || strings.HasPrefix(p, ".agent-kanban/runtime/") {
			t.Errorf("the hook's board commit changed %s", p)
		}
	}
	if st := git(t, f.proj, "status", "--porcelain", "--untracked-files=all", "--", ".agent-kanban"); st != "" {
		t.Errorf("board files left uncommitted:\n%s", st)
	}
	f.wantHumanSame(h)
}

// SH5: a backlog a human staged is never committed by the hook.
func testSH5(t *testing.T) {
	f := newFx(t)
	f.appendFile("docs/BACKLOG.md", "- human staged queue\n")
	git(t, f.proj, "add", "docs/BACKLOG.md")
	index, h, before := f.indexListing(), f.humanState(), f.sha(f.proj, "main")
	r := f.hookSweep()
	f.wantNote(r, "QUEUE_STAGED")
	f.wantUnchanged("local", f.proj, before)
	if f.indexListing() != index {
		t.Errorf("the index changed")
	}
	f.wantHumanSame(h)
}

// SH6: a file the human stages at the moment of the queue commit stays out of it.
func testSH6(t *testing.T) {
	f := newFx(t)
	f.appendFile("docs/BACKLOG.md", "- orchestrator edit\n")
	f.hooks.beforeSweepCommit = func() error {
		writeFile(t, filepath.Join(f.proj, "notes.txt"), "staged in the race\n")
		git(t, f.proj, "add", "notes.txt")
		return nil
	}
	before := f.sha(f.proj, "main")
	f.hookSweep()
	f.wantOnlyPaths(before, queuePath)
	if len(f.commitsSince(before)) != 1 {
		t.Errorf("want one queue commit")
	}
	if st := git(t, f.proj, "status", "--porcelain", "--", "notes.txt"); !strings.HasPrefix(st, "M ") {
		t.Errorf("the human's staged notes.txt is no longer staged: %q", st)
	}
}

// SH7: without commit authorization the hook is read-only.
func testSH7(t *testing.T) {
	f := newFx(t)
	f.committing = false
	f.appendFile("docs/BACKLOG.md", "- edit\n")
	before := f.sha(f.proj, "main")
	f.hookSweep()
	f.wantUnchanged("local", f.proj, before)
	if st := git(t, f.proj, "status", "--porcelain", "--", "docs/BACKLOG.md"); st == "" {
		t.Errorf("the backlog edit was committed")
	}
}

// ---- knowledge learn ----

func (f *fx) learn(args ...string) result {
	f.t.Helper()
	return f.run(append([]string{"knowledge-learn"}, args...)...)
}

// wantLearned asserts `LEARNED <a> added, <s> skipped` (the API's shape; the design gives
// learn no result line).
func (f *fx) wantLearned(r result, added, skipped int) {
	f.t.Helper()
	f.want(r, "LEARNED")
	if want := fmt.Sprintf("LEARNED %d added, %d skipped", added, skipped); !strings.HasPrefix(r.last(), want) {
		f.t.Errorf("result %q, want %q", r.last(), want)
	}
}

const t1rel = "docs/agents/t1.md"

func (f *fx) t1() string { return readFile(f.t, filepath.Join(f.proj, "docs", "agents", "t1.md")) }

// section is the text of a level-2 section of a knowledge file, heading excluded.
func section(doc, name string) string {
	i := strings.Index(doc, "## "+name+"\n")
	if i < 0 {
		return ""
	}
	rest := doc[i+len(name)+4:]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		return rest[:j+1]
	}
	return rest
}

// KL1: without --commit it writes in place: the line lands in Landmines, nothing is committed.
func testKL1(t *testing.T) {
	f := newFx(t)
	before := f.sha(f.proj, "main")
	r := f.learn("t1: watch the line endings")
	f.wantLearned(r, 1, 0)
	if !strings.Contains(section(f.t1(), "Landmines"), "- watch the line endings\n") {
		t.Errorf("not in Landmines:\n%s", f.t1())
	}
	f.wantUnchanged("local", f.proj, before)
	if st := git(t, f.proj, "status", "--porcelain", "--", t1rel); st == "" {
		t.Errorf("want the file written in place, uncommitted")
	}
}

// KL2: each named section gets its line.
func testKL2(t *testing.T) {
	f := newFx(t)
	r := f.learn("t1/invariants: inv line", "t1/map: map line", "t1/verify: verify line", "t1/landmines: mine line")
	f.wantLearned(r, 4, 0)
	doc := f.t1()
	for name, line := range map[string]string{"Invariants": "inv line", "Map": "map line", "Verify": "verify line", "Landmines": "mine line"} {
		if !strings.Contains(section(doc, name), "- "+line+"\n") {
			t.Errorf("%q not in %s:\n%s", line, name, doc)
		}
	}
	if !strings.HasSuffix(strings.TrimRight(section(doc, "Map"), "\n"), "- map line") {
		t.Errorf("the line is not at the end of Map:\n%s", section(doc, "Map"))
	}
}

// KL3: duplicates are skipped: within one run and against the file.
func testKL3(t *testing.T) {
	f := newFx(t)
	r := f.learn("t1: once", "t1: once")
	f.wantLearned(r, 1, 1)
	r = f.learn("t1: once")
	f.wantLearned(r, 0, 1)
	if n := countLines(f.t1(), "- once"); n != 1 {
		t.Errorf("line appears %d times", n)
	}
}

// KL4: an unknown name is a NOTE and writes nothing.
func testKL4(t *testing.T) {
	f := newFx(t)
	r := f.learn("nobody: a line")
	f.wantNote(r, "KNOWLEDGE_UNKNOWN")
	f.wantNext(r, "DECIDE")
	if exists(filepath.Join(f.proj, "docs", "agents", "nobody.md")) {
		t.Errorf("learn created a knowledge file")
	}
}

// KL5: the size limits, 150 lines and 12,000 bytes, refuse the line and leave the file.
func testKL5(t *testing.T) {
	for _, c := range []struct {
		name string
		grow func(string) string
	}{
		{"lines", func(s string) string {
			for n := strings.Count(s, "\n"); n < 150; n++ {
				s += "- filler\n"
			}
			return s
		}},
		{"bytes", func(s string) string {
			return strings.Replace(s, "## Landmines\n", "## Landmines\n\n- "+strings.Repeat("x", 12000-len(s)-10)+"\n", 1)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFx(t)
			full := c.grow(knowledgeFile)
			writeFile(t, filepath.Join(f.proj, "docs", "agents", "t1.md"), full)
			r := f.learn("t1: one more line than fits")
			f.wantNote(r, "KNOWLEDGE_FULL")
			if f.t1() != full {
				t.Errorf("a full file changed")
			}
		})
	}
}

// KL6: --file holds one entry per line, # comments and blank lines allowed.
func testKL6(t *testing.T) {
	f := newFx(t)
	p := filepath.Join(f.dir, "learned.txt")
	writeFile(t, p, "# from the report\nt1: from the file\n\nt1/invariants: kept invariant\n")
	r := f.learn("--file", p)
	f.wantLearned(r, 2, 0)
	doc := f.t1()
	if !strings.Contains(section(doc, "Landmines"), "- from the file\n") || !strings.Contains(section(doc, "Invariants"), "- kept invariant\n") {
		t.Errorf("--file lines missing:\n%s", doc)
	}
	if strings.Contains(doc, "from the report") {
		t.Errorf("a comment was learned")
	}
}

// KL7: --commit commits the file by path with its trailer; staged human work stays staged
// and out of the commit; nothing is pushed.
func testKL7(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.proj, "notes.txt"), "human staged\n")
	git(t, f.proj, "add", "notes.txt")
	h := f.humanState()
	before, remote := f.sha(f.proj, "main"), f.refsOf(f.remote)
	r := f.learn("t1: committed line", "--commit")
	f.wantLearned(r, 1, 0)
	cs := f.commitsSince(before)
	if len(cs) != 1 {
		t.Fatalf("%d commits, want 1", len(cs))
	}
	if got := f.pathsOf(cs[0]); !eqStrings(got, []string{t1rel}) {
		t.Errorf("knowledge commit changed %q", got)
	}
	if msg := f.message(f.proj, cs[0]); !strings.Contains(msg, "Agent-Land: knowledge t1") {
		t.Errorf("knowledge commit trailer missing:\n%s", msg)
	}
	f.wantHumanSame(h)
	if f.refsOf(f.remote) != remote {
		t.Errorf("knowledge learn pushed")
	}
	if st := git(t, f.proj, "status", "--porcelain", "--", t1rel); st != "" {
		t.Errorf("the file is still dirty after --commit: %s", st)
	}
}

// KL8: --commit with a human editing the file skips it, changing nothing.
func testKL8(t *testing.T) {
	f := newFx(t)
	f.appendFile(t1rel, "- human draft\n")
	h, before := f.humanState(), f.sha(f.proj, "main")
	r := f.learn("t1: a line", "--commit")
	f.wantNote(r, "LEARNED_SKIPPED")
	f.wantNext(r, "DECIDE")
	f.wantUnchanged("local", f.proj, before)
	f.wantHumanSame(h)
}

// KL9: --commit without commit authorization stops.
func testKL9(t *testing.T) {
	f := newFx(t)
	f.committing = false
	before := f.sha(f.proj, "main")
	r := f.learn("t1: a line", "--commit")
	f.want(r, "STOP CONFIG_AUTHORIZATION")
	f.wantUnchanged("local", f.proj, before)
	if f.t1() != knowledgeFile {
		t.Errorf("the file changed on a stop")
	}
}

// KL10: --commit under a held lock stops LOCKED.
func testKL10(t *testing.T) {
	f := newFx(t)
	liveLock(t, f)
	before := f.sha(f.proj, "main")
	r := f.learn("t1: a line", "--commit")
	f.want(r, "STOP LOCKED")
	f.wantNext(r, "RETRY")
	f.wantUnchanged("local", f.proj, before)
	if f.t1() != knowledgeFile {
		t.Errorf("the file changed on a stop")
	}
}

// KL11: without --commit a dirty file is still written, keeping the human's edit.
func testKL11(t *testing.T) {
	f := newFx(t)
	f.appendFile(t1rel, "- human draft\n")
	r := f.learn("t1: added beside a draft")
	f.wantLearned(r, 1, 0)
	doc := f.t1()
	if !strings.Contains(doc, "- human draft\n") || !strings.Contains(doc, "- added beside a draft\n") {
		t.Errorf("want both lines:\n%s", doc)
	}
}

// ---- migrate ----

const hookCommand = `"$CLAUDE_PROJECT_DIR"/.claude/scaffold-audit/scaffold-audit sweep --hook --quiet --exit-zero`

func testdata(t *testing.T, rel string) string {
	t.Helper()
	return readFile(t, filepath.Join("testdata", filepath.FromSlash(rel)))
}

// legacyManifest is a pre-landing manifest, keys in this order, no landing object.
const legacyManifest = `{
  "harness_command": "sh verify.sh",
  "work_queue": "backlog",
  "knowledge_dir": "docs/agents",
  "runbooks": ["docs/runbooks/landing.md"],
  "status_file": "docs/STATUS.md"
}
`

const legacySettings = `{
  "permissions": { "allow": ["Bash(git status)"] },
  "hooks": {
    "SessionStart": [
      { "matcher": "startup",
        "hooks": [
          { "type": "command", "command": "\"$CLAUDE_PROJECT_DIR\"/.claude/scaffold-audit/scaffold-audit worktrees --clean --quiet --exit-zero" },
          { "type": "command", "command": "\"$CLAUDE_PROJECT_DIR\"/.claude/scaffold-audit/scaffold-audit knowledge --quiet --exit-zero" }
        ] },
      { "matcher": "resume", "hooks": [ { "type": "command", "command": "echo resumed" } ] }
    ],
    "PreToolUse": [ { "matcher": "Bash", "hooks": [ { "type": "command", "command": "echo pre" } ] } ]
  }
}
`

type legacyOpts struct {
	runbook   string            // docs/runbooks/landing.md content; "" for none
	operating string            // the Operating model section
	settings  string            // .claude/settings.json
	manifest  string            // .claude/scaffold.json
	edit      func(f *fx)       // more changes before the bootstrap commit
	files     map[string]string // extra files
}

// legacyFx is a project bootstrapped under the old prose runbook: the 3604f56 runbook as
// bootstrap filled it in, the old Operating model, the two session-start hook entries, a
// manifest with no landing object, all committed and pushed, plus an unpushed legacy
// "Update backlog" commit (no trailer) as the old step 11 made.
func legacyFx(t *testing.T, mod func(o *legacyOpts)) *fx {
	f := newFx(t)
	o := &legacyOpts{runbook: testdata(t, "legacy/landing.md"), operating: testdata(t, "legacy/operating-model.md"),
		settings: legacySettings, manifest: legacyManifest}
	if mod != nil {
		mod(o)
	}
	f.manifest = nil // every command reads .claude/scaffold.json, as after a real bootstrap
	writeFile(t, filepath.Join(f.proj, ".claude", "scaffold.json"), o.manifest)
	writeFile(t, filepath.Join(f.proj, "CLAUDE.md"), "# fixture\n\n"+o.operating)
	writeFile(t, filepath.Join(f.proj, ".claude", "settings.json"), o.settings)
	writeFile(t, filepath.Join(f.proj, "docs", "STATUS.md"), "# Status\n")
	if o.runbook != "" {
		writeFile(t, filepath.Join(f.proj, "docs", "runbooks", "landing.md"), o.runbook)
	}
	for rel, body := range o.files {
		writeFile(t, filepath.Join(f.proj, filepath.FromSlash(rel)), body)
	}
	if o.edit != nil {
		o.edit(f)
	}
	git(t, f.proj, "add", "-A")
	git(t, f.proj, "commit", "-q", "-m", "bootstrap (prose runbook)")
	git(t, f.proj, "push", "-q", "origin", "main")
	f.appendFile("docs/BACKLOG.md", "- left by the last session\n")
	git(t, f.proj, "commit", "-q", "-m", "Update backlog", "--", "docs/BACKLOG.md")
	landingT, operatingT := testdata(t, "new/landing.md"), testdata(t, "new/operating-model.md")
	f.adjust = func(p *Project) {
		p.LandingTemplate = landingT
		p.OperatingTemplate = operatingT
		p.SettingsRel = ".claude/settings.json"
		p.HookCommand = hookCommand
	}
	return f
}

func (f *fx) migrate(args ...string) result {
	f.t.Helper()
	return f.run(append([]string{"migrate"}, args...)...)
}

// snapshotTree is every file outside .git with its bytes.
func (f *fx) snapshotTree() map[string]string {
	f.t.Helper()
	out := map[string]string{}
	filepath.WalkDir(f.proj, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(f.proj, p)
			b, _ := os.ReadFile(p)
			out[filepath.ToSlash(rel)] = string(b)
		}
		return nil
	})
	return out
}

func (f *fx) wantTreeSame(before map[string]string) {
	f.t.Helper()
	after := f.snapshotTree()
	for k, v := range before {
		if after[k] != v {
			f.t.Errorf("%s changed", k)
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			f.t.Errorf("%s was created", k)
		}
	}
}

func (f *fx) manifestLanding() map[string]any {
	f.t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(readFile(f.t, filepath.Join(f.proj, ".claude", "scaffold.json"))), &m); err != nil {
		f.t.Fatalf("manifest is not JSON after migrate: %v", err)
	}
	l, _ := m["landing"].(map[string]any)
	return l
}

// templateItem is the Operating model item of tpl starting with lead, filled for this project.
func templateItem(t *testing.T, tpl, lead string) string {
	i := strings.Index(tpl, "\n"+lead)
	if i < 0 {
		t.Fatalf("template has no item %q", lead)
	}
	rest := tpl[i+1:]
	if j := strings.Index(rest[1:], "\n- "); j >= 0 {
		rest = rest[:j+2]
	}
	return strings.ReplaceAll(rest, "<audit>", ".claude/scaffold-audit/scaffold-audit")
}

// MG1: --dry-run writes nothing.
func testMG1(t *testing.T) {
	f := legacyFx(t, nil)
	tree, refs, index := f.snapshotTree(), f.refsOf(f.proj), f.indexListing()
	r := f.migrate("--dry-run")
	if !strings.HasPrefix(r.last(), "DRY-RUN") || r.exit != 0 {
		t.Errorf("dry run: exit %d, %q", r.exit, r.last())
	}
	f.wantTreeSame(tree)
	if f.refsOf(f.proj) != refs || f.indexListing() != index {
		t.Errorf("--dry-run changed refs or the index")
	}
}

// MG2: migrate does the whole layout change, commits nothing, and the project then lands
// through land, its legacy Update backlog commit accepted as own.
func testMG2(t *testing.T) {
	f := legacyFx(t, nil)
	writeFile(t, filepath.Join(f.proj, "notes.txt"), "human staged\n")
	git(t, f.proj, "add", "notes.txt")
	h := f.humanState()
	before := f.sha(f.proj, "main")
	oldClaude := readFile(t, filepath.Join(f.proj, "CLAUDE.md"))
	r := f.migrate()
	f.want(r, "MIGRATED")
	f.wantUnchanged("local", f.proj, before)
	f.wantHumanSame(h)
	if strings.Contains(r.out, "ASK RUNBOOK_CUSTOMIZED") || strings.Contains(r.out, "ASK OPERATING_MODEL_CUSTOMIZED") {
		t.Errorf("an unmodified template rendering was reported as customized:\n%s", r.out)
	}

	// The manifest: a landing object, other keys kept in order.
	l := f.manifestLanding()
	if l["branch"] != "main" || l["squash"] != false {
		t.Errorf("landing %v, want branch main, squash false", l)
	}
	// Pushing authorized and origin/HEAD is main, so the Writers item's isolation is valid.
	if l["worktrees"] != "isolation" {
		t.Errorf("landing.worktrees %v, want isolation (design 6: present in the Writers item and valid)", l["worktrees"])
	}
	raw := readFile(t, filepath.Join(f.proj, ".claude", "scaffold.json"))
	order := []string{`"harness_command"`, `"work_queue"`, `"knowledge_dir"`, `"runbooks"`, `"status_file"`}
	last := -1
	for _, k := range order {
		i := strings.Index(raw, k)
		if i <= last {
			t.Errorf("manifest key %s lost or out of order:\n%s", k, raw)
		}
		last = i
	}

	// The runbook: the new template, filled.
	want := strings.ReplaceAll(testdata(t, "new/landing.md"), "<audit>", ".claude/scaffold-audit/scaffold-audit")
	if got := readFile(t, filepath.Join(f.proj, "docs", "runbooks", "landing.md")); strings.TrimSpace(got) != strings.TrimSpace(want) {
		t.Errorf("runbook after migrate:\n%s\nwant\n%s", got, want)
	}

	// The Operating model: template items replaced, answers and fill-ins kept.
	cl := readFile(t, filepath.Join(f.proj, "CLAUDE.md"))
	opT := testdata(t, "new/operating-model.md")
	if w := templateItem(t, opT, "- Writers each get a worktree"); !strings.Contains(cl, w) {
		t.Errorf("the Writers item was not replaced by the template's:\n%s", cl)
	}
	if strings.Contains(cl, "git worktree add .worktrees/<task>") {
		t.Errorf("the old Writers instruction is still there")
	}
	for _, keep := range []string{"Committing: authorized. Pushing: authorized.", "Session-start hook: installed and observed.",
		"- Specialists: t1 (the fixture area).", "- This section governs only the main session"} {
		if !strings.Contains(cl, keep) {
			t.Errorf("CLAUDE.md lost %q", keep)
		}
	}
	for _, bad := range []string{"<audit>", "<installed", "<authorized", "<name> (<area>)"} {
		if strings.Contains(cl, bad) {
			t.Errorf("CLAUDE.md now holds the unfilled %q", bad)
		}
	}
	if !strings.HasPrefix(cl, "# fixture\n\n## Operating model\n") || len(cl) < len(oldClaude)/2 {
		t.Errorf("CLAUDE.md lost its structure:\n%s", cl)
	}

	// Settings: the two entries become the one sweep --hook; the rest is kept.
	var s struct {
		Permissions map[string]any `json:"permissions"`
		Hooks       map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type, Command string
			} `json:"hooks"`
		} `json:"hooks"`
	}
	sraw := readFile(t, filepath.Join(f.proj, ".claude", "settings.json"))
	if err := json.Unmarshal([]byte(sraw), &s); err != nil {
		t.Fatalf("settings.json is not JSON after migrate: %v\n%s", err, sraw)
	}
	if s.Permissions == nil || len(s.Hooks["PreToolUse"]) != 1 {
		t.Errorf("migrate dropped unrelated settings:\n%s", sraw)
	}
	n, resume := 0, false
	for _, e := range s.Hooks["SessionStart"] {
		for _, h := range e.Hooks {
			if h.Command == hookCommand {
				n++
			}
			if strings.Contains(h.Command, "worktrees --clean") || strings.Contains(h.Command, "scaffold-audit knowledge") {
				t.Errorf("an old entry is still there: %s", h.Command)
			}
			if e.Matcher == "resume" && h.Command == "echo resumed" {
				resume = true
			}
		}
	}
	if n != 1 || !resume {
		t.Errorf("SessionStart: %d sweep --hook entries (want 1), resume entry kept %v:\n%s", n, resume, sraw)
	}
	f.wantOutputMentions(r, "scaffold-commit")

	// Then the project commits the scaffold and lands through land.
	c := f.run("scaffold-commit")
	f.want(c, "COMMITTED")
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	lr := f.land(w.branch, "--task", task)
	f.wantLanded(lr, w.branch, "pushed", "")
	f.wantMergedOnce(tip)
	f.wantPushedEqual()
	if !strings.Contains(f.remoteFile("docs/BACKLOG.md"), "left by the last session") {
		t.Errorf("the legacy Update backlog commit did not go out with the landing")
	}
	if !strings.Contains(f.remoteFile("docs/runbooks/landing.md"), "scaffold-audit land <branch>") {
		t.Errorf("the migrated runbook is not on the remote")
	}
}

// MG3: a second migrate is NOTHING and writes nothing.
func testMG3(t *testing.T) {
	f := legacyFx(t, nil)
	f.want(f.migrate(), "MIGRATED")
	tree := f.snapshotTree()
	r := f.migrate()
	f.want(r, "NOTHING")
	f.wantTreeSame(tree)
}

// MG4: with pushing not authorized, isolation is invalid (design 2.2, 5.4), so worktrees
// is new even though the old Writers item mentions isolation.
func testMG4(t *testing.T) {
	f := legacyFx(t, func(o *legacyOpts) {
		o.operating = strings.Replace(o.operating, "Pushing: authorized.", "Pushing: not authorized.", 1)
	})
	f.pushing = false
	f.want(f.migrate(), "MIGRATED")
	if l := f.manifestLanding(); l["worktrees"] != "new" {
		t.Errorf("landing.worktrees %v with pushing not authorized, want new", l["worktrees"])
	}
}

// MG5: a project line in the runbook is reported, and the runbook is still rewritten.
func testMG5(t *testing.T) {
	const own = "14. **Publish docs.** Run `make docs` after every landing."
	f := legacyFx(t, func(o *legacyOpts) {
		o.runbook = strings.Replace(o.runbook, "\n**Rebuild**", "\n"+own+"\n\n**Rebuild**", 1)
	})
	r := f.migrate()
	f.want(r, "MIGRATED")
	if _, ok := r.lineWith("ASK RUNBOOK_CUSTOMIZED"); !ok {
		t.Fatalf("no ASK RUNBOOK_CUSTOMIZED:\n%s", r.out)
	}
	f.wantOutputMentions(r, "make docs")
	if got := readFile(t, filepath.Join(f.proj, "docs", "runbooks", "landing.md")); strings.Contains(got, "git merge --ff-only") {
		t.Errorf("the legacy runbook was left in place")
	}
}

// MG6: an Operating model item the user changed is reported and left alone.
func testMG6(t *testing.T) {
	const custom = "  are never pushed. Checks using the shared resources in STATUS run one at a time, and\n  writers run `make lint` before reporting.\n"
	f := legacyFx(t, func(o *legacyOpts) {
		o.operating = strings.Replace(o.operating,
			"  are never pushed. Checks using the shared resources in STATUS run one at a time.\n", custom, 1)
	})
	r := f.migrate()
	f.want(r, "MIGRATED")
	if _, ok := r.lineWith("ASK OPERATING_MODEL_CUSTOMIZED"); !ok {
		t.Errorf("no ASK OPERATING_MODEL_CUSTOMIZED:\n%s", r.out)
	}
	if cl := readFile(t, filepath.Join(f.proj, "CLAUDE.md")); !strings.Contains(cl, custom) {
		t.Errorf("the customized Writers item was rewritten:\n%s", cl)
	}
}

// MG7: a squash project landing on develop (the 9b6944f template): branch develop, squash
// true, and worktrees new since develop is not origin's HEAD.
func testMG7(t *testing.T) {
	f := legacyFx(t, func(o *legacyOpts) {
		o.runbook = testdata(t, "legacy/landing-squash-develop.md")
		o.operating = strings.NewReplacer("-b agent/<task> main`", "-b agent/<task> develop`",
			"landings push to main,", "landings push to develop,", "committed on main", "committed on develop").Replace(o.operating)
		o.edit = func(f *fx) {
			git(t, f.proj, "branch", "develop", "main")
		}
	})
	f.want(f.migrate(), "MIGRATED")
	l := f.manifestLanding()
	if l["branch"] != "develop" || l["squash"] != true {
		t.Errorf("landing %v, want branch develop, squash true", l)
	}
	if l["worktrees"] != "new" {
		t.Errorf("landing.worktrees %v; isolation is invalid where the branch is not origin's HEAD", l["worktrees"])
	}
}

// MG8: an older project: no landing runbook, the branch only in the hook's --main. The
// landing branch must be desktop, or an ASK; never a silent main.
func testMG8(t *testing.T) {
	f := legacyFx(t, func(o *legacyOpts) {
		o.runbook = ""
		o.manifest = strings.Replace(o.manifest, `["docs/runbooks/landing.md"]`, `[]`, 1)
		o.settings = strings.Replace(o.settings, "worktrees --clean --quiet", "worktrees --main desktop --clean --quiet", 1)
	})
	r := f.migrate()
	l := f.manifestLanding()
	_, asked := r.lineWith("ASK LANDING_BRANCH_UNKNOWN")
	switch {
	case l != nil && l["branch"] == "desktop":
	case asked && (l == nil || l["branch"] == nil):
	default:
		t.Errorf("landing %v (ASK %v): the project lands on desktop (its hook says --main desktop)\n%s", l, asked, r.out)
	}
}

// MG9: a committed audit bin/ that differs from the running binary is noted.
func testMG9(t *testing.T) {
	name := "scaffold-audit-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	f := legacyFx(t, func(o *legacyOpts) {
		o.files = map[string]string{".claude/scaffold-audit/bin/" + name: "an older build\n"}
	})
	r := f.migrate()
	f.wantNote(r, "BIN_COMMITTED_OLD")
}

// MG10: migrate under a held lock stops and writes nothing.
func testMG10(t *testing.T) {
	f := legacyFx(t, nil)
	liveLock(t, f)
	tree := f.snapshotTree()
	r := f.migrate()
	f.want(r, "STOP LOCKED")
	delete(tree, ".git/agent-land.lock")
	f.wantTreeSame(tree)
}

// MG11: after migrate, the runbook holds neither legacy step the audit flags
// (LANDING_RUNBOOK_LEGACY: `git merge --ff-only`, `worktrees ... --only`).
func testMG11(t *testing.T) {
	f := legacyFx(t, nil)
	f.want(f.migrate(), "MIGRATED")
	rb := readFile(t, filepath.Join(f.proj, "docs", "runbooks", "landing.md"))
	if strings.Contains(rb, "git merge --ff-only") || regexp.MustCompile(`worktrees .*--only`).MatchString(rb) {
		t.Errorf("legacy steps remain:\n%s", rb)
	}
	if !regexp.MustCompile("(?m)^\\s+\\.claude/scaffold-audit/scaffold-audit land ").MatchString(rb) ||
		!regexp.MustCompile("(?m)^\\s+\\.claude/scaffold-audit/scaffold-audit sweep\\s*$").MatchString(rb) {
		t.Errorf("the new runbook lacks the one-line land and sweep commands:\n%s", rb)
	}
}
