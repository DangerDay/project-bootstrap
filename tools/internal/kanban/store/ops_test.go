package store

import (
	"reflect"
	"strings"
	"testing"
)

// Every operation from every card state: the allowed transitions succeed and everything else is
// refused with invalid, leaving the board untouched.
func TestTransitionTable(t *testing.T) {
	states := map[string]func(t *testing.T, s *Store) int{
		"ready task": func(t *testing.T, s *Store) int { return addReady(t, s, "task") },
		"ready draft": func(t *testing.T, s *Store) int {
			return must(s.Add(uiActor, NewTask{Title: "draft", Goal: "g", DoneWhen: []string{"d"}, Draft: true})).Card.ID
		},
		"ready blocked": func(t *testing.T, s *Store) int {
			dep := addReady(t, s, "dep")
			return addReady(t, s, "blocked", dep)
		},
		"in flight": func(t *testing.T, s *Store) int {
			id := addReady(t, s, "flying")
			startCard(t, s, id)
			return id
		},
		"waiting task": func(t *testing.T, s *Store) int {
			id := addReady(t, s, "waiting")
			must(s.WaitOnMe(cliActor, id, "which name?"))
			return id
		},
		"waiting decision": func(t *testing.T, s *Store) int { return addDecision(t, s) },
		"replied task": func(t *testing.T, s *Store) int {
			id := addReady(t, s, "replied")
			must(s.WaitOnMeWith(cliActor, id, NewAsk{Reason: "which name?", Options: []NewOption{{Label: "x"}, {Label: "y"}}}))
			must(s.Reply(uiActor, id, "a", ""))
			return id
		},
		"review landed": func(t *testing.T, s *Store) int {
			id := addReady(t, s, "landed")
			startCard(t, s, id)
			must(s.Land(cliActor, id, "abcdef1"))
			return id
		},
		"done landed": func(t *testing.T, s *Store) int {
			id := addReady(t, s, "landed")
			startCard(t, s, id)
			must(s.Land(cliActor, id, "abcdef1"))
			must(s.Reviewed(uiActor, id))
			return id
		},
		"done answered": func(t *testing.T, s *Store) int {
			id := addDecision(t, s)
			must(s.Answer(uiActor, id, "a", ""))
			return id
		},
	}
	ops := map[string]func(s *Store, id int) error{
		"mark ready": func(s *Store, id int) error { _, err := s.MarkReady(uiActor, id); return err },
		"start": func(s *Store, id int) error {
			_, err := s.Start(cliActor, id, AgentRef{Label: "k-x-sonnet", Model: "sonnet"}, "b")
			return err
		},
		"land":       func(s *Store, id int) error { _, err := s.Land(cliActor, id, "1234567"); return err },
		"requeue":    func(s *Store, id int) error { _, err := s.Requeue(cliActor, id); return err },
		"drop":       func(s *Store, id int) error { _, err := s.Drop(cliActor, id); return err },
		"wait on me": func(s *Store, id int) error { _, err := s.WaitOnMe(cliActor, id, "a question"); return err },
		"answer":     func(s *Store, id int) error { _, err := s.Answer(uiActor, id, "a", ""); return err },
		"reply":      func(s *Store, id int) error { _, err := s.Reply(uiActor, id, "", "go ahead"); return err },
		"reopen":     func(s *Store, id int) error { _, err := s.Reopen(uiActor, id); return err },
		"reorder":    func(s *Store, id int) error { _, err := s.Reorder(uiActor, id, 0); return err },
		"stop":       func(s *Store, id int) error { _, err := s.RequestStop(uiActor, id, "requeue"); return err },
		"edit title": func(s *Store, id int) error {
			title := "Renamed"
			_, err := s.Edit(uiActor, id, Patch{Title: &title}, nil, "")
			return err
		},
		"record":   func(s *Store, id int) error { _, err := s.Record(cliActor, id, "docs/STATUS.md"); return err },
		"reviewed": func(s *Store, id int) error { _, err := s.Reviewed(uiActor, id); return err },
		"send back": func(s *Store, id int) error {
			_, err := s.SendBack(uiActor, id, "the flag is ignored on Windows", false)
			return err
		},
	}
	allowed := map[string][]string{
		"ready task":       {"mark ready", "start", "drop", "wait on me", "reorder", "edit title"},
		"ready draft":      {"mark ready", "drop", "reorder", "edit title"},
		"ready blocked":    {"mark ready", "drop", "wait on me", "reorder", "edit title"},
		"in flight":        {"land", "requeue", "drop", "wait on me", "stop", "edit title"},
		"waiting task":     {"start", "land", "requeue", "drop", "wait on me", "reply", "reorder", "edit title"},
		"replied task":     {"mark ready", "start", "drop", "wait on me", "reorder", "edit title"},
		"waiting decision": {"drop", "answer", "reorder", "edit title"},
		"review landed":    {"reviewed", "send back"},
		"done landed":      {"reopen"},
		"done answered":    {"record"},
	}
	for state, setup := range states {
		ok := map[string]bool{}
		for _, op := range allowed[state] {
			ok[op] = true
		}
		for op, run := range ops {
			t.Run(state+"/"+op, func(t *testing.T) {
				s, _ := newBoard(t)
				id := setup(t, s)
				beforeBoard := readBoardFile(t, s)
				before := must(s.Get(id))
				err := run(s, id)
				if ok[op] {
					if err != nil {
						t.Fatalf("want success, got %v", err)
					}
					if r := Check(s.Root()); !r.OK {
						t.Fatalf("board fails check after %s: %+v", op, r.Findings)
					}
					return
				}
				if err == nil {
					t.Fatalf("want refusal, got success")
				}
				if c := CodeOf(err); c != CodeInvalid && c != CodeBadRequest {
					t.Fatalf("want invalid or bad_request, got %s: %v", c, err)
				}
				after := must(s.Get(id))
				if after.Rev != before.Rev || !reflect.DeepEqual(readBoardFile(t, s), beforeBoard) {
					t.Fatalf("a refused %s changed the board", op)
				}
			})
		}
	}
}

