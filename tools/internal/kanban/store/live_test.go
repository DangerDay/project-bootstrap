package store

import (
	"os"
	"reflect"
	"testing"
	"time"
)

func osGetpid() int { return os.Getpid() }

func TestNotePhaseVerifyAndStaleness(t *testing.T) {
	s, c := newBoard(t)
	id := addReady(t, s, "work")
	startCard(t, s, id)

	v := must(s.Get(id))
	if v.Live.Stale || v.Live.LastActivity != "2026-10-02T14:00:00.000Z" {
		t.Fatalf("just started: %+v", v.Live)
	}
	c.add(11 * time.Minute)
	if v = must(s.Get(id)); !v.Live.Stale {
		t.Fatalf("no activity for 11 minutes should be stale: %+v", v.Live)
	}
	mustOK(t, s.Note(cliActor, id, "tests pass\nlocally", ""))
	v = must(s.Get(id))
	if v.Live.Stale || v.Live.Note != "tests pass locally" || v.Live.NoteAt != stampMs(c.now()) {
		t.Fatalf("after a note: %+v", v.Live)
	}
	mustOK(t, s.Phase(cliActor, id, "Verifying"))
	mustOK(t, s.Note(cliActor, id, "go test ./... ok", "pass"))
	v = must(s.Get(id))
	if v.Live.Phase != PhaseVerifying || v.Live.Verify == nil || v.Live.Verify.Status != "pass" ||
		!reflect.DeepEqual(v.Badges, []string{BadgeVerifying}) || v.Live.Note != "tests pass locally" {
		t.Fatalf("after verify: %+v badges %v", v.Live, v.Badges)
	}
	evs := events(t, s)
	got := eventTypes(evs[len(evs)-3:])
	if !reflect.DeepEqual(got, []string{"agent.note", "agent.phase", "verify.result"}) {
		t.Fatalf("live events = %v", got)
	}
	bv := must(s.Snapshot()).BoardView()
	if bv.LastVerify == nil || bv.LastVerify.Card != id || bv.LastVerify.Status != "pass" {
		t.Fatalf("board last_verify = %+v", bv.LastVerify)
	}

	// Touch counts as activity without an event.
	c.add(20 * time.Minute)
	n := len(events(t, s))
	mustOK(t, s.Touch(Actor{By: "server"}, id, c.now()))
	if v = must(s.Get(id)); v.Live.Stale || len(events(t, s)) != n {
		t.Fatalf("touch: stale=%v events %d->%d", v.Live.Stale, n, len(events(t, s)))
	}

	wantCode(t, s.Phase(cliActor, id, "napping"), CodeBadRequest)
	wantCode(t, s.Note(cliActor, id, "  ", ""), CodeBadRequest)
	wantCode(t, s.Note(cliActor, id, "x", "maybe"), CodeBadRequest)
	wantCode(t, s.Note(cliActor, 99, "x", ""), CodeNotFound)

	// Notes on cards outside In flight are accepted and leave no live entry behind.
	other := addReady(t, s, "not started")
	mustOK(t, s.Note(cliActor, other, "early note", ""))
	if s.PeekLive().Cards[idKey(other)] != nil {
		t.Fatalf("a note on a ready card left live state")
	}
}

func TestSuggestReady(t *testing.T) {
	s, _ := newBoard(t)
	id := addDraft(t, s, "shaping")
	ready := addReady(t, s, "already ready")
	wantCode(t, s.SuggestReady(Actor{By: "card-agent"}, ready, true), CodeInvalid)
	mustOK(t, s.SuggestReady(Actor{By: "card-agent"}, id, true))
	if v := must(s.Get(id)); !v.Live.SuggestReady {
		t.Fatalf("suggest_ready not shown")
	}
	goal, dw := "g", []string{"d"}
	must(s.Edit(uiActor, id, Patch{Goal: &goal, DoneWhen: &dw}, nil, ""))
	must(s.MarkReady(uiActor, id))
	if v := must(s.Get(id)); v.Live.SuggestReady || s.PeekLive().Cards[idKey(id)] != nil {
		t.Fatalf("marking ready should clear the suggestion")
	}
}

func TestUpdateLiveAgents(t *testing.T) {
	s, c := newBoard(t)
	id := addReady(t, s, "mapped")
	startCard(t, s, id)
	err := s.UpdateLive(Actor{By: "hook", Session: "S1"}, func(l *Live, emit EmitFunc) error {
		at := stampMs(c.now())
		l.Agents["claude:abc"] = &LiveAgent{Client: "claude", AgentID: "abc", Label: "k1-mapped-sonnet",
			Model: "sonnet", Card: id, Started: at, LastSeen: at}
		l.Agents["claude:old"] = &LiveAgent{Client: "claude", AgentID: "old", Card: id,
			Started: stampMs(c.now().Add(-time.Hour)), LastSeen: at}
		l.Agents["claude:lost"] = &LiveAgent{Client: "claude", AgentID: "lost", Started: at, LastSeen: at}
		emit("agent.started", id, map[string]any{"agent": l.Agents["claude:abc"]})
		emit("agent.activity", id, map[string]any{"agent": "claude:abc", "tool": "Edit"})
		return nil
	})
	mustOK(t, err)
	v := must(s.Get(id))
	if len(v.Live.Agents) != 1 || v.Live.Agents[0].Key != "claude:abc" || v.Live.Agents[0].Model != "sonnet" {
		t.Fatalf("agents on card = %+v", v.Live.Agents)
	}
	if bv := must(s.Snapshot()).BoardView(); bv.UnmappedAgents != 1 {
		t.Fatalf("unmapped agents = %d", bv.UnmappedAgents)
	}
	evs := events(t, s)
	started, activity := evs[len(evs)-2], evs[len(evs)-1]
	if eventData(t, started)["view"] == nil || eventData(t, activity)["view"] != nil {
		t.Fatalf("agent.started carries a view and agent.activity does not")
	}

	// Stopped agents are forgotten a day later.
	mustOK(t, s.UpdateLive(Actor{By: "hook"}, func(l *Live, emit EmitFunc) error {
		at := stampMs(c.now())
		l.Agents["claude:lost"].Stopped = &at
		return nil
	}))
	c.add(25 * time.Hour)
	mustOK(t, s.Note(cliActor, id, "still here", ""))
	if _, ok := s.PeekLive().Agents["claude:lost"]; ok {
		t.Fatalf("a day-old stopped agent was kept")
	}
}

func TestBrokenLiveFileIsReplaced(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "x")
	startCard(t, s, id)
	writeFile(t, s.path("runtime", "live.json"), "{not json")
	mustOK(t, s.Note(cliActor, id, "after the break", ""))
	if lc := s.PeekLive().Cards[idKey(id)]; lc == nil || lc.Note != "after the break" {
		t.Fatalf("live.json not rebuilt: %+v", lc)
	}
	writeFile(t, s.path("runtime", "live.json"), `{"schema": 99, "cards": {}}`)
	if l := s.PeekLive(); l.Schema != liveSchema || len(l.Cards) != 0 {
		t.Fatalf("unknown live schema should read as fresh: %+v", l)
	}
}
