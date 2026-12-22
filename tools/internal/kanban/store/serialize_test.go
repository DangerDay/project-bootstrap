package store

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGoldenTaskCard(t *testing.T) {
	c := &Card{Schema: Schema, ID: 12, Kind: KindTask, Title: "Add --json flag to export", Badges: []string{"draft"},
		Why:         "Users want to pipe export output into jq.",
		Goal:        "export supports --json with the same fields as the table output.",
		DoneWhen:    []string{"npm test passes with a new --json test"},
		Constraints: []Constraint{{Text: "No new runtime deps", Source: "AGENTS.md"}},
		Scope:       []string{"src/export/"},
		StartHere: []string{"src/export/table.go renderTable(): add the --json branch beside it",
			`src/export/table_test.go: copy the "renders a table" test`},
		Created: "2026-10-02T14:00:00Z", Updated: "2026-10-02T14:05:00Z"}
	golden(t, "task.json", must(c.encode()))
}

func TestGoldenDecisionCard(t *testing.T) {
	c := &Card{Schema: Schema, ID: 7, Kind: KindDecision, Title: "Which cache backend?",
		Why:      "The export job re-reads the same rows on every page.",
		Question: "Which cache backend should export use?",
		Options: []Option{
			{ID: "a", Label: "In-process LRU", Consequence: "No new service; cache is lost on restart."},
			{ID: "b", Label: "Redis", Consequence: "Shared and persistent; adds a service to run."}},
		Recommendation: strPtr("a"), Created: "2026-10-02T14:00:00Z", Updated: "2026-10-02T14:00:00Z"}
	golden(t, "decision.json", must(c.encode()))
}

func TestGoldenBoard(t *testing.T) {
	b := &Board{Schema: Schema, NextID: 16, Settings: DefaultSettings(),
		Lanes: Lanes{Ready: []int{12, 14}, InFlight: []int{9}, WaitingOnMe: []int{7}, Review: []int{13}, Done: []int{11, 10}},
		Cats:  []Cat{{Name: "Miso", Coat: "orange", Personality: "sleepy"}}}
	golden(t, "board.json", must(encodeCanonical(b)))
}

// Every golden file decodes strictly and re-encodes to the same bytes.
func TestGoldenRoundTrip(t *testing.T) {
	entries := must(os.ReadDir(filepath.Join("testdata", "golden")))
	for _, e := range entries {
		data := must(os.ReadFile(filepath.Join("testdata", "golden", e.Name())))
		data = []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
		var got []byte
		if strings.HasSuffix(e.Name(), "board.json") {
			b, _, err := decodeBoard(data)
			mustOK(t, err)
			got = must(encodeCanonical(b))
		} else {
			c, _, err := decodeCard(data, e.Name())
			mustOK(t, err)
			got = must(c.encode())
		}
		if string(got) != string(data) {
			t.Errorf("%s does not round-trip:\n%s", e.Name(), got)
		}
	}
}

// A scripted sequence of operations writes exactly these bytes. Landing card 1 puts it in Review
// and unblocks card 2 without rewriting it: blocked is derived, never stored.
func TestGoldenFlow(t *testing.T) {
	s, c := newBoard(t)
	cats := []Cat{{Name: "Miso", Coat: "orange", Personality: "sleepy"}}
	mustOK(t, s.UpdateSettings(cliActor, nil, &cats))

	must(s.Add(uiActor, NewTask{Title: "Add --json flag to export", Why: "Users want to pipe export output into jq.",
		Goal: "export supports --json with the same fields as the table output.", Draft: true,
		DoneWhen:    []string{"npm test passes with a new --json test"},
		Constraints: []Constraint{{Text: "No new runtime deps", Source: "AGENTS.md"}}, Scope: []string{"src/export/"}}))
	c.set(14, 5)
	must(s.MarkReady(uiActor, 1))
	c.set(14, 6)
	v2 := must(s.Add(cliActor, NewTask{Title: "Fix <flaky> & slow login test", Goal: "login test passes 20 runs in a row",
		DoneWhen: []string{"go test -count=20 ./login passes"}, WaitsOn: []int{1}}))
	if !reflect.DeepEqual(v2.Badges, []string{"blocked"}) || !reflect.DeepEqual(v2.BlockedBy, []int{1}) {
		t.Fatalf("k2 should be blocked by k1, got badges %v blocked_by %v", v2.Badges, v2.BlockedBy)
	}
	c.set(14, 10)
	must(s.Start(orchActor, 1, AgentRef{Label: "k1-add-json-flag-sonnet", Model: "sonnet"}, "worktree-agent-a1b2"))
	c.set(14, 20)
	must(s.Land(orchActor, 1, "A1B2C3D"))
	c.set(14, 21)
	must(s.Decide(cliActor, NewDecision{Title: "Which cache backend?", Question: "Which cache backend should export use?",
		Why: "The export job re-reads the same rows on every page.", Recommend: "a",
		Options: []NewOption{{"In-process LRU", "No new service; cache is lost on restart."},
			{"Redis", "Shared and persistent; adds a service to run."}}}))

	golden(t, "flow-board.json", must(os.ReadFile(s.path("board.json"))))
	golden(t, "flow-0001.json", must(os.ReadFile(s.cardPath(1))))
	golden(t, "flow-0002.json", must(os.ReadFile(s.cardPath(2))))
	golden(t, "flow-0003.json", must(os.ReadFile(s.cardPath(3))))

	v2 = must(s.Get(2))
	if len(v2.Badges) != 0 || len(v2.BlockedBy) != 0 {
		t.Fatalf("k2 should be unblocked after k1 landed, got %v %v", v2.Badges, v2.BlockedBy)
	}
	want := []string{"settings.updated", "card.created", "card.updated", "card.created",
		"orchestrator.connected", "card.moved", "card.moved", "card.updated", "card.created"}
	evs := events(t, s)
	if got := eventTypes(evs); !reflect.DeepEqual(got, want) {
		t.Fatalf("events:\n got %v\nwant %v", got, want)
	}
	for i, e := range evs {
		if e.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d", i, e.Seq)
		}
	}
	if d := eventData(t, evs[2]); d["cause"] != "ready" {
		t.Errorf("mark ready cause = %v", d["cause"])
	}
	land := eventData(t, evs[6])
	if land["cause"] != "land" || land["commit"] != "a1b2c3d" || land["from"] != "in_flight" || land["to"] != "review" {
		t.Errorf("land event data = %v", land)
	}
	if lanes, _ := land["lanes"].(map[string]any); lanes == nil || lanes["review"] == nil || lanes["in_flight"] == nil {
		t.Errorf("land event should carry the review and in_flight orders, got %v", land["lanes"])
	}
	if d := eventData(t, evs[7]); evs[7].Card != 2 || d["cause"] != "unblocked" {
		t.Errorf("want k2 unblocked, got card %d %v", evs[7].Card, d["cause"])
	}
	if evs[6].Session != "S1" || evs[6].By != "cli" {
		t.Errorf("event actor = %q %q", evs[6].By, evs[6].Session)
	}
}

