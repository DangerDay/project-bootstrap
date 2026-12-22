package chat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const capFirst = `{"type":"system","subtype":"init","session_id":"s-cap","model":"claude-haiku-4-5"}
{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"text"}},"session_id":"s-cap","parent_tool_use_id":null}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Let me read src/cli.js."}},"session_id":"s-cap","parent_tool_use_id":null}
{"type":"result","subtype":"error_max_turns","is_error":true,"session_id":"s-cap","num_turns":7,"total_cost_usd":0.01,"errors":["Reached maximum number of turns (6)"],"modelUsage":{"claude-haiku-4-5":{"inputTokens":100,"outputTokens":50,"cacheReadInputTokens":1000,"cacheCreationInputTokens":500,"costUSD":0.01}}}
`

const capWrap = `{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"text"}},"session_id":"s-cap","parent_tool_use_id":null}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Here is the card."}},"session_id":"s-cap","parent_tool_use_id":null}
{"type":"result","subtype":"success","is_error":false,"session_id":"s-cap","result":"Here is the card.\n` + "```card-patch\\n{\\\"goal\\\": \\\"g\\\", \\\"start_here\\\": [\\\"src/cli.js:4 main(): add the flag\\\"]}\\n```" + `","total_cost_usd":0.012,"modelUsage":{"claude-haiku-4-5":{"inputTokens":110,"outputTokens":80,"cacheReadInputTokens":1000,"cacheCreationInputTokens":1500,"costUSD":0.012}}}
`

// A turn that hits --max-turns is resumed once with tools off, so it still ends with a reply
// and its card-patch, and its cost covers both calls.
func TestMaxTurnsWrapUp(t *testing.T) {
	count := filepath.Join(t.TempDir(), "count")
	fixtures := writeFixture(t, capFirst) + string(os.PathListSeparator) + writeFixture(t, capWrap)
	r, root, log := harness(t, "CHAT_FAKE_FIXTURES="+fixtures, "CHAT_FAKE_COUNT="+count)
	var streamed strings.Builder
	res, err := r.Run(context.Background(), Request{CardID: 4, Message: "add a flag", Client: Claude, Model: "haiku", Root: root,
		Context: &Context{Card: CardState{ID: 4, Lane: "ready", Title: "New card"}}}, func(s string) { streamed.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if !res.WrappedUp || res.Text != "Here is the card." || res.SessionID != "s-cap" {
		t.Fatalf("result %+v", res)
	}
	if res.Patch == nil || res.Patch.Goal == nil || res.Patch.StartHere == nil || (*res.Patch.StartHere)[0] != "src/cli.js:4 main(): add the flag" {
		t.Fatalf("patch %+v", res.Patch)
	}
	if res.Tokens != 110+80+1000+1500 || res.USD == nil || *res.USD != 0.012 {
		t.Fatalf("tokens %d usd %v", res.Tokens, res.USD)
	}
	if got := streamed.String(); got != "Let me read src/cli.js.\n\nHere is the card." {
		t.Errorf("streamed %q", got)
	}
	calls := readCalls(t, log)
	if len(calls) != 2 {
		t.Fatalf("%d calls", len(calls))
	}
	first, wrap := strings.Join(calls[0].Args, " "), calls[1].Args
	if !strings.Contains(first, "--tools Read,Grep,Glob") || !strings.Contains(first, "--max-turns 6") || strings.Contains(first, "--resume") {
		t.Errorf("first call %s", first)
	}
	if !hasPair(wrap, "--tools", "") || !hasPair(wrap, "--max-turns", "1") || !hasPair(wrap, "--resume", "s-cap") ||
		!hasPair(wrap, "--model", "haiku") || calls[1].Stdin != wrapUpMessage {
		t.Errorf("wrap-up call %q stdin %q", wrap, calls[1].Stdin)
	}

	// A cap that keeps failing still ends as an error, not a loop.
	count2 := filepath.Join(t.TempDir(), "count")
	r, root, log = harness(t, "CHAT_FAKE_FIXTURES="+writeFixture(t, capFirst), "CHAT_FAKE_COUNT="+count2)
	_, err = r.Run(context.Background(), Request{Message: "x", Client: Claude, Root: root}, nil)
	if err == nil || !strings.Contains(err.Error(), "maximum number of turns") || len(readCalls(t, log)) != 2 {
		t.Fatalf("err %v calls %d", err, len(readCalls(t, log)))
	}

	// MaxTurns below zero sets no cap.
	r, root, log = harness(t, "CHAT_FAKE_FIXTURE="+fixture(t, "claude-first.jsonl"))
	r.MaxTurns = -1
	if _, err := r.Run(context.Background(), Request{Message: "x", Client: Claude, Root: root}, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(readCalls(t, log)[0].Args, " "), "--max-turns") {
		t.Error("cap set with MaxTurns -1")
	}
}

func hasPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

func TestTurnShare(t *testing.T) {
	usd := func(v float64) *float64 { return &v }
	now := Totals{Usage: Usage{InputTokens: 50, OutputTokens: 30}, USD: usd(0.5)}
	u, d := turnShare(now, Totals{Usage: Usage{InputTokens: 20, OutputTokens: 10}, USD: usd(0.2)})
	if u.InputTokens != 30 || u.OutputTokens != 20 || d == nil || *d < 0.2999 || *d > 0.3001 {
		t.Errorf("share %+v %v", u, *d)
	}
	// A report below the prior one means the client counted the turn on its own.
	u, d = turnShare(now, Totals{Usage: Usage{InputTokens: 80}, USD: usd(0.1)})
	if u != now.Usage || *d != 0.5 {
		t.Errorf("restarted share %+v %v", u, *d)
	}
	// Codex: no dollars.
	if _, d = turnShare(Totals{Usage: Usage{InputTokens: 5}}, Totals{}); d != nil {
		t.Errorf("usd %v", *d)
	}
}

func TestFastModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	if FastModel(Claude) != "sonnet" || FastModel(Codex) != "gpt-6-luna" {
		t.Fatalf("fast models %q %q", FastModel(Claude), FastModel(Codex))
	}
	os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-6-astra"},{"slug":"gpt-6-luna"}]}`), 0o644)
	if FastModel(Codex) != "gpt-6-luna" {
		t.Fatal("listed model refused")
	}
	os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-7"}]}`), 0o644)
	if FastModel(Codex) != "" {
		t.Fatal("a retired fast model should fall back to the client default")
	}
	os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(`not json`), 0o644)
	if FastModel(Codex) != "gpt-6-luna" {
		t.Fatal("an unreadable cache should not block the fast model")
	}
}

