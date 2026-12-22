package cli

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// TestReviewCLI: a landed card sits in Review, where list, show, and the summary count it as done
// and an agent spawned for it is told so; reviewed and reviewed --all move cards to Done; a card
// sent back ready from the page wakes the orchestrator like any card marked ready.
func TestReviewCLI(t *testing.T) {
	p := newProject(t)
	as(t, "orch")
	for _, title := range []string{"Add a --version flag", "Add a --shout flag", "Fix the README"} {
		p.must("add", "--title", title, "--goal", "g", "--done-when", "d")
	}
	p.must("add", "--title", "Waits for the flag", "--goal", "g", "--done-when", "d", "--waits-on", "1")
	for _, id := range []string{"1", "2", "3"} {
		p.must("start", id, "--agent", "k"+id+"-x-haiku", "--model", "haiku")
		if out := p.must("land", id, "--commit", "abc1234"); out != "k"+id+" landed abc1234\n" {
			t.Fatalf("land printed %q", out)
		}
	}
	// Landing again is the same quiet success it is in Done.
	if out := p.must("land", "1", "--commit", "abc1234"); out != "k1 already landed abc1234\n" {
		t.Fatalf("land again printed %q", out)
	}

	out := p.must("list", "--summary")
	if !strings.Contains(out, "Board: 1 ready (1 to dispatch), 0 in flight, 0 waiting on me, 3 done (3 in review).\n") {
		t.Fatalf("summary:\n%s", out)
	}
	if out := p.must("list", "--lane", "review"); !strings.HasSuffix(out, "\n"+
		"review (3)\n  k3 Fix the README | landed abc1234\n  k2 Add a --shout flag | landed abc1234\n  k1 Add a --version flag | landed abc1234\n") {
		t.Fatalf("list --lane review:\n%s", out)
	}
	if out := p.must("show", "1"); !strings.Contains(out, "lane: review | kind: task") || !strings.Contains(out, "landed: abc1234") {
		t.Fatalf("show:\n%s", out)
	}
	sn, err := p.store().Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got := agentText(sn, 2); got != "Card k2 is already done. Do not start work: stop and report that to the orchestrator.\n" {
		t.Fatalf("agent text for a card in review: %q", got)
	}
	if got := agentText(sn, 4); !strings.Contains(got, "Waits on: k1 (done)\n") {
		t.Fatalf("brief of a card whose dependency is in review:\n%s", got)
	}

	if out := p.must("reviewed", "k1"); out != "k1 reviewed\n" {
		t.Fatalf("reviewed printed %q", out)
	}
	p.expect(6, "reviewed", "1")
	p.expect(2, "reviewed")
	p.expect(2, "reviewed", "2", "--all")
	if out := p.must("reviewed", "--all"); out != "reviewed k3, k2\n" {
		t.Fatalf("reviewed --all printed %q", out)
	}
	if out := p.must("reviewed", "--all"); out != "nothing in review\n" {
		t.Fatalf("empty reviewed --all printed %q", out)
	}
	if out := p.must("reviewed", "--all", "--json"); out != "{\n  \"reviewed\": []\n}\n" {
		t.Fatalf("reviewed --all --json printed %q", out)
	}
	if out := p.must("list", "--summary"); !strings.Contains(out, ", 3 done.\n") {
		t.Fatalf("summary after review:\n%s", out)
	}

	// The page sends a card back ready: the orchestrator's next prompt hears of it.
	p.must("start", "4", "--agent", "k4-x-haiku", "--model", "haiku")
	p.must("land", "4", "--commit", "def5678")
	p.must("watch", "--once")
	st := p.store()
	if _, err := st.SendBack(store.Actor{By: "ui"}, 4, "the flag is ignored", true); err != nil {
		t.Fatal(err)
	}
	if out := p.must("watch", "--once"); out != "agent-kanban: ready k5 \"Waits for the flag\"\n" {
		t.Fatalf("watch after a ready send back printed %q", out)
	}
	// A draft send back waits for the user, as any draft does.
	p.must("start", "5", "--agent", "k5-x-haiku", "--model", "haiku")
	p.must("land", "5", "--commit", "def5678")
	if _, err := st.SendBack(store.Actor{By: "ui"}, 5, "", false); err != nil {
		t.Fatal(err)
	}
	if out := p.must("watch", "--once"); out != "" {
		t.Fatalf("watch after a draft send back printed %q", out)
	}
}

// TestLandRecordsSummary: land records the git summary of what it landed into Review, for a
// merged branch (by its tip) and for a squash commit (that commit against its first parent).
func TestLandRecordsSummary(t *testing.T) {
	p := gitProject(t)
	p.now = time.Now().UTC() // the card's start is compared with main's reflog, which git stamps
	as(t, "orch")
	p.must("add", "--title", "Merged", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Squashed", "--goal", "g", "--done-when", "d")
	work := func(id int, commits ...[]string) {
		t.Helper()
		b := "agent/k" + strconv.Itoa(id)
		gitIn(t, p.root, "checkout", "-q", "-b", b, "main")
		for i, files := range commits {
			commitFiles(t, p, b+" "+strconv.Itoa(i), files...)
		}
		gitIn(t, p.root, "checkout", "-q", "main")
		p.must("start", strconv.Itoa(id), "--agent", "k"+strconv.Itoa(id)+"-x-haiku", "--model", "haiku", "--branch", b)
	}
	// summary is the recorded summary; base and tip, full shas, must span exactly the files it
	// counts, and are then left out so the rest compares as a value.
	summary := func(id int) *store.GitSummary {
		t.Helper()
		lc := p.store().PeekLive().Cards[strconv.Itoa(id)]
		if lc == nil || lc.Git == nil {
			return nil
		}
		g := *lc.Git
		if len(g.Base) != 40 || len(g.Tip) != 40 {
			t.Fatalf("k%d summary base %q tip %q, want full shas", id, g.Base, g.Tip)
		}
		if names := strings.Fields(gitIn(t, p.root, "diff", "--name-only", g.Base+"..."+g.Tip)); len(names) != g.FilesChanged {
			t.Fatalf("k%d base...tip changes %v, summary says %d files", id, names, g.FilesChanged)
		}
		g.Base, g.Tip = "", ""
		return &g
	}

	work(1, []string{"src/a.js"}, []string{"src/b.js", "src/c.js"})
	gitIn(t, p.root, "merge", "-q", "--no-ff", "-m", "Merge agent/k1", "agent/k1")
	p.must("land", "1", "--commit", gitIn(t, p.root, "rev-parse", "HEAD"))
	if g := summary(1); g == nil || *g != (store.GitSummary{Branch: "agent/k1", Ahead: 2, FilesChanged: 3}) {
		t.Fatalf("merged branch summary %+v", g)
	}

	work(2, []string{"src/d.js"}, []string{"src/e.js"})
	gitIn(t, p.root, "merge", "-q", "--squash", "agent/k2")
	gitIn(t, p.root, "commit", "-q", "-m", "Squash k2")
	p.must("land", "2", "--commit", gitIn(t, p.root, "rev-parse", "HEAD"))
	if g := summary(2); g == nil || *g != (store.GitSummary{Branch: "agent/k2", Ahead: 1, FilesChanged: 2}) {
		t.Fatalf("squash summary %+v", g)
	}
}
