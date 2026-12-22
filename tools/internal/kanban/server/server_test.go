package server

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

func TestServerFileAndHealth(t *testing.T) {
	h := serve(t, nil, nil)
	var sf serverFile
	if err := h.st.ReadRuntime(serverFileName, &sf); err != nil {
		t.Fatalf("server.json: %v", err)
	}
	if sf.Schema != 1 || sf.Port != h.info.Port || sf.Token != h.info.Token || sf.URL != h.info.URL ||
		sf.Version != "agent-kanban test" || sf.PID == 0 {
		t.Fatalf("server.json = %+v, info %+v", sf, h.info)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(sf.Token) {
		t.Fatalf("token %q is not 64 lowercase hex", sf.Token)
	}
	if !strings.HasPrefix(sf.URL, "http://127.0.0.1:") {
		t.Fatalf("url %q", sf.URL)
	}
	m := h.want(h.call("GET", "/api/health", nil), 200).json(t)
	if m["ok"] != true || m["port"] != float64(h.info.Port) || m["version"] != "agent-kanban test" || m["tabs"] != float64(0) {
		t.Fatalf("health = %v", m)
	}
}

func TestSecurity(t *testing.T) {
	h := serve(t, nil, nil)
	id := addTask(t, h.st, "Secure", true)
	path := "/api/cards/" + strconv.Itoa(id)

	noToken := func(r *http.Request) { r.Header.Del(tokenHeader) }
	badToken := func(r *http.Request) { r.Header.Set(tokenHeader, strings.Repeat("0", 64)) }
	for name, mod := range map[string]func(*http.Request){"missing": noToken, "wrong": badToken} {
		r := h.call("GET", "/api/board", nil, mod)
		if r.status != 401 || r.code(t) != "unauthorized" {
			t.Fatalf("%s token: %d %s", name, r.status, r.body)
		}
	}
	// ?token= works only for the event stream.
	r := h.call("GET", "/api/board?token="+h.info.Token, nil, noToken)
	if r.status != 401 {
		t.Fatalf("query token on board: %d", r.status)
	}

	for _, host := range []string{"evil.example:" + strconv.Itoa(h.info.Port), "127.0.0.1:1", "127.0.0.1"} {
		for _, p := range []string{"/", "/api/health"} {
			r := h.call("GET", p, nil, func(r *http.Request) { r.Host = host })
			if r.status != 403 || r.code(t) != "forbidden" {
				t.Fatalf("Host %s on %s: %d %s", host, p, r.status, r.body)
			}
		}
	}
	h.want(h.call("GET", "/api/health", nil, func(r *http.Request) { r.Host = "localhost:" + strconv.Itoa(h.info.Port) }), 200)

	evil := func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") }
	r = h.call("POST", path+"/ready", map[string]any{}, evil)
	if r.status != 403 || r.code(t) != "forbidden" {
		t.Fatalf("cross-origin POST: %d %s", r.status, r.body)
	}
	r = h.call("DELETE", path, nil, func(r *http.Request) { r.Header.Set("Origin", "null") })
	if r.status != 403 {
		t.Fatalf("Origin null DELETE: %d", r.status)
	}
	// A same-origin write and a cross-origin read pass the Origin check.
	h.want(h.call("PATCH", path, map[string]any{"set": map[string]any{"why": "w"}, "base": map[string]any{"why": ""}},
		func(r *http.Request) { r.Header.Set("Origin", h.base) }), 200)
	h.want(h.call("GET", path, nil, evil), 200)

	r = h.call("OPTIONS", path, nil, func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
		r.Header.Set("Access-Control-Request-Method", "DELETE")
	})
	if r.status != 405 {
		t.Fatalf("OPTIONS: %d", r.status)
	}
	for k := range r.header {
		if strings.HasPrefix(strings.ToLower(k), "access-control-") {
			t.Fatalf("CORS header %s sent", k)
		}
	}

	r = h.call("POST", "/api/cards", `{"title":"x"}`, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	if r.status != 415 {
		t.Fatalf("text/plain body: %d", r.status)
	}
	// A declared body over 1 MiB is refused before it is read.
	conn, err := net.Dial("tcp", h.info.URL[len("http://"):len(h.info.URL)-1])
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "POST /api/cards HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n%s: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n",
		h.info.Port, tokenHeader, h.info.Token, maxBody+1)
	status, _ := bufio.NewReader(conn).ReadString('\n')
	conn.Close()
	if !strings.Contains(status, " 413 ") {
		t.Fatalf("oversized body: %q", status)
	}
	// A chunked body is cut at the limit while it is read.
	big := `{"title":"` + strings.Repeat("a", maxBody) + `"}`
	r = h.call("POST", "/api/cards", nil, func(req *http.Request) {
		req.Body = io.NopCloser(strings.NewReader(big))
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/json")
	})
	if r.status != 413 {
		t.Fatalf("chunked 1 MiB body: %d %s", r.status, r.body)
	}

	r = h.call("GET", "/api/health", nil)
	for _, want := range [][2]string{{"Cache-Control", "no-store"}, {"X-Content-Type-Options", "nosniff"},
		{"Referrer-Policy", "no-referrer"}, {"X-Frame-Options", "DENY"}} {
		if got := r.header.Get(want[0]); got != want[1] {
			t.Fatalf("%s = %q", want[0], got)
		}
	}
}

