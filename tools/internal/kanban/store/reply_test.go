package store

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

// A task waits on the user with options, the user picks one, and the card goes back to the top of
// Ready with its agent and live state gone and the question kept beside the reply. start, land,
// and edits keep the reply as history.
func TestReplyLifecycle(t *testing.T) {
	s, _ := newBoard(t)
	other := addReady(t, s, "other")
	id := addReady(t, s, "notify")
	startCard(t, s, id)
	mustOK(t, s.Note(cliActor, id, "need a call", ""))
	v := must(s.WaitOnMeWith(cliActor, id, NewAsk{Reason: "Your decision: allow OS notifications?",
		Options: []NewOption{{Label: "Allow", Consequence: "the browser asks once"}, {Label: "Not now"}}, Recommend: "allow"}))
	if v.Lane != WaitingOnMe || strVal(v.Card.Recommendation) != "a" || len(v.Card.Options) != 2 ||
		v.Card.Options[1].ID != "b" || v.Card.Options[0].Consequence != "the browser asks once" || v.Card.Agent == nil {
		t.Fatalf("waiting = %+v", v.Card)
	}

	v = must(s.Reply(uiActor, id, " A ", "  only on this machine \n"))
	if v.Lane != Ready || v.Index != 0 || v.Card.Agent != nil || v.Card.Reply == nil ||
		strVal(v.Card.Reply.Option) != "a" || v.Card.Reply.Note != "only on this machine" ||
		strVal(v.Card.Ask) != "Your decision: allow OS notifications?" || len(v.Card.Options) != 2 ||
		strVal(v.Card.Recommendation) != "a" || v.Card.Reply.Answered != "2026-10-02T14:00:00Z" {
		t.Fatalf("replied = %+v %+v", v.Card, v.Card.Reply)
	}
	if order := readBoardFile(t, s).Lanes.Ready; !reflect.DeepEqual(order, []int{id, other}) {
		t.Fatalf("a reply goes to the top of ready: %v", order)
	}
	if lc := s.PeekLive().Cards[idKey(id)]; lc != nil {
		t.Fatalf("live entry should be cleared, got %+v", lc)
	}
	evs := events(t, s)
	last := evs[len(evs)-1]
	d := eventData(t, last)
	reply, _ := d["reply"].(map[string]any)
	if last.Type != "card.moved" || d["cause"] != "reply" || d["from"] != "waiting_on_me" || d["to"] != "ready" ||
		reply["option"] != "a" || reply["label"] != "Allow" || reply["note"] != "only on this machine" {
		t.Fatalf("reply event = %s %v", last.Type, d)
	}
	if r := Check(s.Root()); !r.OK {
		t.Fatalf("check after reply: %+v", r.Findings)
	}

	// Editing the ready card keeps the reply; it cannot grow new options outside Waiting on me.
	goal := "notifications follow the user's answer"
	v = must(s.Edit(uiActor, id, Patch{Goal: &goal}, nil, ""))
	if v.Card.Reply == nil || len(v.Card.Options) != 2 {
		t.Fatalf("edit lost the reply: %+v", v.Card)
	}
	opts := []Option{{ID: "a", Label: "x"}, {ID: "b", Label: "y"}}
	_, err := s.Edit(uiActor, id, Patch{Options: &opts}, nil, "")
	wantCode(t, err, CodeInvalid)

	startCard(t, s, id)
	v = must(s.Get(id))
	if v.Lane != InFlight || v.Card.Reply == nil || v.Card.Ask == nil {
		t.Fatalf("start should keep the reply and its question: %+v", v.Card)
	}
	v = must(s.Land(cliActor, id, "abcdef1"))
	if v.Lane != Review || v.Card.Reply == nil || len(v.Card.Options) != 2 {
		t.Fatalf("land should keep the reply: %+v", v.Card)
	}
	if r := Check(s.Root()); !r.OK {
		t.Fatalf("check after land: %+v", r.Findings)
	}
}

