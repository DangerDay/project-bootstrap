package hooks

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// splitScans reads path's lines in two scans split after each line boundary in turn, and once in
// one scan; every way must give total tokens and the messages, in order.
func splitScans(t *testing.T, fixture string, total int64, msgs []string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "t.jsonl")
	lines := bytes.SplitAfter(data, []byte("\n"))
	for k := 0; k <= len(lines); k++ {
		writeFile(t, p, string(bytes.Join(lines[:k], nil)))
		first, ok := scanTranscript(p, store.TranscriptTally{})
		if !ok {
			t.Fatalf("split %d: first scan failed", k)
		}
		writeFile(t, p, string(data))
		second, ok := scanTranscript(p, first.tally)
		if !ok {
			t.Fatalf("split %d: second scan failed", k)
		}
		if got := second.tally.Total(); got != total {
			t.Errorf("%s split after %d lines: %d tokens, want %d", fixture, k, got, total)
		}
		var got []string
		for _, m := range append(first.msgs, second.msgs...) {
			got = append(got, m.text)
		}
		if strings.Join(got, "|") != strings.Join(msgs, "|") {
			t.Errorf("%s split after %d lines: messages %q, want %q", fixture, k, got, msgs)
		}
		if second.tally.Off != int64(len(data)) {
			t.Errorf("%s split after %d lines: offset %d, want %d", fixture, k, second.tally.Off, len(data))
		}
	}
}

// TestTranscriptTally: reading a transcript in pieces gives what reading it whole does, the same
// as claudeTokens and codexTokens; a line still being written waits; a shorter file starts over.
func TestTranscriptTally(t *testing.T) {
	want, _ := claudeTokens(filepath.Join("testdata", "claude-agent-transcript.jsonl"))
	splitScans(t, "claude-agent-transcript.jsonl", want, []string{"Done. VERIFY: pass node --test: 4 passed"})
	codexWant, _ := codexTokens(filepath.Join("testdata", "codex-child-rollout-tokens.jsonl"))
	splitScans(t, "codex-child-rollout-tokens.jsonl", codexWant, []string{"VERIFY: pass node --test: 4 passed"})

	p := filepath.Join(t.TempDir(), "t.jsonl")
	writeFile(t, p, `{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":1,"output_tokens":2}}}`+"\n"+`{"type":"assist`)
	res, _ := scanTranscript(p, store.TranscriptTally{})
	if res.tally.Off != int64(strings.Index(readText(t, p), "\n")+1) || len(res.msgs) != 1 || res.tally.Total() != 3 {
		t.Fatalf("partial last line: %+v", res)
	}
	// Replaced by a shorter file: read again from the top.
	writeFile(t, p, `{"type":"assistant","message":{"id":"m9","usage":{"input_tokens":5,"output_tokens":5}}}`+"\n")
	if res, _ = scanTranscript(p, store.TranscriptTally{Path: p, Off: 1 << 20, Sum: 999}); res.tally.Total() != 10 {
		t.Fatalf("restart: %+v", res.tally)
	}
	// One line past the read window (a huge tool result) is skipped, not read forever.
	writeFile(t, p, strings.Repeat("x", scanMax+10))
	if res, _ = scanTranscript(p, store.TranscriptTally{}); res.tally.Off != scanMax {
		t.Fatalf("huge line: offset %d", res.tally.Off)
	}
	if _, ok := scanTranscript(filepath.Join(t.TempDir(), "missing.jsonl"), store.TranscriptTally{}); ok {
		t.Fatal("a missing transcript scanned")
	}
}

