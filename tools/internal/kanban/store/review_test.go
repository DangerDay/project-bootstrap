package store

import (
	"reflect"
	"testing"
)

// TestReviewLane: with settings.review on (new and migrated boards), landing puts a task at the
// top of Review with outcome landed; a card waiting on it is unblocked; reviewed moves it to the
// top of Done; Review is read-only and never pruned.
func TestReviewLane(t *testing.T) {
	s, _ := newBoard(t)
	if b := readBoardFile(t, s); !b.Settings.Review || b.Schema != Schema || b.Lanes.Review == nil {
		t.Fatalf("new board: schema %d, review %v, lane %v", b.Schema, b.Settings.Review, b.Lanes.Review)
	}
	a := addReady(t, s, "a")
	b := addReady(t, s, "b")
	waiter := addReady(t, s, "waits on a", a)
	startCard(t, s, a)
	startCard(t, s, b)
	from, _ := s.LastSeq()
	v := must(s.Land(cliActor, a, "abc1234"))
	if v.Lane != Review || v.Index != 0 || strVal(v.Card.Outcome) != OutcomeLanded || strVal(v.Card.Landed) != "abc1234" {
		t.Fatalf("landed card: %s %d %+v", v.Lane, v.Index, v.Card)
	}
	if w := must(s.Get(waiter)); len(w.BlockedBy) != 0 {
		t.Fatalf("a card in review still blocks: %v", w.BlockedBy)
	}
	evs := must(s.ReadEvents(from))
	if d := eventData(t, evs[0]); evs[0].Type != "card.moved" || d["to"] != "review" || d["cause"] != "land" {
		t.Fatalf("land event %s %v", evs[0].Type, d)
	}
	// The poller's land goes the same way, to the top.
	must(s.Edit(cliActor, b, Patch{Branch: strPtr("agent/b")}, nil, ""))
	must(s.LandMerged(Actor{By: "git"}, b, "agent/b", "def5678"))
	if order := readBoardFile(t, s).Lanes.Review; !reflect.DeepEqual(order, []int{b, a}) {
		t.Fatalf("review order %v", order)
	}
	if r := Check(s.Root()); !r.OK || len(r.Findings) != 0 {
		t.Fatalf("check: %+v", r.Findings)
	}

	// Read-only there: no edit, no drop, no wait-on-me, no reopen.
	title := "x"
	for name, err := range map[string]error{
		"edit":   errOf(s.Edit(uiActor, a, Patch{Title: &title}, nil, "")),
		"drop":   errOf(s.Drop(cliActor, a)),
		"wait":   errOf(s.WaitOnMe(cliActor, a, "why")),
		"reopen": errOf(s.Reopen(uiActor, a)),
	} {
		if CodeOf(err) != CodeInvalid {
			t.Errorf("%s on a review card: %v", name, err)
		}
	}

	from, _ = s.LastSeq()
	v = must(s.Reviewed(uiActor, a))
	if v.Lane != Done || v.Index != 0 || strVal(v.Card.Outcome) != OutcomeLanded {
		t.Fatalf("reviewed: %s %d", v.Lane, v.Index)
	}
	evs = must(s.ReadEvents(from))
	if d := eventData(t, evs[0]); len(evs) != 1 || d["from"] != "review" || d["to"] != "done" || d["cause"] != "reviewed" || d["view"] == nil {
		t.Fatalf("reviewed events %v", eventTypes(evs))
	}
	if _, err := s.Reviewed(uiActor, a); CodeOf(err) != CodeInvalid {
		t.Fatalf("reviewed twice: %v", err)
	}

	// Review is never pruned: past DoneLimit landings it keeps every card.
	for i := 0; i < DoneLimit+2; i++ {
		id := addReady(t, s, "bulk")
		startCard(t, s, id)
		must(s.Land(cliActor, id, "1234567"))
	}
	if n := len(readBoardFile(t, s).Lanes.Review); n != DoneLimit+3 {
		t.Fatalf("review holds %d", n)
	}
}

// TestReviewedAll moves every review card to Done, newest on top as they were.
func TestReviewedAll(t *testing.T) {
	s, _ := newBoard(t)
	if ids := must(s.ReviewedAll(uiActor)); len(ids) != 0 {
		t.Fatalf("empty review: %v", ids)
	}
	old := addReady(t, s, "already done")
	startCard(t, s, old)
	must(s.Land(cliActor, old, "1111111"))
	must(s.Reviewed(uiActor, old))
	var landed []int
	for _, title := range []string{"one", "two", "three"} {
		id := addReady(t, s, title)
		startCard(t, s, id)
		must(s.Land(cliActor, id, "2222222"))
		landed = append([]int{id}, landed...)
	}
	from, _ := s.LastSeq()
	ids := must(s.ReviewedAll(uiActor))
	b := readBoardFile(t, s)
	if !reflect.DeepEqual(ids, landed) || len(b.Lanes.Review) != 0 || !reflect.DeepEqual(b.Lanes.Done, append(landed, old)) {
		t.Fatalf("ids %v, review %v, done %v", ids, b.Lanes.Review, b.Lanes.Done)
	}
	if evs := must(s.ReadEvents(from)); len(evs) != 3 || eventData(t, evs[0])["cause"] != "reviewed" {
		t.Fatalf("events %v", eventTypes(evs))
	}
}

