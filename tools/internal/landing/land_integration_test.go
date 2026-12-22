package landing

// Every case id in design 4.1, as subtests of TestLand named by id. Each asserts the result
// line's code, the remote's and local main's first-parent subjects, the human's index and
// working-tree bytes, and the worktree and branch state; fixture_test.go's checkSafety adds, for
// every case, that no agent branch reaches the remote and no stash entry exists.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

const task = "t1 task"

// wantLanded asserts a LANDED line: branch, local main's sha7, how (pushed, unpushed, already),
// and cleanup when given.
func (f *fx) wantLanded(r result, branch, how, cleanup string) {
	f.t.Helper()
	f.want(r, "LANDED")
	fields := strings.Fields(r.last())
	if len(fields) < 4 {
		f.t.Fatalf("LANDED line too short: %q", r.last())
	}
	if fields[1] != branch {
		f.t.Errorf("LANDED names %s, want %s", fields[1], branch)
	}
	if main := f.sha(f.proj, "refs/heads/main"); !strings.HasPrefix(main, fields[2]) || len(fields[2]) < 7 {
		f.t.Errorf("LANDED sha %s is not local main %s", fields[2], main)
	}
	if fields[3] != how {
		f.t.Errorf("LANDED %s, want %s: %q", fields[3], how, r.last())
	}
	if cleanup != "" && r.field("cleanup") != cleanup {
		f.t.Errorf("cleanup=%s, want %s: %q", r.field("cleanup"), cleanup, r.last())
	}
}

// wantPushedEqual asserts local main and the remote's main are the same commit.
func (f *fx) wantPushedEqual() {
	f.t.Helper()
	if l, r := f.sha(f.proj, "refs/heads/main"), f.sha(f.remote, "refs/heads/main"); l != r {
		f.t.Errorf("local main %s, remote main %s: want the landing pushed", l, r)
	}
}

// wantMergedOnce asserts tip is on the remote's main and merged exactly once in its history.
func (f *fx) wantMergedOnce(tip string) {
	f.t.Helper()
	if !f.isAncestor(f.remote, tip, "main") {
		f.t.Fatalf("branch tip %s is not on the remote's main", tip)
	}
	if n := f.mergesOf(f.remote, "main", tip); n != 1 {
		f.t.Errorf("the branch tip is a parent of %d merge commits on the remote, want exactly 1", n)
	}
}

// remoteFile is a file's content on the remote's main.
func (f *fx) remoteFile(rel string) string {
	f.t.Helper()
	out, err := gitOut(f.remote, "show", "main:"+rel)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fx) wantUnchanged(what, dir, before string) {
	f.t.Helper()
	if after := f.sha(dir, "refs/heads/main"); after != before {
		f.t.Errorf("%s main moved: %s -> %s, want unchanged", what, before, after)
	}
}

func (f *fx) wantOutputMentions(r result, s string) {
	f.t.Helper()
	if !strings.Contains(r.out, s) {
		f.t.Errorf("output does not mention %q:\n%s", s, r.out)
	}
}

// TestLandJ16 changes the process environment (locale), so it is a sequential top-level test:
// Go runs those before releasing any parallel top-level test (TestLand, TestCases).
func TestLandJ16(t *testing.T) { testJ16(t) }

func TestLand(t *testing.T) {
	t.Parallel() // overlaps TestCases and the other parallel top-level tests

	cases := []struct {
		id string
		fn func(t *testing.T)
	}{
		{"A2", testA2}, {"A2b", testA2b}, {"C4", testC4},
		{"M1", testM1}, {"M2", testM2}, {"M3", testM3}, {"M4", testM4}, {"M5", testM5}, {"M6", testM6},
		{"R1", testR1}, {"R2", testR2}, {"R3a", testR3a}, {"R3b", testR3b}, {"R3c", testR3c},
		{"R4", testR4}, {"R4b", testR4b},
		{"J1", testJ1}, {"J2", testJ2}, {"J3", testJ3}, {"J4", testJ4}, {"J5", testJ5}, {"J6", testJ6},
		{"J7", testJ7}, {"J8", testJ8}, {"J9", testJ9}, {"J10", testJ10}, {"J11", testJ11},
		{"J12", testJ12}, {"J13", testJ13}, {"J14", testJ14}, {"J15", testJ15}, {"J17", testJ17},
		{"J18", testJ18}, {"J19", testJ19}, {"J20", testJ20},
	}
	cases = append(cases, phase2Cases...)
	cases = append(cases, phase3Cases...)
	cases = append(cases, finalCases...)
	cases = append(cases, fixpass2Cases...)
	cases = append(cases, fixpass3Cases...)
	for _, c := range cases {
		c := c
		t.Run(c.id, func(t *testing.T) {
			t.Parallel()
			c.fn(t)
		})
	}
}

// A2: local main behind origin; Claude worktree from origin. LANDED pushed; the remote's first
// parent keeps the teammate's commit.
func testA2(t *testing.T) {
	f := newFx(t)
	f.mateCommitPush("b.txt", "mate-b\n")
	git(t, f.proj, "fetch", "-q", "origin")
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	h := f.humanState()
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "removed")
	f.wantFP("remote", f.remoteFP(), "Merge worktree-agent-t1: "+task, "teammate: b.txt", "init")
	f.wantFP("local", f.localFP(), "Merge worktree-agent-t1: "+task, "teammate: b.txt", "init")
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	f.wantHumanSame(h)
	f.wantRemoved(w)
}

// A2b: local main behind origin, where the teammate's commit touches .agent-kanban/: inspect
// (L4) must look at the branch's own commits only, so the landing does not stop
// BRANCH_TOUCHES_BOARD. A dry run first must write nothing.
func testA2b(t *testing.T) {
	f := newFx(t)
	f.mateEditPush("Update board", func(dir string) {
		writeFile(t, filepath.Join(dir, ".agent-kanban", "x.json"), "{}\n")
	})
	git(t, f.proj, "fetch", "-q", "origin")
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	localRefs, remoteRefs := f.refsOf(f.proj), f.refsOf(f.remote)
	dry := f.land(w.branch, "--task", task, "--dry-run")
	if strings.Contains(dry.out, "BRANCH_TOUCHES_BOARD") {
		t.Errorf("dry run reports the teammate's board file as the branch's:\n%s", dry.out)
	}
	if strings.Contains(dry.out, "x.json") {
		t.Errorf("dry run's plan names the teammate's .agent-kanban/x.json as a branch path:\n%s", dry.out)
	}
	if got := f.refsOf(f.proj); got != localRefs {
		t.Errorf("--dry-run changed local refs:\n before %s\n after  %s", localRefs, got)
	}
	if got := f.refsOf(f.remote); got != remoteRefs {
		t.Errorf("--dry-run changed the remote")
	}
	f.wantWTOnBranchClean(w, tip)

	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
	if strings.Contains(r.out, "BRANCH_TOUCHES_BOARD") {
		t.Errorf("land reports the teammate's board file:\n%s", r.out)
	}
	f.wantFP("remote", f.remoteFP(), "Merge worktree-agent-t1: "+task, "Update board", "init")
	f.wantPushedEqual()
}

