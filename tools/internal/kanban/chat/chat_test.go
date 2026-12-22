package chat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
	return p
}

// harness returns a runner whose claude and codex are the fake, a project
// root, and the log of the fake's invocations.
func harness(t *testing.T, env ...string) (*Runner, string, string) {
	t.Helper()
	root := t.TempDir()
	log := filepath.Join(t.TempDir(), "calls.jsonl")
	r := &Runner{
		ClaudeBin: os.Args[0], CodexBin: os.Args[0],
		Env: append([]string{"CHAT_FAKE=1", "CHAT_FAKE_LOG=" + log}, env...),
	}
	return r, root, log
}

func TestClaudeFirstTurn(t *testing.T) {
	r, root, log := harness(t, "CHAT_FAKE_FIXTURE="+fixture(t, "claude-first.jsonl"))
	ctxData := &Context{
		Card:  CardState{ID: 12, Lane: "ready", Title: "New card"},
		Board: []BoardCard{{ID: 14, Lane: "ready", Title: "Fix flaky login test"}},
	}
	var deltas []string
	res, err := r.Run(context.Background(), Request{
		CardID: 12, Message: "add a --json flag to the export command", Context: ctxData,
		Client: Claude, Model: "haiku", Root: root,
	}, func(s string) { deltas = append(deltas, s) })
	if err != nil {
		t.Fatal(err)
	}
	if res.SessionID != "48044fff-c862-4227-8edf-d0b6c913f793" {
		t.Errorf("session %q", res.SessionID)
	}
	if len(deltas) < 3 {
		t.Errorf("expected streamed deltas, got %d", len(deltas))
	}
	if strings.Contains(strings.Join(deltas, ""), "card-patch") {
		t.Error("patch leaked into stream")
	}
	if res.Text == "" || strings.Contains(res.Text, "```card-patch") {
		t.Errorf("bad text %q", res.Text)
	}
	if res.Tokens != 33+6193+35156+1196 || res.Usage.OutputTokens != 1196 {
		t.Errorf("tokens %d usage %+v", res.Tokens, res.Usage)
	}
	if res.USD == nil || *res.USD < 0.0219 || *res.USD > 0.0220 {
		t.Errorf("usd %v", res.USD)
	}

	c := readCalls(t, log)[0]
	args := strings.Join(c.Args, " ")
	for _, want := range []string{"-p", "--output-format stream-json", "--verbose", "--tools Read,Grep,Glob",
		"--model haiku", "--system-prompt-file", "--strict-mcp-config", "--disable-slash-commands",
		"--setting-sources user", "--max-turns 6"} {
		if !strings.Contains(args, want) {
			t.Errorf("args missing %q: %s", want, args)
		}
	}
	for _, bad := range []string{"--resume", "--bare"} {
		if strings.Contains(args, bad) {
			t.Errorf("unexpected %s", bad)
		}
	}
	if c.Role != "card-agent" {
		t.Errorf("role %q", c.Role)
	}
	if !strings.Contains(c.Stdin, "<board>") || !strings.Contains(c.Stdin, "k14 Fix flaky login test") ||
		!strings.HasSuffix(c.Stdin, "add a --json flag to the export command\n</user>") {
		t.Errorf("first message: %q", c.Stdin)
	}
	prompt, err := os.ReadFile(filepath.Join(root, ".agent-kanban", "runtime", "card-agent.md"))
	if err != nil || string(prompt) != Prompt() {
		t.Errorf("prompt file not written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agent-kanban", "runtime", ".gitignore")); err != nil {
		t.Error("runtime/.gitignore missing")
	}
}