// TestSendBack: a review card goes back as a new task at the top of Ready, made as reopen makes
// it, with the user's note as its why; a draft unless ready. The original moves to Done.
func TestSendBack(t *testing.T) {
	s, _ := newBoard(t)
	id := must(s.Add(cliActor, NewTask{Title: "Add --shout", Why: "orig why", Goal: "g", DoneWhen: []string{"d"},
		Scope: []string{"src/cli.js"}, StartHere: []string{"src/cli.js parseArgs()"}})).Card.ID
	startCard(t, s, id)
	must(s.Land(cliActor, id, "abc1234"))
	other := addReady(t, s, "other")

	from, _ := s.LastSeq()
	v := must(s.SendBack(uiActor, id, "  shouts\ntwice on Windows ", false))
	c := v.Card
	if v.Lane != Ready || v.Index != 0 || !c.HasBadge(BadgeDraft) || c.Title != "Add --shout" || c.Why != "shouts twice on Windows" ||
		c.Goal != "g" || c.Scope[0] != "src/cli.js" || c.StartHere[0] != "src/cli.js parseArgs()" || c.ReopenedFrom == nil || *c.ReopenedFrom != id {
		t.Fatalf("sent back as %+v", c)
	}
	if orig := must(s.Get(id)); orig.Lane != Done || orig.Index != 0 {
		t.Fatalf("original in %s", orig.Lane)
	}
	if order := readBoardFile(t, s).Lanes.Ready; !reflect.DeepEqual(order, []int{c.ID, other}) {
		t.Fatalf("ready order %v", order)
	}
	evs := must(s.ReadEvents(from))
	if got := eventTypes(evs); !reflect.DeepEqual(got, []string{"card.moved", "card.created"}) {
		t.Fatalf("events %v", got)
	}
	if d := eventData(t, evs[0]); d["cause"] != "sendback" || d["from"] != "review" || d["to"] != "done" {
		t.Fatalf("moved %v", d)
	}
	if d := eventData(t, evs[1]); d["cause"] != "sendback" || evs[1].Card != c.ID {
		t.Fatalf("created %v", d)
	}

	// Ready, and an empty note keeps the original's why.
	id2 := addReady(t, s, "second")
	startCard(t, s, id2)
	must(s.Land(cliActor, id2, "abc1234"))
	v = must(s.SendBack(uiActor, id2, "", true))
	if v.Card.HasBadge(BadgeDraft) || v.Card.Why != "" || v.Lane != Ready {
		t.Fatalf("ready send back %+v", v.Card)
	}
	if _, err := s.SendBack(uiActor, id2, "again", false); CodeOf(err) != CodeInvalid {
		t.Fatalf("send back from done: %v", err)
	}
	if r := Check(s.Root()); !r.OK || len(r.Findings) != 0 {
		t.Fatalf("check: %+v", r.Findings)
	}
}

// TestReviewOff: with settings.review off, landing goes straight to Done as before; drops and
// answers always do.
func TestReviewOff(t *testing.T) {
	s, _ := newBoard(t)
	set := readBoardFile(t, s).Settings
	set.Review = false
	mustOK(t, s.UpdateSettings(uiActor, &set, nil))
	id := addReady(t, s, "a")
	startCard(t, s, id)
	if v := must(s.Land(cliActor, id, "abc1234")); v.Lane != Done {
		t.Fatalf("landed into %s with review off", v.Lane)
	}
	set.Review = true
	mustOK(t, s.UpdateSettings(uiActor, &set, nil))
	drop := addReady(t, s, "dropped")
	if v := must(s.Drop(cliActor, drop)); v.Lane != Done {
		t.Fatalf("dropped into %s", v.Lane)
	}
	dec := addDecision(t, s)
	if v := must(s.Answer(uiActor, dec, "a", "")); v.Lane != Done {
		t.Fatalf("answered into %s", v.Lane)
	}
}