func TestStartRefusesDraftAndBlocked(t *testing.T) {
	s, _ := newBoard(t)
	draft := addDraft(t, s, "draft")
	_, err := s.Start(cliActor, draft, AgentRef{Label: "l", Model: "m"}, "")
	if err == nil || !strings.Contains(err.Error(), "draft") {
		t.Fatalf("start on a draft: %v", err)
	}
	dep := addReady(t, s, "dep")
	blocked := addReady(t, s, "blocked", dep)
	_, err = s.Start(cliActor, blocked, AgentRef{Label: "l", Model: "m"}, "")
	if err == nil || !strings.Contains(err.Error(), "blocked by k") {
		t.Fatalf("start on a blocked card: %v", err)
	}
	// A dropped dependency still blocks; a landed one does not.
	must(s.Drop(cliActor, dep))
	if v := must(s.Get(blocked)); !reflect.DeepEqual(v.BlockedBy, []int{dep}) {
		t.Fatalf("dropped dependency should still block, got %v", v.BlockedBy)
	}
}

func TestMarkReadyNeedsGoalAndDoneWhen(t *testing.T) {
	s, _ := newBoard(t)
	id := addDraft(t, s, "bare draft")
	_, err := s.MarkReady(uiActor, id)
	wantCode(t, err, CodeInvalid)
	if !strings.Contains(err.Error(), "goal") || !strings.Contains(err.Error(), "done_when") {
		t.Fatalf("error should name the missing fields: %v", err)
	}
	goal, dw := "A goal", []string{"a check"}
	must(s.Edit(uiActor, id, Patch{Goal: &goal, DoneWhen: &dw}, nil, ""))
	v := must(s.MarkReady(uiActor, id))
	if len(v.Badges) != 0 {
		t.Fatalf("still badged: %v", v.Badges)
	}
	// Already ready: a no-op with no event.
	n := len(events(t, s))
	must(s.MarkReady(uiActor, id))
	if len(events(t, s)) != n {
		t.Fatalf("marking a ready card ready emitted an event")
	}
	// A non-draft add without a goal is refused outright.
	_, err = s.Add(cliActor, NewTask{Title: "no goal"})
	wantCode(t, err, CodeInvalid)
}