func TestStaticPage(t *testing.T) {
	h := serve(t, nil, nil)
	none := func(r *http.Request) { r.Header.Del(tokenHeader) }
	r := h.want(h.call("GET", "/", nil, none), 200)
	if !strings.HasPrefix(r.header.Get("Content-Type"), "text/html") || !strings.Contains(r.header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("page headers: %v", r.header)
	}
	r = h.want(h.call("GET", "/assets/app.js", nil, none), 200)
	if !strings.HasPrefix(r.header.Get("Content-Type"), "text/javascript") {
		t.Fatalf("app.js type %q", r.header.Get("Content-Type"))
	}
	for _, p := range []string{"/assets/index.html", "/assets/mock.js", "/assets/nope.js", "/nope", "/api/nope"} {
		r := h.call("GET", p, nil)
		if r.status != 404 || r.code(t) != "not_found" {
			t.Fatalf("%s: %d %s", p, r.status, r.body)
		}
	}
}

func TestBoardAndCards(t *testing.T) {
	h := serve(t, nil, nil)

	m := h.want(h.call("POST", "/api/cards", map[string]any{}), 201).json(t)
	if m["title"] != "New card" || m["lane"] != "ready" || !strings.Contains(string(mustJSON(m["badges"])), "draft") {
		t.Fatalf("new card = %v", m)
	}
	first := int(m["id"].(float64))
	m = h.want(h.call("POST", "/api/cards", map[string]any{"title": "Top one", "position": "top", "draft": true}), 201).json(t)
	top := int(m["id"].(float64))
	if m["index"] != float64(0) {
		t.Fatalf("top card index %v", m["index"])
	}
	if r := h.call("POST", "/api/cards", map[string]any{"title": "x", "bogus": 1}); r.code(t) != "bad_request" {
		t.Fatalf("unknown key: %d %s", r.status, r.body)
	}
	if r := h.call("POST", "/api/cards", map[string]any{"title": "x", "draft": false}); r.status != 422 {
		t.Fatalf("non-draft without goal: %d %s", r.status, r.body)
	}

	board := h.want(h.call("GET", "/api/board", nil), 200).json(t)
	lanes := board["lanes"].(map[string]any)
	if len(lanes["ready"].([]any)) != 2 || board["seq"].(float64) < 2 {
		t.Fatalf("board = %v", board)
	}
	srv := board["server"].(map[string]any)
	if srv["tabs"] != float64(0) || srv["leftovers"] != float64(0) || srv["cost"] != nil {
		t.Fatalf("server = %v", srv)
	}

	p := "/api/cards/" + strconv.Itoa(first)
	h.want(h.call("GET", p, nil), 200)
	if r := h.call("GET", "/api/cards/999", nil); r.status != 404 || r.code(t) != "not_found" {
		t.Fatalf("missing card: %d", r.status)
	}
	if r := h.call("GET", "/api/cards/abc", nil); r.status != 404 {
		t.Fatalf("non-numeric id: %d", r.status)
	}

	// Edits carry their base; a changed base is stale and returns the current card.
	h.want(h.call("PATCH", p, map[string]any{"set": map[string]any{"goal": "g1"}, "base": map[string]any{"goal": ""}}), 200)
	r := h.call("PATCH", p, map[string]any{"set": map[string]any{"goal": "g2"}, "base": map[string]any{"goal": "old"}})
	if r.status != 409 || r.code(t) != "stale" {
		t.Fatalf("stale edit: %d %s", r.status, r.body)
	}
	if card := r.json(t)["error"].(map[string]any)["card"].(map[string]any); card["goal"] != "g1" {
		t.Fatalf("stale card = %v", card)
	}
	if r := h.call("PATCH", p, map[string]any{"set": map[string]any{"goal": "g2"}}); r.code(t) != "bad_request" {
		t.Fatalf("missing base: %s", r.body)
	}
	if r := h.call("PATCH", p, map[string]any{"set": map[string]any{"goal": "g2"}, "base": map[string]any{"why": ""}}); r.code(t) != "bad_request" {
		t.Fatalf("base without the set key: %s", r.body)
	}
	if r := h.call("PATCH", p, map[string]any{"set": map[string]any{"color": "red"}, "base": map[string]any{}}); r.code(t) != "bad_request" {
		t.Fatalf("unknown field: %s", r.body)
	}
	if r := h.call("PATCH", p, map[string]any{"set": map[string]any{"goal": nil}, "base": map[string]any{"goal": "g1"}}); r.code(t) != "bad_request" {
		t.Fatalf("null goal: %s", r.body)
	}
	// Nullable fields take null as clear, in set and in base.
	h.want(h.call("PATCH", p, map[string]any{"set": map[string]any{"branch": "agent/x"}, "base": map[string]any{"branch": nil}}), 200)
	m = h.want(h.call("PATCH", p, map[string]any{"set": map[string]any{"branch": nil}, "base": map[string]any{"branch": "agent/x"}}), 200).json(t)
	if m["branch"] != nil {
		t.Fatalf("branch not cleared: %v", m["branch"])
	}

	// Mark ready needs done_when.
	if r := h.call("POST", p+"/ready", map[string]any{}); r.status != 422 || r.code(t) != "invalid" {
		t.Fatalf("ready without done_when: %d %s", r.status, r.body)
	}
	h.want(h.call("PATCH", p, map[string]any{"set": map[string]any{"done_when": []string{"tests pass"}}, "base": map[string]any{"done_when": []string{}}}), 200)
	m = h.want(h.call("POST", p+"/ready", nil), 200).json(t)
	if len(m["badges"].([]any)) != 0 {
		t.Fatalf("still draft: %v", m["badges"])
	}

	// Reorder within Ready.
	m = h.want(h.call("POST", p+"/move", map[string]any{"before": top}), 200).json(t)
	if m["lane"] != "ready" || mustJSON(m["order"]) != "["+strconv.Itoa(first)+","+strconv.Itoa(top)+"]" {
		t.Fatalf("move = %v", m)
	}
	m = h.want(h.call("POST", p+"/move", map[string]any{"before": nil}), 200).json(t)
	if mustJSON(m["order"]) != "["+strconv.Itoa(top)+","+strconv.Itoa(first)+"]" {
		t.Fatalf("move to end = %v", m)
	}

	// Stop needs In flight.
	if r := h.call("POST", p+"/stop", map[string]any{"then": "requeue"}); r.status != 422 {
		t.Fatalf("stop on ready: %d", r.status)
	}
	startTask(t, h.st, first, "agent/k1")
	if r := h.call("POST", p+"/stop", map[string]any{"then": "later"}); r.code(t) != "bad_request" {
		t.Fatalf("stop then later: %s", r.body)
	}
	m = h.want(h.call("POST", p+"/stop", map[string]any{"then": "drop"}), 200).json(t)
	if !strings.Contains(mustJSON(m["badges"]), "stopping") {
		t.Fatalf("stop badges = %v", m["badges"])
	}

	// Reopen a Done card.
	if _, err := h.st.Drop(cli, first); err != nil {
		t.Fatal(err)
	}
	m = h.want(h.call("POST", p+"/reopen", map[string]any{}), 201).json(t)
	if m["reopened_from"] != float64(first) || m["lane"] != "ready" {
		t.Fatalf("reopen = %v", m)
	}

	// Answer a decision.
	dv, err := h.st.Decide(cli, store.NewDecision{Question: "Which?", Options: []store.NewOption{{Label: "A"}, {Label: "B"}}})
	if err != nil {
		t.Fatal(err)
	}
	dp := "/api/cards/" + strconv.Itoa(dv.Card.ID) + "/answer"
	if r := h.call("POST", dp, map[string]any{}); r.code(t) != "bad_request" {
		t.Fatalf("answer without option: %s", r.body)
	}
	if r := h.call("POST", dp, map[string]any{"option": "z"}); r.status != 400 || r.code(t) != "bad_request" {
		t.Fatalf("answer z: %d %s", r.status, r.body)
	}
	m = h.want(h.call("POST", dp, map[string]any{"option": "b", "note": "fine"}), 200).json(t)
	if m["lane"] != "done" || m["outcome"] != "answered" {
		t.Fatalf("answer = %v", m)
	}

	// Delete.
	tp := "/api/cards/" + strconv.Itoa(top)
	if r := h.call("DELETE", tp, nil); r.status != 204 || len(r.body) != 0 {
		t.Fatalf("delete: %d %s", r.status, r.body)
	}
	h.want(h.call("GET", tp, nil), 404)
	h.want(h.call("DELETE", tp, nil), 404)
}

