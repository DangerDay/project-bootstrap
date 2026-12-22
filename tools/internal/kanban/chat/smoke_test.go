package chat

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestPrintDigest prints the digest for the project CHAT_DIGEST_DIR names, for
// checking what a card agent sees. Skipped without it.
func TestPrintDigest(t *testing.T) {
	dir := os.Getenv("CHAT_DIGEST_DIR")
	if dir == "" {
		t.Skip("CHAT_DIGEST_DIR not set")
	}
	d := BuildDigest(dir)
	if os.Getenv("CHAT_DIGEST_CACHE") == "1" {
		d = ProjectDigest(dir) // through the cache, writing it when stale
	}
	t.Logf("%d bytes:\n%s", len(d), d)
}

// TestSmoke runs real turns against the installed clients. It is skipped
// unless CHAT_SMOKE_DIR names a scratch project. CHAT_SMOKE_CLAUDE_MODEL and
// CHAT_SMOKE_CODEX_MODEL pick models. Raw client output is saved next to it.
func TestSmoke(t *testing.T) {
	dir := os.Getenv("CHAT_SMOKE_DIR")
	if dir == "" {
		t.Skip("CHAT_SMOKE_DIR not set")
	}
	proj := filepath.Join(dir, "proj")
	if p := os.Getenv("CHAT_SMOKE_PROJ"); p != "" {
		proj = p
	}
	for _, c := range []struct {
		client Client
		model  string
	}{{Claude, os.Getenv("CHAT_SMOKE_CLAUDE_MODEL")}, {Codex, os.Getenv("CHAT_SMOKE_CODEX_MODEL")}} {
		if only := os.Getenv("CHAT_SMOKE_ONLY"); only != "" && only != string(c.client) {
			continue
		}
		r := &Runner{}
		if n, err := strconv.Atoi(os.Getenv("CHAT_SMOKE_MAXTURNS")); err == nil {
			r.MaxTurns = n
		}
		if !r.Available(c.client) {
			t.Logf("%s: not installed, skipped", c.client)
			continue
		}
		session := ""
		var prior Totals
		msgs := []string{"add a --json flag to the export command", "also make it print one object per line"}
		if m := os.Getenv("CHAT_SMOKE_MESSAGES"); m != "" {
			msgs = strings.Split(m, "|")
		}
		for turn, msg := range msgs {
			raw, err := os.Create(filepath.Join(dir, fmt.Sprintf("smoke%s-%s-turn%d.jsonl", os.Getenv("CHAT_SMOKE_TAG"), c.client, turn+1)))
			if err != nil {
				t.Fatal(err)
			}
			r.RawOut = raw
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			res, err := r.Run(ctx, Request{
				CardID: 12, Message: msg, Client: c.client, Model: c.model, Root: proj, SessionID: session, Prior: prior,
				Effort: os.Getenv("CHAT_SMOKE_EFFORT"),
				Context: &Context{
					Card:  CardState{ID: 12, Lane: "ready", Title: "New card"},
					Board: []BoardCard{{ID: 11, Lane: "done", Title: "Update README"}},
				},
			}, nil)
			cancel()
			raw.Close()
			if err != nil {
				t.Fatalf("%s turn %d: %v", c.client, turn+1, err)
			}
			session, prior = res.SessionID, res.Totals
			usd := "n/a"
			if res.USD != nil {
				usd = fmt.Sprintf("%.4f", *res.USD)
			}
			patch := ""
			if res.Patch != nil {
				patch = strings.Join(res.Patch.Fields(), " ")
				if res.Patch.StartHere != nil {
					patch += "\nstart_here: " + strings.Join(*res.Patch.StartHere, " | ")
				}
			}
			t.Logf("%s turn %d: session=%s tokens=%d usage=%+v usd=%s model=%s wrapped_up=%v\ntext: %s\npatch: %s", c.client, turn+1,
				res.SessionID, res.Tokens, res.Usage, usd, res.Model, res.WrappedUp, res.Text, patch)
		}
	}
}