func TestEditStaleDetection(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "edit me")
	oldGoal := "goal of edit me"

	// The orchestrator changes the goal after the page loaded the card.
	newGoal := "a sharper goal"
	must(s.Edit(cliActor, id, Patch{Goal: &newGoal}, nil, ""))

	// The page edits the goal from its stale copy: refused with the current card.
	mine := "my goal"
	_, err := s.Edit(uiActor, id, Patch{Goal: &mine}, &Patch{Goal: &oldGoal}, "")
	wantCode(t, err, CodeStale)
	se := err.(*Error)
	if se.Card == nil || se.Card.Card.Goal != newGoal {
		t.Fatalf("stale error should carry the current card, got %+v", se.Card)
	}
	if ExitCode(err) != 7 || HTTPStatus(err) != 409 {
		t.Fatalf("stale maps to exit 7 and 409, got %d %d", ExitCode(err), HTTPStatus(err))
	}

	// An edit to a different field from the same stale copy still applies.
	oldTitle, title := "edit me", "renamed"
	v := must(s.Edit(uiActor, id, Patch{Title: &title}, &Patch{Title: &oldTitle}, ""))
	if v.Card.Title != "renamed" || v.Card.Goal != newGoal {
		t.Fatalf("unrelated edit should apply and keep the goal: %+v", v.Card)
	}

	// Base must cover every edited field; bases compare after normalization.
	_, err = s.Edit(uiActor, id, Patch{Title: &title}, &Patch{Goal: &newGoal}, "")
	wantCode(t, err, CodeBadRequest)
	padded := "  renamed\n"
	again := "renamed again"
	must(s.Edit(uiActor, id, Patch{Title: &again}, &Patch{Title: &padded}, ""))

	// Lists compare whole.
	oldDW := []string{"check for edit me"}
	newDW := []string{"check for edit me", "and another"}
	must(s.Edit(uiActor, id, Patch{DoneWhen: &newDW}, &Patch{DoneWhen: &oldDW}, ""))
	_, err = s.Edit(uiActor, id, Patch{DoneWhen: &oldDW}, &Patch{DoneWhen: &oldDW}, "")
	wantCode(t, err, CodeStale)
}

func TestEditRules(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "rules")
	q := "a question"
	_, err := s.Edit(uiActor, id, Patch{Question: &q}, nil, "")
	wantCode(t, err, CodeInvalid) // decision field on a task

	ask := "why?"
	_, err = s.Edit(uiActor, id, Patch{Ask: &ask}, nil, "")
	wantCode(t, err, CodeInvalid) // ask outside waiting_on_me

	_, err = s.Edit(uiActor, id, Patch{}, nil, "")
	wantCode(t, err, CodeBadRequest)

	empty := ""
	_, err = s.Edit(uiActor, id, Patch{Goal: &empty}, nil, "")
	wantCode(t, err, CodeInvalid) // a ready non-draft needs its goal

	long := strings.Repeat("x", maxTitle+1)
	_, err = s.Edit(uiActor, id, Patch{Title: &long}, nil, "")
	wantCode(t, err, CodeInvalid)

	// An edit that changes nothing writes nothing.
	n := len(events(t, s))
	same := "rules"
	must(s.Edit(uiActor, id, Patch{Title: &same}, nil, ""))
	if len(events(t, s)) != n {
		t.Fatalf("a no-op edit emitted an event")
	}

	// Waiting on me keeps an ask; clearing it is refused.
	must(s.WaitOnMe(cliActor, id, "pick a name"))
	_, err = s.Edit(uiActor, id, Patch{Ask: &empty}, nil, "")
	wantCode(t, err, CodeInvalid)
	ask = "pick a better name"
	v := must(s.Edit(uiActor, id, Patch{Ask: &ask}, nil, ""))
	if strVal(v.Card.Ask) != ask {
		t.Fatalf("ask not updated")
	}

	// Done cards are read-only.
	startCard(t, s, id)
	must(s.Land(cliActor, id, "abcdef0"))
	_, err = s.Edit(uiActor, id, Patch{Title: &same}, nil, "")
	wantCode(t, err, CodeInvalid)

	// Cause and changed fields reach the event.
	id2 := addReady(t, s, "patched")
	g := "patched goal"
	must(s.Edit(Actor{By: "card-agent"}, id2, Patch{Goal: &g}, nil, "patch"))
	evs := events(t, s)
	last := evs[len(evs)-1]
	d := eventData(t, last)
	if last.Type != "card.updated" || d["cause"] != "patch" || !reflect.DeepEqual(d["fields"], []any{"goal"}) {
		t.Fatalf("patch event = %s %v", last.Type, d)
	}
}

