package cli

import (
	"strings"
	"testing"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// wait-on-me takes decide's --option, --consequence, and --recommend, with the same rules.
func TestWaitOnMeOptionFlags(t *testing.T) {
	p := newProject(t)
	as(t, "orch")
	p.must("add", "--title", "Desktop notifications", "--goal", "g", "--done-when", "d")
	for _, args := range [][]string{
		{"--option", "Only"},
		{"--option", "1", "--option", "2", "--option", "3", "--option", "4", "--option", "5", "--option", "6", "--option", "7"},
		{"--recommend", "a"},
		{"--option", "Allow", "--option", "Not now", "--recommend", "c"},
		{"--option", "Allow", "--option", "Not now", "--recommend", "3"},
		{"--consequence", "first", "--option", "Allow", "--option", "Not now"},
	} {
		p.expect(2, append([]string{"wait-on-me", "1", "--reason", "Allow OS notifications?"}, args...)...)
	}
	if v, err := p.store().Get(1); err != nil || v.Lane != store.Ready {
		t.Fatalf("refused flags moved the card: %v %v", v.Lane, err)
	}

	out := p.must("wait-on-me", "1", "--reason", "Your decision: allow OS notifications?",
		"--option", "Allow", "--consequence", "the browser asks once", "--option", "Not now", "--recommend", "1")
	if out != "k1 waiting on you\n" {
		t.Fatalf("wait-on-me printed %q", out)
	}
	v, err := p.store().Get(1)
	if err != nil || v.Lane != store.WaitingOnMe || len(v.Card.Options) != 2 || v.Card.Options[0].Consequence != "the browser asks once" ||
		v.Card.Recommendation == nil || *v.Card.Recommendation != "a" {
		t.Fatalf("waiting card = %+v (%v)", v.Card, err)
	}
	// --recommend by label works as in decide.
	p.must("wait-on-me", "1", "--reason", "Your decision: allow OS notifications?",
		"--option", "Allow", "--consequence", "the browser asks once", "--option", "Not now", "--recommend", "not now")
	if v, _ := p.store().Get(1); v.Card.Recommendation == nil || *v.Card.Recommendation != "b" {
		t.Fatalf("recommend by label = %+v", v.Card.Recommendation)
	}

	show := p.must("show", "1")
	for _, want := range []string{
		"ask: Your decision: allow OS notifications?\n",
		"  a) Allow: the browser asks once\n  b) Not now\nrecommendation: b (Not now)\n",
	} {
		if !strings.Contains(show, want) {
			t.Fatalf("show lacks %q:\n%s", want, show)
		}
	}
	if list := p.must("list", "--lane", "waiting_on_me"); !strings.Contains(list,
		"k1 Desktop notifications | ask: Your decision: allow OS notifications? | options: a) Allow, b) Not now | rec: b (Not now)") {
		t.Fatalf("list:\n%s", list)
	}
	if sum := p.must("list", "--summary"); !strings.Contains(sum,
		"Waiting on me: k1 Desktop notifications (ask: Your decision: allow OS notifications?; 2 options)\n") {
		t.Fatalf("summary:\n%s", sum)
	}
}

// After the user answers on the board, show, list, the summary, and the brief carry the reply, and
// start keeps it.
func TestReplyInCLIOutput(t *testing.T) {
	p := newProject(t)
	as(t, "orch")
	p.must("add", "--title", "Desktop notifications", "--goal", "notify on waits", "--done-when", "d")
	p.must("add", "--title", "Pick a port", "--goal", "g", "--done-when", "d")
	p.must("wait-on-me", "1", "--reason", "Your decision: allow OS notifications?", "--option", "Allow", "--option", "Not now")
	p.must("wait-on-me", "2", "--reason", "Which port?")
	st, ui := p.store(), store.Actor{By: "ui"}
	if _, err := st.Reply(ui, 1, "a", "only on this machine"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Reply(ui, 2, "", "8080"); err != nil {
		t.Fatal(err)
	}

	if show := p.must("show", "1"); !strings.Contains(show, "recommendation: none\nreply: a (Allow) note: \"only on this machine\"\n") {
		t.Fatalf("show:\n%s", show)
	}
	if show := p.must("show", "2"); !strings.Contains(show, "ask: Which port?\nreply: note: \"8080\"\n") {
		t.Fatalf("show note reply:\n%s", show)
	}
	list := p.must("list", "--lane", "ready")
	if !strings.Contains(list, "k2 Pick a port [answered: note: \"8080\"]\n") ||
		!strings.Contains(list, "k1 Desktop notifications [answered: a (Allow) note: \"only on this machine\"]\n") {
		t.Fatalf("list:\n%s", list)
	}
	sum := p.must("list", "--summary")
	if !strings.Contains(sum, "Answered on the board: k2 answered: \"8080\"; k1 answered: Allow, note \"only on this machine\"\n") {
		t.Fatalf("summary:\n%s", sum)
	}

	brief := p.must("brief", "1", "--model", "sonnet")
	if !strings.HasPrefix(brief, "Card k1: Desktop notifications\nAsked: Your decision: allow OS notifications?\n"+
		"User answered: Allow; only on this machine\nGoal: notify on waits\n") {
		t.Fatalf("brief:\n%s", brief)
	}
	// The brief started the card (no hooks here); the reply stays as history.
	v, err := st.Get(1)
	if err != nil || v.Lane != store.InFlight || v.Card.Reply == nil {
		t.Fatalf("after brief: %s %+v %v", v.Lane, v.Card.Reply, err)
	}
	if brief := p.must("brief", "2", "--model", "sonnet"); !strings.Contains(brief, "\nUser answered: 8080\n") {
		t.Fatalf("note-only brief:\n%s", brief)
	}
	if sum := p.must("list", "--summary"); strings.Contains(sum, "Answered on the board") {
		t.Fatalf("started cards are no longer flagged:\n%s", sum)
	}
}