// C4: board, two clones, the other clone pushed an "Update board" commit, local main behind.
// LANDED; card 2 in Review.
func testC4(t *testing.T) {
	f := newFx(t)
	f.boardFixture()
	f.addCard("task t1")
	w1 := f.claudeWT("t1")
	f.startCard(1, w1.branch)
	f.mateEditPush("Update board (other clone)", func(dir string) {
		writeFile(t, filepath.Join(dir, ".agent-kanban", "x.json"), "{}\n")
	})
	git(t, f.proj, "fetch", "-q", "origin")
	id := f.addCard("task t2")
	w2 := f.claudeWT("t2")
	f.startCard(id, w2.branch)
	tip := f.sha(f.proj, w2.branch)
	h := f.humanState()
	r := f.land(w2.branch, "--task", "t2 task")
	f.wantLanded(r, w2.branch, "pushed", "")
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	if !f.isAncestor(f.remote, f.sha(f.mate, "HEAD"), "main") {
		t.Errorf("the other clone's Update board commit is not on the remote's main")
	}
	if fp := f.remoteFP(); fp[len(fp)-1] != "init" {
		t.Errorf("remote first parent does not end at init: %q", fp)
	}
	f.wantHumanSame(h)
	if lane := f.cardLane(id); lane != store.Review {
		t.Errorf("card %d in %s after landing, want %s", id, lane, store.Review)
	}
	f.wantWTOnBranchClean(w1, f.sha(f.proj, w1.branch))
}

// M1: backlog, the other clone pushed "Update backlog", ours dirty in another hunk. LANDED;
// both edits on the remote; local status clean.
func testM1(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	f.mateEditPush("Update backlog", func(dir string) {
		p := filepath.Join(dir, "docs", "BACKLOG.md")
		writeFile(t, p, strings.Replace(readFile(t, p), "# Backlog\n", "# Backlog (shared)\n", 1))
	})
	p := filepath.Join(f.proj, "docs", "BACKLOG.md")
	writeFile(t, p, readFile(t, p)+"- our orchestrator item\n")
	// A second-boundary gap before the first test makes the rebuild's candidate a different
	// object from the first one, which stays only in the worktree's reflog.
	passes := 0
	f.hooks.afterBuild = func() error {
		if passes++; passes == 1 {
			time.Sleep(1100 * time.Millisecond)
		}
		return nil
	}
	r := f.land(w.branch, "--task", task)
	// removed, not ask: the only commits the worktree's reflog holds beyond the branch are the
	// candidates land itself built and tested (Agent-Land trailer), never writer work.
	f.wantLanded(r, w.branch, "pushed", "removed")
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	backlog := f.remoteFile("docs/BACKLOG.md")
	for _, s := range []string{"# Backlog (shared)", "- our orchestrator item"} {
		if !strings.Contains(backlog, s) {
			t.Errorf("remote BACKLOG.md lacks %q:\n%s", s, backlog)
		}
	}
	if st := git(t, f.proj, "status", "--porcelain", "--untracked-files=all"); st != "" {
		t.Errorf("local status not clean after landing:\n%s", st)
	}
	if fp := f.remoteFP(); fp[len(fp)-1] != "init" || !containsStr(fp, "Update backlog") {
		t.Errorf("remote first parent %q: want the other clone's Update backlog on it, ending at init", fp)
	}
}

// M2: backlog, same hunk on both sides. STOP QUEUE_CONFLICT; local main unchanged; worktree
// back on its branch, clean; the orchestrator's queue edit kept.
func testM2(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	mate := f.mateEditPush("Update backlog", func(dir string) {
		p := filepath.Join(dir, "docs", "BACKLOG.md")
		writeFile(t, p, readFile(t, p)+"- mate item\n")
	})
	p := filepath.Join(f.proj, "docs", "BACKLOG.md")
	ours := readFile(t, p) + "- our item\n"
	writeFile(t, p, ours)
	before := f.sha(f.proj, "refs/heads/main")
	r := f.land(w.branch, "--task", task)
	f.want(r, "STOP QUEUE_CONFLICT")
	f.wantNext(r, "ASK_USER")
	f.wantUnchanged("local", f.proj, before)
	if f.isAncestor(f.proj, tip, "main") {
		t.Errorf("the branch reached local main on a stop")
	}
	f.wantFP("local", f.localFP(), "init")
	if got := f.sha(f.remote, "main"); got != mate {
		t.Errorf("remote main %s, want the other clone's %s", got, mate)
	}
	if got := readFile(t, p); got != ours {
		t.Errorf("our BACKLOG.md edit changed:\n%q\nwant\n%q", got, ours)
	}
	f.wantWTOnBranchClean(w, tip)
}

// M3: the sweep committed the queue unpushed, then a landing. LANDED; the queue commit is
// pushed with it.
func testM3(t *testing.T) {
	f := newFx(t)
	p := filepath.Join(f.proj, "docs", "BACKLOG.md")
	writeFile(t, p, readFile(t, p)+"- sweep edit\n")
	git(t, f.proj, "commit", "-q", "-m", "Update backlog", "--trailer", "Agent-Land: queue", "--", "docs/BACKLOG.md")
	queue := f.sha(f.proj, "HEAD")
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	if !f.isAncestor(f.remote, queue, "main") {
		t.Errorf("the queue commit was not pushed with the landing")
	}
	if !strings.Contains(f.remoteFile("docs/BACKLOG.md"), "- sweep edit") {
		t.Errorf("remote BACKLOG.md lacks the sweep's edit")
	}
	fp := f.remoteFP()
	if fp[len(fp)-1] != "init" {
		t.Errorf("remote first parent %q does not end at init", fp)
	}
}

// M4: board, both clones changed board.json. LANDED or STOP QUEUE_CONFLICT as the content
// decides; never a half-landed main.
func testM4(t *testing.T) {
	f := newFx(t)
	f.boardFixture()
	f.addCard("task t1")
	w := f.claudeWT("t1")
	f.startCard(1, w.branch)
	tip := f.sha(f.proj, w.branch)
	mate := f.mateEditPush("Update board", func(dir string) {
		p := filepath.Join(dir, ".agent-kanban", "board.json")
		writeFile(t, p, readFile(t, p)+"\n")
	})
	if st := git(t, f.proj, "status", "--porcelain", "--", ".agent-kanban"); st == "" {
		t.Fatalf("fixture: our board is not dirty")
	}
	r := f.land(w.branch, "--task", task)
	switch r.code() {
	case "LANDED":
		f.wantLanded(r, w.branch, "pushed", "")
		f.wantPushedEqual()
		f.wantMergedOnce(tip)
		if !f.isAncestor(f.remote, mate, "main") {
			t.Errorf("the other clone's board commit is not on the remote's main")
		}
	case "STOP QUEUE_CONFLICT":
		f.want(r, "STOP QUEUE_CONFLICT")
		f.wantNext(r, "ASK_USER")
		if f.isAncestor(f.proj, tip, "main") {
			t.Errorf("half-landed: the branch is on local main after a stop")
		}
		if got := f.sha(f.remote, "main"); got != mate {
			t.Errorf("remote main moved on a stop")
		}
		f.wantWTOnBranchClean(w, tip)
	default:
		t.Fatalf("result %q, want LANDED or STOP QUEUE_CONFLICT\n%s", r.last(), r.out)
	}
}

// M5: rejected push, the teammate's commit conflicts with the landing. HELD REBUILD_CONFLICT
// with ASK_USER; a rerun after the user resolves resumes. Reading of "the user resolves": the
// teammate reverts the conflicting commit (the user's call, made on the other clone), and the
// rerun must push the held landing, merging the branch exactly once.
func testM5(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	var mate string
	f.hooks.beforePush = func(attempt int) error {
		if attempt == 1 && mate == "" {
			mate = f.mateCommitPush("a.txt", "mate-a\n")
		}
		return nil
	}
	h := f.humanState()
	r := f.land(w.branch, "--task", task)
	f.want(r, "HELD REBUILD_CONFLICT")
	f.wantNext(r, "ASK_USER")
	if f.hasNextRedispatch(r) {
		t.Errorf("a held landing must not be re-dispatched:\n%s", r.out)
	}
	held := strings.Fields(r.last())
	if len(held) < 4 || !strings.HasPrefix(f.sha(f.proj, "main"), strings.TrimSuffix(held[3], ":")) {
		t.Errorf("HELD line does not name local main's sha: %q", r.last())
	}
	f.wantFP("local", f.localFP(), "Merge worktree-agent-t1: "+task, "init")
	if got := f.sha(f.remote, "main"); got != mate {
		t.Errorf("remote main %s, want the teammate's %s", got, mate)
	}
	f.wantHumanSame(h)

	f.hooks = hooks{}
	git(t, f.mate, "revert", "--no-edit", "HEAD")
	git(t, f.mate, "push", "-q", "origin", "main")
	r = f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	if !f.isAncestor(f.remote, mate, "main") {
		t.Errorf("the teammate's commits are not on the remote's main after the resume")
	}
	if got := f.remoteFile("a.txt"); got != "v2 from t1\n" {
		t.Errorf("remote a.txt %q, want the landing's", got)
	}
	f.wantHumanSame(h)
}

