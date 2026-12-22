package store

import (
	"encoding/json"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func rawPatch(t *testing.T, js string) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	mustOK(t, json.Unmarshal([]byte(js), &m))
	return m
}

func reasons(res *PatchResult) map[string]string {
	m := map[string]string{}
	for _, r := range res.Rejected {
		m[r.Field] = r.Reason
	}
	return m
}

func TestApplyPatchPerKey(t *testing.T) {
	s, _ := newBoard(t)
	dep := addReady(t, s, "dependency")
	id := addDraft(t, s, "Shape me")
	base := must(s.Get(id)).Card

	// The user edits the title while the agent replies.
	userTitle := "User's title"
	must(s.Edit(uiActor, id, Patch{Title: &userTitle}, nil, ""))

	secret := "ghp_" + strings.Repeat("a1B2", 9)
	res := must(s.ApplyPatch(Actor{By: "card-agent"}, id, rawPatch(t, `{
		"title": "Agent title",
		"goal": "export supports --json\nwith the same fields",
		"done_when": ["npm test passes", "  "],
		"scope": "src/",
		"constraints": [{"text": "token `+secret+`", "source": "x"}],
		"waits_on": [`+strconv.Itoa(dep)+`],
		"why": null,
		"colour": "blue",
		"ready": true
	}`), base))

	if !reflect.DeepEqual(res.Applied, []string{"goal", "done_when", "waits_on", "ready"}) {
		t.Fatalf("applied = %v, rejected = %+v", res.Applied, res.Rejected)
	}
	got := reasons(res)
	want := map[string]string{
		"title":       ReasonChanged,
		"scope":       "must be an array of strings",
		"constraints": "looks like a GitHub token",
		"why":         "must not be null",
		"colour":      "not a card-patch key",
	}
	for k, w := range want {
		if !strings.Contains(got[k], w) {
			t.Errorf("rejection for %s = %q, want it to contain %q", k, got[k], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("rejections = %+v", res.Rejected)
	}
	v := res.View
	if v.Card.Title != userTitle || v.Card.Goal != "export supports --json with the same fields" ||
		!reflect.DeepEqual(v.Card.DoneWhen, []string{"npm test passes"}) || !reflect.DeepEqual(v.Card.WaitsOn, []int{dep}) ||
		!v.Live.SuggestReady || !v.Card.HasBadge(BadgeDraft) {
		t.Fatalf("card after patch = %+v live %+v", v.Card, v.Live)
	}
	evs := events(t, s)
	var causes []string
	for _, e := range evs[len(evs)-2:] {
		causes = append(causes, eventData(t, e)["cause"].(string))
	}
	if !reflect.DeepEqual(causes, []string{"suggest", "patch"}) {
		t.Fatalf("patch events = %v", causes)
	}
	if d := eventData(t, evs[len(evs)-1]); !reflect.DeepEqual(d["fields"], []any{"goal", "done_when", "waits_on"}) {
		t.Fatalf("patch fields = %v", d["fields"])
	}
}

func TestApplyPatchValidation(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "ready card")
	other := addReady(t, s, "other", id)

	res := must(s.ApplyPatch(Actor{By: "card-agent"}, id, rawPatch(t, `{
		"goal": "",
		"title": "`+strings.Repeat("t", maxTitle+1)+`",
		"waits_on": [`+strconv.Itoa(other)+`],
		"why": "fine",
		"ready": true
	}`), nil))
	got := reasons(res)
	if !strings.Contains(got["goal"], "goal is required") || !strings.Contains(got["title"], "limit") ||
		!strings.Contains(got["waits_on"], "cycle") || !strings.Contains(got["ready"], "already ready") {
		t.Fatalf("rejections = %+v", res.Rejected)
	}
	if !reflect.DeepEqual(res.Applied, []string{"why"}) || res.View.Card.Why != "fine" {
		t.Fatalf("applied = %v, why = %q", res.Applied, res.View.Card.Why)
	}

	// Nothing to change: no event.
	n := len(events(t, s))
	res = must(s.ApplyPatch(Actor{By: "card-agent"}, id, rawPatch(t, `{"why": "fine"}`), nil))
	if len(events(t, s)) != n || !reflect.DeepEqual(res.Applied, []string{"why"}) {
		t.Fatalf("an unchanged patch emitted events or was not accepted: %+v", res)
	}

	// Outside Ready, or on a decision, the whole patch is refused.
	flying := addReady(t, s, "flying")
	startCard(t, s, flying)
	_, err := s.ApplyPatch(Actor{By: "card-agent"}, flying, rawPatch(t, `{"why": "x"}`), nil)
	wantCode(t, err, CodeInvalid)
	_, err = s.ApplyPatch(Actor{By: "card-agent"}, addDecision(t, s), rawPatch(t, `{"why": "x"}`), nil)
	wantCode(t, err, CodeInvalid)
	_, err = s.ApplyPatch(Actor{By: "card-agent"}, 99, rawPatch(t, `{"why": "x"}`), nil)
	wantCode(t, err, CodeNotFound)
	if r := Check(s.Root()); !r.OK {
		t.Fatalf("check: %+v", r.Findings)
	}
}

// A Codex card whose turns report no dollars keeps usd null, even after a failed turn that
// reported zero dollars; a real dollar figure starts the total and later zeros keep it.
func TestAddCostKeepsNullUSD(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "codex card")
	zero := 0.0
	n := len(events(t, s))
	v := must(s.AddCost(Actor{By: "server"}, id, 0, &zero))
	if v.Card.Cost.USD != nil || v.Card.Cost.Tokens != 0 || len(events(t, s)) != n {
		t.Fatalf("a failed turn changed the card or emitted: %+v", v.Card.Cost)
	}
	must(s.AddCost(Actor{By: "server"}, id, 87729, nil))
	v = must(s.AddCost(Actor{By: "server"}, id, 500, &zero))
	if v.Card.Cost.USD != nil || v.Card.Cost.Tokens != 88229 {
		t.Fatalf("tokens-only card cost = %+v", v.Card.Cost)
	}
	evs := events(t, s)
	if d := eventData(t, evs[len(evs)-1]); d["usd"] != nil {
		t.Fatalf("zero-dollar increment reported usd %v", d["usd"])
	}
	usd := 0.1
	must(s.AddCost(Actor{By: "server"}, id, 10, &usd))
	v = must(s.AddCost(Actor{By: "server"}, id, 10, &zero))
	if v.Card.Cost.USD == nil || *v.Card.Cost.USD != 0.1 {
		t.Fatalf("dollar total = %v", v.Card.Cost.USD)
	}
	if strings.Contains(string(must(os.ReadFile(s.cardPath(id)))), `"tokens": 88249`) {
		t.Fatalf("a cost rewrote the card file")
	}
}

