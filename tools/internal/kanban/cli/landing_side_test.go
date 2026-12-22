package cli

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// The board side of the landing commands (design 4.1). `worktrees new --card` records the branch
// on a Ready card with `edit --branch` before the writer is spawned, and `land` calls `land <id>
// --commit <sha>` once main holds the work.

// TestEditBranchSurvivesStart: a branch recorded on a Ready card stays through a start by hand
// with no --branch, and through the subagent-start hook whose cwd is the main checkout, which
// names no worktree branch to fill in.
func TestEditBranchSurvivesStart(t *testing.T) {
	p := gitProject(t)
	t.Setenv("AGENT_KANBAN_NO_SERVER", "1")
	as(t, "orch")
	p.must("add", "--title", "Fix login", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Fix logout", "--goal", "g", "--done-when", "d")
	for id, branch := range map[string]string{"1": "agent/k1-fix-login", "2": "agent/k2-fix-logout"} {
		gitIn(t, p.root, "branch", branch, "main")
		p.must("edit", id, "--branch", branch)
	}

	p.must("start", "1", "--agent", "k1-fix-login-haiku", "--model", "haiku")

	writeFile(t, filepath.Join(p.root, "t", "orch", "subagents", "agent-a2.meta.json"),
		`{"name":"k2-fix-logout-haiku","model":"haiku","description":"[haiku] x"}`)
	payload, _ := json.Marshal(map[string]any{"session_id": "orch", "transcript_path": filepath.Join(p.root, "t", "orch.jsonl"),
		"cwd": p.root, "agent_id": "a2", "agent_type": "general-purpose", "hook_event_name": "SubagentStart"})
	if _, errOut, code := p.runIn(string(payload), "hook", "subagent-start", "--client", "claude"); code != 0 || errOut != "" {
		t.Fatalf("subagent-start: exit %d, stderr %q", code, errOut)
	}

	for id, want := range map[int]string{1: "agent/k1-fix-login", 2: "agent/k2-fix-logout"} {
		v, err := p.store().Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if v.Lane != store.InFlight || v.Card.Agent == nil {
			t.Fatalf("k%d not started: %s %+v", id, v.Lane, v.Card.Agent)
		}
		if got := deref(v.Card.Branch); got != want {
			t.Fatalf("k%d branch %q, want %q", id, got, want)
		}
	}
}

// TestLandAfterSquash: `land` squashes a branch into one commit of its own, which the git poller
// cannot tie to the card, then runs `land <id> --commit <sha>`; the card moves to Review with that
// commit, also once the branch is gone, and a rerun changes nothing.
func TestLandAfterSquash(t *testing.T) {
	p := gitProject(t)
	as(t, "orch")
	p.must("add", "--title", "Fix login", "--goal", "g", "--done-when", "d")
	const branch = "agent/k1-fix-login"
	gitIn(t, p.root, "checkout", "-q", "-b", branch, "main")
	commitFiles(t, p, "work one", "src/login.js")
	tip := commitFiles(t, p, "work two", "src/login.js", "src/session.js")
	gitIn(t, p.root, "checkout", "-q", "main")
	p.must("start", "1", "--agent", "k1-fix-login-haiku", "--model", "haiku", "--branch", branch)

	gitIn(t, p.root, "merge", "-q", "--squash", branch)
	gitIn(t, p.root, "commit", "-q", "-m", "Fix login", "--trailer", "Agent-Land: squash "+branch+" "+tip)
	sq := gitIn(t, p.root, "rev-parse", "HEAD")
	gitIn(t, p.root, "branch", "-q", "-D", branch)

	if out := p.must("land", "1", "--commit", sq); out != "k1 landed "+sq[:7]+"\n" {
		t.Fatalf("land printed %q", out)
	}
	v, err := p.store().Get(1)
	if err != nil {
		t.Fatal(err)
	}
	if v.Lane != store.Review || deref(v.Card.Landed) != sq {
		t.Fatalf("card %s landed %q, want review at %s", v.Lane, deref(v.Card.Landed), sq)
	}
	if out := p.must("land", "1", "--commit", sq); out != "k1 already landed "+sq[:7]+"\n" {
		t.Fatalf("land again printed %q", out)
	}
}