func (f *fx) hasNextRedispatch(r result) bool { return r.hasNext("REDISPATCH") }

// M6: squash, the sweep's queue commit unpushed. LANDED; no merge commits on the remote.
func testM6(t *testing.T) {
	f := newFx(t)
	f.landing()["squash"] = true
	p := filepath.Join(f.proj, "docs", "BACKLOG.md")
	writeFile(t, p, readFile(t, p)+"- sweep edit\n")
	// The legacy own shape: subject exactly "Update backlog", queue paths only, no trailer.
	git(t, f.proj, "commit", "-q", "-m", "Update backlog", "--", "docs/BACKLOG.md")
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "removed")
	f.wantPushedEqual()
	if merges := git(t, f.remote, "rev-list", "--merges", "main"); merges != "" {
		t.Errorf("merge commits on the remote after a squash landing:\n%s", merges)
	}
	f.wantFP("remote", f.remoteFP(), task, "Update backlog", "init")
	if f.isAncestor(f.remote, tip, "main") {
		t.Errorf("the branch's own commit reached the remote; a squash lands its tree only")
	}
	if got := f.remoteFile("a.txt"); got != "v2 from t1\n" {
		t.Errorf("remote a.txt %q, want the squashed change", got)
	}
	f.wantRemoved(w)
}

// R1: the human's own unpushed commit touches only BACKLOG.md. STOP UNPUSHED_FOREIGN, listing
// its sha and subject.
func testR1(t *testing.T) {
	f := newFx(t)
	p := filepath.Join(f.proj, "docs", "BACKLOG.md")
	writeFile(t, p, readFile(t, p)+"- human reorder\n")
	git(t, f.proj, "commit", "-q", "-m", "Reorder backlog", "--", "docs/BACKLOG.md")
	foreign := f.sha(f.proj, "HEAD")
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	remoteBefore := f.sha(f.remote, "main")
	r := f.land(w.branch, "--task", task)
	f.want(r, "STOP UNPUSHED_FOREIGN")
	f.wantNext(r, "ASK_USER")
	f.wantOutputMentions(r, foreign[:7])
	f.wantOutputMentions(r, "Reorder backlog")
	f.wantUnchanged("local", f.proj, foreign)
	f.wantUnchanged("remote", f.remote, remoteBefore)
	f.wantWTOnBranchClean(w, tip)
}

// R2: squash, a human edit on a file the landing changes. STOP MAIN_DIRTY_OVERLAP; the branch
// never moved (its log still shows the original commits).
func testR2(t *testing.T) {
	f := newFx(t)
	f.landing()["squash"] = true
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	writeFile(t, filepath.Join(f.proj, "a.txt"), "human\n")
	before, remoteBefore := f.sha(f.proj, "main"), f.sha(f.remote, "main")
	h := f.humanState()
	r := f.land(w.branch, "--task", task)
	f.want(r, "STOP MAIN_DIRTY_OVERLAP")
	f.wantNext(r, "ASK_USER")
	f.wantOutputMentions(r, "a.txt")
	f.wantHumanSame(h)
	f.wantUnchanged("local", f.proj, before)
	f.wantUnchanged("remote", f.remote, remoteBefore)
	f.wantWTOnBranchClean(w, tip)
	if log := git(t, f.proj, "log", "--format=%s", w.branch); log != "task t1\ninit" {
		t.Errorf("branch log %q, want the original commits", log)
	}
}

// R3a: a human merge in progress in the main checkout. STOP MAIN_BUSY; MERGE_HEAD kept.
func testR3a(t *testing.T) {
	f := newFx(t)
	git(t, f.proj, "switch", "-q", "-c", "side")
	writeFile(t, filepath.Join(f.proj, "notes.txt"), "side\n")
	git(t, f.proj, "commit", "-q", "-am", "side")
	git(t, f.proj, "switch", "-q", "main")
	git(t, f.proj, "merge", "-q", "--no-ff", "--no-commit", "side")
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	mergeHead := readFile(t, filepath.Join(f.proj, ".git", "MERGE_HEAD"))
	index, h, before := f.indexListing(), f.humanState(), f.sha(f.proj, "main")
	r := f.land(w.branch, "--task", task)
	f.want(r, "STOP MAIN_BUSY")
	f.wantNext(r, "ASK_USER")
	if got, err := os.ReadFile(filepath.Join(f.proj, ".git", "MERGE_HEAD")); err != nil || string(got) != mergeHead {
		t.Errorf("MERGE_HEAD not kept: %v", err)
	}
	if got := f.indexListing(); got != index {
		t.Errorf("the human's index changed:\n before %s\n after  %s", index, got)
	}
	f.wantHumanSame(h)
	f.wantUnchanged("local", f.proj, before)
	f.wantWTOnBranchClean(w, tip)
}

// R3b: index.lock present in the main checkout. STOP MAIN_LOCKED after retries; the lock is
// someone else's and stays.
func testR3b(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	lock := filepath.Join(f.proj, ".git", "index.lock")
	writeFile(t, lock, "")
	before := f.sha(f.proj, "main")
	start := time.Now()
	r := f.land(w.branch, "--task", task)
	f.want(r, "STOP MAIN_LOCKED")
	f.wantNext(r, "RETRY")
	if d := time.Since(start); d < 5*time.Second {
		t.Errorf("MAIN_LOCKED after %v; the design retries 3 times over 10 s", d)
	}
	if !exists(lock) {
		t.Errorf("land removed the main checkout's index.lock")
	}
	f.wantUnchanged("local", f.proj, before)
	f.wantWTOnBranchClean(w, tip)
}

// R3c: index.lock appears after the fast-forward. LANDED with NOTE QUEUE_COMMIT_FAILED; main
// holds the landing; the orchestrator's queue edit is kept, uncommitted.
func testR3c(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	p := filepath.Join(f.proj, "docs", "BACKLOG.md")
	edited := readFile(t, p) + "- orchestrator item\n"
	writeFile(t, p, edited)
	lock := filepath.Join(f.proj, ".git", "index.lock")
	setAfterFF(&f.hooks, func() error {
		writeFile(t, lock, "")
		return nil
	})
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
	f.wantNote(r, "QUEUE_COMMIT_FAILED")
	if !f.isAncestor(f.proj, tip, "main") {
		t.Errorf("local main does not hold the landing")
	}
	f.wantMergedOnce(tip)
	if got := readFile(t, p); got != edited {
		t.Errorf("the queue edit changed: %q", got)
	}
	if !exists(lock) {
		t.Errorf("land removed an index.lock it did not create")
	}
	os.Rename(lock, filepath.Join(f.dir, "index.lock.left"))
}

// submoduleFixture is lib.sh's R4 setup: lib.git, a seed that adds it as submodule lib, and a
// harness that needs lib/lib.txt.
func submoduleFixture(t *testing.T) (*fx, string) {
	var lib string
	f := newFxSeeded(t, func(f *fx, sd string) {
		lib = filepath.Join(f.dir, "lib.git")
		git(t, f.dir, "init", "-q", "--bare", "-b", "main", lib)
		ls := filepath.Join(f.dir, "libseed")
		git(t, f.dir, "clone", "-q", lib, ls)
		writeFile(t, filepath.Join(ls, "lib.txt"), "lib\n")
		git(t, ls, "add", "-A")
		git(t, ls, "commit", "-q", "-m", "lib")
		git(t, ls, "push", "-q", "origin", "main")
		git(t, sd, "submodule", "add", "-q", lib, "lib")
		writeFile(t, filepath.Join(sd, "verify.sh"), "#!/bin/sh\n[ -f lib/lib.txt ] || { echo \"FAIL no lib\"; exit 1; }; echo PASS\n")
	})
	return f, lib
}

