package server

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// POST /api/cards/{id}/reply answers a task waiting on the user: it lands at the top of Ready with
// the reply, its agent cleared and its question kept, and the event stream carries the reply.
func TestReplyEndpoint(t *testing.T) {
	h := serve(t, nil, nil)
	other := addTask(t, h.st, "other", false)
	id := addTask(t, h.st, "notify", false)
	startTask(t, h.st, id, "worktree-agent-n")
	if _, err := h.st.WaitOnMeWith(cli, id, store.NewAsk{Reason: "Your decision: allow OS notifications?",
		Options: []store.NewOption{{Label: "Allow"}, {Label: "Not now"}}, Recommend: "a"}); err != nil {
		t.Fatal(err)
	}
	p := "/api/cards/" + strconv.Itoa(id) + "/reply"

	for _, tc := range []struct {
		name string
		body any
		code string
	}{
		{"empty body", map[string]any{}, "bad_request"},
		{"blank note", map[string]any{"note": "  "}, "bad_request"},
		{"null both", map[string]any{"option": nil, "note": nil}, "bad_request"},
		{"two-line note", map[string]any{"note": "one\ntwo"}, "bad_request"},
		{"bad option", map[string]any{"option": "z"}, "bad_request"},
		{"unknown key", map[string]any{"option": "a", "answer": "a"}, "bad_request"},
		{"wrong type", map[string]any{"option": 1}, "bad_request"},
	} {
		if r := h.call("POST", p, tc.body); r.status != 400 || r.code(t) != tc.code {
			t.Fatalf("%s: %d %s", tc.name, r.status, r.body)
		}
	}
	evil := func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") }
	if r := h.call("POST", p, map[string]any{"option": "a"}, evil); r.status != 403 {
		t.Fatalf("cross-origin reply: %d %s", r.status, r.body)
	}
	if r := h.call("POST", p, map[string]any{"option": "a"}, func(r *http.Request) { r.Header.Del(tokenHeader) }); r.status != 401 {
		t.Fatalf("reply without the token: %d %s", r.status, r.body)
	}

	s := h.open("", nil)
	m := h.want(h.call("POST", p, map[string]any{"option": "A", "note": "only here"}), 200).json(t)
	reply, _ := m["reply"].(map[string]any)
	if m["lane"] != "ready" || m["index"] != float64(0) || m["agent"] != nil || reply["option"] != "a" ||
		reply["note"] != "only here" || m["ask"] != "Your decision: allow OS notifications?" {
		t.Fatalf("reply = %v", m)
	}
	f := s.next(isEvent("card.moved"), "the reply's card.moved")
	d, _ := dataOf(t, f)["data"].(map[string]any)
	if r, _ := d["reply"].(map[string]any); d["cause"] != "reply" || r["label"] != "Allow" || r["note"] != "only here" {
		t.Fatalf("card.moved data = %v", d)
	}
	if a, _ := d["activity"].(map[string]any); a["text"] != "k"+strconv.Itoa(id)+" answered: Allow" {
		t.Fatalf("feed item = %v", d["activity"])
	}
	sn, _ := h.st.Snapshot()
	if sn.Board.Lanes.Ready[0] != id || sn.Board.Lanes.Ready[1] != other {
		t.Fatalf("ready order = %v", sn.Board.Lanes.Ready)
	}

	// Ready now: a second reply is the wrong lane.
	if r := h.call("POST", p, map[string]any{"note": "again"}); r.status != 422 || r.code(t) != "invalid" {
		t.Fatalf("reply to a ready card: %d %s", r.status, r.body)
	}
	// A decision card is answered, not replied to.
	dv, err := h.st.Decide(cli, store.NewDecision{Question: "Which?", Options: []store.NewOption{{Label: "A"}, {Label: "B"}}})
	if err != nil {
		t.Fatal(err)
	}
	if r := h.call("POST", "/api/cards/"+strconv.Itoa(dv.Card.ID)+"/reply", map[string]any{"option": "a"}); r.status != 422 || r.code(t) != "invalid" {
		t.Fatalf("reply to a decision: %d %s", r.status, r.body)
	}
	h.want(h.call("POST", "/api/cards/999/reply", map[string]any{"note": "x"}), 404)

	// A note alone answers a plain wait-on-me.
	plain := addTask(t, h.st, "port", false)
	if _, err := h.st.WaitOnMe(cli, plain, "Which port?"); err != nil {
		t.Fatal(err)
	}
	m = h.want(h.call("POST", "/api/cards/"+strconv.Itoa(plain)+"/reply", map[string]any{"note": "8080"}), 200).json(t)
	if reply, _ := m["reply"].(map[string]any); reply["option"] != nil || reply["note"] != "8080" || m["lane"] != "ready" {
		t.Fatalf("note reply = %v", m)
	}
	if r := h.call("POST", "/api/cards/"+strconv.Itoa(plain)+"/reply", map[string]any{"option": "a"}); r.status != 422 {
		t.Fatalf("second reply: %d %s", r.status, r.body)
	}
}