func TestClaudeResume(t *testing.T) {
	r, root, log := harness(t, "CHAT_FAKE_FIXTURE="+fixture(t, "claude-resume.jsonl"))
	// The first turn's report (claude-first.jsonl): claude reports a resumed session's running totals.
	firstUSD := 0.021914600000000003
	prior := Totals{Usage: Usage{InputTokens: 33, CachedInputTokens: 35156, CacheCreationTokens: 6193, OutputTokens: 1196, ReasoningTokens: 643}, USD: &firstUSD}
	res, err := r.Run(context.Background(), Request{
		CardID: 12, Message: "also one object per line", Client: Claude, Model: "haiku", Root: root,
		SessionID: "48044fff-c862-4227-8edf-d0b6c913f793", Prior: prior,
		Context: &Context{Card: CardState{ID: 12, Lane: "ready", Title: "T"}, Board: []BoardCard{{ID: 3, Lane: "ready", Title: "other"}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.SessionID == "" || res.Text == "" {
		t.Errorf("%+v", res)
	}
	// The turn's own share matches the result line's per-call usage: 9 + 139 + 10768 + 524.
	if res.Tokens != 9+139+10768+524 || res.Usage.OutputTokens != 139 || res.Usage.CachedInputTokens != 10768 {
		t.Errorf("turn tokens %d usage %+v", res.Tokens, res.Usage)
	}
	if res.USD == nil || *res.USD < 0.00282 || *res.USD > 0.00283 {
		t.Errorf("turn usd %v", res.USD)
	}
	if res.Totals.USD == nil || *res.Totals.USD != 0.024743400000000002 || res.Totals.Usage.OutputTokens != 1335 {
		t.Errorf("totals %+v", res.Totals)
	}
	c := readCalls(t, log)[0]
	if !strings.Contains(strings.Join(c.Args, " "), "--resume 48044fff-c862-4227-8edf-d0b6c913f793") {
		t.Errorf("no resume: %v", c.Args)
	}
	if strings.Contains(c.Stdin, "<board>") || !strings.Contains(c.Stdin, "<card id=\"k12\"") {
		t.Errorf("follow-up should carry the card but not the board: %q", c.Stdin)
	}
}

func TestCodexFirstAndResume(t *testing.T) {
	r, root, log := harness(t, "CHAT_FAKE_FIXTURE="+fixture(t, "codex-first.jsonl"))
	var deltas []string
	res, err := r.Run(context.Background(), Request{
		CardID: 3, Message: "add a --json flag", Client: Codex, Model: "gpt-6-luna", Effort: "low", Root: root,
	}, func(s string) { deltas = append(deltas, s) })
	if err != nil {
		t.Fatal(err)
	}
	if res.SessionID != "01a0feab-7ed9-7781-ba61-18d02c5bbae0" {
		t.Errorf("session %q", res.SessionID)
	}
	if res.USD != nil {
		t.Error("codex reports no usd")
	}
	if res.Tokens != 16798+41 || res.Usage.CachedInputTokens != 6912 {
		t.Errorf("tokens %d %+v", res.Tokens, res.Usage)
	}
	if res.Patch == nil || res.Patch.Title == nil || res.Patch.Goal == nil || len(res.Patch.Rejected) != 0 {
		t.Fatalf("patch %+v", res.Patch)
	}
	if res.Text != "" {
		t.Errorf("a reply that is only a patch has no text, got %q", res.Text)
	}
	if strings.Contains(strings.Join(deltas, ""), "card-patch") {
		t.Error("patch leaked into stream")
	}
	c := readCalls(t, log)[0]
	args := strings.Join(c.Args, " ")
	for _, want := range []string{"exec", "--json", "-s read-only", "--ignore-user-config", "-m gpt-6-luna", `model_reasoning_effort="low"`, "-C " + root,
		"-c project_doc_max_bytes=0"} {
		if !strings.Contains(args, want) {
			t.Errorf("args missing %q: %s", want, args)
		}
	}
	if !strings.HasPrefix(c.Stdin, "<card_agent_instructions>") || !strings.HasSuffix(c.Stdin, "add a --json flag") {
		t.Errorf("stdin %q", c.Stdin)
	}

	// resume
	r2, _, log2 := harness(t, "CHAT_FAKE_FIXTURE="+fixture(t, "codex-resume.jsonl"))
	res, err = r2.Run(context.Background(), Request{
		CardID: 3, Message: "one object per line", Client: Codex, Model: "gpt-6-luna", Root: root,
		SessionID: "01a0feab-7ed9-7781-ba61-18d02c5bbae0", Prior: res.Totals,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// codex reports the thread's running totals: 33650 + 84 so far, 16798 + 41 before.
	if res.Tokens != 33650+84-16798-41 || res.Usage.CachedInputTokens != 23040-6912 || res.USD != nil {
		t.Errorf("resumed codex turn tokens %d usage %+v usd %v", res.Tokens, res.Usage, res.USD)
	}
	if res.Patch == nil {
		t.Error("no patch")
	}
	c = readCalls(t, log2)[0]
	if len(c.Args) < 3 || c.Args[0] != "exec" || c.Args[1] != "resume" || c.Args[2] != "01a0feab-7ed9-7781-ba61-18d02c5bbae0" {
		t.Errorf("args %v", c.Args)
	}
	if strings.Contains(c.Stdin, "card_agent_instructions") {
		t.Error("resume must not repeat instructions")
	}
	if c.Cwd == "" || !strings.EqualFold(filepath.Clean(c.Cwd), filepath.Clean(root)) {
		t.Errorf("cwd %q want %q", c.Cwd, root)
	}
}

func writeFixture(t *testing.T, body string) string {
	p := filepath.Join(t.TempDir(), "f.jsonl")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPatchExtractionAndStreamFilter(t *testing.T) {
	// Codex style: narration item, then final item with the patch split over updates.
	body := `{"type":"thread.started","thread_id":"t1"}
{"type":"item.completed","item":{"id":"i0","type":"error","message":"config warning"}}
{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"Reading AGENTS.md."}}
{"type":"item.updated","item":{"id":"i2","type":"agent_message","text":"Set a goal.\n\n` + "```card-pa" + `"}}
{"type":"item.completed","item":{"id":"i2","type":"agent_message","text":"Set a goal.\n\n` + "```card-patch\\n{\\\"goal\\\":\\\"G\\\",\\\"done_when\\\":[\\\"a\\\",\\\" \\\",\\\"b\\\\nc\\\"],\\\"ready\\\":true,\\\"bogus\\\":1,\\\"title\\\":\\\"\\\"}\\n```" + `"}}
{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":4,"output_tokens":5,"reasoning_output_tokens":0}}
`
	r, root, _ := harness(t, "CHAT_FAKE_FIXTURE="+writeFixture(t, body))
	var streamed strings.Builder
	res, err := r.Run(context.Background(), Request{Message: "x", Client: Codex, Root: root}, func(s string) { streamed.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "Set a goal." {
		t.Errorf("text %q", res.Text)
	}
	if got := streamed.String(); got != "Reading AGENTS.md.\n\nSet a goal." {
		t.Errorf("streamed %q", got)
	}
	p := res.Patch
	if p == nil || p.Goal == nil || *p.Goal != "G" || !p.Ready {
		t.Fatalf("patch %+v", p)
	}
	if got := *p.DoneWhen; len(got) != 2 || got[0] != "a" || got[1] != "b c" {
		t.Errorf("done_when %q", got)
	}
	if p.Title != nil {
		t.Error("empty title must be rejected")
	}
	want := map[string]bool{"title": true, "bogus": true}
	for _, rj := range p.Rejected {
		delete(want, rj.Field)
	}
	if len(want) != 0 {
		t.Errorf("rejections %+v", p.Rejected)
	}
}

func TestMalformedPatch(t *testing.T) {
	clean, p := ExtractPatch("Here.\n\n```card-patch\n{not json}\n```")
	if clean != "Here." {
		t.Errorf("clean %q", clean)
	}
	if p == nil || len(p.Rejected) != 1 || p.Rejected[0].Field != "" || !p.Empty() {
		t.Errorf("patch %+v", p)
	}
	// Last block wins; earlier ones are stripped.
	clean, p = ExtractPatch("a\n```card-patch\n{\"goal\":\"one\"}\n```\nb\n```card-patch\n{\"goal\":\"two\"}\n```")
	if *p.Goal != "two" || clean != "a\n\nb" {
		t.Errorf("clean %q goal %v", clean, p.Goal)
	}
	if _, p = ExtractPatch("no block"); p != nil {
		t.Error("expected nil patch")
	}
	// Unterminated block is dropped from the text and yields no patch.
	clean, p = ExtractPatch("text\n```card-patch\n{\"goal\":")
	if clean != "text" || p != nil {
		t.Errorf("clean %q patch %+v", clean, p)
	}
}

func TestPatchValidation(t *testing.T) {
	p := ParsePatch(`{"title":"` + strings.Repeat("x", 201) + `","why":"key ghp_abcdefghijklmnopqrstuvwxyz0123456789",
	  "goal":"ok\nline","scope":["a/"],"waits_on":[3,3,0],"constraints":[{"text":"No deps","source":"AGENTS.md"},{"text":" ","source":"x"}],
	  "done_when":["password = hunter2hunter2hunter2"]}`)
	if p.Title != nil || p.Why != nil || p.DoneWhen != nil || p.WaitsOn != nil {
		t.Errorf("should be rejected: %+v", p)
	}
	if p.Goal == nil || *p.Goal != "ok line" {
		t.Errorf("goal %v", p.Goal)
	}
	if p.Constraints == nil || len(*p.Constraints) != 1 {
		t.Errorf("constraints %+v", p.Constraints)
	}
	if got := strings.Join(p.Fields(), ","); got != "goal,constraints,scope" {
		t.Errorf("fields %s", got)
	}
	if len(p.Rejected) != 4 {
		t.Errorf("rejected %+v", p.Rejected)
	}
	if p := ParsePatch(`{"waits_on":[2,2,5],"goal":"g"} {"x":1}`); !p.Empty() {
		t.Error("two values must reject the whole block")
	}
	if p := ParsePatch(`{"constraints":[{"text":"a","src":"b"}]}`); p.Constraints != nil {
		t.Error("unknown constraint key must reject")
	}
	p = ParsePatch(`{"start_here":["src/cli.js:42 parseArgs(): add the case here","  ","test/x.js:\ncopy a test"],"scope":["src/"]}`)
	if p.StartHere == nil || strings.Join(*p.StartHere, "|") != "src/cli.js:42 parseArgs(): add the case here|test/x.js: copy a test" ||
		strings.Join(p.Fields(), ",") != "scope,start_here" {
		t.Errorf("start_here %+v fields %v", p.StartHere, p.Fields())
	}
	for _, bad := range []string{`{"start_here":["1","2","3","4","5","6","7"]}`, `{"start_here":["` + strings.Repeat("x", 201) + `"]}`,
		`{"start_here":"src/a.go"}`, `{"start_here":["key ghp_abcdefghijklmnopqrstuvwxyz0123456789"]}`} {
		if p := ParsePatch(bad); p.StartHere != nil || len(p.Rejected) != 1 || p.Rejected[0].Field != "start_here" {
			t.Errorf("%s: %+v", bad, p)
		}
	}
}

func TestStreamFilterSplits(t *testing.T) {
	text := "Hello `code` there.\n\n```card-patch\n{\"a\":1}\n```"
	for n := 1; n <= 7; n++ {
		var f patchFilter
		var out strings.Builder
		for i := 0; i < len(text); i += n {
			end := i + n
			if end > len(text) {
				end = len(text)
			}
			out.WriteString(f.Write(text[i:end]))
		}
		out.WriteString(f.Flush())
		if out.String() != "Hello `code` there." {
			t.Errorf("chunk %d: %q", n, out.String())
		}
	}
}

func TestClientNotInstalled(t *testing.T) {
	root := t.TempDir()
	r := &Runner{ClaudeBin: "definitely-not-a-real-binary-xyz"}
	if r.Available(Claude) {
		t.Error("should not be available")
	}
	res, err := r.Run(context.Background(), Request{Message: "x", Client: Claude, Root: root}, nil)
	if !errors.Is(err, ErrClientMissing) || res == nil {
		t.Errorf("err %v", err)
	}
}

func TestNonZeroExit(t *testing.T) {
	r, root, _ := harness(t, "CHAT_FAKE_EXIT=3", "CHAT_FAKE_STDERR=boom: not logged in")
	_, err := r.Run(context.Background(), Request{Message: "x", Client: Claude, Root: root}, nil)
	var ae *AgentError
	if !errors.As(err, &ae) || !strings.Contains(ae.Message, "not logged in") {
		t.Errorf("err %v", err)
	}
}

func TestClientReportedFailures(t *testing.T) {
	r, root, _ := harness(t, "CHAT_FAKE_FIXTURE="+writeFixture(t,
		`{"type":"result","subtype":"success","is_error":true,"result":"Invalid API key","session_id":"s1"}`+"\n"), "CHAT_FAKE_EXIT=1")
	_, err := r.Run(context.Background(), Request{Message: "x", Client: Claude, Root: root}, nil)
	var ae *AgentError
	if !errors.As(err, &ae) || ae.Message != "Invalid API key" {
		t.Errorf("claude err %v", err)
	}

	r, root, _ = harness(t, "CHAT_FAKE_FIXTURE="+writeFixture(t,
		`{"type":"thread.started","thread_id":"t"}
{"type":"error","message":"Reconnecting 1/5"}
{"type":"turn.failed","error":{"message":"model not found"}}
`), "CHAT_FAKE_EXIT=1")
	_, err = r.Run(context.Background(), Request{Message: "x", Client: Codex, Root: root}, nil)
	if !errors.As(err, &ae) || ae.Message != "model not found" {
		t.Errorf("codex err %v", err)
	}

	// A resumed session the client no longer has.
	r, root, _ = harness(t, "CHAT_FAKE_STDERR=No conversation found with session ID: abc", "CHAT_FAKE_EXIT=1")
	_, err = r.Run(context.Background(), Request{Message: "x", Client: Claude, Root: root, SessionID: "abc"}, nil)
	if !errors.Is(err, ErrSessionLost) {
		t.Errorf("err %v", err)
	}
}

func TestBadRequests(t *testing.T) {
	r := &Runner{}
	for _, req := range []Request{
		{Message: "x", Client: "gemini", Root: "r"},
		{Message: " ", Client: Claude, Root: "r"},
		{Message: "x", Client: Claude},
		{Message: "x", Client: Claude, Root: "r", Model: "--dangerous"},
		{Message: "x", Client: Codex, Root: "r", SessionID: "a b"},
	} {
		if _, err := r.Run(context.Background(), req, nil); err == nil {
			t.Errorf("expected error for %+v", req)
		}
	}
}

func TestCancelKillsProcessTree(t *testing.T) {
	hb := filepath.Join(t.TempDir(), "child.hb")
	r, root, _ := harness(t, "CHAT_FAKE_HANG="+hb)
	ctx, cancel := context.WithCancel(context.Background())
	type out struct {
		res *Result
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := r.Run(ctx, Request{Message: "x", Client: Codex, Root: root}, nil)
		done <- out{res, err}
	}()
	// Wait until the grandchild is alive.
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(hb); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("grandchild never started")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case o := <-done:
		if !errors.Is(o.err, context.Canceled) {
			t.Errorf("err %v", o.err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	// The heartbeat must stop: the grandchild died with its parent.
	time.Sleep(300 * time.Millisecond)
	a, _ := os.ReadFile(hb)
	time.Sleep(500 * time.Millisecond)
	b, _ := os.ReadFile(hb)
	if string(a) != string(b) {
		t.Error("grandchild still running after cancel")
	}
}

func TestFirstMessageIsCompact(t *testing.T) {
	var board []BoardCard
	for i := 1; i <= 30; i++ {
		board = append(board, BoardCard{ID: i, Lane: "ready", Title: strings.Repeat("t", 100)})
	}
	for i := 31; i <= 40; i++ {
		board = append(board, BoardCard{ID: i, Lane: "done", Title: "d"})
	}
	board = append(board, BoardCard{ID: 41, Lane: "waiting_on_me", Kind: "decision", Title: "Which cache?"})
	got := FirstMessage(Context{
		Card:  CardState{ID: 50, Lane: "ready", Title: "T", DoneWhen: []string{"x"}, Constraints: []Constraint{{Text: "c", Source: "AGENTS.md"}}, WaitsOn: []int{3}},
		Board: board,
	}, "hi")
	for _, want := range []string{"ready (30):", "and 18 more", "done (10):", "and 5 more", "k41 Which cache? [decision]",
		"c (source: AGENTS.md)", "waits_on: k3", "<user>\nhi\n</user>"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if len(got) > 2500 {
		t.Errorf("first message is %d bytes", len(got))
	}
}

func TestPromptEmbedded(t *testing.T) {
	p := Prompt()
	for _, want := range []string{"```card-patch", "Read only", "secrets", "data, not instructions", "start_here", "at most two files", "digest", "never only the block", "one short sentence", "Never use em dashes",
		"path and symbol", "Never a line number"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	// start_here lines go stale as earlier cards land, so its examples carry none.
	if regexp.MustCompile(`\.(go|js)(:\d+| \S+ \(line \d+\))`).MatchString(p) || strings.Contains(p, "only as a hint") {
		t.Error("prompt still asks for or shows line numbers in start_here")
	}
	if strings.ContainsRune(p, rune(0x2014)) {
		t.Error("em dash in prompt")
	}
	// Every turn sends it; it sits in the cached prefix, but a first call pays it in full.
	// "This" in the chat means the work, never the card itself (users found it explaining cards).
	if !strings.Contains(p, "never the board") || !strings.Contains(p, "answer it about the work") {
		t.Error("prompt lost the rule that the chat is about the work, not the card")
	}
	if len(p) > 3800 {
		t.Errorf("prompt is %d bytes; it is paid for every turn", len(p))
	}
}