// R4: the writer bumped a submodule and pushed it. LANDED cleanup=removed via the automatic
// discard; NOTE SUBMODULES_LAG.
func testR4(t *testing.T) {
	f, _ := submoduleFixture(t)
	git(t, f.proj, "submodule", "update", "-q", "--init")
	w := f.claudeWT("t1")
	git(t, w.path, "submodule", "update", "-q", "--init")
	sub := filepath.Join(w.path, "lib")
	git(t, sub, "switch", "-q", "-c", "work")
	writeFile(t, filepath.Join(sub, "lib.txt"), "lib2\n")
	git(t, sub, "commit", "-q", "-am", "lib2")
	git(t, sub, "push", "-q", "origin", "HEAD:main")
	bumped := f.sha(sub, "HEAD")
	git(t, w.path, "add", "lib")
	git(t, w.path, "commit", "-q", "-m", "bump lib")
	tip := f.sha(f.proj, w.branch)
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "removed")
	f.wantNote(r, "SUBMODULES_LAG")
	f.wantNext(r, "TELL_USER")
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	if got := strings.Fields(git(t, f.remote, "ls-tree", "main", "lib")); len(got) < 3 || got[2] != bumped {
		t.Errorf("remote lib gitlink %v, want %s", got, bumped)
	}
	f.wantRemoved(w)
}

// R4b: a submodule, nothing else special. The harness passes because L7 initialises
// submodules in the test worktree (neither checkout initialised it).
func testR4b(t *testing.T) {
	f, _ := submoduleFixture(t)
	w := f.claudeWT("t1")
	if exists(filepath.Join(w.path, "lib", "lib.txt")) {
		t.Fatalf("fixture: lib initialised in the worktree")
	}
	tip := f.sha(f.proj, w.branch)
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	f.wantFP("remote", f.remoteFP(), "Merge worktree-agent-t1: "+task, "init")
}

// J1 (Major 1): the sweep's "Update board" commit unpushed; worktrees new bases on local main;
// the branch is clean. LANDED; L4 reports no board path.
func testJ1(t *testing.T) {
	f := newFx(t)
	f.boardFixture()
	f.addCard("task t1")
	git(t, f.proj, "add", "-A", "--", ".agent-kanban")
	git(t, f.proj, "commit", "-q", "-m", "Update board", "--trailer", "Agent-Land: queue", "--", ".agent-kanban")
	board := f.sha(f.proj, "main")
	w, nr := f.newWT("t1", 0)
	f.want(nr, "WORKTREE")
	if w.branch != "agent/t1" {
		t.Errorf("worktrees new branch %s, want agent/t1", w.branch)
	}
	if base := nr.worktreeBase(); base != "main@"+board[:7] {
		t.Errorf("worktrees new base %s, want main@%s (local main ahead with an own commit)", base, board[:7])
	}
	if !f.isAncestor(f.proj, board, w.branch) {
		t.Errorf("the new branch does not contain local main's board commit")
	}
	f.taskCommit(w, "t1")
	tip := f.sha(f.proj, w.branch)
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
	if strings.Contains(r.out, "BRANCH_TOUCHES_BOARD") {
		t.Errorf("L4 counted local main's board commit against the branch:\n%s", r.out)
	}
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	if !f.isAncestor(f.remote, board, "main") {
		t.Errorf("the own board commit was not pushed")
	}
}

// J2 (Major 2): Claude, board, hooks simulated with a main-checkout cwd; worktrees new
// --card 3. Card 3 records agent/k3-... before spawn; after land, the card is in Review.
func testJ2(t *testing.T) {
	f := newFx(t)
	f.boardFixture()
	f.addCard("task t1")
	f.addCard("task t2")
	id := f.addCard("task t3")
	if id != 3 {
		t.Fatalf("fixture: third card is %d", id)
	}
	w, nr := f.newWT("t3", 3)
	f.want(nr, "WORKTREE")
	if w.branch != "agent/k3-t3" {
		t.Errorf("branch %s, want agent/k3-t3", w.branch)
	}
	if want := filepath.Join(f.proj, ".worktrees", "k3-t3"); !sameFile(w.path, want) {
		t.Errorf("path %s, want %s", w.path, want)
	}
	if nr.note("BOARD_BRANCH_NOT_RECORDED") {
		t.Fatalf("the board edit failed:\n%s", nr.out)
	}
	if got := f.cardBranch(3); got != "agent/k3-t3" {
		t.Errorf("card 3 records branch %q before spawn, want agent/k3-t3", got)
	}
	// The orchestrator starts the card without --branch, from the main checkout.
	f.startCard(3, "")
	if got := f.cardBranch(3); got != "agent/k3-t3" {
		t.Errorf("card 3 branch %q after start from the main checkout, want agent/k3-t3 kept", got)
	}
	f.taskCommit(w, "t3")
	tip := f.sha(f.proj, w.branch)
	r := f.land(w.branch, "--task", "t3 task")
	f.wantLanded(r, w.branch, "pushed", "")
	f.wantMergedOnce(tip)
	if lane := f.cardLane(3); lane != store.Review {
		t.Errorf("card 3 in %s after landing, want %s", lane, store.Review)
	}
}

func sameFile(a, b string) bool {
	ia, err1 := os.Stat(a)
	ib, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ia, ib)
}

// J3 (Major 3): a fresh bootstrap: agent-kanban init, the scaffold drafted, scaffold-commit,
// then the first land. COMMITTED; the first LANDED pushed carries the scaffold commit; a fresh
// clone has the launcher. A human's unrelated dirty file stays out of the scaffold commit.
func testJ3(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.proj, "notes.txt"), "human, not scaffold\n")
	git(t, f.proj, "add", "notes.txt")
	writeFile(t, filepath.Join(f.proj, "b.txt"), "human unstaged\n")
	h := f.humanState()
	f.initBoard()
	// The scaffold draft: the manifest now names the board, CLAUDE.md grew, a new specialist.
	m, _ := jsonIndent(f.manifest)
	writeFile(t, filepath.Join(f.proj, ".claude", "scaffold.json"), m)
	cl := filepath.Join(f.proj, "CLAUDE.md")
	writeFile(t, cl, readFile(t, cl)+"\n## Work queue\n\nThe board.\n")
	writeFile(t, filepath.Join(f.proj, "docs", "agents", "t2.md"), strings.Replace(knowledgeFile, "t1", "t2", 1))
	before := f.sha(f.proj, "main")

	// The orchestrator drafted these by hand (no tool recorded writing them), so it declares
	// them (regrade finding 2); the board files are the work queue and always go in.
	r := f.run("scaffold-commit", "--include", ".claude/scaffold.json", "--include", "CLAUDE.md",
		"--include", "docs/agents/t2.md", "--include", ".gitignore")
	f.want(r, "COMMITTED")
	f.wantHumanSame(h)
	sc := f.sha(f.proj, "main")
	if sc == before || f.sha(f.proj, "main^") != before {
		t.Fatalf("scaffold-commit did not add one commit on main")
	}
	if got := strings.Fields(r.last()); len(got) < 2 || !strings.HasPrefix(sc, got[1]) {
		t.Errorf("COMMITTED names %v, want %s", got, sc[:7])
	}
	msg := git(t, f.proj, "log", "-1", "--format=%B", "main")
	if !strings.HasPrefix(msg, "Bootstrap scaffold") || !strings.Contains(msg, "Agent-Land: scaffold") {
		t.Errorf("scaffold commit message %q", msg)
	}
	paths := strings.Split(git(t, f.proj, "diff-tree", "--no-commit-id", "-r", "--name-only", "main"), "\n")
	for _, want := range []string{".agent-kanban/agent-kanban", ".agent-kanban/board.json", ".claude/scaffold.json", "CLAUDE.md", "docs/agents/t2.md", ".gitignore"} {
		if !containsStr(paths, want) {
			t.Errorf("scaffold commit lacks %s: %q", want, paths)
		}
	}
	for _, not := range []string{"notes.txt", "b.txt"} {
		if containsStr(paths, not) {
			t.Errorf("scaffold commit took the human's %s", not)
		}
	}

	w, nr := f.newWT("t1", 0)
	f.want(nr, "WORKTREE")
	f.taskCommit(w, "t1")
	tip := f.sha(f.proj, w.branch)
	lr := f.land(w.branch, "--task", task)
	f.wantLanded(lr, w.branch, "pushed", "")
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	if !f.isAncestor(f.remote, sc, "main") {
		t.Errorf("the first landing did not carry the scaffold commit")
	}
	f.wantHumanSame(h)
	fresh := filepath.Join(f.dir, "fresh")
	git(t, f.dir, "clone", "-q", f.remote, fresh)
	if !exists(filepath.Join(fresh, ".agent-kanban", "agent-kanban")) {
		t.Errorf("a fresh clone has no board launcher")
	}
}