// TestCheckReviewLane: a decision, a dropped task, or a task without a landing commit in Review
// fails check.
func TestCheckReviewLane(t *testing.T) {
	for name, edit := range map[string]func(c *Card){
		"dropped": func(c *Card) { c.Outcome = strPtr(OutcomeDropped) },
		"no sha":  func(c *Card) { c.Landed = nil },
		"no outcome": func(c *Card) {
			c.Outcome = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newBoard(t)
			id := addReady(t, s, "a")
			startCard(t, s, id)
			c := must(s.Land(cliActor, id, "abc1234")).Card
			edit(c)
			data := must(c.encode())
			writeFile(t, s.cardPath(id), string(data))
			if r := Check(s.Root()); r.OK {
				t.Fatalf("check passed a %s card in review", name)
			}
		})
	}
	s, _ := newBoard(t)
	dec := addDecision(t, s)
	b := readBoardFile(t, s)
	b.Lanes.WaitingOnMe, b.Lanes.Review = []int{}, []int{dec}
	writeFile(t, s.path("board.json"), string(must(encodeCanonical(b))))
	if r := Check(s.Root()); r.OK || !r.Has(codeKindLane) {
		t.Fatalf("decision in review: %+v", r.Findings)
	}
}

func errOf[T any](_ T, err error) error { return err }

// TestReviewKeepsVerifyAndGit: landing into Review keeps the agent's last verify result on the
// view, RecordLanding adds the git summary (with a git.activity event), later writes keep both, and
// both go when the card leaves Review. Landing into Done keeps neither.
func TestReviewKeepsVerifyAndGit(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "a")
	startCard(t, s, id)
	mustOK(t, s.Phase(cliActor, id, "verifying"))
	mustOK(t, s.Note(cliActor, id, "go test ./... ok", "pass"))
	v := must(s.Land(cliActor, id, "abc1234"))
	if v.Live.Verify == nil || v.Live.Verify.Status != "pass" || v.Live.Verify.Text != "go test ./... ok" || v.Live.Phase != "" || v.Live.Note != "" {
		t.Fatalf("review view live: %+v", v.Live)
	}
	if err := s.RecordLanding(Actor{By: "git"}, id, GitSummary{Branch: "agent/a", Ahead: 2, FilesChanged: 3}); err != nil {
		t.Fatal(err)
	}
	lc := s.PeekLive().Cards[idKey(id)]
	if lc == nil || lc.Git == nil || *lc.Git != (GitSummary{Branch: "agent/a", Ahead: 2, FilesChanged: 3}) || lc.Verify == nil {
		t.Fatalf("live entry %+v", lc)
	}
	evs := must(s.ReadEvents(0))
	last := evs[len(evs)-1]
	if d := eventData(t, last); last.Type != "git.activity" || last.Card != id || d["ahead"] != float64(2) || d["files_changed"] != float64(3) ||
		d["merged"] != true || d["branch"] != "agent/a" || d["view"] == nil {
		t.Fatalf("event %s %v", last.Type, d)
	}
	// Other writes keep the entry; reviewed clears it.
	addReady(t, s, "unrelated")
	if v := must(s.Get(id)); v.Live.Verify == nil || s.PeekLive().Cards[idKey(id)].Git == nil {
		t.Fatalf("a later write dropped the review card's live entry: %+v", v.Live)
	}
	must(s.Reviewed(uiActor, id))
	if v := must(s.Get(id)); v.Live.Verify != nil || s.PeekLive().Cards[idKey(id)] != nil {
		t.Fatalf("reviewed kept live state: %+v", v.Live)
	}
	// Not in Review: nothing recorded.
	if err := s.RecordLanding(Actor{By: "git"}, id, GitSummary{Ahead: 1}); err != nil || s.PeekLive().Cards[idKey(id)] != nil {
		t.Fatalf("recorded on a done card: %v", err)
	}

	// Send back clears it too.
	b := addReady(t, s, "b")
	startCard(t, s, b)
	mustOK(t, s.Note(cliActor, b, "ok", "pass"))
	must(s.Land(cliActor, b, "abc1234"))
	mustOK(t, s.RecordLanding(Actor{By: "git"}, b, GitSummary{Ahead: 1, FilesChanged: 1}))
	must(s.SendBack(uiActor, b, "", false))
	if s.PeekLive().Cards[idKey(b)] != nil {
		t.Fatal("send back kept live state")
	}

	// With review off, a landing keeps nothing.
	set := readBoardFile(t, s).Settings
	set.Review = false
	mustOK(t, s.UpdateSettings(uiActor, &set, nil))
	c := addReady(t, s, "c")
	startCard(t, s, c)
	mustOK(t, s.Note(cliActor, c, "ok", "pass"))
	if v := must(s.Land(cliActor, c, "abc1234")); v.Live.Verify != nil || s.PeekLive().Cards[idKey(c)] != nil {
		t.Fatalf("done card kept live state: %+v", v.Live)
	}
}
