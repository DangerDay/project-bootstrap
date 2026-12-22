package server

import (
	"context"
	"net/url"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/chat"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// TestCardActivity: GET activity is the card's log, oldest first, cut to the newest limit.
func TestCardActivity(t *testing.T) {
	h := serve(t, nil, nil)
	id := addTask(t, h.st, "Work", false)
	empty := addTask(t, h.st, "Quiet", false)
	if err := h.st.AppendActivity(id,
		store.ActivityEntry{At: "2026-10-02T14:00:05.000Z", Agent: "claude:a1", Kind: store.ActivityTool, Tool: "Bash", Target: "go test"},
		store.ActivityEntry{At: "2026-10-02T14:00:01.000Z", Agent: "claude:a1", Kind: store.ActivitySaid, Text: "Looking at the parser."},
		store.ActivityEntry{At: "2026-10-02T14:00:09.000Z", Agent: "claude:a1", Kind: store.ActivityReport, Text: "Done.\n\n- fixed"},
		store.ActivityEntry{At: "2026-10-02T14:00:09.000Z", Agent: "claude:a1", Kind: store.ActivityStopped, Tokens: 1234},
	); err != nil {
		t.Fatal(err)
	}
	path := "/api/cards/" + strconv.Itoa(id) + "/activity"
	items := h.want(h.call("GET", path, nil), 200).json(t)["items"].([]any)
	var kinds []string
	for _, it := range items {
		kinds = append(kinds, it.(map[string]any)["kind"].(string))
	}
	if strings.Join(kinds, ",") != "said,tool,report,stopped" {
		t.Fatalf("order %v", kinds)
	}
	tool := items[1].(map[string]any)
	if tool["tool"] != "Bash" || tool["target"] != "go test" || tool["agent"] != "claude:a1" || tool["text"] != nil {
		t.Fatalf("tool entry %v", tool)
	}
	if stop := items[3].(map[string]any); stop["tokens"] != float64(1234) || stop["text"] != nil {
		t.Fatalf("stopped entry %v", stop)
	}
	if last := h.want(h.call("GET", path+"?limit=2", nil), 200).json(t)["items"].([]any); len(last) != 2 || last[0].(map[string]any)["kind"] != "report" {
		t.Fatalf("limit 2: %v", last)
	}
	for _, q := range []string{"0", "501", "x"} {
		h.want(h.call("GET", path+"?limit="+q, nil), 400)
	}
	if m := h.want(h.call("GET", "/api/cards/"+strconv.Itoa(empty)+"/activity", nil), 200); strings.TrimSpace(string(m.body)) != `{"items":[]}` {
		t.Fatalf("no log: %s", m.body)
	}
	h.want(h.call("GET", "/api/cards/999/activity", nil), 404)
}

// changesRepo is a repository holding a board, with card 1 landed from branch agent/k1 (merged
// with a merge commit) and its summary recorded, before any server runs. It returns the repo,
// the store, main's tip before the merge, and the landed tip.
func changesRepo(t *testing.T) (repo string, st *store.Store, pre, tip string) {
	t.Helper()
	repo = t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	gitT(t, repo, "config", "core.autocrlf", "false")
	writeT(t, filepath.Join(repo, "README.md"), "hello\n")
	writeT(t, filepath.Join(repo, "old.txt"), "same words\nin a file that moves\n")
	writeT(t, filepath.Join(repo, "del.txt"), "gone\n")
	st, _, err := store.Init(repo, store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "base")
	id := addTask(t, st, "Plan", false)
	startTask(t, st, id, "agent/k1")
	gitT(t, repo, "checkout", "-q", "-b", "agent/k1")
	writeT(t, filepath.Join(repo, "README.md"), "hello\nmore\nlines\n")
	writeT(t, filepath.Join(repo, "docs", "plan.md"), "# Plan\n\n- wedge\n")
	writeT(t, filepath.Join(repo, "bin.dat"), "a\x00b\x00c")
	gitT(t, repo, "rm", "-q", "del.txt")
	gitT(t, repo, "mv", "old.txt", "new.txt")
	gitT(t, repo, "add", "-A") // the board's own files come along: never listed
	gitT(t, repo, "commit", "-q", "-m", "plan")
	tip = gitT(t, repo, "rev-parse", "HEAD")
	gitT(t, repo, "checkout", "-q", "main")
	pre = gitT(t, repo, "rev-parse", "HEAD")
	gitT(t, repo, "merge", "-q", "--no-ff", "-m", "Merge agent/k1", "agent/k1")
	if v, err := st.Land(cli, id, tip); err != nil || v.Lane != store.Review {
		t.Fatalf("land: %v", err)
	}
	if err := st.RecordLanding(store.Actor{By: "git"}, id, store.GitSummary{Branch: "agent/k1", Ahead: 1, FilesChanged: 5, Base: pre, Tip: tip}); err != nil {
		t.Fatal(err)
	}
	return repo, st, pre, tip
}

// TestChanges: a Review card's changed files with status and line counts, and one file's diff or
// content at the tip; only files the landing changed can be read.
func TestChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	repo, st, pre, tip := changesRepo(t)
	notLanded := addTask(t, st, "Not yet", false)
	h := serve(t, st, nil)

	m := h.want(h.call("GET", "/api/cards/1/changes", nil), 200).json(t)
	if m["base"] != pre || m["tip"] != tip || m["truncated"] != false {
		t.Fatalf("range %v %v %v, want %s %s", m["base"], m["tip"], m["truncated"], pre, tip)
	}
	files := map[string]map[string]any{}
	for _, f := range m["files"].([]any) {
		f := f.(map[string]any)
		files[f["path"].(string)] = f
	}
	want := map[string]string{"README.md": "M +2 -0", "docs/plan.md": "A +3 -0", "del.txt": "D +0 -1", "new.txt": "R +0 -0", "bin.dat": "A binary"}
	if len(files) != len(want) {
		t.Fatalf("files %v", m["files"])
	}
	for p, w := range want {
		f := files[p]
		got := ""
		if f != nil {
			got = f["status"].(string) + " +" + strconv.Itoa(int(f["added"].(float64))) + " -" + strconv.Itoa(int(f["deleted"].(float64)))
			if f["binary"] == true {
				got = f["status"].(string) + " binary"
			}
		}
		if got != w {
			t.Errorf("%s: %q, want %q", p, got, w)
		}
	}
	if files["new.txt"]["old_path"] != "old.txt" || files["README.md"]["old_path"] != nil {
		t.Errorf("old_path: %v %v", files["new.txt"], files["README.md"])
	}

	get := func(path, view string) resp {
		return h.call("GET", "/api/cards/1/changes/file?path="+url.QueryEscape(path)+"&view="+view, nil)
	}
	if f := h.want(get("docs/plan.md", "file"), 200).json(t); f["text"] != "# Plan\n\n- wedge\n" || f["view"] != "file" || f["binary"] != false {
		t.Fatalf("file view %v", f)
	}
	if f := h.want(get("docs/plan.md", ""), 200).json(t); f["view"] != "diff" || !strings.Contains(f["text"].(string), "+# Plan") {
		t.Fatalf("default diff %v", f)
	}
	if f := h.want(get("del.txt", "diff"), 200).json(t); !strings.Contains(f["text"].(string), "-gone") {
		t.Fatalf("deleted diff %v", f)
	}
	h.want(get("del.txt", "file"), 404)
	if f := h.want(get("new.txt", "diff"), 200).json(t); !strings.Contains(f["text"].(string), "rename from old.txt") {
		t.Fatalf("rename diff %v", f)
	}
	if f := h.want(get("bin.dat", "file"), 200).json(t); f["binary"] != true || f["text"] != "" {
		t.Fatalf("binary %v", f)
	}
	h.want(get("src/elsewhere.go", "file"), 404)
	h.want(get(".agent-kanban/board.json", "file"), 404)
	h.want(get("README.md", "raw"), 400)
	h.want(h.call("GET", "/api/cards/1/changes/file?view=file", nil), 400)
	if r := h.call("GET", "/api/cards/"+strconv.Itoa(notLanded)+"/changes", nil); r.status != 409 || r.code(t) != "not_landed" {
		t.Fatalf("not landed: %d %s", r.status, r.body)
	}
	h.want(h.call("GET", "/api/cards/999/changes", nil), 404)

	// No base in the summary: tip~ahead, else tip^. A commit git does not have: 503.
	gitT(t, repo, "checkout", "-q", "-b", "agent/k2")
	for i, p := range []string{"a.txt", "b.txt"} {
		writeT(t, filepath.Join(repo, p), "x\n")
		gitT(t, repo, "add", "--", p)
		gitT(t, repo, "commit", "-q", "-m", "k2 "+strconv.Itoa(i))
	}
	tip2 := gitT(t, repo, "rev-parse", "HEAD")
	gitT(t, repo, "checkout", "-q", "main")
	gitT(t, repo, "merge", "-q", "--ff-only", "agent/k2")
	k2 := addTask(t, st, "Two", false)
	startTask(t, st, k2, "")
	if _, err := st.Land(cli, k2, tip2); err != nil {
		t.Fatal(err)
	}
	paths := func(id int) string {
		var out []string
		for _, f := range h.want(h.call("GET", "/api/cards/"+strconv.Itoa(id)+"/changes", nil), 200).json(t)["files"].([]any) {
			out = append(out, f.(map[string]any)["path"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := paths(k2); got != "b.txt" {
		t.Fatalf("tip^ fallback: %s", got)
	}
	if err := st.RecordLanding(store.Actor{By: "git"}, k2, store.GitSummary{Ahead: 2, FilesChanged: 2}); err != nil {
		t.Fatal(err)
	}
	if got := paths(k2); got != "a.txt,b.txt" {
		t.Fatalf("tip~ahead fallback: %s", got)
	}
	k3 := addTask(t, st, "Three", false)
	startTask(t, st, k3, "")
	st.Land(cli, k3, "abc1234")
	if r := h.call("GET", "/api/cards/"+strconv.Itoa(k3)+"/changes", nil); r.status != 503 || r.code(t) != "git" {
		t.Fatalf("unknown commit: %d %s", r.status, r.body)
	}
}

// TestReviewChat: a message on a Review card runs a review mode turn in its own session, with what
// landed and the agent's report in its context; the reply keeps its send-back note and never
// changes the card.
func TestReviewChat(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	_, st, _, tip := changesRepo(t)
	if err := st.AppendActivity(1, store.ActivityEntry{At: "2026-10-02T14:00:09.000Z", Agent: "claude:a1", Kind: store.ActivityReport, Text: "Wrote docs/plan.md."}); err != nil {
		t.Fatal(err)
	}
	// An earlier shaping session on the card: review does not resume it.
	if err := st.WriteRuntime(chatFile(1), chatSession{Schema: chatSessionSchema, Card: 1, Client: "claude", SessionID: "s-shape"}); err != nil {
		t.Fatal(err)
	}
	h := serve(t, st, nil)
	before, _ := st.Get(1)
	h.runner.set(func(ctx context.Context, req chat.Request, onDelta func(string)) (*chat.Result, error) {
		res := reply("It skips pricing.\n```card-patch\n{\"goal\": \"changed\"}\n```", "s-review")
		res.SendBack = "Add a pricing stance."
		return res, nil
	})
	h.want(h.call("POST", "/api/cards/1/chat", map[string]any{"text": "does it cover pricing?"}), 202)
	_, msgs := h.settled(1, 2)
	bot := msgs[1]
	if bot["text"] != "It skips pricing." || bot["send_back"] != "Add a pricing stance." || bot["patch"] != nil {
		t.Fatalf("reply %v", bot)
	}
	req := h.runner.requests()[0]
	rv := req.Context.Review
	if req.Mode != chat.ModeReview || req.SessionID != "" || req.Context.Card.Lane != "review" || rv == nil ||
		rv.Tip != tip || rv.Report != "Wrote docs/plan.md." || len(rv.Files) != 5 || rv.Commit != tip {
		t.Fatalf("request mode %q session %q review %+v", req.Mode, req.SessionID, rv)
	}
	if v, _ := st.Get(1); v.Card.Goal != before.Card.Goal {
		t.Fatalf("review changed the card: %q", v.Card.Goal)
	}
	var sess chatSession
	if err := st.ReadRuntime(chatFile(1), &sess); err != nil || sess.Mode != "review" || sess.SessionID != "s-review" {
		t.Fatalf("session %+v %v", sess, err)
	}
	// The next review turn resumes the review session.
	h.want(h.call("POST", "/api/cards/1/chat", map[string]any{"text": "and the wedge?"}), 202)
	h.settled(1, 4)
	if reqs := h.runner.requests(); len(reqs) != 2 || reqs[1].SessionID != "s-review" || reqs[1].Mode != chat.ModeReview {
		t.Fatalf("second turn %+v", reqs[len(reqs)-1])
	}
}