// J4 (rebuild minor): push rejected once, no conflict. LANDED pushed; the branch is merged
// exactly once in all of history and the rebuild merge has origin as its first parent.
func testJ4(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	var mate string
	f.hooks.beforePush = func(attempt int) error {
		if mate == "" {
			mate = f.mateCommitPush("b.txt", "mate-b\n")
		}
		return nil
	}
	h := f.humanState()
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	if n := f.mergesOf(f.proj, "main", tip); n != 1 {
		t.Errorf("local history merges the branch %d times, want 1", n)
	}
	if got := f.sha(f.remote, "main^1"); got != mate {
		t.Errorf("the rebuild's first parent is %s, want origin's %s", got, mate)
	}
	if msg := git(t, f.remote, "log", "-1", "--format=%B", "main"); !strings.Contains(msg, "Agent-Land: rebuild") {
		t.Errorf("the rebuild commit carries no rebuild trailer:\n%s", msg)
	}
	if got := f.remoteFile("b.txt"); got != "mate-b\n" {
		t.Errorf("the teammate's change was lost: b.txt %q", got)
	}
	f.wantHumanSame(h)
}

// J5 (cleanup minor): the writer left an ignored .env in the worktree. LANDED cleanup=ask with
// RESUME_WRITER; after it is gone, --cleanup-only removes the worktree.
func testJ5(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	env := filepath.Join(w.path, ".env")
	writeFile(t, env, "SECRET=1\n")
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "ask")
	if _, ok := r.lineWith("ASK "); !ok {
		t.Errorf("cleanup=ask without an ASK line:\n%s", r.out)
	}
	f.wantNext(r, "RESUME_WRITER")
	if !exists(env) {
		t.Fatalf("cleanup deleted the kept file")
	}
	// The writer deletes it (moved out of the worktree here).
	if err := os.Rename(env, filepath.Join(f.dir, "env.moved")); err != nil {
		t.Fatal(err)
	}
	main := f.sha(f.proj, "main")
	r = f.land(w.branch, "--cleanup-only")
	f.wantLanded(r, w.branch, "already", "removed")
	f.wantRemoved(w)
	f.wantUnchanged("local", f.proj, main)
}

// J6: rerun after LANDED. LANDED already, no new commits: once with the worktree kept (an ASK
// at cleanup), once after the worktree and its branch were removed (NOTE ALREADY_REMOVED, the
// L11 line for a worktree already gone with its branch).
func testJ6(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	writeFile(t, filepath.Join(w.path, ".env"), "SECRET=1\n")
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "ask")
	local, remote := f.refsOf(f.proj), f.refsOf(f.remote)
	r = f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "already", "")
	if got := f.refsOf(f.proj); got != local {
		t.Errorf("a rerun changed local refs:\n before %s\n after  %s", local, got)
	}
	if got := f.refsOf(f.remote); got != remote {
		t.Errorf("a rerun changed the remote")
	}

	g := newFx(t)
	w2 := g.claudeWT("t1")
	r = g.land(w2.branch, "--task", task)
	g.wantLanded(r, w2.branch, "pushed", "removed")
	g.wantRemoved(w2)
	local, remote = g.refsOf(g.proj), g.refsOf(g.remote)
	r = g.land(w2.branch, "--task", task)
	g.wantLanded(r, w2.branch, "already", "")
	g.wantNote(r, "ALREADY_REMOVED")
	if got := g.refsOf(g.proj); got != local {
		t.Errorf("a rerun after removal changed local refs")
	}
	if got := g.refsOf(g.remote); got != remote {
		t.Errorf("a rerun after removal changed the remote")
	}
}

// J7: a crash after L6, after L7, and after L8 (seams that end the run). The rerun lands once;
// no duplicate merges.
func testJ7(t *testing.T) {
	crash := fmt.Errorf("simulated crash")
	for _, c := range []struct {
		name string
		set  func(h *hooks)
		main bool // local main holds the landing after the crash
	}{
		{"afterBuild", func(h *hooks) { h.afterBuild = func() error { return crash } }, false},
		{"beforeFF", func(h *hooks) { h.beforeFF = func() error { return crash } }, false},
		{"beforePush", func(h *hooks) { h.beforePush = func(int) error { return crash } }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFx(t)
			w := f.claudeWT("t1")
			tip := f.sha(f.proj, w.branch)
			before, remoteBefore := f.sha(f.proj, "main"), f.sha(f.remote, "main")
			c.set(&f.hooks)
			r := f.land(w.branch, "--task", task)
			if r.exit != 3 {
				t.Fatalf("crash seam: exit %d, want 3\n%s", r.exit, r.out)
			}
			f.wantUnchanged("remote", f.remote, remoteBefore)
			if c.main {
				if !f.isAncestor(f.proj, tip, "main") {
					t.Errorf("after L8, local main does not hold the landing")
				}
			} else {
				f.wantUnchanged("local", f.proj, before)
			}
			// A real crash leaves the lock with a dead pid; this process is still alive.
			if exists(filepath.Join(f.proj, ".git", "agent-land.lock")) {
				writeStaleLock(t, f)
			}
			f.hooks = hooks{}
			r = f.land(w.branch, "--task", task)
			f.wantLanded(r, w.branch, "pushed", "")
			f.wantPushedEqual()
			f.wantMergedOnce(tip)
			if n := f.mergesOf(f.proj, "main", tip); n != 1 {
				t.Errorf("local history merges the branch %d times, want 1", n)
			}
			f.wantFP("remote", f.remoteFP(), "Merge worktree-agent-t1: "+task, "init")
		})
	}
}

