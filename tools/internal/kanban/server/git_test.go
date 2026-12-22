package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// gitT runs git in dir for test setup, failing the test on error.
func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeT(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// gitEvents are the logged events of typ after seq, decoded.
func gitEvents(t *testing.T, st *store.Store, typ string, after int64) []map[string]any {
	t.Helper()
	evs, err := st.ReadEvents(after)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, e := range evs {
		if e.Type == typ {
			var d map[string]any
			json.Unmarshal(e.Data, &d)
			d["_card"] = float64(e.Card)
			out = append(out, d)
		}
	}
	return out
}

func TestGitPoller(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	gitT(t, repo, "config", "core.autocrlf", "false")
	writeT(t, filepath.Join(repo, "README.md"), "hello\n")
	st, _, err := store.Init(repo, store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "base")

	id := addTask(t, st, "Feature", false)
	startTask(t, st, id, "agent/k1")
	s, err := newServer(st, Options{iv: fastIntervals()})
	if err != nil {
		t.Fatal(err)
	}

	// No branch yet: nothing reported.
	s.pollGit()
	if evs := gitEvents(t, st, "git.activity", 0); len(evs) != 0 {
		t.Fatalf("activity before the branch exists: %v", evs)
	}

	wt := filepath.Join(repo, ".worktrees", "k1")
	gitT(t, repo, "worktree", "add", "-q", "-b", "agent/k1", wt)
	s.pollGit()
	evs := gitEvents(t, st, "git.activity", 0)
	if len(evs) != 1 || evs[0]["ahead"] != float64(0) || evs[0]["merged"] != false || evs[0]["files_changed"] != float64(0) {
		t.Fatalf("fresh branch: %v", evs)
	}
	seq, _ := st.LastSeq()

	// An uncommitted edit counts as activity and as a changed file.
	writeT(t, filepath.Join(wt, "feature.go"), "package feature\n")
	s.pollGit()
	evs = gitEvents(t, st, "git.activity", seq)
	if len(evs) != 1 || evs[0]["files_changed"] != float64(1) || evs[0]["view"] == nil {
		t.Fatalf("dirty worktree: %v", evs)
	}
	v, _ := st.Get(id)
	if v.Live.LastActivity == "" {
		t.Fatal("git change did not touch the card")
	}

	// A commit is ahead of main; polling again without a change reports nothing new.
	gitT(t, wt, "add", "-A")
	gitT(t, wt, "commit", "-q", "-m", "feature")
	seq, _ = st.LastSeq()
	s.pollGit()
	s.pollGit()
	evs = gitEvents(t, st, "git.activity", seq)
	if len(evs) != 1 || evs[0]["ahead"] != float64(1) || evs[0]["files_changed"] != float64(1) || evs[0]["branch"] != "agent/k1" {
		t.Fatalf("after commit: %v", evs)
	}

	// Merged into main. A fresh server, with no memory of the commits, sees the merge through the
	// branch's reflog: ahead 0 and merged, and the card lands with the branch tip. The landing into
	// Review then records what the merge brought (from main's reflog), with its own git.activity.
	gitT(t, repo, "merge", "-q", "--ff-only", "agent/k1")
	tip := gitT(t, repo, "rev-parse", "agent/k1")
	seq, _ = st.LastSeq()
	s2, _ := newServer(st, Options{iv: fastIntervals()})
	s2.pollGit()
	evs = gitEvents(t, st, "git.activity", seq)
	if len(evs) != 2 || evs[0]["ahead"] != float64(0) || evs[0]["merged"] != true || evs[0]["_card"] != float64(id) ||
		evs[1]["ahead"] != float64(1) || evs[1]["files_changed"] != float64(1) || evs[1]["merged"] != true || evs[1]["_card"] != float64(id) {
		t.Fatalf("after merge: %v", evs)
	}
	if v, _ := st.Get(id); v.Lane != store.Review || v.Card.Landed == nil || *v.Card.Landed != tip {
		t.Fatalf("after merge: %s landed %v, want %s", v.Lane, v.Card.Landed, tip)
	}

	// The card left In flight: the poller forgets it and runs no git for it.
	s.pollGit()
	if len(s.gitState) != 0 {
		t.Fatalf("state kept for a landed card: %v", s.gitState)
	}

	// Leftovers: the landed card's worktree is no longer held. Within the grace it is skipped.
	s.computeLeftovers()
	if len(s.leftovers.paths) != 0 {
		t.Fatalf("leftovers inside the grace: %v", s.leftovers.paths)
	}
	s.iv.grace = 0
	seq, _ = st.LastSeq()
	s.computeLeftovers()
	if strings.Join(s.leftovers.paths, ",") != ".worktrees/k1" {
		t.Fatalf("leftovers %v", s.leftovers.paths)
	}
	lev := gitEvents(t, st, "worktree.leftovers", seq)
	if len(lev) != 1 || lev[0]["count"] != float64(1) {
		t.Fatalf("worktree.leftovers events %v", lev)
	}
	// Unchanged: no new event.
	s.computeLeftovers()
	if lev := gitEvents(t, st, "worktree.leftovers", seq); len(lev) != 1 {
		t.Fatalf("repeated leftovers event: %v", lev)
	}

	// The repository was only read: main and the branch are where the test left them.
	if gitT(t, repo, "rev-parse", "main") != gitT(t, repo, "rev-parse", "agent/k1") {
		t.Fatal("branches moved")
	}
}

// TestAutoLand: the poller lands a card once its branch is fully merged into main, as land
// --commit would, with actor git and the branch tip as the landing commit.
func TestAutoLand(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	gitT(t, repo, "config", "core.autocrlf", "false")
	writeT(t, filepath.Join(repo, "README.md"), "hello\n")
	st, _, err := store.Init(repo, store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "base")
	s, _ := newServer(st, Options{iv: fastIntervals()})

	// work dispatches a card on its own branch and worktree, with one commit of its own.
	work := func(name string, files ...string) (int, string) {
		t.Helper()
		id := addTask(t, st, name, false)
		branch := "agent/" + name
		startTask(t, st, id, branch)
		wt := filepath.Join(repo, ".worktrees", name)
		gitT(t, repo, "worktree", "add", "-q", "-b", branch, wt)
		for _, f := range append([]string{name + ".txt"}, files...) {
			writeT(t, filepath.Join(wt, filepath.FromSlash(f)), name+"\n")
		}
		gitT(t, wt, "add", "-A")
		gitT(t, wt, "commit", "-q", "-m", name)
		return id, wt
	}
	lane := func(id int) (store.Lane, string) {
		v, err := st.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return v.Lane, deref(v.Card.Landed)
	}

	ff, _ := work("ff")
	merged, _ := work("merged")
	board, _ := work("board", ".agent-kanban/notes.txt")
	gone, goneWT := work("gone")
	manual, _ := work("manual")
	s.pollGit() // every branch seen ahead of main
	for _, id := range []int{ff, merged, board, gone, manual} {
		if l, _ := lane(id); l != store.InFlight {
			t.Fatalf("k%d landed before its merge: %s", id, l)
		}
	}

	// A fast-forward and a merge commit both land; the recorded commit is the branch tip.
	gitT(t, repo, "merge", "-q", "--ff-only", "agent/ff")
	gitT(t, repo, "merge", "-q", "--no-ff", "-m", "merge merged", "agent/merged")
	// A branch that changed .agent-kanban/ is refused, as the landing rule refuses it.
	gitT(t, repo, "merge", "-q", "--no-ff", "-m", "merge board", "agent/board")
	// Merged and then removed by the landing sweep before the next poll.
	gitT(t, repo, "merge", "-q", "--no-ff", "-m", "merge gone", "agent/gone")
	goneTip := gitT(t, repo, "rev-parse", "agent/gone")
	gitT(t, repo, "worktree", "remove", goneWT)
	gitT(t, repo, "branch", "-D", "agent/gone")
	// Landed by hand first, with the merge commit.
	gitT(t, repo, "merge", "-q", "--no-ff", "-m", "merge manual", "agent/manual")
	mergeSHA := gitT(t, repo, "rev-parse", "HEAD")
	if _, err := st.Land(cli, manual, mergeSHA); err != nil {
		t.Fatal(err)
	}
	seq, _ := st.LastSeq()
	s.pollGit()
	for id, branch := range map[int]string{ff: "agent/ff", merged: "agent/merged"} {
		if l, landed := lane(id); l != store.Review || landed != gitT(t, repo, "rev-parse", branch) {
			t.Errorf("k%d: %s landed %q", id, l, landed)
		}
	}
	if l, landed := lane(gone); l != store.Review || landed != goneTip {
		t.Errorf("deleted branch: %s landed %q, want %s", l, landed, goneTip)
	}
	if l, landed := lane(manual); l != store.Review || landed != mergeSHA {
		t.Errorf("manual land replaced: %s landed %q, want %s", l, landed, mergeSHA)
	}
	if l, _ := lane(board); l != store.InFlight {
		t.Fatalf("board-touching branch landed: %s", l)
	}
	notes := gitEvents(t, st, "agent.note", seq)
	if len(notes) != 1 || notes[0]["_card"] != float64(board) ||
		notes[0]["text"] != "branch agent/board is merged into main but touches .agent-kanban/; not landed automatically. Check the board files on main, then land by hand" {
		t.Fatalf("notes %v", notes)
	}
	// Landings are card.moved with cause land by actor git; nothing else moved.
	evs, _ := st.ReadEvents(seq)
	landed := 0
	for _, ev := range evs {
		if ev.Type == "card.moved" {
			landed++
			if ev.By != "git" || !strings.Contains(string(ev.Data), `"cause":"land"`) {
				t.Errorf("move %s by %s: %s", ev.Type, ev.By, ev.Data)
			}
		}
	}
	if landed != 3 {
		t.Fatalf("%d cards moved, want 3", landed)
	}
	// The refusal is said once, not on every poll.
	s.pollGit()
	if notes := gitEvents(t, st, "agent.note", seq); len(notes) != 1 {
		t.Fatalf("refusal repeated: %v", notes)
	}

	// A branch with nothing of its own, only fast-forwarded to main, is not a landing; nor is a
	// card whose branch is main itself.
	ffOnly := addTask(t, st, "ff-only", false)
	startTask(t, st, ffOnly, "agent/ff-only")
	gitT(t, repo, "branch", "agent/ff-only", "main~1")
	gitT(t, repo, "worktree", "add", "-q", filepath.Join(repo, ".worktrees", "ff-only"), "agent/ff-only")
	gitT(t, filepath.Join(repo, ".worktrees", "ff-only"), "merge", "-q", "--ff-only", "main")
	onMain := addTask(t, st, "on-main", false)
	startTask(t, st, onMain, "main")
	s.pollGit()
	s.pollGit()
	for _, id := range []int{ffOnly, onMain} {
		if l, _ := lane(id); l != store.InFlight {
			t.Errorf("k%d landed: %s", id, l)
		}
	}

	// LandMerged changes nothing once the card has moved on, so a late poll never wins.
	if v, err := st.LandMerged(actor("git"), manual, "agent/manual", "abcdef1"); err != nil || v != nil {
		t.Fatalf("late land: %v %v", v, err)
	}
	if v, err := st.LandMerged(actor("git"), board, "agent/other", "abcdef1"); err != nil || v != nil {
		t.Fatalf("land on another branch: %v %v", v, err)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestGitPollerWithoutGitRepo(t *testing.T) {
	st := newStore(t)
	id := addTask(t, st, "No repo", false)
	startTask(t, st, id, "agent/k1")
	s, _ := newServer(st, Options{iv: fastIntervals()})
	s.pollGit()
	s.computeLeftovers()
	if evs := gitEvents(t, st, "git.activity", 0); len(evs) != 0 {
		t.Fatalf("activity without a repo: %v", evs)
	}
	if len(s.leftovers.paths) != 0 {
		t.Fatalf("leftovers without a repo: %v", s.leftovers.paths)
	}
}

func TestOKBranch(t *testing.T) {
	for b, want := range map[string]bool{"agent/k1": true, "worktree-agent-ab12": true, "-x": false,
		"a..b": false, "a b": false, "a~1": false, "": false, "feat^": false} {
		if okBranch(b) != want {
			t.Errorf("okBranch(%q) = %v", b, !want)
		}
	}
}

func TestStalenessAndLeaseChecks(t *testing.T) {
	st := newStore(t)
	now := time.Date(2026, 10, 2, 14, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return now }
	id := addTask(t, st, "Quiet", false)
	startTask(t, st, id, "")
	if _, err := st.AcquireLease(store.Actor{By: "cli", Session: "S1", Client: "claude"}); err != nil {
		t.Fatal(err)
	}
	s, _ := newServer(st, Options{iv: fastIntervals()})
	prev := map[int]bool{}
	s.checkOnce(prev)
	if evs := gitEvents(t, st, "agent.stale", 0); len(evs) != 0 {
		t.Fatalf("stale event on the first check: %v", evs)
	}

	now = now.Add(11 * time.Minute)
	s.checkOnce(prev)
	evs := gitEvents(t, st, "agent.stale", 0)
	if len(evs) != 1 || evs[0]["stale"] != true || evs[0]["_card"] != float64(id) || evs[0]["view"] == nil {
		t.Fatalf("stale events %v", evs)
	}
	s.checkOnce(prev)
	if evs := gitEvents(t, st, "agent.stale", 0); len(evs) != 1 {
		t.Fatalf("stale event repeated: %v", evs)
	}

	// A note makes it fresh again.
	if err := st.Note(cli, id, "still here", ""); err != nil {
		t.Fatal(err)
	}
	s.checkOnce(prev)
	if evs := gitEvents(t, st, "agent.stale", 0); len(evs) != 2 || evs[1]["stale"] != false {
		t.Fatalf("fresh again: %v", evs)
	}

	// The lease (unknown pid) goes stale after 30 minutes without a heartbeat.
	now = now.Add(31 * time.Minute)
	s.checkOnce(prev)
	dis := gitEvents(t, st, "orchestrator.disconnected", 0)
	if len(dis) != 1 || dis[0]["reason"] != "stale" {
		t.Fatalf("disconnected events %v", dis)
	}
}

func TestStatusPhase(t *testing.T) {
	root := t.TempDir()
	if got := statusPhase(root); got != "" {
		t.Fatalf("no status: %q", got)
	}
	writeT(t, filepath.Join(root, "STATUS.md"), "# Project status\n\nSome text.\n")
	if got := statusPhase(root); got != "Project status" {
		t.Fatalf("heading: %q", got)
	}
	writeT(t, filepath.Join(root, "docs", "STATUS.md"), "# Status\n\n**Phase:** Milestone 1\n")
	if got := statusPhase(root); got != "Milestone 1" {
		t.Fatalf("phase line: %q", got)
	}
	writeT(t, filepath.Join(root, "docs", "STATUS.md"), "intro\nPhase: Beta hardening\n# Later\n")
	if got := statusPhase(root); got != "Beta hardening" {
		t.Fatalf("plain phase line: %q", got)
	}
}

func TestSessionModel(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	writeT(t, filepath.Join(cfg, "projects", "C--code-app", "abc-123.jsonl"),
		`{"type":"assistant","message":{"model":"claude-opus-5-5"}}`+"\n"+
			`{"type":"assistant","message":{"model":"<synthetic>"}}`+"\n"+
			`{"type":"user","message":{"content":"hi"}}`+"\n")
	if got := sessionModel("claude", "abc-123"); got != "claude-opus-5-5" {
		t.Fatalf("claude model %q", got)
	}
	if got := sessionModel("claude", "../etc"); got != "" {
		t.Fatalf("unsafe session %q", got)
	}
	codex := t.TempDir()
	t.Setenv("CODEX_HOME", codex)
	writeT(t, filepath.Join(codex, "sessions", "2026", "10", "02", "rollout-2026-10-02T14-00-00-th-9.jsonl"),
		`{"type":"session_meta","payload":{"id":"th-9"}}`+"\n"+`{"type":"turn_context","payload":{"model":"gpt-5.5"}}`+"\n")
	if got := sessionModel("codex", "th-9"); got != "gpt-5.5" {
		t.Fatalf("codex model %q", got)
	}
	if got := sessionModel("codex", "missing"); got != "" {
		t.Fatalf("missing session %q", got)
	}
}