func TestSettings(t *testing.T) {
	h := serve(t, nil, nil)
	sn, _ := h.st.Snapshot()
	set := sn.Board.Settings
	set.CardAgent = store.CardAgent{Client: "codex", Model: "gpt-test"}
	set.Cats.Calm = true
	m := h.want(h.call("PATCH", "/api/settings", map[string]any{"settings": set}), 200).json(t)
	if m["settings"].(map[string]any)["card_agent"].(map[string]any)["client"] != "codex" {
		t.Fatalf("settings = %v", m)
	}
	if _, ok := m["cats"].([]any); !ok {
		t.Fatalf("cats missing: %v", m)
	}
	m = h.want(h.call("PATCH", "/api/settings", map[string]any{"cats": []store.Cat{{Name: "Tofu", Coat: "gray", Personality: "curious"}}}), 200).json(t)
	if cats := m["cats"].([]any); len(cats) != 1 || cats[0].(map[string]any)["name"] != "Tofu" {
		t.Fatalf("cats = %v", m["cats"])
	}
	if r := h.call("PATCH", "/api/settings", map[string]any{}); r.code(t) != "bad_request" {
		t.Fatalf("empty settings: %s", r.body)
	}
	if r := h.call("PATCH", "/api/settings", map[string]any{"settings": map[string]any{"theme": "dark"}}); r.code(t) != "bad_request" {
		t.Fatalf("unknown setting: %s", r.body)
	}
	if r := h.call("PATCH", "/api/settings", map[string]any{"cats": []store.Cat{{Name: "X", Coat: "plaid", Personality: "sleepy"}}}); r.status != 422 {
		t.Fatalf("bad coat: %d %s", r.status, r.body)
	}
}