// J8: a second land while one holds the lock; a stale lock with a dead pid. STOP LOCKED; NOTE
// LOCK_STALE then LANDED.
func testJ8(t *testing.T) {
	t.Run("held", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		w := f.claudeWT("t1")
		other := f.claudeWT("t2")
		var inner result
		f.hooks.afterBuild = func() error {
			inner = f.runHooks(hooks{}, "land", other.branch, "--task", "t2 task")
			return nil
		}
		r := f.land(w.branch, "--task", task)
		f.wantLanded(r, w.branch, "pushed", "")
		if inner.code() != "STOP LOCKED" {
			t.Fatalf("a second land under the lock: %q, want STOP LOCKED\n%s", inner.last(), inner.out)
		}
		if inner.exit != 1 {
			t.Errorf("STOP LOCKED exit %d, want 1", inner.exit)
		}
		f.wantNext(inner, "RETRY")
		f.wantWTOnBranchClean(other, f.sha(f.proj, other.branch))
	})
	t.Run("stale", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		w := f.claudeWT("t1")
		writeStaleLock(t, f)
		r := f.land(w.branch, "--task", task)
		f.wantNote(r, "LOCK_STALE")
		f.wantLanded(r, w.branch, "pushed", "")
	})
	// Not in the 4.1 table: the safest reading of 2.0's Lock rule, which makes a lock stale only
	// for a dead pid on this host or an age past the harness timeout plus 15 minutes. A lock
	// just created and not yet written (O_EXCL, then the write) is neither, so it holds.
	t.Run("unreadable-fresh", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		w := f.claudeWT("t1")
		tip := f.sha(f.proj, w.branch)
		lock := filepath.Join(f.proj, ".git", "agent-land.lock")
		writeFile(t, lock, "")
		before := f.sha(f.proj, "main")
		r := f.land(w.branch, "--task", task)
		f.want(r, "STOP LOCKED")
		f.wantNext(r, "RETRY")
		f.wantUnchanged("local", f.proj, before)
		f.wantWTOnBranchClean(w, tip)
		if !exists(lock) {
			t.Errorf("land removed a lock it could not read")
		}
	})
}

// J9: the harness fails; the harness times out (a sleeping script). STOP HARNESS_FAILED /
// HARNESS_TIMEOUT; the worktree back on its branch; no orphan process.
func testJ9(t *testing.T) {
	t.Run("failed", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		w := f.claudeWT("t1")
		writeFile(t, filepath.Join(w.path, "fail.txt"), "FAIL\n")
		tip := f.commitAll(w, "break the harness")
		before := f.sha(f.proj, "main")
		r := f.land(w.branch, "--task", task)
		f.want(r, "STOP HARNESS_FAILED")
		f.wantNext(r, "REDISPATCH")
		indented := false
		for _, l := range r.lines {
			if (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) && strings.Contains(l, "FAIL") {
				indented = true
			}
		}
		if !indented {
			t.Errorf("the harness log's tail is not indented above the result:\n%s", r.out)
		}
		logs, _ := filepath.Glob(filepath.Join(f.proj, ".git", "agent-land", "logs", "*.log"))
		if len(logs) == 0 {
			t.Errorf("no harness log under .git/agent-land/logs")
		}
		f.wantUnchanged("local", f.proj, before)
		f.wantWTOnBranchClean(w, tip)
	})
	t.Run("timeout", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.landing()["harness_timeout"] = "3s"
		w := f.claudeWT("t1")
		marker := filepath.ToSlash(filepath.Join(f.dir, "orphan-marker"))
		// The late write is a grandchild of the harness shell, so only a process-tree kill stops it.
		writeFile(t, filepath.Join(w.path, "verify.sh"),
			"#!/bin/sh\nsh -c 'sleep 8; echo late > \""+marker+"\"'\necho PASS\n")
		tip := f.commitAll(w, "slow harness")
		before := f.sha(f.proj, "main")
		r := f.land(w.branch, "--task", task)
		f.want(r, "STOP HARNESS_TIMEOUT")
		f.wantNext(r, "REDISPATCH")
		// The grandchild started before land returned, so it would write within 8 s of the return;
		// a land that waited on it instead returns after the write. Either way the marker shows it.
		if !neverAppears(filepath.FromSlash(marker), 9*time.Second) {
			t.Errorf("an orphan of the timed-out harness kept running and wrote %s", marker)
		}
		f.wantUnchanged("local", f.proj, before)
		f.wantWTOnBranchClean(w, tip)
	})
}

// J10: the branch touches .agent-kanban/. STOP BRANCH_TOUCHES_BOARD; the live board
// byte-identical.
func testJ10(t *testing.T) {
	f := newFx(t)
	f.boardFixture()
	f.addCard("task t1")
	w := f.claudeWT("t1")
	f.startCard(1, w.branch)
	writeFile(t, filepath.Join(w.path, ".agent-kanban", "x.json"), "{}\n")
	tip := f.commitAll(w, "touch the board")
	board, before := f.boardBytes(), f.sha(f.proj, "main")
	r := f.land(w.branch, "--task", task)
	f.want(r, "STOP BRANCH_TOUCHES_BOARD")
	f.wantNext(r, "RESUME_WRITER")
	after := f.boardBytes()
	if len(after) != len(board) {
		t.Errorf("board files: %d before, %d after", len(board), len(after))
	}
	for k, v := range board {
		if after[k] != v {
			t.Errorf("live board file %s changed", k)
		}
	}
	f.wantUnchanged("local", f.proj, before)
	f.wantWTOnBranchClean(w, tip)
}

// J11: an unrelated human staged edit, an unstaged edit elsewhere, a file staged and then
// edited again, and an untracked file. LANDED; all byte-identical and still staged, unstaged,
// or untracked as they were.
func testJ11(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	writeFile(t, filepath.Join(f.proj, "notes.txt"), "human staged\n")
	git(t, f.proj, "add", "notes.txt")
	writeFile(t, filepath.Join(f.proj, "b.txt"), "human staged b\n")
	git(t, f.proj, "add", "b.txt")
	writeFile(t, filepath.Join(f.proj, "b.txt"), "human staged b, then edited\n")
	writeFile(t, filepath.Join(f.proj, "docs", "agents", "t1.md"), knowledgeFile+"human unstaged\n")
	writeFile(t, filepath.Join(f.proj, "human-untracked.txt"), "mine\n")
	h := f.humanState()
	if len(h) != 4 {
		t.Fatalf("fixture: %d human paths, want 4: %v", len(h), h)
	}
	// The orchestrator's queue edit, so L9b's queue commit runs beside the human's staged files.
	p := filepath.Join(f.proj, "docs", "BACKLOG.md")
	writeFile(t, p, readFile(t, p)+"- orchestrator item\n")
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "")
	f.wantHumanSame(h)
	if !strings.Contains(f.remoteFile("docs/BACKLOG.md"), "- orchestrator item") {
		t.Errorf("the queue edit was not committed and pushed")
	}
	root := git(t, f.remote, "rev-list", "--max-parents=0", "main")
	if diff := git(t, f.remote, "diff", "--name-only", root, "main", "--", "notes.txt", "b.txt", "docs/agents/t1.md", "human-untracked.txt"); diff != "" {
		t.Errorf("the human's files reached the remote: %s", diff)
	}
	f.wantPushedEqual()
	f.wantMergedOnce(tip)
	f.wantFP("remote", f.remoteFP(), "Update backlog", "Merge worktree-agent-t1: "+task, "init")
	if got := readFile(t, filepath.Join(f.proj, "a.txt")); got != "v2 from t1\n" {
		t.Errorf("the main checkout's a.txt %q, want the landing's", got)
	}
}

