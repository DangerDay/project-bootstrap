package store

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestDonePruning(t *testing.T) {
	s, _ := newBoard(t)
	first := addReady(t, s, "first")
	waiter := addReady(t, s, "waiter", first)
	var dropped []int
	dropped = append(dropped, first)
	must(s.Drop(cliActor, first))
	for i := 0; i < DoneLimit+4; i++ {
		id := addReady(t, s, "filler")
		dropped = append(dropped, id)
		must(s.Drop(cliActor, id))
	}
	b := readBoardFile(t, s)
	if len(b.Lanes.Done) != DoneLimit {
		t.Fatalf("done holds %d cards, want %d", len(b.Lanes.Done), DoneLimit)
	}
	pruned := dropped[:5]
	for _, id := range pruned {
		if exists(s.cardPath(id)) {
			t.Errorf("k%d should have been pruned", id)
		}
	}
	if !reflect.DeepEqual(b.Lanes.Done[0], dropped[len(dropped)-1]) || b.Lanes.Done[DoneLimit-1] != dropped[5] {
		t.Fatalf("done should keep the newest first: %v", b.Lanes.Done)
	}
	var prunedIDs []int
	sawUnblock := false
	for _, e := range events(t, s) {
		d := eventData(t, e)
		if e.Type == "card.deleted" && d["cause"] == "prune" {
			prunedIDs = append(prunedIDs, e.Card)
			if d["from"] != "done" {
				t.Errorf("prune event from = %v", d["from"])
			}
		}
		if e.Type == "card.updated" && e.Card == waiter {
			sawUnblock = true
		}
	}
	if !reflect.DeepEqual(prunedIDs, pruned) {
		t.Fatalf("prune events for %v, want %v", prunedIDs, pruned)
	}
	v := must(s.Get(waiter))
	if len(v.Card.WaitsOn) != 0 || len(v.Badges) != 0 || !sawUnblock {
		t.Fatalf("pruned id should be scrubbed from waits_on: %v (event %v)", v.Card.WaitsOn, sawUnblock)
	}
	if r := Check(s.Root()); !r.OK || r.Warnings != 0 {
		t.Fatalf("check after pruning: %+v", r.Findings)
	}
}

func TestEventSeqAcrossStores(t *testing.T) {
	s, _ := newBoard(t)
	s2 := must(Open(s.Root()))
	addReady(t, s, "a")
	addReady(t, s2, "b")
	mustOK(t, s.Note(cliActor, 1, "hello", ""))
	evs := events(t, s)
	for i, e := range evs {
		if e.Seq != int64(i+1) {
			t.Fatalf("seqs = %v", evs)
		}
	}
	if last := must(s2.LastSeq()); last != int64(len(evs)) {
		t.Fatalf("LastSeq = %d, want %d", last, len(evs))
	}
}

func TestEmitAttachesViews(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "a")
	startCard(t, s, id)
	ev := must(s.Emit(Actor{By: "server"}, "agent.stale", id, map[string]any{"stale": true}))
	d := eventData(t, ev)
	if view, _ := d["view"].(map[string]any); view == nil || view["lane"] != "in_flight" {
		t.Fatalf("agent.stale should carry the view: %v", d)
	}
	ev = must(s.Emit(Actor{By: "server"}, "worktree.leftovers", 0, map[string]any{"count": 2}))
	if d := eventData(t, ev); d["view"] != nil || d["count"] != float64(2) || ev.Card != 0 {
		t.Fatalf("leftovers event = %+v %v", ev, d)
	}
	_, err := s.Emit(Actor{By: "server"}, "git.activity", 99, nil)
	wantCode(t, err, CodeNotFound)
}

