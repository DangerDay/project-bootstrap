package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// gitIn runs git in dir for test setup, failing the test on error.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// gitProject is a project that is a git repository on main, its board committed.
func gitProject(t *testing.T) *project {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	p := newProject(t)
	gitIn(t, p.root, "init", "-q", "-b", "main")
	gitIn(t, p.root, "config", "core.autocrlf", "false")
	writeFile(t, filepath.Join(p.root, "src", "cli.js"), "base\n")
	gitIn(t, p.root, "add", "-A")
	gitIn(t, p.root, "commit", "-q", "-m", "base")
	return p
}

// commitFiles writes files on the checked-out branch, commits only them, and returns the commit.
func commitFiles(t *testing.T, p *project, msg string, files ...string) string {
	t.Helper()
	for _, f := range files {
		writeFile(t, filepath.Join(p.root, filepath.FromSlash(f)), msg+"\n")
	}
	gitIn(t, p.root, append([]string{"add", "--"}, files...)...)
	gitIn(t, p.root, "commit", "-q", "-m", msg)
	return gitIn(t, p.root, "rev-parse", "HEAD")
}

// TestBriefLandedSince: a card written before other cards landed in the same files gets a short
// section naming them, newest first, from its scope and start_here paths matched against their
// scope and the files their landing commits changed. Cards that landed before it was written, in
// other files, or after its agent started are left out.
func TestBriefLandedSince(t *testing.T) {
	p := gitProject(t)
	as(t, "orch")
	at := func(min int) { p.now = fixedNow.Add(time.Duration(min) * time.Minute) }
	land := func(id int, sha string) {
		t.Helper()
		p.must("start", strconv.Itoa(id), "--agent", "k"+strconv.Itoa(id)+"-x-haiku", "--model", "haiku")
		p.must("land", strconv.Itoa(id), "--commit", sha)
	}
	p.must("add", "--title", "Early fix", "--goal", "g", "--done-when", "d", "--scope", "src/")
	early := commitFiles(t, p, "early", "src/cli.js")
	at(1)
	land(1, early)

	at(2)
	p.must("add", "--title", "Add a --shout flag", "--goal", "g", "--done-when", "d", "--scope", "src/cli.js",
		"--start-here", "src/cli.js:12 parseArgs(): add the case")
	p.must("add", "--title", "Add a --version flag", "--goal", "g", "--done-when", "d", "--scope", "src/cli.js")
	p.must("add", "--title", "Tidy the README", "--goal", "g", "--done-when", "d", "--scope", "README.md")
	p.must("add", "--title", "Other module", "--goal", "g", "--done-when", "d", "--scope", "lib/")
	p.must("add", "--title", "Started work", "--goal", "g", "--done-when", "d", "--scope", "./SRC/")
	p.must("add", "--title", "Reshaped later", "--goal", "g", "--done-when", "d", "--scope", "src/cli.js")
	p.must("add", "--title", "No paths", "--goal", "g", "--done-when", "d", "--start-here", "the failing test")
	version := commitFiles(t, p, "version", "src/cli.js")
	at(3)
	land(3, version) // same scope
	at(4)
	p.must("start", "6", "--agent", "k6-started-work-haiku", "--model", "haiku")
	readme := commitFiles(t, p, "readme", "README.md", "src/cli.js")
	at(5)
	land(4, readme) // other scope, but its commit changed src/cli.js
	other := commitFiles(t, p, "other", "lib/other.js")
	at(6)
	land(5, other) // other files
	at(7)
	p.must("edit", "7", "--why", "w") // written again with every landing in view

	want := "Card k2: Add a --shout flag\nGoal: g\nScope: src/cli.js\nStart here:\n- src/cli.js:12 parseArgs(): add the case\n" +
		"Landed since this card was written (same files; keep their behavior working, line numbers above may have moved):\n" +
		"- k4 Tidy the README (" + readme[:7] + ")\n" +
		"- k3 Add a --version flag (" + version[:7] + ")\n" +
		"Done when:\n- d\n" +
		"Report: files changed; commands run, exit status, verdict; uncertainty; `Did NOT do/check: ...`.\n" +
		"End it with one line: `VERIFY: pass|fail <check: result>`. Run the Done when checks once, after your last edit. Work alone; commit on your branch before reporting; never edit .agent-kanban/.\n"
	sn, err := p.store().Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	// What the hooks hand the agent at spawn, the card still in Ready.
	if got := agentText(sn, 2); got != want {
		t.Fatalf("agent text\n%s\nwant\n%s", got, want)
	}
	// The section is one header and one short line per card.
	if n := strings.Index(want, "Done when:") - strings.Index(want, "Landed since"); n > 200 {
		t.Fatalf("landed section is %d bytes", n)
	}
	// A started card: what landed between its creation and its start, the code its agent began from.
	if got := agentText(sn, 6); !strings.Contains(got, "may have moved):\n- k3 Add a --version flag ("+version[:7]+")\nDone when:") {
		t.Fatalf("started card's brief:\n%s", got)
	}
	// Edited after those landings, or naming no paths at all: no section.
	for _, id := range []int{7, 8} {
		if got := agentText(sn, id); strings.Contains(got, "Landed since") {
			t.Fatalf("k%d brief:\n%s", id, got)
		}
	}
	// Claude's pre-tool-use hook appends it to the spawn prompt, and starts the card.
	payload, _ := json.Marshal(map[string]any{"session_id": "orch", "cwd": p.root, "hook_event_name": "PreToolUse",
		"tool_name": "Agent", "tool_use_id": "toolu_1", "tool_input": map[string]any{"name": "k2-add-a-shout-haiku", "prompt": "You work card k2."}})
	out, errOut, code := p.runIn(string(payload), "hook", "pre-tool-use", "--client", "claude")
	var hookOut struct {
		HookSpecificOutput struct {
			UpdatedInput map[string]any `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if code != 0 || errOut != "" || json.Unmarshal([]byte(out), &hookOut) != nil ||
		hookOut.HookSpecificOutput.UpdatedInput["prompt"] != "You work card k2.\n\nYour task card from the agent-kanban board:\n"+want {
		t.Fatalf("pre-tool-use printed %q", out)
	}
	// The agent's own brief command prints the same once the card is in flight: k3 and k4 landed
	// between its creation and its start.
	if out := p.must("brief", "2"); out != want {
		t.Fatalf("brief printed\n%s\nwant\n%s", out, want)
	}
}

// TestLandedSectionCap: at most three cards, newest landing first, from Review and Done alike (a
// card reviewed later sits above older landings in Done but keeps its landing time); without git
// (no repository) the scopes alone decide.
func TestLandedSectionCap(t *testing.T) {
	landed := func(id int, title, updated string, scope ...string) *store.Card {
		sha, outcome := "abcdef"+strconv.Itoa(id), store.OutcomeLanded
		return &store.Card{ID: id, Kind: store.KindTask, Title: title, Scope: scope, Landed: &sha, Outcome: &outcome,
			Created: "2026-10-02T13:00:00Z", Updated: updated}
	}
	c := &store.Card{ID: 9, Kind: store.KindTask, Scope: []string{"src/cli/"}, Created: "2026-10-02T13:00:00Z", Updated: "2026-10-02T14:00:00Z"}
	sn := &store.Snapshot{Root: t.TempDir(), Board: &store.Board{Lanes: store.Lanes{Review: []int{6}, Done: []int{1, 5, 4, 3, 2}}},
		Cards: map[int]*store.Card{
			6: landed(6, "In review", "2026-10-02T14:04:30Z", "src/cli/x.go"),
			5: landed(5, "Newest", "2026-10-02T14:05:00Z", "src/cli/flags.go"),
			4: landed(4, "Elsewhere", "2026-10-02T14:04:00Z", "docs/"),
			3: landed(3, "Third", "2026-10-02T14:03:00Z", "SRC"),
			2: landed(2, strings.Repeat("Long title ", 10), "2026-10-02T14:02:00Z", "src/cli/a.go"),
			1: landed(1, "Oldest, reviewed last", "2026-10-02T14:01:00Z", "src/cli"),
			9: c,
		}}
	got := landedSection(sn, c)
	want := "Landed since this card was written (same files; keep their behavior working, line numbers above may have moved):\n" +
		"- k5 Newest (abcdef5)\n- k6 In review (abcdef6)\n- k3 Third (abcdef3)\n"
	if got != want {
		t.Fatalf("section\n%s\nwant\n%s", got, want)
	}
	// A dropped card, a decision, and the card itself never count.
	dropped := store.OutcomeDropped
	sn.Cards[5].Outcome, sn.Cards[3].Kind, sn.Cards[6].ID = &dropped, store.KindDecision, 9
	if got := landedSection(sn, c); got != "Landed since this card was written (same files; keep their behavior working, line numbers above may have moved):\n"+
		"- k2 "+cut(strings.Repeat("Long title ", 10), watchTitleMax)+" (abcdef2)\n- k1 Oldest, reviewed last (abcdef1)\n" {
		t.Fatalf("section\n%s", got)
	}
}

func TestLandedPaths(t *testing.T) {
	for in, want := range map[string]string{
		"src/cli.js:42 parseArgs(): add the case": "src/cli.js",
		"`src/a.go`: copy the test":               "src/a.go",
		"src/x.go#L42 there":                      "src/x.go",
		"src/x.go:10:5, the loop":                 "src/x.go",
		"README.md":                               "README.md",
		"the failing test in auth_test.go":        "",
		"":                                        "",
	} {
		if got := leadingPath(in); got != want {
			t.Errorf("leadingPath(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		`./Src\Export/`: "src/export",
		"src/*.js":      "src",
		"*.md":          "",
		".":             "",
		"/lib/":         "lib",
	} {
		if got := pathKey(in); got != want {
			t.Errorf("pathKey(%q) = %q, want %q", in, got, want)
		}
	}
	if got := scopePaths([]string{"CLI flags", "src/cli.js (flag parsing)", "*.md"}); !reflect.DeepEqual(got, []string{"cli flags", "src/cli.js"}) {
		t.Errorf("scopePaths = %q", got)
	}
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"src", "src/cli.js", true},
		{"src/cli.js", "src", true},
		{"src/cli.js", "src/cli.js", true},
		{"src/cli.js", "src/cli.jsx", false},
		{"src/cli", "src/client.js", false},
		{"cli flags", "cli flags", true},
	} {
		if got := overlaps([]string{c.a}, []string{c.b}); got != c.want {
			t.Errorf("overlaps(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// TestSpawnLandsMergedBlocker: an agent spawned for a card right after the card it waits on was
// merged is not told its card is blocked. The pre-tool-use hook, and the agent's own brief, first
// land that card as the git poller would (actor git, the branch tip), then start this one. A
// blocker that is not merged yet still stops the agent.
func TestSpawnLandsMergedBlocker(t *testing.T) {
	p := gitProject(t)
	as(t, "orch")
	p.must("add", "--title", "Add a --version flag", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Add a --shout flag", "--goal", "g", "--done-when", "d", "--waits-on", "1")
	p.must("add", "--title", "Third", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Fourth", "--goal", "g", "--done-when", "d", "--waits-on", "3")
	work := func(id int) string {
		t.Helper()
		b := "agent/k" + strconv.Itoa(id)
		gitIn(t, p.root, "checkout", "-q", "-b", b, "main")
		tip := commitFiles(t, p, "work "+strconv.Itoa(id), "src/k"+strconv.Itoa(id)+".js")
		gitIn(t, p.root, "checkout", "-q", "main")
		p.must("start", strconv.Itoa(id), "--agent", "k"+strconv.Itoa(id)+"-x-haiku", "--model", "haiku", "--branch", b)
		return tip
	}
	spawn := func(label, prompt string) string {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{"session_id": "orch", "cwd": p.root, "hook_event_name": "PreToolUse",
			"tool_name": "Agent", "tool_use_id": "toolu_" + label, "tool_input": map[string]any{"name": label, "prompt": prompt}})
		out, errOut, code := p.runIn(string(payload), "hook", "pre-tool-use", "--client", "claude")
		var o struct {
			HookSpecificOutput struct {
				UpdatedInput map[string]any `json:"updatedInput"`
			} `json:"hookSpecificOutput"`
		}
		if code != 0 || errOut != "" || json.Unmarshal([]byte(out), &o) != nil {
			t.Fatalf("pre-tool-use: exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		s, _ := o.HookSpecificOutput.UpdatedInput["prompt"].(string)
		return s
	}
	view := func(id int) *store.View {
		t.Helper()
		v, err := p.store().Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	tip := work(1)
	// Not merged yet: the agent is stopped and nothing lands.
	if got := spawn("k2-add-a-shout-haiku", "You work card k2."); !strings.Contains(got, "Card k2 is blocked by k1. Do not start work") {
		t.Fatalf("unmerged blocker: %q", got)
	}
	if view(1).Lane != store.InFlight || view(2).Lane != store.Ready {
		t.Fatal("a spawn landed or started work whose blocker is not merged")
	}
	gitIn(t, p.root, "merge", "-q", "--no-ff", "-m", "Merge agent/k1", "agent/k1")
	if got := spawn("k2-add-a-shout-haiku", "You work card k2."); !strings.Contains(got, "\nCard k2: Add a --shout flag\n") {
		t.Fatalf("merged blocker: %q", got)
	}
	if v := view(1); v.Lane != store.Review || deref(v.Card.Landed) != tip {
		t.Fatalf("k1 %s landed %q, want the tip %s", v.Lane, deref(v.Card.Landed), tip)
	}
	if v := view(2); v.Lane != store.InFlight || v.Card.Agent.Label != "k2-add-a-shout-haiku" {
		t.Fatalf("k2 %s %+v", v.Lane, v.Card.Agent)
	}
	evs, _ := p.store().ReadEvents(0)
	for _, ev := range evs {
		if ev.Type == "card.moved" && ev.Card == 1 && strings.Contains(string(ev.Data), `"cause":"land"`) && (ev.By != "git" || ev.Session != "") {
			t.Fatalf("k1 landed by %q session %q, want the poller's actor", ev.By, ev.Session)
		}
	}

	// Without hooks the agent runs its own brief, which does the same.
	tip = work(3)
	gitIn(t, p.root, "merge", "-q", "--no-ff", "-m", "Merge agent/k3", "agent/k3")
	if out := p.must("brief", "4"); !strings.HasPrefix(out, "Card k4: Fourth\n") {
		t.Fatalf("brief:\n%s", out)
	}
	if v := view(3); v.Lane != store.Review || deref(v.Card.Landed) != tip || view(4).Lane != store.InFlight {
		t.Fatalf("after brief: k3 %s %q, k4 %s", v.Lane, deref(v.Card.Landed), view(4).Lane)
	}
}

// TestMergeThenSpawnRace replays the measured race: the orchestrator merges a card and at once
// spawns the dependent card that edits the same file, long before the poller's 10 s tick. The
// spawn lands the merged card first, so the dependent starts and its brief names what landed. The
// main session's next tool call and list do the same for later merges, silently.
func TestMergeThenSpawnRace(t *testing.T) {
	p := gitProject(t)
	as(t, "orch")
	p.must("add", "--title", "Add a --version flag", "--goal", "g", "--done-when", "d", "--scope", "src/cli.js")
	p.must("add", "--title", "Add a --shout flag", "--goal", "g", "--done-when", "d", "--scope", "src/cli.js",
		"--start-here", "src/cli.js parseArgs(): add the --shout case", "--waits-on", "1")
	p.must("add", "--title", "Fix the README", "--goal", "g", "--done-when", "d")
	p.must("add", "--title", "Bump the version", "--goal", "g", "--done-when", "d")
	work := func(id int, file string) string {
		t.Helper()
		b := "agent/k" + strconv.Itoa(id)
		gitIn(t, p.root, "checkout", "-q", "-b", b, "main")
		tip := commitFiles(t, p, "work "+strconv.Itoa(id), file)
		gitIn(t, p.root, "checkout", "-q", "main")
		p.must("start", strconv.Itoa(id), "--agent", "k"+strconv.Itoa(id)+"-x-haiku", "--model", "haiku", "--branch", b)
		return tip
	}
	tip := work(1, "src/cli.js")
	p.now = p.now.Add(6 * time.Second)
	gitIn(t, p.root, "merge", "-q", "--no-ff", "-m", "Merge agent/k1", "agent/k1")

	payload, _ := json.Marshal(map[string]any{"session_id": "orch", "cwd": p.root, "hook_event_name": "PreToolUse",
		"tool_name": "Agent", "tool_use_id": "toolu_race", "tool_input": map[string]any{"name": "k2-add-a-shout-haiku", "prompt": "You work card k2."}})
	out, errOut, code := p.runIn(string(payload), "hook", "pre-tool-use", "--client", "claude")
	var o struct {
		HookSpecificOutput struct {
			UpdatedInput map[string]any `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if code != 0 || errOut != "" || json.Unmarshal([]byte(out), &o) != nil {
		t.Fatalf("pre-tool-use: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	prompt, _ := o.HookSpecificOutput.UpdatedInput["prompt"].(string)
	if !strings.Contains(prompt, "\nCard k2: Add a --shout flag\n") || !strings.Contains(prompt,
		"Waits on: k1 (done)\nLanded since this card was written (same files; keep their behavior working, line numbers above may have moved):\n- k1 Add a --version flag ("+tip[:7]+")\nDone when:") {
		t.Fatalf("spawn right after the merge got:\n%s", prompt)
	}
	v1, _ := p.store().Get(1)
	v2, _ := p.store().Get(2)
	if v1.Lane != store.Review || deref(v1.Card.Landed) != tip || v2.Lane != store.InFlight {
		t.Fatalf("k1 %s %q, k2 %s", v1.Lane, deref(v1.Card.Landed), v2.Lane)
	}

	// The main session merges again; its next tool call (any tool) lands it, and prints nothing.
	work(3, "README.md")
	gitIn(t, p.root, "merge", "-q", "--no-ff", "-m", "Merge agent/k3", "agent/k3")
	post, _ := json.Marshal(map[string]any{"session_id": "orch", "cwd": p.root, "hook_event_name": "PostToolUse", "tool_name": "Bash"})
	if out, errOut, code := p.runIn(string(post), "hook", "post-tool-use", "--client", "codex"); out != "" || errOut != "" || code != 0 {
		t.Fatalf("post-tool-use: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if v, _ := p.store().Get(3); v.Lane != store.Review {
		t.Fatalf("k3 after the main session's tool call: %s", v.Lane)
	}

	// And list never shows a merged card In flight.
	work(4, "VERSION")
	gitIn(t, p.root, "merge", "-q", "--no-ff", "-m", "Merge agent/k4", "agent/k4")
	if out := p.must("list"); !strings.Contains(out, "in_flight (1)\n  k2 ") || !strings.Contains(out, "  k4 Bump the version | landed ") {
		t.Fatalf("list after a merge:\n%s", out)
	}
}

// TestMergeDeleteThenCommit replays the S2 ending: the orchestrator merges the last card and
// deletes its branch in one Bash command, then commits the board. The main session's PostToolUse
// recovers the tip from main's reflog and lands the card, so the board commit holds the landing
// and nothing is left uncommitted.
func TestMergeDeleteThenCommit(t *testing.T) {
	p := gitProject(t)
	p.now = time.Now().UTC() // the agent's start is compared with main's reflog, which git stamps
	as(t, "orch")
	p.must("add", "--title", "Add a --shout flag", "--goal", "g", "--done-when", "d", "--scope", "src/cli.js")
	gitIn(t, p.root, "checkout", "-q", "-b", "agent/k1", "main")
	tip := commitFiles(t, p, "shout", "src/cli.js")
	gitIn(t, p.root, "checkout", "-q", "main")
	p.must("start", "1", "--agent", "k1-add-a-shout-haiku", "--model", "haiku", "--branch", "agent/k1")
	gitIn(t, p.root, "add", "--", ".agent-kanban/")
	gitIn(t, p.root, "commit", "-q", "-m", "Update board", "--", ".agent-kanban/")

	// One command: `git merge --no-ff agent/k1 && git branch -d agent/k1`.
	gitIn(t, p.root, "merge", "-q", "--no-ff", "-m", "Merge agent/k1", "agent/k1")
	gitIn(t, p.root, "branch", "-d", "agent/k1")
	post, _ := json.Marshal(map[string]any{"session_id": "orch", "cwd": p.root, "hook_event_name": "PostToolUse", "tool_name": "Bash"})
	if out, errOut, code := p.runIn(string(post), "hook", "post-tool-use", "--client", "claude"); out != "" || errOut != "" || code != 0 {
		t.Fatalf("post-tool-use: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if v, _ := p.store().Get(1); v.Lane != store.Review || deref(v.Card.Landed) != tip {
		t.Fatalf("k1 %s landed %q, want the branch tip %s", v.Lane, deref(v.Card.Landed), tip)
	}

	// The final commit, as the Operating model asks, then nothing of the board is left over.
	gitIn(t, p.root, "add", "--", ".agent-kanban/")
	gitIn(t, p.root, "commit", "-q", "-m", "Update board", "--", ".agent-kanban/")
	if out := gitIn(t, p.root, "status", "--porcelain", "--", ".agent-kanban/"); out != "" {
		t.Fatalf("board files left uncommitted:\n%s", out)
	}
	if card := gitIn(t, p.root, "show", "HEAD:.agent-kanban/cards/0001.json"); !strings.Contains(card, `"outcome": "landed"`) {
		t.Fatalf("the board commit does not hold the landing:\n%s", card)
	}
}

// TestLandMergedBranch: land on a card whose branch is already merged into main records the
// branch tip, as the git poller would, whatever commit it was given, and says merging was enough.
// A branch the poller would not land (it touches .agent-kanban/, it was squash merged, it has no
// commits of its own) records the commit given, as before.
func TestLandMergedBranch(t *testing.T) {
	p := gitProject(t)
	as(t, "orch")
	branchWork := func(id int, files ...string) string {
		t.Helper()
		gitIn(t, p.root, "checkout", "-q", "-b", "agent/k"+strconv.Itoa(id), "main")
		var tip string
		if len(files) > 0 {
			tip = commitFiles(t, p, "work "+strconv.Itoa(id), files...)
		}
		gitIn(t, p.root, "checkout", "-q", "main")
		p.must("start", strconv.Itoa(id), "--agent", "k"+strconv.Itoa(id)+"-x-haiku", "--model", "haiku", "--branch", "agent/k"+strconv.Itoa(id))
		return tip
	}
	merge := func(id int) string {
		t.Helper()
		gitIn(t, p.root, "merge", "-q", "--no-ff", "-m", "Merge", "agent/k"+strconv.Itoa(id))
		return gitIn(t, p.root, "rev-parse", "HEAD")
	}
	for _, title := range []string{"Fix login", "Board edit", "Squashed", "Empty"} {
		p.must("add", "--title", title, "--goal", "g", "--done-when", "d")
	}
	landedAs := func(id int) string {
		v, err := p.store().Get(id)
		if err != nil || v.Lane != store.Review {
			t.Fatalf("k%d: %v %v", id, v, err)
		}
		return deref(v.Card.Landed)
	}

	tip := branchWork(1, "src/login.js")
	m := merge(1)
	if out := p.must("land", "1", "--commit", m); out != "k1 landed "+tip[:7]+", the tip of its merged branch agent/k1 (merging lands a card; no land needed)\n" {
		t.Fatalf("land printed %q", out)
	}
	if got := landedAs(1); got != tip {
		t.Fatalf("landed %s, want the branch tip %s", got, tip)
	}
	if out := p.must("land", "1", "--commit", m); out != "k1 already landed "+tip[:7]+"\n" {
		t.Fatalf("land again printed %q", out)
	}

	branchWork(2, ".agent-kanban/notes.txt", "src/two.js")
	m = merge(2)
	if out := p.must("land", "2", "--commit", m); out != "k2 landed "+m[:7]+"\n" || landedAs(2) != m {
		t.Fatalf("board-touching branch: printed %q, landed %s", out, landedAs(2))
	}

	branchWork(3, "src/three.js")
	gitIn(t, p.root, "merge", "-q", "--squash", "agent/k3")
	gitIn(t, p.root, "commit", "-q", "-m", "Squash k3")
	sq := gitIn(t, p.root, "rev-parse", "HEAD")
	if out := p.must("land", "3", "--commit", sq); out != "k3 landed "+sq[:7]+"\n" || landedAs(3) != sq {
		t.Fatalf("squash: printed %q", out)
	}

	branchWork(4)
	head := gitIn(t, p.root, "rev-parse", "HEAD")
	if out := p.must("land", "4", "--commit", head); out != "k4 landed "+head[:7]+"\n" {
		t.Fatalf("branch with no commits: printed %q", out)
	}
	// A bad sha is still a usage error, merged branch or not.
	p.must("add", "--title", "Five", "--goal", "g", "--done-when", "d")
	branchWork(5, "src/five.js")
	merge(5)
	p.expect(2, "land", "5", "--commit", "HEAD")
}