// A note alone is a reply; a new question clears the old reply; a plain wait-on-me drops options.
func TestReplyNoteAndReask(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "x")
	must(s.WaitOnMe(cliActor, id, "Which port?"))
	_, err := s.Reply(uiActor, id, "a", "")
	wantCode(t, err, CodeBadRequest)
	v := must(s.Reply(uiActor, id, "", "use 8080"))
	if v.Card.Reply == nil || v.Card.Reply.Option != nil || v.Card.Reply.Note != "use 8080" {
		t.Fatalf("note reply = %+v", v.Card.Reply)
	}
	d := eventData(t, events(t, s)[len(events(t, s))-1])
	if reply, _ := d["reply"].(map[string]any); reply["option"] != nil || reply["label"] != "" {
		t.Fatalf("note-only reply event = %v", d)
	}

	v = must(s.WaitOnMeWith(cliActor, id, NewAsk{Reason: "Which host?", Options: []NewOption{{Label: "a.example"}, {Label: "b.example"}}}))
	if v.Card.Reply != nil || strVal(v.Card.Ask) != "Which host?" || len(v.Card.Options) != 2 {
		t.Fatalf("re-asked = %+v", v.Card)
	}
	v = must(s.WaitOnMe(cliActor, id, "Anything else?"))
	if len(v.Card.Options) != 0 || v.Card.Recommendation != nil {
		t.Fatalf("a plain wait-on-me replaces the options: %+v", v.Card)
	}
	if evs := events(t, s); eventData(t, evs[len(evs)-1])["cause"] != "edit" {
		t.Fatalf("updating a waiting card's question is an edit")
	}

	// Requeue from Waiting on me drops the unanswered question, options and all.
	must(s.WaitOnMeWith(cliActor, id, NewAsk{Reason: "Q?", Options: []NewOption{{Label: "p"}, {Label: "q"}}}))
	v = must(s.Requeue(cliActor, id))
	if v.Card.Ask != nil || len(v.Card.Options) != 0 || v.Card.Reply != nil {
		t.Fatalf("requeued = %+v", v.Card)
	}
	if r := Check(s.Root()); !r.OK {
		t.Fatalf("check: %+v", r.Findings)
	}
}

func TestReplyRefusals(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "x")
	two := []NewOption{{Label: "x"}, {Label: "y"}}
	for _, in := range []NewAsk{
		{Reason: "q", Options: []NewOption{{Label: "only"}}},
		{Reason: "q", Options: []NewOption{{Label: "1"}, {Label: "2"}, {Label: "3"}, {Label: "4"}, {Label: "5"}, {Label: "6"}, {Label: "7"}}},
		{Reason: "q", Recommend: "a"},
		{Reason: "q", Options: two, Recommend: "z"},
		{Reason: " ", Options: two},
	} {
		_, err := s.WaitOnMeWith(cliActor, id, in)
		wantCode(t, err, CodeBadRequest)
	}
	_, err := s.WaitOnMeWith(cliActor, id, NewAsk{Reason: "q", Options: []NewOption{{Label: " "}, {Label: "y"}}})
	wantCode(t, err, CodeInvalid)

	_, err = s.Reply(uiActor, id, "a", "")
	wantCode(t, err, CodeInvalid) // ready, not waiting
	must(s.WaitOnMeWith(cliActor, id, NewAsk{Reason: "q", Options: two}))
	_, err = s.Reply(uiActor, id, "", " \n ")
	wantCode(t, err, CodeBadRequest)
	_, err = s.Reply(uiActor, id, "c", "")
	wantCode(t, err, CodeBadRequest)
	dec := addDecision(t, s)
	_, err = s.Reply(uiActor, dec, "a", "")
	wantCode(t, err, CodeInvalid)
	_, err = s.Reply(uiActor, 99, "a", "")
	wantCode(t, err, CodeNotFound)

	// A waiting task's options are edited like a decision's.
	opts := []Option{{ID: "a", Label: "x"}, {ID: "b", Label: "y"}, {ID: "c", Label: "z"}}
	rec := "c"
	v := must(s.Edit(uiActor, id, Patch{Options: &opts, Recommendation: &rec}, nil, ""))
	if len(v.Card.Options) != 3 || strVal(v.Card.Recommendation) != "c" {
		t.Fatalf("edited options = %+v", v.Card)
	}
	one := []Option{{ID: "a", Label: "x"}}
	_, err = s.Edit(uiActor, id, Patch{Options: &one}, nil, "")
	wantCode(t, err, CodeInvalid)
}