// Claude card agents get a five-minute prompt cache and no CLAUDE.md, each unless the user set it,
// and no thinking cap (the measured default); Codex gets none of these.
func TestClaudeEnv(t *testing.T) {
	t.Setenv("CLAUDE_CODE_PROMPT_CACHE_TTL", "")
	t.Setenv("MAX_THINKING_TOKENS", "")
	t.Setenv("CLAUDE_CODE_DISABLE_CLAUDE_MDS", "")
	r, root, log := harness(t, "CHAT_FAKE_FIXTURE="+fixture(t, "claude-first.jsonl"))
	if _, err := r.Run(context.Background(), Request{Message: "x", Client: Claude, Root: root, Model: FastModel(Claude)}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), Request{Message: "x", Client: Claude, Root: root}, nil); err != nil {
		t.Fatal(err)
	}
	calls := readCalls(t, log)
	for _, c := range calls {
		if c.Thinking != "" || c.TTL != "5m" || c.NoClaudeMD != "1" {
			t.Fatalf("claude env %+v", c)
		}
	}
	t.Setenv("CLAUDE_CODE_PROMPT_CACHE_TTL", "1h")
	if _, err := r.Run(context.Background(), Request{Message: "x", Client: Claude, Root: root}, nil); err != nil {
		t.Fatal(err)
	}
	if c := readCalls(t, log)[2]; c.TTL != "1h" || c.NoClaudeMD != "1" {
		t.Fatalf("the user's TTL was overridden: %+v", c)
	}
	t.Setenv("CLAUDE_CODE_PROMPT_CACHE_TTL", "")
	rc, root2, log2 := harness(t, "CHAT_FAKE_FIXTURE="+fixture(t, "codex-first.jsonl"))
	if _, err := rc.Run(context.Background(), Request{Message: "x", Client: Codex, Root: root2}, nil); err != nil {
		t.Fatal(err)
	}
	if c := readCalls(t, log2)[0]; c.Thinking != "" || c.TTL != "" || c.NoClaudeMD != "" {
		t.Fatalf("codex env %+v", c)
	}
}