func TestShutdownEndpoint(t *testing.T) {
	st := newStore(t)
	h := serve(t, st, nil)
	h.want(h.call("POST", "/api/shutdown", map[string]any{}), 202)
	if err := h.wait(5 * time.Second); err != nil {
		t.Fatalf("serve returned %v", err)
	}
	if err := st.ReadRuntime(serverFileName, &serverFile{}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("server.json still there: %v", err)
	}
	// The lock was released: a new server starts.
	h2 := serve(t, st, nil)
	h2.want(h2.call("GET", "/api/health", nil), 200)
}

func TestSecondServerRefused(t *testing.T) {
	h := serve(t, nil, nil)
	err := Serve(context.Background(), h.st, Options{IdleTimeout: -1, iv: fastIntervals()})
	if err == nil || !strings.Contains(err.Error(), h.info.URL) {
		t.Fatalf("second serve: %v", err)
	}
}

func TestIdleShutdown(t *testing.T) {
	st := newStore(t)
	h := serve(t, st, func(o *Options) { o.IdleTimeout = 300 * time.Millisecond })
	// A connected tab keeps the server up past the idle timeout.
	s := h.open("", nil)
	s.next(isEvent("server.hello"), "hello")
	time.Sleep(600 * time.Millisecond)
	h.want(h.call("GET", "/api/health", nil), 200)
	s.close()
	start := time.Now()
	if err := h.wait(5 * time.Second); err != nil {
		t.Fatalf("idle exit returned %v", err)
	}
	if time.Since(start) < 250*time.Millisecond {
		t.Fatalf("exited %v after the last activity, before the idle timeout", time.Since(start))
	}
	if err := st.ReadRuntime(serverFileName, &serverFile{}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("server.json still there after idle exit: %v", err)
	}
}

func TestOpenBrowser(t *testing.T) {
	got := make(chan string, 1)
	h := serve(t, nil, func(o *Options) {
		o.Open = true
		o.OpenBrowser = func(u string) error { got <- u; return nil }
	})
	select {
	case u := <-got:
		if u != h.info.URL+"#token="+h.info.Token {
			t.Fatalf("opened %q", u)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("browser not opened")
	}
}

func mustJSON(v any) string {
	b, _ := store.MarshalCompact(v)
	return string(b)
}