func readText(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestSayLine: an agent's message as one plain line: code and headings dropped, markdown marks
// stripped, lines ended as sentences, cut at a word; a message with a secret is never shown. A
// report keeps its lines.
func TestSayLine(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"## Summary\n\n- Fixed **parseDate** in `src/date.go`\n- Added a test\n\n```go\nfunc x() {}\n```\nDone.",
			"Fixed parseDate in src/date.go. Added a test. Done."},
		{"> quoted\n1. one\n2) two\nsee [the docs](https://x.example/a) now", "quoted. one. two. see the docs now"},
		{"Running the tests now, then the race check:\n\n```\ngo test ./...\n```", "Running the tests now, then the race check:"},
		{"Found it:\nthe guard treats '' as epoch", "Found it: the guard treats '' as epoch"},
		{"## Done", "Done"},
		{"```\nonly code\n```", ""},
		{"token ghp_abcdefghijklmnopqrstuvwxyz0123456789 here", ""},
		{"  \n ", ""},
	} {
		if got := sayLine(c.in, saidMax); got != c.want {
			t.Errorf("sayLine(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	long := sayLine(strings.Repeat("word ", 200), saidMax)
	if n := utf8.RuneCountInString(long); n > saidMax || !strings.HasSuffix(long, "word…") {
		t.Errorf("long: %d runes, %q", n, long)
	}
	if got := reportText("## Done\r\n\r\n\r\n\r\n- a\n- b\x07"); got != "## Done\n\n- a\n- b" {
		t.Errorf("report %q", got)
	}
	if reportText("key: sk-ant-api03-abcdefghijklmnopqrstuvwx") != "" {
		t.Error("report with a secret kept")
	}
	if n := utf8.RuneCountInString(reportText(strings.Repeat("line of text\n", 1000))); n > reportMax {
		t.Errorf("report %d runes", n)
	}
}

// TestAgentWordsAndActivityLog: post-tool-use logs every mapped tool call, and on its write
// (at most every 10 s) reads what the agent said and its tokens so far, for the card and the
// agent.activity event; subagent-stop logs the report and the stop. Views never carry the tally.
func TestAgentWordsAndActivityLog(t *testing.T) {
	b := newBoard(t)
	id := b.task("Fix login", "k1-fix-login-sonnet", "claude")
	tp := b.meta("orch", "a1", map[string]any{"name": "k1-fix-login-sonnet", "model": "sonnet"})
	agentTP := filepath.Join(strings.TrimSuffix(tp, ".jsonl"), "subagents", "agent-a1.jsonl")
	data, _ := os.ReadFile(filepath.Join("testdata", "claude-agent-transcript.jsonl"))
	lines := bytes.SplitAfter(data, []byte("\n"))
	writeFile(t, agentTP, string(bytes.Join(lines[:4], nil))) // no text yet
	base := map[string]any{"session_id": "orch", "transcript_path": tp, "cwd": b.root, "agent_id": "a1"}
	tool := func(name, cmd string) map[string]any {
		m := map[string]any{"tool_name": name, "tool_input": map[string]any{"command": cmd}}
		for k, v := range base {
			m[k] = v
		}
		return m
	}
	b.now = t0.Add(10 * time.Second)
	b.hook("SubagentStart", "claude", base)
	b.now = t0.Add(15 * time.Second)
	b.hook("PostToolUse", "claude", tool("Bash", "go test ./..."))
	b.now = t0.Add(21 * time.Second)
	b.hook("PostToolUse", "claude", tool("Bash", "go vet ./..."))
	acts := b.events("agent.activity")
	if len(acts) != 1 || !strings.Contains(string(acts[0].Data), `"run_tokens":45118`) || !strings.Contains(string(acts[0].Data), `"said":""`) {
		t.Fatalf("first write: %s", acts[0].Data)
	}
	// The agent writes a message; a call inside 10 s only logs the tool, the next write reads it.
	writeFile(t, agentTP, string(data))
	b.now = t0.Add(28 * time.Second)
	b.hook("PostToolUse", "claude", tool("Bash", "git status"))
	if a := b.agent("claude:a1"); a.Said != "" || a.RunTokens != 45118 {
		t.Fatalf("throttled call read the transcript: %+v", a)
	}
	b.now = t0.Add(32 * time.Second)
	b.hook("PostToolUse", "claude", tool("Bash", "git commit -m x"))
	a := b.agent("claude:a1")
	if a.Said != "Done. VERIFY: pass node --test: 4 passed" || a.SaidAt != "2026-10-02T14:00:20.000Z" || a.RunTokens != 95442 || a.Tally == nil {
		t.Fatalf("agent after the message: %+v", a)
	}
	acts = b.events("agent.activity")
	if len(acts) != 2 || !strings.Contains(string(acts[1].Data), `"said":"Done. VERIFY: pass node --test: 4 passed"`) ||
		!strings.Contains(string(acts[1].Data), `"said_at":"2026-10-02T14:00:20.000Z"`) || !strings.Contains(string(acts[1].Data), `"run_tokens":95442`) {
		t.Fatalf("activity %s", acts[len(acts)-1].Data)
	}
	v, _ := b.store().Get(id)
	if av := v.Live.Agents[0]; av.Said != a.Said || av.RunTokens != 95442 || av.SaidAt != a.SaidAt {
		t.Fatalf("card view agent %+v", av)
	}
	viewJSON, _ := json.Marshal(v)
	for _, ev := range b.events("") {
		if bytes.Contains(ev.Data, []byte(`"tally"`)) {
			t.Fatalf("%s carries the tally: %s", ev.Type, ev.Data)
		}
	}
	if bytes.Contains(viewJSON, []byte(`"tally"`)) {
		t.Fatal("the card view carries the tally")
	}

	// A final message only the stop sees: logged as the report, not again as said.
	final := "All done.\n\n- login fixed\n- VERIFY: pass go test ./... ok"
	more, _ := json.Marshal(map[string]any{"type": "assistant", "timestamp": "2026-10-02T14:00:40.000Z", "message": map[string]any{"id": "msg_01CCC",
		"content": []any{map[string]any{"type": "text", "text": final}},
		"usage":   map[string]any{"input_tokens": 1, "output_tokens": 10, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 100}}})
	writeFile(t, agentTP, string(data)+string(more)+"\n")
	stop := map[string]any{"hook_event_name": "SubagentStop", "agent_transcript_path": agentTP, "last_assistant_message": final}
	for k, v := range base {
		stop[k] = v
	}
	b.now = t0.Add(time.Minute)
	b.hook("SubagentStop", "claude", stop)
	if a := b.agent("claude:a1"); a.Said != "All done. login fixed. VERIFY: pass go test ./... ok" || a.Tokens != 95553 || a.RunTokens != 95553 {
		t.Fatalf("stopped agent %+v", a)
	}
	log, err := b.store().ReadActivity(id)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range log {
		k := e.Kind
		switch e.Kind {
		case store.ActivityTool:
			k += ":" + e.Target
		case store.ActivitySaid:
			k += ":" + e.Text
		case store.ActivityStopped:
			k += ":" + strconv.FormatInt(e.Tokens, 10)
		}
		kinds = append(kinds, k)
	}
	want := []string{"tool:go test", "said:Done. VERIFY: pass node --test: 4 passed", "tool:go vet", "tool:git status",
		"tool:git commit", "report", "stopped:95553"}
	if strings.Join(kinds, "|") != strings.Join(want, "|") {
		t.Fatalf("activity log\n got %q\nwant %q", kinds, want)
	}
	if log[5].Text != final || log[0].Agent != "claude:a1" {
		t.Fatalf("report %+v", log[5])
	}
}

// TestUnmappedAgentKeepsItsLines: an agent no card claims yet logs nothing and leaves its
// transcript unread, so its card's log gets the lines once it maps.
func TestUnmappedAgentKeepsItsLines(t *testing.T) {
	b := newBoard(t)
	b.task("One", "k1-one-sonnet", "claude")
	b.task("Two", "k2-two-sonnet", "claude")
	tp := filepath.Join(b.root, "transcripts", "orch.jsonl")
	agentTP := filepath.Join(strings.TrimSuffix(tp, ".jsonl"), "subagents", "agent-q1.jsonl")
	data, _ := os.ReadFile(filepath.Join("testdata", "claude-agent-transcript.jsonl"))
	writeFile(t, agentTP, string(data))
	payload := map[string]any{"session_id": "orch", "transcript_path": tp, "cwd": b.root, "agent_id": "q1", "tool_name": "Read"}
	b.hook("SubagentStart", "claude", payload)
	b.now = t0.Add(5 * time.Second)
	b.hook("PostToolUse", "claude", payload)
	if a := b.agent("claude:q1"); a.Card != 0 || a.Tally != nil || a.Said != "" {
		t.Fatalf("unmapped agent read its transcript: %+v", a)
	}
	b.meta("orch", "q1", map[string]any{"name": "k2-two-sonnet"})
	b.now = t0.Add(8 * time.Second)
	b.hook("PostToolUse", "claude", payload)
	if a := b.agent("claude:q1"); a.Card != 2 || a.Said == "" || a.RunTokens != 95442 {
		t.Fatalf("mapped agent %+v", a)
	}
	log, _ := b.store().ReadActivity(2)
	if len(log) != 2 || log[0].Kind != store.ActivityTool || log[1].Kind != store.ActivitySaid {
		t.Fatalf("k2 log %+v", log)
	}
	if l, _ := b.store().ReadActivity(1); len(l) != 0 {
		t.Fatalf("k1 log %+v", l)
	}
}

// BenchmarkScanWindow: one full read window (4 MiB of real transcript lines), the most a tool
// call's hook ever reads.
func BenchmarkScanWindow(b *testing.B) {
	data, err := os.ReadFile(filepath.Join("testdata", "claude-agent-transcript.jsonl"))
	if err != nil {
		b.Fatal(err)
	}
	p := filepath.Join(b.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, bytes.Repeat(data, scanMax/len(data)), 0o644); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if res, ok := scanTranscript(p, store.TranscriptTally{}); !ok || res.tally.Off == 0 {
			b.Fatal("nothing read")
		}
	}
}