func TestTailer(t *testing.T) {
	s, _ := newBoard(t)
	tl := s.NewTailer(0)
	if evs, _, err := tl.Poll(); err != nil || len(evs) != 0 {
		t.Fatalf("empty log: %v %v", evs, err)
	}
	a := addReady(t, s, "a")
	addReady(t, s, "b")
	evs, resync, err := tl.Poll()
	if err != nil || resync || len(evs) != 2 || evs[0].Seq != 1 || evs[1].Seq != 2 {
		t.Fatalf("first poll: %v %v %v", evs, resync, err)
	}
	if evs, _, _ := tl.Poll(); len(evs) != 0 {
		t.Fatalf("events delivered twice: %v", evs)
	}

	// A half-written line is held back until it completes.
	path := s.path("runtime", "events.jsonl")
	f := must(os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644))
	f.WriteString(`{"seq":3,"at":"2026-10-02T14:00:00.000Z","type":"x",`)
	f.Close()
	if evs, _, _ := tl.Poll(); len(evs) != 0 {
		t.Fatalf("partial line delivered: %v", evs)
	}
	f = must(os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644))
	f.WriteString(`"by":"cli","data":{}}` + "\n")
	f.Close()
	if evs, _, _ := tl.Poll(); len(evs) != 1 || evs[0].Seq != 3 || evs[0].Type != "x" {
		t.Fatalf("completed line: %v", evs)
	}

	// A tailer starting later skips what it has seen.
	late := s.NewTailer(2)
	if evs, _, _ := late.Poll(); len(evs) != 1 || evs[0].Seq != 3 {
		t.Fatalf("late tailer: %v", evs)
	}

	// Trimming keeps the newest lines; the tailer continues without repeats or gaps.
	defer func(m int64, k int) { eventsMaxBytes, eventsKeep = m, k }(eventsMaxBytes, eventsKeep)
	eventsMaxBytes, eventsKeep = 4000, 3
	for i := 0; i < 8; i++ {
		mustOK(t, s.Note(cliActor, a, strings.Repeat("n", 300), ""))
	}
	lines := strings.Split(strings.TrimSpace(string(must(os.ReadFile(path)))), "\n")
	if len(lines) > 12 {
		t.Fatalf("log not trimmed: %d lines", len(lines))
	}
	var got []int64
	for i := 0; i < 3; i++ {
		evs, resync, err := tl.Poll()
		mustOK(t, err)
		if resync {
			t.Fatalf("a trim is not a reset")
		}
		for _, e := range evs {
			got = append(got, e.Seq)
		}
	}
	if last := must(s.LastSeq()); len(got) == 0 || got[len(got)-1] != last {
		t.Fatalf("tailer ended at %v, log at %d", got, last)
	}
	for i := 1; i < len(got); i++ {
		if got[i] <= got[i-1] {
			t.Fatalf("repeated or out of order seqs: %v", got)
		}
	}

	// Deleting the log restarts numbering; the tailer reports a resync and delivers it all.
	mustOK(t, os.Remove(path))
	tl.Poll()
	addReady(t, s, "c")
	evs, resync, err = tl.Poll()
	if err != nil || !resync || len(evs) != 1 || evs[0].Seq != 1 {
		t.Fatalf("after reset: %v resync=%v err=%v", evs, resync, err)
	}
}

func TestAppendNeverGluesOntoATornLine(t *testing.T) {
	s, _ := newBoard(t)
	addReady(t, s, "a")
	path := s.path("runtime", "events.jsonl")
	f := must(os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644))
	f.WriteString(`{"seq":2,"torn`)
	f.Close()
	addReady(t, s, "b")
	evs := events(t, s)
	if len(evs) != 2 || evs[1].Seq != 2 || evs[1].Type != "card.created" {
		t.Fatalf("events after a torn line: %+v", evs)
	}
}

func TestOversizedEventDropsView(t *testing.T) {
	s, _ := newBoard(t)
	defer func(n int) { eventLineMax = n }(eventLineMax)
	eventLineMax = 600
	addReady(t, s, strings.Repeat("long title ", 15))
	evs := events(t, s)
	d := eventData(t, evs[0])
	if d["truncated"] != true || d["view"] != nil {
		t.Fatalf("oversized event = %v", d)
	}
}

func TestAppendRuntimeCaps(t *testing.T) {
	s, _ := newBoard(t)
	for i := 0; i < 50; i++ {
		mustOK(t, s.AppendRuntime("hook-errors.log", []byte(strings.Repeat("e", 40)), 1000))
	}
	data := must(os.ReadFile(s.path("runtime", "hook-errors.log")))
	if len(data) > 1000 || !strings.HasSuffix(string(data), "\n") || strings.HasPrefix(string(data), "\n") {
		t.Fatalf("log not capped to whole lines: %d bytes", len(data))
	}
	_, err := s.RuntimePath("../board.json")
	wantCode(t, err, CodeBadRequest)
	var v map[string]int
	mustOK(t, s.WriteRuntime("watch/S1.json", map[string]int{"last_seq": 4}))
	mustOK(t, s.ReadRuntime("watch/S1.json", &v))
	if v["last_seq"] != 4 {
		t.Fatalf("runtime round trip = %v", v)
	}
	mustOK(t, s.RemoveRuntime("watch/S1.json"))
	mustOK(t, s.RemoveRuntime("watch/S1.json"))
}

// TestTailEvents reads only the end of the log, whole lines, oldest first.
func TestTailEvents(t *testing.T) {
	s, _ := newBoard(t)
	if evs := must(s.TailEvents(1 << 20)); len(evs) != 0 {
		t.Fatalf("empty log: %v", evs)
	}
	for i := 0; i < 20; i++ {
		addDraft(t, s, "card")
	}
	all := must(s.ReadEvents(0))
	evs := must(s.TailEvents(1 << 20))
	if len(evs) != len(all) || evs[0].Seq != all[0].Seq {
		t.Fatalf("a large bound reads %d of %d", len(evs), len(all))
	}
	last := must(os.ReadFile(s.path("runtime", "events.jsonl")))
	lines := strings.Split(strings.TrimRight(string(last), "\n"), "\n")
	bound := int64(len(lines[len(lines)-1]) + len(lines[len(lines)-2]) + 2 + 5)
	evs = must(s.TailEvents(bound))
	if len(evs) != 2 || evs[1].Seq != all[len(all)-1].Seq || evs[0].Seq != all[len(all)-2].Seq {
		t.Fatalf("tail of %d bytes: %v", bound, evs)
	}
}