// J12: --learned twice with the same line; the file at the size limit; a human editing the
// file. One line added; KNOWLEDGE_FULL; LEARNED_SKIPPED.
func testJ12(t *testing.T) {
	const line = "watch the a.txt line endings"
	t.Run("dedupe", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		w := f.claudeWT("t1")
		r := f.land(w.branch, "--task", task, "--learned", "t1: "+line, "--learned", "t1: "+line)
		f.wantLanded(r, w.branch, "pushed", "")
		got := f.remoteFile("docs/agents/t1.md")
		if n := countLines(got, "- "+line); n != 1 {
			t.Errorf("the learned line appears %d times, want 1:\n%s", n, got)
		}
		lm := strings.Index(got, "## Landmines")
		vf := strings.Index(got, "## Verify")
		at := strings.Index(got, "- "+line)
		if !(lm >= 0 && lm < at && at < vf) {
			t.Errorf("the learned line is not in the Landmines section:\n%s", got)
		}
		f.wantPushedEqual()
		if st := git(t, f.proj, "status", "--porcelain", "--", "docs/agents"); st != "" {
			t.Errorf("knowledge file left dirty: %s", st)
		}
		found := false
		for _, s := range strings.Split(git(t, f.remote, "log", "--format=%B%x00", "main", "--", "docs/agents/t1.md"), "\x00") {
			if strings.Contains(s, "Agent-Land: knowledge t1") {
				found = true
			}
		}
		if !found {
			t.Errorf("no commit with the trailer Agent-Land: knowledge t1 changed the file")
		}
		// A second landing passing the same line again adds nothing.
		w2 := f.claudeWTFrom("t2", "origin/main")
		r = f.land(w2.branch, "--task", "t2 task", "--learned", "t1: "+line)
		f.wantLanded(r, w2.branch, "pushed", "")
		if n := countLines(f.remoteFile("docs/agents/t1.md"), "- "+line); n != 1 {
			t.Errorf("after a second landing the line appears %d times, want 1", n)
		}
	})
	t.Run("full", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		full := knowledgeFile
		for n := strings.Count(full, "\n"); n < 150; n++ {
			full += "- filler line\n"
		}
		if n := strings.Count(full, "\n"); n != 150 {
			t.Fatalf("fixture: %d lines", n)
		}
		p := filepath.Join(f.proj, "docs", "agents", "t1.md")
		writeFile(t, p, full)
		git(t, f.proj, "commit", "-q", "-am", "fill t1")
		git(t, f.proj, "push", "-q", "origin", "main")
		w := f.claudeWTFrom("t1", "origin/main")
		r := f.land(w.branch, "--task", task, "--learned", "t1: "+line)
		f.wantLanded(r, w.branch, "pushed", "")
		f.wantNote(r, "KNOWLEDGE_FULL")
		f.wantNext(r, "DECIDE")
		if got := f.remoteFile("docs/agents/t1.md"); got != full {
			t.Errorf("a full knowledge file was changed")
		}
		if got := readFile(t, p); got != full {
			t.Errorf("the main checkout's full knowledge file was changed")
		}
	})
	t.Run("human-editing", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		w := f.claudeWT("t1")
		p := filepath.Join(f.proj, "docs", "agents", "t1.md")
		writeFile(t, p, knowledgeFile+"- human draft\n")
		h := f.humanState()
		r := f.land(w.branch, "--task", task, "--learned", "t1: "+line)
		f.wantLanded(r, w.branch, "pushed", "")
		f.wantNote(r, "LEARNED_SKIPPED")
		f.wantNext(r, "DECIDE")
		f.wantHumanSame(h)
		if got := f.remoteFile("docs/agents/t1.md"); got != knowledgeFile {
			t.Errorf("the remote knowledge file changed while a human was editing it:\n%s", got)
		}
	})
}

// claudeWTFrom is claudeWT from a given start point.
func (f *fx) claudeWTFrom(name, from string) wt {
	f.t.Helper()
	git(f.t, f.proj, "fetch", "-q", "origin")
	w := wt{"worktree-agent-" + name, filepath.Join(f.proj, ".claude", "worktrees", "agent-"+name)}
	git(f.t, f.proj, "worktree", "add", "-q", "-b", w.branch, w.path, from)
	writeFile(f.t, filepath.Join(w.path, name+"-new.txt"), "new\n")
	f.commitAll(w, "task "+name)
	return w
}

// J13: pushing not authorized. LANDED unpushed; no push and no fetch attempted; the base is
// local main.
func testJ13(t *testing.T) {
	f := newFx(t)
	f.pushing = false
	f.mateCommitPush("b.txt", "mate-b\n")
	w := f.claudeWT("t1") // origin/main is still init: proj never fetched
	tip := f.sha(f.proj, w.branch)
	remote, tracking := f.refsOf(f.remote), f.sha(f.proj, "refs/remotes/origin/main")
	h := f.humanState()
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "unpushed", "")
	if got := f.refsOf(f.remote); got != remote {
		t.Errorf("the remote changed with pushing not authorized")
	}
	if got := f.sha(f.proj, "refs/remotes/origin/main"); got != tracking {
		t.Errorf("origin/main moved: land fetched with pushing not authorized")
	}
	f.wantFP("local", f.localFP(), "Merge worktree-agent-t1: "+task, "init")
	if !f.isAncestor(f.proj, tip, "main") {
		t.Errorf("local main does not hold the landing")
	}
	f.wantHumanSame(h)
}

// J15: a protected branch (a pre-receive hook in remote.git that exits 1). HELD PUSH_REJECTED.
func testJ15(t *testing.T) {
	f := newFx(t)
	hook := filepath.Join(f.remote, "hooks", "pre-receive")
	writeFile(t, hook, "#!/bin/sh\necho protected branch >&2\nexit 1\n")
	os.Chmod(hook, 0o755)
	w := f.claudeWT("t1")
	tip := f.sha(f.proj, w.branch)
	remoteBefore := f.sha(f.remote, "main")
	r := f.land(w.branch, "--task", task)
	f.want(r, "HELD PUSH_REJECTED")
	f.wantNext(r, "ASK_USER")
	f.wantUnchanged("remote", f.remote, remoteBefore)
	if !f.isAncestor(f.proj, tip, "main") {
		t.Errorf("a held landing is not on local main")
	}
	f.wantFP("local", f.localFP(), "Merge worktree-agent-t1: "+task, "init")
}

// J16: core.autocrlf=true, a path with spaces and non-ASCII, a German locale. The same results
// as the plain cases: a landing, and a conflict that names the path exactly.
func testJ16(t *testing.T) {
	t.Setenv("LANGUAGE", "de")
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	t.Setenv("LANG", "de_DE.UTF-8")
	const odd = "dir with space/naïve é.txt"
	t.Run("land", func(t *testing.T) {
		f := newFx(t)
		git(t, f.proj, "config", "core.autocrlf", "true")
		w := f.claudeWT("t1")
		writeFile(t, filepath.Join(w.path, filepath.FromSlash(odd)), "odd\n")
		tip := f.commitAll(w, "odd path")
		writeFile(t, filepath.Join(f.proj, "human dir", "ümlaut file.txt"), "mine\n")
		writeFile(t, filepath.Join(f.proj, "notes.txt"), "human\n")
		h := f.humanState()
		r := f.land(w.branch, "--task", task)
		f.wantLanded(r, w.branch, "pushed", "removed")
		f.wantPushedEqual()
		f.wantMergedOnce(tip)
		if ls := git(t, f.remote, "-c", "core.quotePath=false", "ls-tree", "-r", "--name-only", "main"); !strings.Contains(ls, odd) {
			t.Errorf("the remote lacks %q:\n%s", odd, ls)
		}
		f.wantHumanSame(h)
		f.wantRemoved(w)
	})
	t.Run("conflict", func(t *testing.T) {
		f := newFx(t)
		git(t, f.proj, "config", "core.autocrlf", "true")
		w := f.claudeWT("t1")
		writeFile(t, filepath.Join(w.path, filepath.FromSlash(odd)), "ours\n")
		tip := f.commitAll(w, "odd path")
		mate := f.mateCommitPush(odd, "theirs\n")
		before := f.sha(f.proj, "main")
		r := f.land(w.branch, "--task", task)
		f.want(r, "STOP MERGE_CONFLICT")
		f.wantNext(r, "REDISPATCH")
		f.wantOutputMentions(r, odd)
		f.wantUnchanged("local", f.proj, before)
		if got := f.sha(f.remote, "main"); got != mate {
			t.Errorf("remote moved on a stop")
		}
		f.wantWTOnBranchClean(w, tip)
	})
}

