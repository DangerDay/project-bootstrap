package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

func TestHelpAndUsage(t *testing.T) {
	p := newProject(t)
	out, _ := p.expect(0, "--help")
	if !strings.Contains(out, "Usage: agent-kanban <command>") || !strings.Contains(out, "brief <id>") {
		t.Fatalf("main help:\n%s", out)
	}
	if strings.ContainsRune(out, '\u2014') {
		t.Fatal("help holds an em dash")
	}
	for name, text := range commandHelp {
		if commands[name] == nil {
			t.Errorf("help for unknown command %s", name)
		}
		if !strings.HasPrefix(text, "Usage: agent-kanban "+name) {
			t.Errorf("%s help starts %q", name, strings.SplitN(text, "\n", 2)[0])
		}
		if strings.ContainsRune(text, '\u2014') {
			t.Errorf("%s help holds an em dash", name)
		}
	}
	for name := range commands {
		if commandHelp[name] == "" {
			t.Errorf("%s has no help", name)
		}
		out, _ := p.expect(0, name, "--help")
		if out != commandHelp[name] {
			t.Errorf("%s --help printed %q", name, out)
		}
	}
	if out, _ := p.expect(0, "help", "brief"); out != commandHelp["brief"] {
		t.Errorf("help brief printed %q", out)
	}
	if out, _ := p.expect(0, "--version"); out != Version+"\n" {
		t.Errorf("--version printed %q", out)
	}
	_, errOut := p.expect(2)
	if !strings.Contains(errOut, "Usage:") {
		t.Errorf("no args printed %q", errOut)
	}
	_, errOut = p.expect(2, "frobnicate")
	if errOut != "agent-kanban: unknown command \"frobnicate\"; run agent-kanban --help\n" {
		t.Errorf("unknown command: %q", errOut)
	}
	_, errOut = p.expect(2, "list", "--frob")
	if errOut != "agent-kanban: unknown flag --frob; see agent-kanban list --help\n" {
		t.Errorf("unknown flag: %q", errOut)
	}
	p.expect(2, "add", "--title")
	p.expect(2, "list", "--all=yes")
	p.expect(2, "show")
	p.expect(2, "show", "1", "2")
	p.expect(2, "show", "x12")
}