func TestWaitsOnValidation(t *testing.T) {
	s, _ := newBoard(t)
	a := addReady(t, s, "a")
	b := addReady(t, s, "b", a)

	self := []int{a}
	_, err := s.Edit(uiActor, a, Patch{WaitsOn: &self}, nil, "")
	wantCode(t, err, CodeInvalid)

	cycle := []int{b}
	_, err = s.Edit(uiActor, a, Patch{WaitsOn: &cycle}, nil, "")
	wantCode(t, err, CodeInvalid)
	if !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("want a cycle error, got %v", err)
	}

	missing := []int{999}
	_, err = s.Edit(uiActor, a, Patch{WaitsOn: &missing}, nil, "")
	wantCode(t, err, CodeInvalid)

	// Clearing the dependency unblocks b with a card.updated event for b's own edit.
	none := []int{}
	v := must(s.Edit(uiActor, b, Patch{WaitsOn: &none}, nil, ""))
	if len(v.BlockedBy) != 0 {
		t.Fatalf("b still blocked: %v", v.BlockedBy)
	}
}

func TestReorder(t *testing.T) {
	s, _ := newBoard(t)
	a, b, c := addReady(t, s, "a"), addReady(t, s, "b"), addReady(t, s, "c")
	order := must(s.Reorder(uiActor, c, a))
	if !reflect.DeepEqual(order, []int{c, a, b}) {
		t.Fatalf("order = %v", order)
	}
	order = must(s.Reorder(uiActor, c, 0))
	if !reflect.DeepEqual(order, []int{a, b, c}) {
		t.Fatalf("order = %v", order)
	}
	// Same position: no event.
	n := len(events(t, s))
	must(s.Reorder(uiActor, c, 0))
	if len(events(t, s)) != n {
		t.Fatalf("a no-op reorder emitted an event")
	}
	evs := events(t, s)
	d := eventData(t, evs[len(evs)-1])
	if d["cause"] != "reorder" || d["from"] != "ready" || d["to"] != "ready" {
		t.Fatalf("reorder event = %v", d)
	}
	// Before a card in another lane is refused, and so is reordering In flight.
	dec := addDecision(t, s)
	_, err := s.Reorder(uiActor, a, dec)
	wantCode(t, err, CodeInvalid)
	startCard(t, s, b)
	_, err = s.Reorder(uiActor, b, 0)
	wantCode(t, err, CodeInvalid)
	_, err = s.Reorder(uiActor, a, a)
	wantCode(t, err, CodeBadRequest)
}

func TestDeleteScrubsDependencies(t *testing.T) {
	s, _ := newBoard(t)
	a := addReady(t, s, "a")
	b := addReady(t, s, "b", a)
	mustOK(t, s.Delete(uiActor, a))
	if exists(s.cardPath(a)) {
		t.Fatalf("card file not deleted")
	}
	v := must(s.Get(b))
	if len(v.Card.WaitsOn) != 0 || len(v.Badges) != 0 {
		t.Fatalf("b should no longer wait on the deleted card: %+v", v.Card.WaitsOn)
	}
	_, err := s.Get(a)
	wantCode(t, err, CodeNotFound)
	wantCode(t, s.Delete(uiActor, a), CodeNotFound)
	if ExitCode(s.Delete(uiActor, a)) != 3 {
		t.Fatalf("not_found should exit 3")
	}
	evs := events(t, s)
	var del map[string]any
	for _, e := range evs {
		if e.Type == "card.deleted" {
			del = eventData(t, e)
		}
	}
	if del["cause"] != "delete" || del["from"] != "ready" || del["title"] != "a" {
		t.Fatalf("delete event = %v", del)
	}
	if r := Check(s.Root()); !r.OK {
		t.Fatalf("check after delete: %+v", r.Findings)
	}
}