// TestCostWaitsForTheNextWrite: a cost increment writes no card file; it waits in costs.json,
// views add it, and the next write of the card file (a lane change, an edit) takes it in
// (board files change only when the work does).
func TestCostWaitsForTheNextWrite(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "costly")
	path := s.cardPath(id)
	before := must(os.ReadFile(path))
	board := must(os.ReadFile(s.path("board.json")))
	usd := 0.25
	must(s.AddCost(Actor{By: "server"}, id, 1000, &usd))
	v := must(s.AddCost(Actor{By: "server"}, id, 500, nil))
	if string(must(os.ReadFile(path))) != string(before) || string(must(os.ReadFile(s.path("board.json")))) != string(board) {
		t.Fatal("a cost increment changed a board file")
	}
	if v.Card.Cost.Tokens != 1500 || v.Card.Cost.USD == nil || *v.Card.Cost.USD != 0.25 {
		t.Fatalf("view cost %+v", v.Card.Cost)
	}
	// Another store (another process) sees the same whole, from the files alone.
	other, err := Open(s.root)
	mustOK(t, err)
	sn := must(other.Snapshot())
	if v, _ := sn.View(id); v.Card.Cost.Tokens != 1500 {
		t.Fatalf("snapshot cost %+v", v.Card.Cost)
	}
	// The next card write takes it in, once.
	must(s.Start(Actor{By: "cli"}, id, AgentRef{Label: "k1-costly-sonnet", Model: "sonnet"}, ""))
	if file := string(must(os.ReadFile(path))); !strings.Contains(file, `"tokens": 1500`) || !strings.Contains(file, `"usd": 0.25`) {
		t.Fatalf("card file after start:\n%s", file)
	}
	var dc DayCosts
	mustOK(t, s.ReadRuntime("costs.json", &dc))
	if len(dc.Cards) != 0 || len(dc.Days) != 1 {
		t.Fatalf("costs.json after the fold: %+v", dc)
	}
	if v := must(s.Get(id)); v.Card.Cost.Tokens != 1500 || *v.Card.Cost.USD != 0.25 {
		t.Fatalf("view after the fold %+v", v.Card.Cost)
	}
	// A deleted card's waiting cost goes with it.
	gone := addReady(t, s, "gone")
	must(s.AddCost(Actor{By: "server"}, gone, 7, nil))
	mustOK(t, s.Delete(Actor{By: "cli"}, gone))
	dc = DayCosts{}
	mustOK(t, s.ReadRuntime("costs.json", &dc))
	if len(dc.Cards) != 0 {
		t.Fatalf("a deleted card's cost stayed: %+v", dc.Cards)
	}
}

func TestAddCostOnDecision(t *testing.T) {
	s, _ := newBoard(t)
	id := addDecision(t, s)
	before := must(s.Get(id)).Rev
	usd := 0.5
	v := must(s.AddCost(Actor{By: "server"}, id, 300, &usd))
	if v.Rev != before {
		t.Fatalf("a decision card changed on a cost increment")
	}
	var dc DayCosts
	mustOK(t, s.ReadRuntime("costs.json", &dc))
	for _, d := range dc.Days {
		if d.Tokens != 300 || d.USD != 0.5 {
			t.Fatalf("day totals = %+v", dc)
		}
	}
	evs := events(t, s)
	if evs[len(evs)-1].Type != "cost.updated" {
		t.Fatalf("want cost.updated, got %s", evs[len(evs)-1].Type)
	}
}
