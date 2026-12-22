package store

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLeaseRules(t *testing.T) {
	s, c := newBoard(t)
	a, b := addReady(t, s, "a"), addReady(t, s, "b")

	// Anonymous callers neither take nor need the lease.
	startCard(t, s, a)
	if ls := must(s.Lease()); ls.Connected {
		t.Fatalf("anonymous start took the lease: %+v", ls)
	}

	// The first identified session takes it with a dispatch operation.
	must(s.Start(orchActor, b, AgentRef{Label: "kb", Model: "opus"}, ""))
	ls := must(s.Lease())
	if !ls.Connected || ls.Session != "S1" || ls.Client != "claude" || !ls.HeldBy("S1") || ls.HeldBy("S2") {
		t.Fatalf("lease = %+v", ls)
	}

	// Another session can read and add but not dispatch.
	id := addReady(t, s, "c")
	_, err := s.Start(otherActor, id, AgentRef{Label: "kc", Model: "gpt"}, "")
	wantCode(t, err, CodeLeaseHeld)
	if ExitCode(err) != 5 || !strings.Contains(err.Error(), "codex") && !strings.Contains(err.Error(), "claude") {
		t.Fatalf("lease_held: exit %d, %v", ExitCode(err), err)
	}
	_, err = s.Requeue(otherActor, a)
	wantCode(t, err, CodeLeaseHeld)
	wantCode(t, s.Delete(otherActor, a), CodeLeaseHeld)
	must(s.Drop(otherActor, id)) // not in flight: no lease needed
	must(s.RequestStop(uiActor, a, "drop"))
	_, err = s.AcquireLease(otherActor)
	wantCode(t, err, CodeLeaseHeld)

	// The page and anonymous callers are never blocked.
	mustOK(t, s.Delete(uiActor, a))

	// Heartbeats move only for the holder and at most every 30 seconds.
	hb := must(s.Lease()).Heartbeat
	c.add(10 * time.Second)
	mustOK(t, s.Heartbeat(orchActor))
	if got := must(s.Lease()).Heartbeat; got != hb {
		t.Fatalf("heartbeat moved within 30 s")
	}
	c.add(time.Minute)
	mustOK(t, s.Heartbeat(orchActor))
	mustOK(t, s.Heartbeat(otherActor))
	if got := must(s.Lease()).Heartbeat; got == hb || got != stampMs(c.now()) {
		t.Fatalf("holder heartbeat not recorded: %s", got)
	}

	// Releasing frees it for the next session, with both events.
	mustOK(t, s.ReleaseLease(otherActor)) // not the holder: no-op
	if !must(s.Lease()).Connected {
		t.Fatalf("a non-holder released the lease")
	}
	mustOK(t, s.ReleaseLease(orchActor))
	if must(s.Lease()).Connected {
		t.Fatalf("lease still connected after release")
	}
	got := must(s.AcquireLease(otherActor))
	if !got.HeldBy("S2") {
		t.Fatalf("S2 could not take a released lease: %+v", got)
	}
	var types []string
	for _, e := range events(t, s) {
		if strings.HasPrefix(e.Type, "orchestrator.") {
			types = append(types, e.Type+":"+eventData(t, e)["session"].(string))
		}
	}
	want := []string{"orchestrator.connected:S1", "orchestrator.disconnected:S1", "orchestrator.connected:S2"}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("lease events = %v", types)
	}
}

func TestLeaseStaleness(t *testing.T) {
	s, c := newBoard(t)

	// A known pid that dies frees the lease at once; the taker reports the replacement.
	dead := Actor{By: "cli", Session: "D", Client: "claude", PID: 4242}
	must(s.AcquireLease(dead))
	if must(s.Lease()).Connected {
		t.Fatalf("a lease held by a dead pid counts as connected")
	}
	must(s.AcquireLease(orchActor))
	evs := events(t, s)
	last3 := eventTypes(evs[len(evs)-3:])
	if !reflect.DeepEqual(last3, []string{"orchestrator.connected", "orchestrator.disconnected", "orchestrator.connected"}) {
		t.Fatalf("replace events = %v", last3)
	}
	if d := eventData(t, evs[len(evs)-2]); d["reason"] != "replaced" || d["session"] != "D" {
		t.Fatalf("replaced event = %v", d)
	}

	// A live pid holds for 12 hours of silence, not longer.
	c.add(11 * time.Hour)
	if !must(s.Lease()).Connected {
		t.Fatalf("live pid lease expired early")
	}
	c.add(2 * time.Hour)
	if must(s.Lease()).Connected {
		t.Fatalf("lease outlived 12 hours without a heartbeat")
	}

	// An unknown pid holds for 30 minutes.
	codex := Actor{By: "cli", Session: "X", Client: "codex"}
	must(s.AcquireLease(codex))
	c.add(29 * time.Minute)
	if !must(s.Lease()).Connected {
		t.Fatalf("unknown-pid lease expired early")
	}
	c.add(2 * time.Minute)
	if must(s.Lease()).Connected {
		t.Fatalf("unknown-pid lease outlived 30 minutes")
	}

	// The server's check marks it released once and emits stale once.
	if !must(s.ExpireLease(Actor{By: "server"})) {
		t.Fatalf("ExpireLease did not expire a stale lease")
	}
	if must(s.ExpireLease(Actor{By: "server"})) {
		t.Fatalf("ExpireLease expired twice")
	}
	evs = events(t, s)
	if d := eventData(t, evs[len(evs)-1]); evs[len(evs)-1].Type != "orchestrator.disconnected" || d["reason"] != "stale" {
		t.Fatalf("stale event = %s %v", evs[len(evs)-1].Type, d)
	}
	// After an expiry, taking the lease emits no second disconnect.
	n := len(evs)
	must(s.AcquireLease(codex))
	if got := eventTypes(events(t, s)[n:]); !reflect.DeepEqual(got, []string{"orchestrator.connected"}) {
		t.Fatalf("after expiry: %v", got)
	}
}

func TestActorFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cases := []struct {
		vars map[string]string
		want Actor
	}{
		{map[string]string{}, Actor{By: "cli"}},
		{map[string]string{"CLAUDE_CODE_SESSION_ID": "abc", "CLAUDE_PID": "51088"}, Actor{By: "cli", Session: "abc", Client: "claude", PID: 51088}},
		{map[string]string{"CODEX_THREAD_ID": "t1"}, Actor{By: "cli", Session: "t1", Client: "codex"}},
		{map[string]string{"AGENT_KANBAN_SESSION": "x", "AGENT_KANBAN_CLIENT": "codex", "AGENT_KANBAN_PID": "7",
			"CLAUDE_CODE_SESSION_ID": "abc"}, Actor{By: "cli", Session: "x", Client: "codex", PID: 7}},
		{map[string]string{"CLAUDE_CODE_SESSION_ID": "abc", "CLAUDE_PID": "junk"}, Actor{By: "cli", Session: "abc", Client: "claude"}},
	}
	for _, tc := range cases {
		if got := actorFromEnv("cli", env(tc.vars)); got != tc.want {
			t.Errorf("%v: got %+v want %+v", tc.vars, got, tc.want)
		}
	}
}

func TestProcessAliveSelf(t *testing.T) {
	if !processAlive(osGetpid()) {
		t.Fatalf("this process should be alive")
	}
	if processAlive(0) || processAlive(-1) {
		t.Fatalf("pid 0 and -1 are never alive")
	}
}
