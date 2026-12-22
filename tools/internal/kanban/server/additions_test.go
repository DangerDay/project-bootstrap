package server

import (
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

func TestCommitTemplate(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/acme/app.git":                    "https://github.com/acme/app/commit/{sha}",
		"https://github.com/acme/app":                        "https://github.com/acme/app/commit/{sha}",
		"https://user:ghp_secret123@github.com/acme/app.git": "https://github.com/acme/app/commit/{sha}",
		"git@github.com:acme/app.git":                        "https://github.com/acme/app/commit/{sha}",
		"ssh://git@github.com/acme/app.git":                  "https://github.com/acme/app/commit/{sha}",
		"ssh://git@ssh.github.com:443/acme/app.git":          "https://github.com/acme/app/commit/{sha}",
		"https://github.example.com/team/app.git":            "https://github.example.com/team/app/commit/{sha}",
		"https://gitlab.com/group/sub/app.git":               "https://gitlab.com/group/sub/app/-/commit/{sha}",
		"git@gitlab.com:group/app.git":                       "https://gitlab.com/group/app/-/commit/{sha}",
		"https://gitlab.example.com:8443/g/app.git":          "https://gitlab.example.com:8443/g/app/-/commit/{sha}",
		"ssh://git@gitlab.example.com:2222/g/app.git":        "https://gitlab.example.com/g/app/-/commit/{sha}",
		"https://bitbucket.org/team/app.git":                 "https://bitbucket.org/team/app/commits/{sha}",
		"git@bitbucket.org:team/app.git":                     "https://bitbucket.org/team/app/commits/{sha}",
		"http://github.local/acme/app":                       "http://github.local/acme/app/commit/{sha}",
		"https://dev.azure.com/org/project/_git/app":         "",
		"https://example.com/acme/app.git":                   "",
		"git@github.com:app.git":                             "",
		`C:\code\app`:                                        "",
		"../app":                                             "",
		"/srv/git/app.git":                                   "",
		"file:///srv/git/app.git":                            "",
		"https://github.com/acme/<script>.git":               "",
		"https://github.com/acme/../app":                     "",
		"":                                                   "",
	} {
		if got := commitTemplate(remote); got != want {
			t.Errorf("commitTemplate(%q) = %q, want %q", remote, got, want)
		}
	}
}

func TestBoardCommitURLAndLeftoverPaths(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	repo := t.TempDir()
	gitT(t, repo, "init", "-q", "-b", "main")
	st, _, err := store.Init(repo, store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// A long leftover interval keeps the loop from recounting over the paths set below.
	h := serve(t, st, func(o *Options) { o.iv.leftovers = time.Hour })
	srv := h.want(h.call("GET", "/api/board", nil), 200).json(t)["server"].(map[string]any)
	if _, ok := srv["commit_url"]; ok {
		t.Fatalf("commit_url without a remote: %v", srv["commit_url"])
	}
	if paths, ok := srv["leftover_paths"].([]any); !ok || len(paths) != 0 {
		t.Fatalf("leftover_paths = %v", srv["leftover_paths"])
	}

	gitT(t, repo, "remote", "add", "origin", "git@github.com:acme/tidepool.git")
	h.srv.refreshCommitURL()
	h.srv.trackMu.Lock()
	h.srv.leftovers.paths = []string{"a", "b"}
	for i := 0; i < 30; i++ {
		h.srv.leftovers.paths = append(h.srv.leftovers.paths, "p"+strconv.Itoa(i))
	}
	h.srv.trackMu.Unlock()
	srv = h.want(h.call("GET", "/api/board", nil), 200).json(t)["server"].(map[string]any)
	if srv["commit_url"] != "https://github.com/acme/tidepool/commit/{sha}" {
		t.Fatalf("commit_url = %v", srv["commit_url"])
	}
	if srv["leftovers"] != float64(32) || len(srv["leftover_paths"].([]any)) != maxLeftoverPaths {
		t.Fatalf("leftovers %v paths %v", srv["leftovers"], srv["leftover_paths"])
	}
}

func TestEventsResumeTakesTheLarger(t *testing.T) {
	h := serve(t, nil, nil)
	for i := 0; i < 4; i++ {
		addTask(t, h.st, "card "+strconv.Itoa(i), true)
	}
	evs, _ := h.st.ReadEvents(0)
	low, high := evs[0].Seq, evs[2].Seq
	for name, hdr := range map[string]struct {
		lastID string
		after  int64
	}{"header larger": {strconv.FormatInt(high, 10), low}, "query larger": {strconv.FormatInt(low, 10), high}} {
		s := h.open("&after="+strconv.FormatInt(hdr.after, 10), map[string]string{"Last-Event-ID": hdr.lastID})
		f := s.next(func(f sseFrame) bool { return f.id != "" }, name)
		if f.id != strconv.FormatInt(high+1, 10) {
			t.Fatalf("%s: first event %s, want %d", name, f.id, high+1)
		}
		s.close()
	}
}

func TestOrchestratorSeen(t *testing.T) {
	h := serve(t, nil, nil)
	const session = "codex.thread/7"
	if _, err := h.st.AcquireLease(store.Actor{By: "cli", Session: session, Client: "codex"}); err != nil {
		t.Fatal(err)
	}
	if cursorName(session) != "watch/codex_thread_7.json" || cursorName("") != "watch/anonymous.json" {
		t.Fatalf("cursor name %q", cursorName(session))
	}
	s := h.open("", nil)
	s.next(isEvent("server.hello"), "hello")
	eventually(t, "subscribed", func() bool { return h.call("GET", "/api/health", nil).json(t)["tabs"] == float64(1) })

	if err := h.st.WriteRuntime(cursorName(session), watchCursor{Schema: 1, Session: session, LastSeq: 3}); err != nil {
		t.Fatal(err)
	}
	d := dataOf(t, s.next(isEvent("orchestrator.seen"), "orchestrator.seen"))
	if d["seq"] != float64(3) || d["session"] != session {
		t.Fatalf("seen = %v", d)
	}
	srv := h.want(h.call("GET", "/api/board", nil), 200).json(t)["server"].(map[string]any)
	if srv["orchestrator_seen"] != float64(3) {
		t.Fatalf("orchestrator_seen = %v", srv["orchestrator_seen"])
	}
	// Another session's cursor says nothing about the orchestrator.
	if err := h.st.WriteRuntime(cursorName("someone-else"), watchCursor{Schema: 1, Session: "someone-else", LastSeq: 99}); err != nil {
		t.Fatal(err)
	}
	h.st.WriteRuntime(cursorName(session), watchCursor{Schema: 1, Session: session, LastSeq: 5})
	if d := dataOf(t, s.next(isEvent("orchestrator.seen"), "second seen")); d["seq"] != float64(5) {
		t.Fatalf("second seen = %v", d)
	}
}