func TestDecisionLifecycle(t *testing.T) {
	s, _ := newBoard(t)
	_, err := s.Decide(cliActor, NewDecision{Question: "One option?", Options: []NewOption{{Label: "only"}}})
	wantCode(t, err, CodeBadRequest)
	_, err = s.Decide(cliActor, NewDecision{Question: "Q?", Options: []NewOption{{Label: "x"}, {Label: "y"}}, Recommend: "z"})
	wantCode(t, err, CodeBadRequest)

	v := must(s.Decide(cliActor, NewDecision{Question: "Cache backend?",
		Options: []NewOption{{Label: "LRU"}, {Label: "Redis"}}, Recommend: "redis"}))
	id := v.Card.ID
	if v.Lane != WaitingOnMe || strVal(v.Card.Recommendation) != "b" || v.Card.Title != "Cache backend?" {
		t.Fatalf("decision = %+v in %s", v.Card, v.Lane)
	}
	_, err = s.Answer(uiActor, id, "c", "")
	wantCode(t, err, CodeBadRequest)
	_, err = s.Record(cliActor, id, "docs/STATUS.md")
	wantCode(t, err, CodeInvalid)

	v = must(s.Answer(uiActor, id, "B", "  fine by me \n"))
	if v.Lane != Done || v.Index != 0 || strVal(v.Card.Outcome) != OutcomeAnswered || v.Card.Answer.Option != "b" ||
		v.Card.Answer.Note != "fine by me" || v.Card.Answer.RecordedIn != nil {
		t.Fatalf("answered = %+v", v.Card)
	}
	evs := events(t, s)
	moved := eventData(t, evs[len(evs)-1])
	ans, _ := moved["answer"].(map[string]any)
	if moved["cause"] != "answer" || ans["label"] != "Redis" || ans["note"] != "fine by me" {
		t.Fatalf("answer event = %v", moved)
	}
	_, err = s.Answer(uiActor, id, "a", "")
	wantCode(t, err, CodeInvalid)

	v = must(s.Record(cliActor, id, "docs/STATUS.md"))
	if strVal(v.Card.Answer.RecordedIn) != "docs/STATUS.md" {
		t.Fatalf("not recorded")
	}
	if r := Check(s.Root()); !r.OK {
		t.Fatalf("check: %+v", r.Findings)
	}
}

func TestReopen(t *testing.T) {
	s, _ := newBoard(t)
	id := must(s.Add(cliActor, NewTask{Title: "orig", Why: "w", Goal: "g", DoneWhen: []string{"d"},
		Constraints: []Constraint{{Text: "c", Source: "AGENTS.md"}}, Scope: []string{"src/"}})).Card.ID
	startCard(t, s, id)
	must(s.Land(cliActor, id, "abc1234"))
	must(s.Reviewed(uiActor, id))
	other := addReady(t, s, "other")
	v := must(s.Reopen(uiActor, id))
	if v.Lane != Ready || v.Index != 0 || !v.Card.HasBadge(BadgeDraft) || v.Card.ReopenedFrom == nil ||
		*v.Card.ReopenedFrom != id || v.Card.Goal != "g" || v.Card.Scope[0] != "src/" || v.Card.Agent != nil {
		t.Fatalf("reopened = %+v", v.Card)
	}
	if order := readBoardFile(t, s).Lanes.Ready; !reflect.DeepEqual(order, []int{v.Card.ID, other}) {
		t.Fatalf("reopened card should be at the top: %v", order)
	}
}