func TestInit(t *testing.T) {
	clearIdentity(t)
	root := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(root, 0o755)
	p := &project{t: t, root: root, now: fixedNow, goos: "linux"}
	out := p.must("init")
	want := "created .agent-kanban/runtime/.gitignore\ncreated .agent-kanban/board.json\ncreated .agent-kanban/.ignore\n" +
		"created .agent-kanban/agent-kanban\ncreated .agent-kanban/agent-kanban.cmd\nappended .gitignore\n" +
		"board ready: " + root + "\n"
	if out != want {
		t.Fatalf("init printed\n%s\nwant\n%s", out, want)
	}
	if out := p.must("init"); out != "board ready: "+root+"\n" {
		t.Fatalf("second init printed %q", out)
	}
	gi, _ := os.ReadFile(filepath.Join(root, ".gitignore"))
	if string(gi) != ".agent-kanban/runtime/\n" {
		t.Fatalf(".gitignore is %q", gi)
	}
	p.expect(2, "init", "--template", "bootstrap")
	if p.spawned() != 0 {
		t.Fatal("init started a server")
	}
	out = p.must("init", "--json")
	var res struct {
		OK      bool     `json:"ok"`
		Root    string   `json:"root"`
		Created []string `json:"created"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || !res.OK || res.Root != filepath.ToSlash(root) || len(res.Created) != 0 {
		t.Fatalf("init --json: %s", out)
	}
	// --dir creates the board there.
	other := filepath.Join(t.TempDir(), "other")
	os.MkdirAll(other, 0o755)
	p.must("init", "--dir", other)
	if _, err := os.Stat(filepath.Join(other, ".agent-kanban", "board.json")); err != nil {
		t.Fatal(err)
	}
}

// seed makes the contract's example board: two ready cards (one a blocked draft), one in flight,
// one decision, one task waiting on the user, and two done.
func seed(t *testing.T, p *project) {
	t.Helper()
	as(t, "orch")
	p.must("add", "--title", "Add --json flag to export", "--why", "Users want to pipe export output into jq.",
		"--goal", "export supports --json with the same fields as the table output.",
		"--done-when", "npm test passes with a new --json test", "--constraint", "No new runtime deps",
		"--source", "AGENTS.md", "--scope", "src/export/")
	p.must("add", "--title", "Fix flaky login test", "--draft", "--waits-on", "k1")
	p.must("add", "--title", "Migrate DB layer", "--goal", "db layer uses the new driver", "--done-when", "go test ./db/... passes")
	p.must("start", "3", "--agent", "k3-migrate-db-layer-sonnet", "--model", "sonnet")
	p.now = p.now.Add(12 * time.Minute)
	p.must("phase", "3", "verifying")
	p.must("note", "3", "unit tests pass; running e2e")
	p.must("decide", "--question", "Which cache backend?", "--option", "In-process LRU", "--consequence",
		"No new service; cache is lost on restart.", "--option", "Redis", "--consequence",
		"Shared and persistent; adds a service to run.", "--recommend", "a")
	p.must("add", "--title", "Confirm API rename", "--goal", "rename agreed", "--done-when", "user picked a name")
	p.must("wait-on-me", "5", "--reason", "which name do you prefer")
	p.must("add", "--title", "Update README", "--goal", "README current", "--done-when", "links work")
	p.must("start", "6", "--agent", "k6-update-readme-haiku", "--model", "haiku")
	p.must("land", "6", "--commit", "a1b2c3d4e5f6")
	p.must("decide", "--question", "Cache backend", "--option", "In-process LRU", "--option", "Redis")
	if _, err := p.store().Answer(store.Actor{By: "ui"}, 7, "b", ""); err != nil {
		t.Fatal(err)
	}
}

func TestListGolden(t *testing.T) {
	p := newProject(t)
	seed(t, p)
	out := p.must("list")
	want := `board: myproject | orchestrator: this session | server: starting
ready (2)
  k1 Add --json flag to export
  k2 Fix flaky login test [draft] [blocked by k1]
in_flight (1)
  k3 Migrate DB layer | sonnet | 12m | verifying | "unit tests pass; running e2e"
waiting_on_me (2)
  k4 Which cache backend? [decision] rec: a (In-process LRU)
  k5 Confirm API rename | ask: which name do you prefer
review (1)
  k6 Update README | landed a1b2c3d
done (1)
  k7 Cache backend | answered b (Redis) | not recorded
`
	if out != want {
		t.Fatalf("list printed\n%s\nwant\n%s", out, want)
	}
	if out := p.must("list", "--lane", "waiting-on-me", "--no-server"); !strings.HasPrefix(out,
		"board: myproject | orchestrator: this session | server: down\nwaiting_on_me (2)\n") || strings.Contains(out, "ready") {
		t.Fatalf("list --lane printed\n%s", out)
	}
	p.expect(2, "list", "--lane", "doing")

	// Stale, a stop request, and Done past five.
	st := p.store()
	if _, err := st.RequestStop(store.Actor{By: "ui"}, 3, "requeue"); err != nil {
		t.Fatal(err)
	}
	p.now = p.now.Add(11 * time.Minute)
	for i := 0; i < 5; i++ {
		p.must("add", "--title", "Filler", "--draft")
	}
	for id := 8; id <= 12; id++ {
		p.must("drop", "k"+strconv.Itoa(id))
	}
	out = p.must("list", "--lane", "in_flight")
	if !strings.Contains(out, `  k3 Migrate DB layer | sonnet | 23m | verifying | stale | stop: requeue | "unit tests pass; running e2e"`) {
		t.Fatalf("in flight line:\n%s", out)
	}
	out = p.must("list", "--lane", "done")
	if !strings.Contains(out, "done (6, newest 5)\n  k12 Filler | dropped\n") || strings.Contains(out, "k7 ") {
		t.Fatalf("done lane:\n%s", out)
	}
	if out := p.must("list", "--lane", "done", "--all"); !strings.Contains(out, "done (6)\n") || !strings.Contains(out, "k7 Cache backend") {
		t.Fatalf("done --all:\n%s", out)
	}
	if out := p.must("list", "--lane", "review"); !strings.Contains(out, "review (1)\n  k6 Update README | landed a1b2c3d\n") {
		t.Fatalf("review lane:\n%s", out)
	}
	out = p.must("list", "--json")
	var bv struct {
		Project string `json:"project"`
		Lanes   map[string][]map[string]any
		Server  any `json:"server"`
	}
	if err := json.Unmarshal([]byte(out), &bv); err != nil || bv.Project != "myproject" || len(bv.Lanes["done"]) != 6 || len(bv.Lanes["review"]) != 1 || bv.Server != nil {
		t.Fatalf("list --json: %v\n%s", err, out)
	}

	// Another session sees the lease as someone else's.
	as(t, "other")
	if out := p.must("list", "--lane", "ready"); !strings.HasPrefix(out, "board: myproject | orchestrator: other session (claude, 23m) |") {
		t.Fatalf("other session header: %q", strings.SplitN(out, "\n", 2)[0])
	}
}

func TestShowGolden(t *testing.T) {
	p := newProject(t)
	seed(t, p)
	out := p.must("show", "k1")
	want := `k1 Add --json flag to export
lane: ready | kind: task | badges: none | rev: ` + rev(t, p, 1) + `
why: Users want to pipe export output into jq.
goal: export supports --json with the same fields as the table output.
done when:
  - npm test passes with a new --json test
constraints:
  - No new runtime deps (AGENTS.md)
scope:
  - src/export/
waits on: none
branch: none | landed: none | cost: 0 tokens
created: 2026-10-02T14:00:00Z | updated: 2026-10-02T14:00:00Z
`
	if out != want {
		t.Fatalf("show printed\n%s\nwant\n%s", out, want)
	}
	out = p.must("show", "2")
	for _, s := range []string{"badges: draft, blocked", "waits on: k1 | blocked by k1", "goal: none", "done when: none"} {
		if !strings.Contains(out, s) {
			t.Errorf("show 2 lacks %q:\n%s", s, out)
		}
	}
	p.must("note", "3", "--verify", "pass", "go test ./... ok")
	if _, err := p.store().Emit(store.Actor{By: "ui"}, "chat.message", 3, map[string]any{"message": map[string]any{
		"id": "m1", "at": "2026-10-02T14:13:00.000Z", "to": "orchestrator", "role": "user", "text": "also update docs"}}); err != nil {
		t.Fatal(err)
	}
	out = p.must("show", "3")
	for _, s := range []string{
		"agent: k3-migrate-db-layer-sonnet | sonnet | claude | started 12m ago",
		"phase: verifying\n",
		`note: "unit tests pass; running e2e" (0s ago)`,
		`verify: pass "go test ./... ok" (0s ago)`,
		"unread messages:\n  - 0s ago: \"also update docs\"\n",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("show 3 lacks %q:\n%s", s, out)
		}
	}
	out = p.must("show", "4")
	for _, s := range []string{"kind: decision", "question: Which cache backend?",
		"  a) In-process LRU: No new service; cache is lost on restart.\n", "recommendation: a (In-process LRU)", "answer: none"} {
		if !strings.Contains(out, s) {
			t.Errorf("show 4 lacks %q:\n%s", s, out)
		}
	}
	if out := p.must("show", "7"); !strings.Contains(out, "answer: b (Redis) | not recorded\noutcome: answered\n") {
		t.Errorf("show 7:\n%s", out)
	}
	if out := p.must("show", "5"); !strings.Contains(out, "ask: which name do you prefer\n") {
		t.Errorf("show 5:\n%s", out)
	}
	out = p.must("show", "1", "--json")
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil || v["id"] != float64(1) || v["lane"] != "ready" || v["rev"] != rev(t, p, 1) {
		t.Fatalf("show --json: %v %s", err, out)
	}
}

func rev(t *testing.T, p *project, id int) string {
	t.Helper()
	v, err := p.store().Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return v.Rev
}

// TestSourcesPairInOrder: --source flags pair in order with the run of --constraint flags before
// them, not only when each sits right after its constraint.
func TestSourcesPairInOrder(t *testing.T) {
	p := newProject(t)
	cons := func(id int) []store.Constraint {
		t.Helper()
		v, err := p.store().Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return v.Card.Constraints
	}
	same := func(got []store.Constraint, want ...store.Constraint) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}
	p.must("add", "--title", "All after", "--draft", "--constraint", "A", "--constraint", "B", "--source", "SA", "--source", "SB")
	if c := cons(1); !same(c, store.Constraint{Text: "A", Source: "SA"}, store.Constraint{Text: "B", Source: "SB"}) {
		t.Fatalf("all after: %+v", c)
	}
	// Fewer sources go to the last constraints: a source right after its constraint stays its own.
	p.must("add", "--title", "Last only", "--draft", "--constraint", "A", "--constraint", "B", "--source", "SB")
	if c := cons(2); !same(c, store.Constraint{Text: "A"}, store.Constraint{Text: "B", Source: "SB"}) {
		t.Fatalf("last only: %+v", c)
	}
	p.must("add", "--title", "Between", "--draft", "--constraint", "A", "--scope", "x", "--source", "SA", "--constraint", "B")
	if c := cons(3); !same(c, store.Constraint{Text: "A", Source: "SA"}, store.Constraint{Text: "B"}) {
		t.Fatalf("other flags between: %+v", c)
	}
	p.must("edit", "3", "--constraint", "C", "--constraint", "D", "--source", "SC", "--source", "SD")
	if c := cons(3); !same(c, store.Constraint{Text: "C", Source: "SC"}, store.Constraint{Text: "D", Source: "SD"}) {
		t.Fatalf("edit: %+v", c)
	}
	p.expect(2, "add", "--title", "x", "--draft", "--constraint", "A", "--source", "S1", "--source", "S2")
}

// TestTerseCards: add and edit warn about long fields and long done-when lists on stderr, and
// save anyway; an edit warns only about what it changed.
func TestTerseCards(t *testing.T) {
	p := newProject(t)
	long := strings.Repeat("w", 170)
	out, errOut, code := p.run("add", "--title", "Wordy", "--goal", "g", "--why", long,
		"--done-when", "1", "--done-when", "2", "--done-when", "3", "--done-when", "4", "--done-when", "5")
	if code != 0 || out != "k1 added to ready\n" ||
		errOut != "agent-kanban: k1 saved, but it is long (why 170 chars, done_when 5 items). Every brief carries it: keep fields under 160 characters and done_when to 4 items.\n" {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	if _, errOut, _ := p.run("edit", "1", "--goal", "short"); errOut != "" {
		t.Fatalf("an edit of a short field warned: %q", errOut)
	}
	if _, errOut, code := p.run("edit", "1", "--goal", long, "--json"); code != 0 || !strings.Contains(errOut, "(goal 170 chars)") {
		t.Fatalf("edit: %d %q", code, errOut)
	}
	if _, errOut, _ := p.run("add", "--title", "Terse", "--goal", "g", "--done-when", "d"); errOut != "" {
		t.Fatalf("a terse card warned: %q", errOut)
	}
}

// TestEditAskOutsideWaiting: the error names the command that does it.
func TestEditAskOutsideWaiting(t *testing.T) {
	p := newProject(t)
	p.must("add", "--title", "T", "--goal", "g", "--done-when", "d")
	if _, errOut := p.expect(6, "edit", "1", "--ask", "Which one?"); !strings.Contains(errOut, `wait-on-me 1 --reason "<what you need>"`) {
		t.Fatalf("stderr %q", errOut)
	}
}

func TestFlagOrderAndIDs(t *testing.T) {
	p := newProject(t)
	out := p.must("add", "--constraint", "No deps", "--source", "AGENTS.md", "--constraint", "Keep API",
		"--title=Ordered", "--draft", "--constraint", "Fast", "--source", "docs/PERF.md", "--waits-on", "")
	if out != "k1 added to ready (draft)\n" {
		t.Fatalf("add printed %q", out)
	}
	v, _ := p.store().Get(1)
	want := []store.Constraint{{Text: "No deps", Source: "AGENTS.md"}, {Text: "Keep API"}, {Text: "Fast", Source: "docs/PERF.md"}}
	if len(v.Card.Constraints) != 3 || v.Card.Constraints[0] != want[0] || v.Card.Constraints[1] != want[1] || v.Card.Constraints[2] != want[2] {
		t.Fatalf("constraints %+v", v.Card.Constraints)
	}
	p.expect(2, "add", "--title", "x", "--source", "AGENTS.md", "--constraint", "c", "--draft")
	p.must("add", "--title", "Two", "--draft", "--waits-on", "k1,")
	p.expect(6, "add", "--title", "Self", "--draft", "--waits-on", "3")
	p.must("add", "--draft", "--title", "Multi", "--waits-on", "k1 k2")
	if v, _ := p.store().Get(3); len(v.Card.WaitsOn) != 2 {
		t.Fatalf("waits_on %v", v.Card.WaitsOn)
	}
	// Not a draft: goal and done-when are required.
	_, errOut := p.expect(6, "add", "--title", "Bare")
	if !strings.HasPrefix(errOut, "agent-kanban: ") || strings.Count(errOut, "\n") != 1 ||
		!strings.HasSuffix(errOut, " (add --draft to save it as a draft, or pass --goal and --done-when)\n") {
		t.Fatalf("invalid add stderr %q", errOut)
	}
	// Other validation failures get no draft hint.
	if _, errOut := p.expect(6, "add", "--title", strings.Repeat("x", 201), "--goal", "g", "--done-when", "d"); strings.Contains(errOut, "--draft") {
		t.Fatalf("long title stderr %q", errOut)
	}
	p.expect(2, "add", "--why", "no title")
	// decide pairs consequences with the option before them.
	p.must("decide", "--question", "Q?", "--option", "A", "--option", "B", "--consequence", "bee", "--recommend", "B")
	d, _ := p.store().Get(4)
	if d.Card.Options[0].Consequence != "" || d.Card.Options[1].Consequence != "bee" || *d.Card.Recommendation != "b" {
		t.Fatalf("decision %+v", d.Card.Options)
	}
	p.expect(2, "decide", "--question", "Q?", "--option", "only")
	p.expect(2, "decide", "--question", "Q?", "--consequence", "c", "--option", "A", "--option", "B")
	p.expect(2, "decide", "--option", "A", "--option", "B")
	p.expect(2, "decide", "--question", "Q", "--option", "A", "--option", "B", "--recommend", "z")
}

func TestEdit(t *testing.T) {
	p := newProject(t)
	p.must("add", "--title", "T", "--draft", "--scope", "a/", "--done-when", "x")
	if out := p.must("edit", "k1", "--goal", "G", "--scope", "b/", "--scope", "c/"); out != "k1 updated: goal, scope\n" {
		t.Fatalf("edit printed %q", out)
	}
	v, _ := p.store().Get(1)
	if v.Card.Goal != "G" || strings.Join(v.Card.Scope, ",") != "b/,c/" {
		t.Fatalf("card %+v", v.Card)
	}
	if out := p.must("edit", "1", "--clear", "scope", "--clear", "done-when", "--branch", "feat/x"); out != "k1 updated: done_when, scope, branch\n" {
		t.Fatalf("edit printed %q", out)
	}
	v, _ = p.store().Get(1)
	if len(v.Card.Scope) != 0 || len(v.Card.DoneWhen) != 0 || *v.Card.Branch != "feat/x" {
		t.Fatalf("card %+v", v.Card)
	}
	p.must("edit", "1", "--clear", "branch")
	if v, _ = p.store().Get(1); v.Card.Branch != nil {
		t.Fatal("branch not cleared")
	}
	p.expect(2, "edit", "1")
	p.expect(2, "edit", "1", "--clear", "title")
	p.expect(2, "edit", "1", "--goal", "x", "--clear", "goal")
	p.expect(6, "edit", "1", "--ask", "why?")
	p.expect(3, "edit", "9", "--goal", "x")
	p.must("decide", "--question", "Q?", "--option", "A", "--option", "B")
	p.must("edit", "2", "--option", "X", "--consequence", "x!", "--option", "Y", "--option", "Z", "--recommend", "c")
	d, _ := p.store().Get(2)
	if len(d.Card.Options) != 3 || d.Card.Options[2].ID != "c" || d.Card.Options[0].Consequence != "x!" || *d.Card.Recommendation != "c" {
		t.Fatalf("decision %+v", d.Card)
	}
	p.expect(6, "edit", "2", "--goal", "nope")
	if out, _ := p.expect(0, "edit", "1", "--why", "because", "--json"); !strings.Contains(out, `"why": "because"`) {
		t.Fatalf("edit --json: %s", out)
	}
}

func TestLifecycleAndLease(t *testing.T) {
	p := newProject(t)
	p.must("add", "--title", "Work", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Draft", "--draft")
	p.expect(2, "start", "1", "--agent", "k1-work-sonnet")
	_, errOut := p.expect(6, "start", "2", "--agent", "k2-draft-sonnet", "--model", "sonnet")
	if !strings.Contains(errOut, "draft") {
		t.Fatalf("draft start: %q", errOut)
	}
	as(t, "orch")
	if out := p.must("start", "1", "--agent", "k1-work-sonnet", "--model", "sonnet", "--branch", "agent/k1"); out != "k1 started: k1-work-sonnet (sonnet)\n" {
		t.Fatalf("start printed %q", out)
	}
	// Working agents' commands print nothing.
	if out := p.must("note", "1", "halfway", "there"); out != "" {
		t.Fatalf("note printed %q", out)
	}
	if out := p.must("phase", "k1", "Verifying"); out != "" {
		t.Fatalf("phase printed %q", out)
	}
	p.must("note", "1", "--verify", "fail", "go test: 1 failure")
	p.expect(2, "note", "1")
	p.expect(2, "note", "1", "x", "--verify", "maybe")
	p.expect(2, "phase", "1", "napping")
	p.expect(3, "note", "42", "x")
	v, _ := p.store().Get(1)
	if v.Live.Note != "halfway there" || v.Live.Phase != "verifying" || v.Live.Verify.Status != "fail" {
		t.Fatalf("live %+v", v.Live)
	}
	if out := p.must("note", "1", "ok", "--json"); out != "{\n  \"ok\": true\n}\n" {
		t.Fatalf("note --json printed %q", out)
	}

	// Another session can read and add but not dispatch.
	as(t, "intruder")
	_, errOut = p.expect(5, "requeue", "1")
	if !strings.Contains(errOut, "another session (claude, since") {
		t.Fatalf("lease_held stderr %q", errOut)
	}
	p.must("add", "--title", "From elsewhere", "--draft")
	p.must("list")
	// An anonymous caller is never blocked, but is told.
	t.Setenv("AGENT_KANBAN_SESSION", "")
	_, errOut = p.expect(0, "wait-on-me", "1", "--reason", "pick a name")
	if !strings.Contains(errOut, "note: another session (claude, since") {
		t.Fatalf("anonymous notice %q", errOut)
	}
	as(t, "orch")
	if out := p.must("requeue", "1"); out != "k1 back in ready\n" {
		t.Fatalf("requeue printed %q", out)
	}
	p.must("start", "1", "--agent", "k1-work-sonnet", "--model", "sonnet")
	p.expect(2, "land", "1")
	p.expect(2, "land", "1", "--commit", "abcdef1", "--recorded-in", "x")
	if out := p.must("land", "1", "--commit", "ABCDEF1234"); out != "k1 landed abcdef1\n" {
		t.Fatalf("land printed %q", out)
	}
	p.expect(6, "requeue", "1")
	if out := p.must("drop", "2"); out != "k2 dropped\n" {
		t.Fatalf("drop printed %q", out)
	}
	p.must("decide", "--question", "Q?", "--option", "A", "--option", "B")
	p.expect(6, "land", "4", "--recorded-in", "docs/STATUS.md")
	p.store().Answer(store.Actor{By: "ui"}, 4, "a", "fine")
	if out := p.must("land", "4", "--recorded-in", "docs/STATUS.md"); out != "k4 recorded in docs/STATUS.md\n" {
		t.Fatalf("record printed %q", out)
	}
	if out, _ := p.expect(6, "ready", "3", "--json"); !strings.Contains(out, `"code": "invalid"`) {
		t.Fatalf("ready without a goal: %s", out)
	}
	p.must("edit", "3", "--goal", "g", "--done-when", "d")
	if out := p.must("ready", "3"); out != "k3 ready\n" {
		t.Fatalf("ready printed %q", out)
	}
	if out := p.must("delete", "k3"); out != "k3 deleted\n" {
		t.Fatalf("delete printed %q", out)
	}
	if out := p.must("delete", "4", "--json"); out != "{\n  \"ok\": true\n}\n" {
		t.Fatalf("delete --json printed %q", out)
	}
}

func TestExitCodesAndErrors(t *testing.T) {
	r := &runner{}
	for _, c := range []struct {
		code string
		exit int
	}{{store.CodeBadRequest, 2}, {store.CodeNotFound, 3}, {store.CodeNoBoard, 4}, {store.CodeLeaseHeld, 5},
		{store.CodeInvalid, 6}, {store.CodeStale, 7}, {store.CodeLockTimeout, 8}, {store.CodeSchema, 9}, {store.CodeInternal, 1}} {
		var errw strings.Builder
		r.errw = &errw
		if got := r.fail(&store.Error{Code: c.code, Message: "boom\nsecond line"}); got != c.exit {
			t.Errorf("%s exits %d, want %d", c.code, got, c.exit)
		}
		if errw.String() != "agent-kanban: boom second line\n" {
			t.Errorf("%s printed %q", c.code, errw.String())
		}
	}
	if got := r.fail(errors.New("disk on fire")); got != 1 {
		t.Errorf("plain error exits %d", got)
	}

	p := newProject(t)
	out, errOut := p.expect(3, "show", "9", "--json")
	if errOut != "" || out != "{\n  \"error\": {\n    \"code\": \"not_found\",\n    \"message\": \"no card k9 on the board\"\n  }\n}\n" {
		t.Fatalf("json error: %q %q", out, errOut)
	}
	out, _ = p.expect(2, "list", "--bogus", "--json")
	if !strings.Contains(out, `"code": "bad_request"`) {
		t.Fatalf("json usage error: %q", out)
	}

	// No board anywhere above the folder.
	empty := t.TempDir()
	q := &project{t: t, root: empty, now: fixedNow}
	_, errOut = q.expect(4, "list")
	if !strings.Contains(errOut, "run agent-kanban init") {
		t.Fatalf("no board stderr %q", errOut)
	}
	q.expect(4, "check")

	// A board written by a newer binary.
	board := filepath.Join(p.root, ".agent-kanban", "board.json")
	data, _ := os.ReadFile(board)
	os.WriteFile(board, regexp.MustCompile(`"schema": [0-9]+`).ReplaceAll(data, []byte(`"schema": 99`)), 0o644)
	p.expect(9, "list")
	out, _ = p.expect(1, "check")
	if !strings.Contains(out, "FAIL KANBAN_SCHEMA") || !strings.Contains(out, "CHECK: FAIL") {
		t.Fatalf("check printed %q", out)
	}
	os.WriteFile(board, data, 0o644)
}

func TestCheck(t *testing.T) {
	p := newProject(t)
	p.must("add", "--title", "T", "--draft")
	out, _ := p.expect(0, "check")
	if out != "CHECK: PASS (0 failures, 0 warnings, 1 card)\n" {
		t.Fatalf("check printed %q", out)
	}
	if p.spawned() != 1 {
		t.Fatalf("spawns %d: check must not start a server", p.spawned())
	}
	out, _ = p.expect(0, "check", "--json")
	if !strings.Contains(out, `"ok": true`) {
		t.Fatalf("check --json %q", out)
	}
	// A folder with .agent-kanban/ but no board.json is a broken board.
	os.Rename(filepath.Join(p.root, ".agent-kanban", "board.json"), filepath.Join(p.root, ".agent-kanban", "board.bak"))
	out, _ = p.expect(1, "check")
	if !strings.Contains(out, "FAIL KANBAN_NO_BOARD") {
		t.Fatalf("check printed %q", out)
	}
}

func TestDirAndWorktreeResolution(t *testing.T) {
	p := newProject(t)
	sub := filepath.Join(p.root, "src", "deep")
	os.MkdirAll(sub, 0o755)
	var out strings.Builder
	env := p.env("")
	env.Stdout, env.Stderr, env.Cwd = &out, &out, sub
	if code := Main([]string{"add", "--title", "From below", "--draft"}, env); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	out.Reset()
	env.Cwd = t.TempDir()
	if code := Main([]string{"--dir", p.root, "list", "--no-server"}, env); code != 0 || !strings.Contains(out.String(), "k1 From below") {
		t.Fatalf("--dir before the command: %d %s", code, out.String())
	}
}

func TestStartClient(t *testing.T) {
	p := newProject(t)
	for i := 0; i < 3; i++ {
		p.must("add", "--title", "T", "--goal", "g", "--done-when", "d")
	}
	t.Setenv("AGENT_KANBAN_SESSION", "cx")
	t.Setenv("AGENT_KANBAN_CLIENT", "codex")
	p.must("start", "1", "--agent", "k1_t_o3", "--model", "o3")
	p.must("start", "2", "--agent", "k2-t-sonnet", "--model", "sonnet", "--client", "Claude")
	p.expect(2, "start", "3", "--agent", "k3", "--model", "m", "--client", "vim")
	t.Setenv("AGENT_KANBAN_CLIENT", "something-else")
	p.must("start", "3", "--agent", "k3-t-m", "--model", "m")
	for id, want := range map[int]string{1: "codex", 2: "claude", 3: "claude"} {
		if v, _ := p.store().Get(id); v.Card.Agent.Client != want {
			t.Errorf("k%d client %q, want %q", id, v.Card.Agent.Client, want)
		}
	}
}

func TestRecommendLetters(t *testing.T) {
	p := newProject(t)
	_, errOut := p.expect(2, "decide", "--question", "Q?", "--option", "A", "--option", "B", "--recommend", "3")
	if errOut != "agent-kanban: --recommend \"3\" is not an option: use its letter, a to b, or its number, 1 to 2 (a or 1 is the first --option), or its label\n" {
		t.Fatalf("decide --recommend 3: %q", errOut)
	}
	p.expect(2, "decide", "--question", "Q?", "--option", "A", "--option", "B", "--recommend", "c")
	p.must("decide", "--question", "Q?", "--option", "Keep", "--option", "Drop", "--recommend", "B")
	p.must("decide", "--question", "Q?", "--option", "Keep", "--option", "Drop", "--recommend", "drop")
	// A number counts from 1, unless an option's label is that number.
	p.must("decide", "--question", "Q?", "--option", "Keep", "--option", "Drop", "--recommend", "2")
	p.must("decide", "--question", "Q?", "--option", "2", "--option", "1", "--recommend", "1")
	for id, want := range map[int]string{1: "b", 2: "b", 3: "b", 4: "b"} {
		if v, _ := p.store().Get(id); v.Card.Recommendation == nil || *v.Card.Recommendation != want {
			t.Errorf("k%d recommendation %v", id, v.Card.Recommendation)
		}
	}
	p.must("edit", "1", "--recommend", "1")
	if v, _ := p.store().Get(1); *v.Card.Recommendation != "a" {
		t.Fatalf("edit --recommend 1: %v", *v.Card.Recommendation)
	}
	p.expect(2, "edit", "1", "--option", "X", "--option", "Y", "--recommend", "c")
	p.expect(2, "edit", "1", "--option", "X", "--option", "Y", "--recommend", "3")
	p.must("edit", "1", "--recommend", "a")
	if !strings.Contains(commandHelp["decide"], "a, b, c, ... in the order") || !strings.Contains(mainHelp, "--recommend a|b|...|1|2|...") {
		t.Fatal("help does not say option ids are letters or numbers")
	}
}

func TestShowCost(t *testing.T) {
	p := newProject(t)
	p.must("add", "--title", "Codex card", "--draft")
	p.must("add", "--title", "Claude card", "--draft")
	// A board saved before the store fix holds usd 0 for a Codex card; it shows tokens only.
	card := filepath.Join(p.root, ".agent-kanban", "cards", "0001.json")
	data, _ := os.ReadFile(card)
	data = []byte(strings.Replace(strings.Replace(string(data), `"tokens": 0`, `"tokens": 87729`, 1), `"usd": null`, `"usd": 0`, 1))
	if err := os.WriteFile(card, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if out := p.must("show", "1"); !strings.Contains(out, "| cost: 87729 tokens\n") {
		t.Fatalf("usd 0 shown as dollars:\n%s", out)
	}
	usd := 0.12
	if _, err := p.store().AddCost(store.Actor{By: "server"}, 2, 500, &usd); err != nil {
		t.Fatal(err)
	}
	if out := p.must("show", "2"); !strings.Contains(out, "| cost: 500 tokens ($0.12)\n") {
		t.Fatalf("dollars missing:\n%s", out)
	}
	if out := p.must("show", "1", "--json"); !strings.Contains(out, `"usd": 0`) {
		t.Fatalf("--json changed the stored value:\n%s", out)
	}
}