func TestOneLine(t *testing.T) {
	cases := map[string]string{
		"plain":                   "plain",
		"  trimmed\t":             "trimmed",
		"two  spaces stay":        "two  spaces stay",
		"tab\tbecomes space":      "tab becomes space",
		"line\nbreak":             "line break",
		"crlf \r\n  run":          "crlf run",
		"para\n\n\nthree":         "para three",
		"bell\x07 dropped":        "bell dropped",
		"sep\xe2\x80\xa8line":     "sep line",
		"\n\nonly breaks\n":       "only breaks",
		"caf\xc3\xa9 <b> & \"q\"": "caf\xc3\xa9 <b> & \"q\"",
		"invalid \xff utf8":       "invalid \xef\xbf\xbd utf8",
		"form\ffeed":              "form feed",
		"vertical\vtab and\ttab ": "vertical tab and tab",
	}
	for in, want := range cases {
		if got := OneLine(in); got != want {
			t.Errorf("OneLine(%q) = %q, want %q", in, got, want)
		}
	}
}

// Stored text is normalized, empty list items dropped, and no HTML escaping happens on disk.
func TestNormalizationOnWrite(t *testing.T) {
	s, _ := newBoard(t)
	v := must(s.Add(cliActor, NewTask{Title: "  Wrapped\ntitle ", Goal: "a <b> & c",
		DoneWhen: []string{"one", "  ", "two\r\nlines"}, Scope: []string{""}}))
	if v.Card.Title != "Wrapped title" || !reflect.DeepEqual(v.Card.DoneWhen, []string{"one", "two lines"}) ||
		len(v.Card.Scope) != 0 {
		t.Fatalf("not normalized: %+v", v.Card)
	}
	raw := string(must(os.ReadFile(s.cardPath(v.Card.ID))))
	if !strings.Contains(raw, `"goal": "a <b> & c"`) {
		t.Fatalf("HTML was escaped or goal lost:\n%s", raw)
	}
}

// Strict decoding names unknown, missing, and null keys and wrong types.
func TestStrictDecode(t *testing.T) {
	// A CRLF checkout (core.autocrlf=true) must not change what the edits below match.
	base := strings.ReplaceAll(string(must(os.ReadFile(filepath.Join("testdata", "golden", "task.json")))), "\r\n", "\n")
	cases := []struct{ name, edit, want string }{
		{"unknown key", strings.Replace(base, `"why":`, `"extra": 1, "why":`, 1), "unknown key extra"},
		{"missing key", strings.Replace(base, `  "why": "Users want to pipe export output into jq.",`+"\n", "", 1), "missing why"},
		{"null list", strings.Replace(base, `"waits_on": []`, `"waits_on": null`, 1), "waits_on must not be null"},
		{"wrong type", strings.Replace(base, `"id": 12`, `"id": "12"`, 1), "wrong type"},
		{"nested unknown", strings.Replace(base, `"source": "AGENTS.md"`, `"source": "AGENTS.md", "url": "x"`, 1), "unknown key constraints[0].url"},
		{"trailing data", base + "{}", "more data"},
		{"not object", "[]", "top level must be an object"},
	}
	for _, tc := range cases {
		_, _, err := decodeCard([]byte(tc.edit), "0012.json")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want error containing %q, got %v", tc.name, tc.want, err)
		}
	}
}

// A view serializes the card keys in file order, then the view keys.
func TestViewJSONOrder(t *testing.T) {
	s, _ := newBoard(t)
	id := addReady(t, s, "Ordered")
	raw := string(must(MarshalCompact(must(s.Get(id)))))
	order := []string{`"schema"`, `"id"`, `"kind"`, `"title"`, `"badges"`, `"updated"`, `"lane"`, `"index"`, `"rev"`, `"blocked_by"`, `"live"`}
	last := -1
	for _, k := range order {
		i := strings.Index(raw, k)
		if i <= last {
			t.Fatalf("key %s out of order in %s", k, raw)
		}
		last = i
	}
	if !strings.Contains(raw, `"agents":[]`) {
		t.Fatalf("live.agents should be an empty array: %s", raw)
	}
}
