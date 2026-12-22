package server

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// landed adds a task, starts it, and lands it: with settings.review on it is in Review.
func landed(t *testing.T, st *store.Store, title string) int {
	t.Helper()
	cli := store.Actor{By: "cli"}
	v, err := st.Add(cli, store.NewTask{Title: title, Goal: "g", DoneWhen: []string{"d"}, Scope: []string{"src/"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Start(cli, v.Card.ID, store.AgentRef{Label: "x", Model: "haiku"}, ""); err != nil {
		t.Fatal(err)
	}
	if v, err = st.Land(cli, v.Card.ID, "abc1234"); err != nil || v.Lane != store.Review {
		t.Fatalf("land: %v %v", err, v)
	}
	return v.Card.ID
}

// TestReviewEndpoints: reviewed, reviewed-all, and send-back move cards out of Review with the
// usual card views and error shapes; the board view carries the review lane.
func TestReviewEndpoints(t *testing.T) {
	h := serve(t, nil, nil)
	a := landed(t, h.st, "a")
	b := landed(t, h.st, "b")
	c := landed(t, h.st, "c")

	board := h.want(h.call("GET", "/api/board", nil), 200).json(t)
	lanes := board["lanes"].(map[string]any)
	if review, _ := lanes["review"].([]any); len(review) != 3 || board["settings"].(map[string]any)["review"] != true {
		t.Fatalf("board review lane %v, settings %v", lanes["review"], board["settings"])
	}

	m := h.want(h.call("POST", "/api/cards/"+strconv.Itoa(a)+"/reviewed", map[string]any{}), 200).json(t)
	if m["lane"] != "done" || m["index"] != float64(0) || m["outcome"] != "landed" {
		t.Fatalf("reviewed: %v", m)
	}
	if r := h.call("POST", "/api/cards/"+strconv.Itoa(a)+"/reviewed", nil); r.status != 422 || r.code(t) != "invalid" {
		t.Fatalf("reviewed twice: %d %s", r.status, r.body)
	}
	h.want(h.call("POST", "/api/cards/999/reviewed", nil), 404)
	if r := h.call("POST", "/api/cards/"+strconv.Itoa(b)+"/reviewed", map[string]any{"x": 1}); r.code(t) != "bad_request" {
		t.Fatalf("unknown key: %s", r.body)
	}

	m = h.want(h.call("POST", "/api/cards/"+strconv.Itoa(b)+"/send-back", map[string]any{"note": "fails on Windows", "ready": true}), 201).json(t)
	if m["lane"] != "ready" || m["why"] != "fails on Windows" || m["reopened_from"] != float64(b) || m["title"] != "b" || len(m["badges"].([]any)) != 0 {
		t.Fatalf("send back: %v", m)
	}
	if v, _ := h.st.Get(b); v.Lane != store.Done {
		t.Fatalf("sent-back original in %s", v.Lane)
	}
	if r := h.call("POST", "/api/cards/"+strconv.Itoa(b)+"/send-back", map[string]any{"note": "x"}); r.status != 422 {
		t.Fatalf("send back from done: %d %s", r.status, r.body)
	}
	if r := h.call("POST", "/api/cards/"+strconv.Itoa(c)+"/send-back", map[string]any{"ready": "yes"}); r.code(t) != "bad_request" {
		t.Fatalf("bad ready: %s", r.body)
	}

	d := landed(t, h.st, "d")
	m = h.want(h.call("POST", "/api/review/reviewed-all", nil), 200).json(t)
	if ids, _ := m["reviewed"].([]any); len(ids) != 2 || ids[0] != float64(d) || ids[1] != float64(c) {
		t.Fatalf("reviewed-all: %v", m)
	}
	if m = h.want(h.call("POST", "/api/review/reviewed-all", map[string]any{}), 200).json(t); len(m["reviewed"].([]any)) != 0 {
		t.Fatalf("reviewed-all on an empty review: %v", m)
	}
}

// TestSettingsReview: PATCH settings turns review off and on; a settings object without the key
// (a page from before schema 3) keeps the board's value.
func TestSettingsReview(t *testing.T) {
	h := serve(t, nil, nil)
	sn, _ := h.st.Snapshot()
	set := sn.Board.Settings
	set.Review = false
	if m := h.want(h.call("PATCH", "/api/settings", map[string]any{"settings": set}), 200).json(t); m["settings"].(map[string]any)["review"] != false {
		t.Fatalf("review off: %v", m)
	}
	old := map[string]any{"card_agent": map[string]any{"client": "auto", "model": "fast"}, "notifications_asked": false,
		"cats": map[string]any{"enabled": true, "calm": false, "sound": false}}
	if m := h.want(h.call("PATCH", "/api/settings", map[string]any{"settings": old}), 200).json(t); m["settings"].(map[string]any)["review"] != false {
		t.Fatalf("settings without review changed it: %v", m)
	}
	cli := store.Actor{By: "cli"}
	v, _ := h.st.Add(cli, store.NewTask{Title: "x", Goal: "g", DoneWhen: []string{"d"}})
	h.st.Start(cli, v.Card.ID, store.AgentRef{Label: "x", Model: "haiku"}, "")
	if v, err := h.st.Land(cli, v.Card.ID, "abc1234"); err != nil || v.Lane != store.Done {
		t.Fatalf("with review off, landing went to %v (%v)", v, err)
	}
	old["review"] = true
	if m := h.want(h.call("PATCH", "/api/settings", map[string]any{"settings": old}), 200).json(t); m["settings"].(map[string]any)["review"] != true {
		t.Fatalf("review on: %v", m)
	}
}

// TestPollerReviewSummary: the git poller's landing into Review records what the branch brought
// into main, and GET /api/board serves it where the page reads it, server.git[id], next to the
// card's kept verify result. Both survive a server restart and go when the card is reviewed.
func TestPollerReviewSummary(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	gitT(t, repo, "config", "core.autocrlf", "false")
	writeT(t, filepath.Join(repo, "README.md"), "hello\n")
	st, _, err := store.Init(repo, store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "base")
	id := addTask(t, st, "Feature", false)
	startTask(t, st, id, "agent/k1")
	if err := st.Note(store.Actor{By: "hook"}, id, "go test ./... ok", "pass"); err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "checkout", "-q", "-b", "agent/k1")
	for i, files := range [][]string{{"src/a.js"}, {"src/b.js", "src/c.js"}} {
		for _, p := range files {
			writeT(t, filepath.Join(repo, filepath.FromSlash(p)), "work\n")
		}
		gitT(t, repo, append([]string{"add", "--"}, files...)...)
		gitT(t, repo, "commit", "-q", "-m", "work "+strconv.Itoa(i))
	}
	gitT(t, repo, "checkout", "-q", "main")

	h := serve(t, st, nil)
	eventually(t, "the poller sees the branch ahead", func() bool {
		g, _ := h.want(h.call("GET", "/api/board", nil), 200).json(t)["server"].(map[string]any)["git"].(map[string]any)["1"].(map[string]any)
		return g != nil && g["ahead"] == float64(2)
	})
	gitT(t, repo, "merge", "-q", "--no-ff", "-m", "Merge agent/k1", "agent/k1")
	want := map[string]any{"branch": "agent/k1", "ahead": float64(2), "files_changed": float64(3), "merged": true}
	check := func(h *harness) {
		t.Helper()
		b := h.want(h.call("GET", "/api/board", nil), 200).json(t)
		review := b["lanes"].(map[string]any)["review"].([]any)
		if len(review) != 1 {
			t.Fatalf("review lane %v", review)
		}
		verify, _ := review[0].(map[string]any)["live"].(map[string]any)["verify"].(map[string]any)
		if verify == nil || verify["status"] != "pass" || verify["text"] != "go test ./... ok" {
			t.Fatalf("review card verify %v", verify)
		}
		g, _ := b["server"].(map[string]any)["git"].(map[string]any)["1"].(map[string]any)
		for k, v := range want {
			if g[k] != v {
				t.Fatalf("server.git[1] = %v, want %v", g, want)
			}
		}
	}
	eventually(t, "the poller lands the card and records its summary", func() bool {
		lc := st.PeekLive().Cards["1"]
		return lc != nil && lc.Git != nil
	})
	check(h)

	// A restart keeps both: they live in runtime/live.json.
	h.cancel()
	if err := h.wait(10 * time.Second); err != nil {
		t.Fatalf("serve: %v", err)
	}
	h2 := serve(t, st, nil)
	check(h2)

	h2.want(h2.call("POST", "/api/cards/1/reviewed", nil), 200)
	b := h2.want(h2.call("GET", "/api/board", nil), 200).json(t)
	if g := b["server"].(map[string]any)["git"].(map[string]any)["1"]; g != nil {
		t.Fatalf("server.git[1] after reviewed: %v", g)
	}
}