// J17: worktrees new: an idempotent rerun, an existing branch, a path that exists, not
// ignored, the board not committed, a fetch failure, no commit authorization, isolation, and
// the origin base when local main is behind.
func testJ17(t *testing.T) {
	t.Run("idempotent", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		w, r := f.newWT("t1", 0)
		f.want(r, "WORKTREE")
		if w.branch != "agent/t1" || !sameFile(w.path, filepath.Join(f.proj, ".worktrees", "t1")) {
			t.Errorf("WORKTREE %s %s, want agent/t1 at .worktrees/t1", w.path, w.branch)
		}
		if !filepath.IsAbs(w.path) {
			t.Errorf("WORKTREE path %s is not absolute", w.path)
		}
		if base := r.worktreeBase(); base != "origin/main@"+f.sha(f.proj, "main")[:7] {
			t.Errorf("base %s, want origin/main@<sha7> (local main equal to origin)", base)
		}
		if gitOK(f.proj, "rev-parse", "--abbrev-ref", "agent/t1@{upstream}") {
			t.Errorf("the new branch tracks an upstream; a stray push would have one")
		}
		w2, r2 := f.newWT("t1", 0)
		f.want(r2, "WORKTREE")
		if !strings.HasSuffix(r2.last(), " existing") {
			t.Errorf("rerun result %q, want the same WORKTREE line with existing", r2.last())
		}
		if w2 != w {
			t.Errorf("rerun %v, want %v", w2, w)
		}
	})
	t.Run("branch-exists", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		git(t, f.proj, "branch", "agent/t2", "main")
		r := f.run("worktrees", "new", "t2")
		f.want(r, "STOP BRANCH_EXISTS")
		f.wantNext(r, "DECIDE")
		if exists(filepath.Join(f.proj, ".worktrees", "t2")) {
			t.Errorf("a worktree was made anyway")
		}
	})
	t.Run("path-exists", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		writeFile(t, filepath.Join(f.proj, ".worktrees", "t3", "keep.txt"), "someone's\n")
		r := f.run("worktrees", "new", "t3")
		f.want(r, "STOP PATH_EXISTS")
		f.wantNext(r, "ASK_USER")
		if got := readFile(t, filepath.Join(f.proj, ".worktrees", "t3", "keep.txt")); got != "someone's\n" {
			t.Errorf("the existing path was touched")
		}
	})
	t.Run("not-ignored", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		writeFile(t, filepath.Join(f.proj, ".gitignore"), ".claude/worktrees/\n.scratch/\n.env\n")
		r := f.run("worktrees", "new", "t4")
		f.want(r, "STOP NOT_IGNORED")
		f.wantNext(r, "REPAIR")
		if exists(filepath.Join(f.proj, ".worktrees", "t4")) {
			t.Errorf("a worktree was made anyway")
		}
	})
	t.Run("board-not-committed", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.initBoard()
		r := f.run("worktrees", "new", "t5")
		f.want(r, "STOP BOARD_NOT_COMMITTED")
		f.wantNext(r, "DECIDE")
	})
	t.Run("fetch-failed", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		git(t, f.proj, "remote", "set-url", "origin", filepath.Join(f.dir, "no-such-remote.git"))
		w, r := f.newWT("t6", 0)
		f.want(r, "WORKTREE")
		f.wantNote(r, "FETCH_FAILED")
		main := f.sha(f.proj, "main")
		if base := r.worktreeBase(); !strings.HasSuffix(base, "@"+main[:7]) {
			t.Errorf("base %s, want local main's %s", base, main[:7])
		}
		if f.sha(f.proj, w.branch) != main {
			t.Errorf("the new branch is not at local main")
		}
	})
	t.Run("not-authorized", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.committing = false
		r := f.run("worktrees", "new", "t7")
		f.want(r, "STOP NOT_AUTHORIZED")
		f.wantNext(r, "DECIDE")
	})
	t.Run("isolation", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		f.landing()["worktrees"] = "isolation"
		r := f.run("worktrees", "new", "t8")
		if r.exit != 0 {
			t.Errorf("isolation: exit %d, want 0", r.exit)
		}
		f.wantNote(r, "USE_ISOLATION")
		if exists(filepath.Join(f.proj, ".worktrees", "t8")) || gitOK(f.proj, "rev-parse", "--verify", "-q", "refs/heads/agent/t8") {
			t.Errorf("isolation made a worktree or branch")
		}
	})
	t.Run("origin-base", func(t *testing.T) {
		t.Parallel()
		f := newFx(t)
		mate := f.mateCommitPush("b.txt", "mate-b\n")
		w, r := f.newWT("t9", 0)
		f.want(r, "WORKTREE")
		if base := r.worktreeBase(); base != "origin/main@"+mate[:7] {
			t.Errorf("base %s, want origin/main@%s (local main behind)", base, mate[:7])
		}
		if f.sha(f.proj, w.branch) != mate {
			t.Errorf("the new branch is not at origin/main")
		}
	})
}

// J19: squash, a rejected push. HELD SQUASH_PUSH_RACE.
func testJ19(t *testing.T) {
	f := newFx(t)
	f.landing()["squash"] = true
	w := f.claudeWT("t1")
	var mate string
	f.hooks.beforePush = func(attempt int) error {
		if mate == "" {
			mate = f.mateCommitPush("b.txt", "mate-b\n")
		}
		return nil
	}
	r := f.land(w.branch, "--task", task)
	f.want(r, "HELD SQUASH_PUSH_RACE")
	f.wantNext(r, "ASK_USER")
	if got := f.sha(f.remote, "main"); got != mate {
		t.Errorf("remote main %s, want the teammate's %s", got, mate)
	}
	f.wantFP("local", f.localFP(), task, "init")
	if merges := git(t, f.proj, "rev-list", "--merges", "main"); merges != "" {
		t.Errorf("a squash landing made merge commits on local main")
	}
}

// J20: the harness rewrites a tracked file. NOTE HARNESS_DIRTIED_TREE; cleanup ask.
func testJ20(t *testing.T) {
	f := newFx(t)
	w := f.claudeWT("t1")
	writeFile(t, filepath.Join(w.path, "verify.sh"), "#!/bin/sh\necho dirt >> notes.txt\necho PASS\n")
	tip := f.commitAll(w, "dirty harness")
	r := f.land(w.branch, "--task", task)
	f.wantLanded(r, w.branch, "pushed", "ask")
	f.wantNote(r, "HARNESS_DIRTIED_TREE")
	if l, _ := r.lineWith("NOTE HARNESS_DIRTIED_TREE"); !strings.Contains(l, "notes.txt") {
		t.Errorf("HARNESS_DIRTIED_TREE does not name notes.txt: %q", l)
	}
	f.wantNext(r, "DECIDE")
	f.wantMergedOnce(tip)
	if !exists(w.path) {
		t.Errorf("a worktree the harness dirtied was removed")
	}
	if got := readFile(t, filepath.Join(f.proj, "notes.txt")); got != "n1\n" {
		t.Errorf("the harness's dirt reached the main checkout: notes.txt %q", got)
	}
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func setAfterFF(h *hooks, fn func() error) { h.afterFF = fn }

func jsonIndent(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return string(b) + "\n", err
}

// deadPID is the pid of a process that has exited.
func deadPID(t *testing.T) int {
	cmd := exec.Command("git", "--version")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.ProcessState.Pid()
}

// writeStaleLock leaves the lock a crashed land on this host would: its pid dead, started a
// minute ago. The design fixes what the lock holds (pid, hostname, command, start time), not
// its encoding; the encoding here is the implementation's JSON (lock.go's lockInfo).
func writeStaleLock(t *testing.T, f *fx) {
	host, _ := os.Hostname()
	body, _ := json.Marshal(map[string]any{"pid": deadPID(t), "host": host, "command": "land",
		"start": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)})
	writeFile(t, filepath.Join(f.proj, ".git", "agent-land.lock"), string(body)+"\n")
}
