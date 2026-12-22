package store

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// start_here is a task key every write path carries, bounded to a few one-line pointers.
func TestStartHere(t *testing.T) {
	s, c := newBoard(t)
	pointers := []string{"src/cli.js:42 parseArgs(): add the --version case here", "  ", "test/cli.test.js:\ncopy the \"prints help\" test"}
	v := must(s.Add(cliActor, NewTask{Title: "Add --version", Goal: "g", DoneWhen: []string{"npm test"}, StartHere: pointers}))
	id := v.Card.ID
	want := []string{"src/cli.js:42 parseArgs(): add the --version case here", `test/cli.test.js: copy the "prints help" test`}
	if !reflect.DeepEqual(v.Card.StartHere, want) {
		t.Fatalf("add start_here = %q", v.Card.StartHere)
	}
	raw := string(must(os.ReadFile(s.cardPath(id))))
	if !strings.Contains(raw, "  \"scope\": [],\n  \"start_here\": [\n") {
		t.Fatalf("start_here not after scope:\n%s", raw)
	}
	if !strings.Contains(string(must(MarshalCompact(v))), `"start_here":["src/cli.js:42`) {
		t.Fatalf("view lacks start_here")
	}

	// Limits: at most MaxStartHere items, each at most MaxStartHereLen characters.
	seven := make([]string, MaxStartHere+1)
	for i := range seven {
		seven[i] = "a.go:1"
	}
	_, err := s.Edit(uiActor, id, Patch{StartHere: &seven}, nil, "")
	wantCode(t, err, CodeInvalid)
	long := []string{strings.Repeat("x", MaxStartHereLen+1)}
	_, err = s.Edit(uiActor, id, Patch{StartHere: &long}, nil, "")
	wantCode(t, err, CodeInvalid)
	if err == nil || !strings.Contains(err.Error(), "start_here[0] is 201 characters; the limit is 200") {
		t.Fatalf("long item error = %v", err)
	}

	// Edit is stale-checked like any field.
	one := []string{"src/cli.js:10 main()"}
	base := Patch{StartHere: &want}
	v = must(s.Edit(uiActor, id, Patch{StartHere: &one}, &base, ""))
	if !reflect.DeepEqual(v.Card.StartHere, one) {
		t.Fatalf("edit start_here = %q", v.Card.StartHere)
	}
	_, err = s.Edit(uiActor, id, Patch{StartHere: &want}, &base, "")
	wantCode(t, err, CodeStale)
	evs := events(t, s)
	if d := eventData(t, evs[len(evs)-1]); !reflect.DeepEqual(d["fields"], []any{"start_here"}) {
		t.Fatalf("edit event fields = %v", d["fields"])
	}

	// A card-patch may set it; the same limits apply per key.
	draft := addDraft(t, s, "shape me")
	res := must(s.ApplyPatch(Actor{By: "card-agent"}, draft, rawPatch(t, `{"start_here": ["src/a.go:3 f(): here"], "scope": ["src/"]}`), nil))
	if !reflect.DeepEqual(res.Applied, []string{"scope", "start_here"}) || !reflect.DeepEqual(res.View.Card.StartHere, []string{"src/a.go:3 f(): here"}) {
		t.Fatalf("patch = %+v", res)
	}
	res = must(s.ApplyPatch(Actor{By: "card-agent"}, draft, rawPatch(t, `{"start_here": ["1","2","3","4","5","6","7"], "why": "w"}`), nil))
	if got := reasons(res); !strings.Contains(got["start_here"], "start_here has 7 items; the limit is 6") || !reflect.DeepEqual(res.Applied, []string{"why"}) {
		t.Fatalf("patch over the limit = %+v", res)
	}
	res = must(s.ApplyPatch(Actor{By: "card-agent"}, draft, rawPatch(t, `{"start_here": "src/a.go"}`), nil))
	if got := reasons(res); got["start_here"] != "must be an array of strings" {
		t.Fatalf("string start_here = %+v", res.Rejected)
	}
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	res = must(s.ApplyPatch(Actor{By: "card-agent"}, draft, rawPatch(t, `{"start_here": ["config.js:1 token `+secret+`"]}`), nil))
	if got := reasons(res); !strings.Contains(got["start_here"], "GitHub token") {
		t.Fatalf("secret start_here = %+v", res.Rejected)
	}

	// Decisions never carry it; reopening a done task keeps it.
	dec := string(must(os.ReadFile(s.cardPath(addDecision(t, s)))))
	if strings.Contains(dec, "start_here") {
		t.Fatalf("decision card has start_here:\n%s", dec)
	}
	_, err = s.Edit(uiActor, addDecision(t, s), Patch{StartHere: &one}, nil, "")
	wantCode(t, err, CodeInvalid)
	startCard(t, s, id)
	c.add(60)
	must(s.Land(orchActor, id, "abc1234"))
	must(s.Reviewed(uiActor, id))
	re := must(s.Reopen(cliActor, id))
	if !reflect.DeepEqual(re.Card.StartHere, one) {
		t.Fatalf("reopen start_here = %q", re.Card.StartHere)
	}
	if r := Check(s.Root()); !r.OK {
		t.Fatalf("check: %+v", r.Findings)
	}
}

// check flags a hand-edited start_here that breaks the limits.
func TestCheckStartHere(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "pointers")
	editJSON(t, s.cardPath(id), func(m map[string]any) { m["start_here"] = []any{"a", "b", "c", "d", "e", "f", "g"} })
	if r := Check(s.Root()); r.OK || !r.Has(codeField) {
		t.Fatalf("check should flag 7 pointers: %+v", r.Findings)
	}
	editJSON(t, s.cardPath(id), func(m map[string]any) { delete(m, "start_here") })
	if r := Check(s.Root()); r.OK || !r.Has("KANBAN_BAD_JSON") {
		t.Fatalf("check should flag a schema 2 task without start_here: %+v", r.Findings)
	}
}