// A schema 3 board reads as schema 4: task cards gain options, recommendation, and reply, and the
// first write migrates every file in one transaction.
func TestMigrateSchema3(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "old waiting")
	must(s.WaitOnMe(cliActor, id, "which name?"))
	dec := addDecision(t, s)
	for _, p := range []string{s.cardPath(id), s.cardPath(dec), s.path("board.json")} {
		editJSON(t, p, func(m map[string]any) {
			m["schema"] = 3
			delete(m, "options")
			if m["kind"] == "task" {
				delete(m, "recommendation")
			}
			delete(m, "reply")
		})
	}
	// The decision keeps its options: put them back after the generic edit removed them.
	editJSON(t, s.cardPath(dec), func(m map[string]any) {
		m["options"] = []any{map[string]any{"id": "a", "label": "Left", "consequence": ""},
			map[string]any{"id": "b", "label": "Right", "consequence": "more work"}}
	})
	before := string(must(os.ReadFile(s.cardPath(id))))
	v := must(s.Get(id))
	if v.Card.Schema != Schema || v.Card.Options == nil || len(v.Card.Options) != 0 || v.Card.Reply != nil {
		t.Fatalf("v3 task read as %+v", v.Card)
	}
	if string(must(os.ReadFile(s.cardPath(id)))) != before {
		t.Fatalf("a read rewrote the file")
	}
	if r := Check(s.Root()); !r.OK {
		t.Fatalf("check on a v3 board: %+v", r.Findings)
	}
	must(s.Reply(uiActor, id, "", "call it kanban"))
	want := fmt.Sprintf("\"schema\": %d,", Schema)
	task := string(must(os.ReadFile(s.cardPath(id))))
	if !strings.Contains(task, want) || !strings.Contains(task, "\"ask\": \"which name?\",\n  \"options\": [],\n  \"recommendation\": null,\n  \"reply\": {") {
		t.Fatalf("v3 task not migrated:\n%s", task)
	}
	d := string(must(os.ReadFile(s.cardPath(dec))))
	if !strings.Contains(d, want) || strings.Contains(d, "\"reply\"") {
		t.Fatalf("v3 decision not migrated as a decision:\n%s", d)
	}
	if b := string(must(os.ReadFile(s.path("board.json")))); !strings.Contains(b, want) {
		t.Fatalf("board not migrated:\n%s", b)
	}
	if r := Check(s.Root()); !r.OK || len(r.Findings) != 0 {
		t.Fatalf("check after the migration: %+v", r.Findings)
	}
}

func TestGoldenRepliedTask(t *testing.T) {
	c := &Card{Schema: Schema, ID: 25, Kind: KindTask, Title: "Desktop notifications", Badges: []string{},
		Goal:     "the board notifies when a card waits on the user",
		DoneWhen: []string{"a card entering waiting_on_me shows a notification"},
		Ask:      strPtr("Your decision: allow OS notifications?"),
		Options: []Option{{ID: "a", Label: "Allow", Consequence: "the browser asks once"},
			{ID: "b", Label: "Not now", Consequence: ""}},
		Recommendation: strPtr("a"),
		Reply:          &Reply{Option: strPtr("a"), Note: "only on this machine", Answered: "2026-10-02T14:10:00Z"},
		Created:        "2026-10-02T14:00:00Z", Updated: "2026-10-02T14:10:00Z"}
	golden(t, "task-reply.json", must(c.encode()))
}