func TestRequeueDropWaitClearState(t *testing.T) {
	s, _ := newBoard(t)
	a := addReady(t, s, "a")
	b := addReady(t, s, "b")
	startCard(t, s, a)
	mustOK(t, s.Phase(cliActor, a, "verifying"))
	mustOK(t, s.Note(cliActor, a, "halfway", ""))
	must(s.RequestStop(uiActor, a, "requeue"))
	v := must(s.Get(a))
	if !reflect.DeepEqual(v.Badges, []string{BadgeVerifying, BadgeStopping}) {
		t.Fatalf("in flight badges = %v", v.Badges)
	}
	v = must(s.Requeue(cliActor, a))
	if v.Lane != Ready || v.Index != 0 || v.Card.Agent != nil || len(v.Badges) != 0 || v.Live.Phase != "" || v.Live.Stop != nil {
		t.Fatalf("requeued = %+v live %+v", v.Card, v.Live)
	}
	if order := readBoardFile(t, s).Lanes.Ready; !reflect.DeepEqual(order, []int{a, b}) {
		t.Fatalf("requeue goes to the top: %v", order)
	}
	if lc := s.PeekLive().Cards[idKey(a)]; lc != nil {
		t.Fatalf("live entry should be cleared, got %+v", lc)
	}

	startCard(t, s, b)
	v = must(s.WaitOnMe(cliActor, b, "need a name"))
	if v.Lane != WaitingOnMe || strVal(v.Card.Ask) != "need a name" || v.Card.Agent == nil {
		t.Fatalf("waiting = %+v", v.Card)
	}
	v = must(s.Drop(cliActor, b))
	if v.Lane != Done || strVal(v.Card.Outcome) != OutcomeDropped || v.Card.Ask != nil {
		t.Fatalf("dropped = %+v", v.Card)
	}
	_, err := s.WaitOnMe(cliActor, a, "  ")
	wantCode(t, err, CodeBadRequest)
	draft := addDraft(t, s, "d")
	_, err = s.WaitOnMe(cliActor, draft, "q")
	wantCode(t, err, CodeInvalid)
	if r := Check(s.Root()); !r.OK {
		t.Fatalf("check: %+v", r.Findings)
	}
}

func TestLandValidatesCommit(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "x")
	startCard(t, s, id)
	for _, bad := range []string{"", "xyz1234", "abc", strings.Repeat("a", 65)} {
		_, err := s.Land(cliActor, id, bad)
		wantCode(t, err, CodeBadRequest)
	}
	v := must(s.Land(cliActor, id, " ABCDEF1234 "))
	if strVal(v.Card.Landed) != "abcdef1234" {
		t.Fatalf("landed = %q", strVal(v.Card.Landed))
	}
}

func TestIDAllocationSkipsExistingFiles(t *testing.T) {
	s, _ := newBoard(t)
	a := addReady(t, s, "a")
	// A merge brought in a card file the index does not list yet.
	writeFile(t, s.cardPath(7), "{}")
	b := addReady(t, s, "b")
	if a != 1 || b != 8 {
		t.Fatalf("ids = %d, %d; want 1, 8", a, b)
	}
	if nb := readBoardFile(t, s); nb.NextID != 9 {
		t.Fatalf("next_id = %d", nb.NextID)
	}
}

func TestCostAndSettings(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "costly")
	usd := 0.25
	must(s.AddCost(cliActor, id, 1000, &usd))
	v := must(s.AddCost(cliActor, id, 500, nil))
	if v.Card.Cost.Tokens != 1500 || v.Card.Cost.USD == nil || *v.Card.Cost.USD != 0.25 {
		t.Fatalf("cost = %+v", v.Card.Cost)
	}
	var dc DayCosts
	mustOK(t, s.ReadRuntime("costs.json", &dc))
	total := DayCost{}
	for _, d := range dc.Days {
		total.Tokens += d.Tokens
		total.USD += d.USD
	}
	if total.Tokens != 1500 || total.USD != 0.25 {
		t.Fatalf("day totals = %+v", dc)
	}
	_, err := s.AddCost(cliActor, id, -1, nil)
	wantCode(t, err, CodeBadRequest)

	bad := DefaultSettings()
	bad.CardAgent.Client = "gpt"
	wantCode(t, s.UpdateSettings(uiActor, &bad, nil), CodeInvalid)
	cats := []Cat{{Name: "A", Coat: "orange", Personality: "sleepy"}, {Name: "B", Coat: "gray", Personality: "curious"},
		{Name: "C", Coat: "black", Personality: "zoomies"}, {Name: "D", Coat: "calico", Personality: "sleepy"}}
	wantCode(t, s.UpdateSettings(uiActor, nil, &cats), CodeInvalid)
	cats = cats[:2]
	good := DefaultSettings()
	good.Cats.Calm = true
	mustOK(t, s.UpdateSettings(uiActor, &good, &cats))
	b := readBoardFile(t, s)
	if !b.Settings.Cats.Calm || len(b.Cats) != 2 {
		t.Fatalf("settings not saved: %+v", b)
	}
}
