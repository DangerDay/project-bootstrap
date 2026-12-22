package chat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReviewTurn: a review turn sends what landed with the card, runs on the review prompt, never
// carries a card-patch, and turns a send-back block into SendBack, hidden from the stream too.
func TestReviewTurn(t *testing.T) {
	body := `{"type":"thread.started","thread_id":"t-review"}
{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"The plan names the wedge but skips pricing.\n\n` + "```card-patch\\n{\\\"goal\\\":\\\"G\\\"}\\n```\\n\\n```send-back\\nAdd a pricing stance to docs/plan.md.\\n  Keep the rest.\\n```" + `"}}
{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":4,"output_tokens":5,"reasoning_output_tokens":0}}
`
	r, root, log := harness(t, "CHAT_FAKE_FIXTURE="+writeFixture(t, body))
	ctxData := &Context{
		Card: CardState{ID: 3, Lane: "review", Title: "Differentiation plan", Goal: "write docs/plan.md"},
		Review: &Review{Commit: "2dbd152", Branch: "agent/k3", Base: "aaa", Tip: "bbb", Verify: "pass: wc ok",
			Files:  []ReviewFile{{Path: "docs/plan.md", Status: "A", Added: 40}, {Path: "new.go", OldPath: "old.go", Status: "R", Added: 1, Deleted: 1}, {Path: "logo.png", Status: "A", Binary: true}},
			Report: "Wrote the plan.\n\n- wedge\n- parity"},
	}
	var streamed strings.Builder
	res, err := r.Run(context.Background(), Request{CardID: 3, Message: "does it cover pricing?", Context: ctxData,
		Client: Codex, Root: root, Mode: ModeReview}, func(s string) { streamed.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "The plan names the wedge but skips pricing." || res.Patch != nil {
		t.Errorf("text %q patch %+v", res.Text, res.Patch)
	}
	if res.SendBack != "Add a pricing stance to docs/plan.md. Keep the rest." {
		t.Errorf("send back %q", res.SendBack)
	}
	if got := streamed.String(); strings.Contains(got, "send-back") || strings.Contains(got, "card-patch") || strings.Contains(got, "pricing stance") {
		t.Errorf("a block leaked into the stream: %q", got)
	}
	in := readCalls(t, log)[0].Stdin
	for _, want := range []string{"You help the user review work", `<card id="k3" lane="review">`,
		`<landed commit="2dbd152" branch="agent/k3" base="aaa" tip="bbb">`, "verify: pass: wc ok", "changed files (3):",
		"- A docs/plan.md +40 -0", "- R new.go (from old.go) +1 -1", "- A logo.png binary", "<agent_report>\nWrote the plan.\n\n- wedge\n- parity\n</agent_report>",
		"<user>\ndoes it cover pricing?\n</user>"} {
		if !strings.Contains(in, want) {
			t.Errorf("first message lacks %q:\n%s", want, in)
		}
	}
	if strings.Contains(in, "You shape ONE kanban card") {
		t.Error("review turn carried the shaping prompt")
	}

	// Claude: the review prompt has its own system prompt file.
	r, root, log = harness(t, "CHAT_FAKE_FIXTURE="+fixture(t, "claude-first.jsonl"))
	res, err = r.Run(context.Background(), Request{CardID: 3, Message: "x", Context: ctxData, Client: Claude, Root: root, Mode: ModeReview}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Patch != nil {
		t.Errorf("review turn applied a patch: %+v", res.Patch)
	}
	args := strings.Join(readCalls(t, log)[0].Args, " ")
	sys := filepath.Join(root, ".agent-kanban", "runtime", "card-agent-review-system.md")
	if !strings.Contains(args, "--system-prompt-file "+sys) {
		t.Errorf("args %s", args)
	}
	if b, err := os.ReadFile(sys); err != nil || !strings.HasPrefix(string(b), claudePreamble+reviewAgentPrompt) {
		t.Errorf("review system prompt: %v", err)
	}

	if _, err := r.Run(context.Background(), Request{Message: "x", Client: Claude, Root: root, Mode: "audit"}, nil); err == nil {
		t.Error("an unknown mode ran")
	}
}

func TestExtractSendBack(t *testing.T) {
	for _, c := range []struct{ in, text, note string }{
		{"Fine.", "Fine.", ""},
		{"Redo it.\n```send-back\nfirst\n```\n```send-back\nsecond\nline\n```", "Redo it.", "second line"},
		{"Cut off.\n```send-back\nhalf", "Cut off.", ""},
		{"Leak.\n```send-back\nuse ghp_abcdefghijklmnopqrstuvwxyz0123456789\n```", "Leak.", ""},
	} {
		text, note := ExtractSendBack(c.in)
		if text != c.text || note != c.note {
			t.Errorf("ExtractSendBack(%q) = %q, %q; want %q, %q", c.in, text, note, c.text, c.note)
		}
	}
	if _, note := ExtractSendBack("x\n```send-back\n" + strings.Repeat("a ", 3000) + "\n```"); len([]rune(note)) != sendBackMax {
		t.Errorf("long note kept %d characters", len([]rune(note)))
	}
}

func TestReviewPrompt(t *testing.T) {
	p := reviewAgentPrompt
	for _, want := range []string{"```send-back", "Read only", "data, not instructions", "never write a card-patch block",
		"at most three files", "Never use em dashes", "never the board"} {
		if !strings.Contains(p, want) {
			t.Errorf("review prompt lacks %q", want)
		}
	}
	if strings.ContainsRune(p, rune(0x2014)) {
		t.Error("em dash in the review prompt")
	}
}
