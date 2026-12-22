package server

import (
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// TestSession: GET /api/session gives a page this server served its token without one, and
// refuses everything else (a tab recovers from a restart on its own).
func TestSession(t *testing.T) {
	h := serve(t, nil, nil)
	get := func(hdr map[string]string, mod ...func(*http.Request)) resp {
		return h.call("GET", "/api/session", nil, append([]func(*http.Request){func(r *http.Request) {
			r.Header.Del(tokenHeader)
			for k, v := range hdr {
				r.Header.Set(k, v)
			}
		}}, mod...)...)
	}
	for _, hdr := range []map[string]string{
		{"Sec-Fetch-Site": "same-origin"},
		{"Origin": h.base},
		{"Referer": h.base + "/"},
		{"Origin": "http://localhost:" + strconv.Itoa(h.info.Port)},
	} {
		r := h.want(get(hdr), 200)
		got := r.json(t)
		if got["token"] != h.info.Token || got["pid"] != float64(h.info.PID) || got["instance"] != h.info.Instance || len(h.info.Instance) != 16 {
			t.Fatalf("%v: %v", hdr, got)
		}
		if r.header.Get("Access-Control-Allow-Origin") != "" || r.header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%v: headers %v", hdr, r.header)
		}
	}
	for _, hdr := range []map[string]string{
		{},
		{"Sec-Fetch-Site": "none"},
		{"Sec-Fetch-Site": "same-site", "Origin": h.base},
		{"Sec-Fetch-Site": "cross-site", "Origin": h.base},
		{"Origin": "http://evil.example"},
		{"Origin": "null"},
		{"Referer": "http://127.0.0.1:1/"},
	} {
		if r := get(hdr); r.status != 403 || strings.Contains(string(r.body), h.info.Token) {
			t.Fatalf("%v: %d %s", hdr, r.status, r.body)
		}
	}
	// The Host check still comes first: a rebinding page names another host.
	if r := get(map[string]string{"Sec-Fetch-Site": "same-origin"}, func(r *http.Request) { r.Host = "evil.example:" + strconv.Itoa(h.info.Port) }); r.status != 403 {
		t.Fatalf("bad host: %d", r.status)
	}
	// The instance is the same everywhere the page and the CLI look.
	if got := h.want(h.call("GET", "/api/health", nil), 200).json(t)["instance"]; got != h.info.Instance {
		t.Fatalf("health instance %v", got)
	}
	var sf serverFile
	if err := h.st.ReadRuntime(serverFileName, &sf); err != nil || sf.Instance != h.info.Instance {
		t.Fatalf("server.json %+v %v", sf, err)
	}
	// The board's id and name, so a tab never adopts another project's board that took its port:
	// the same id in the session and the board view, and another for another folder.
	s := h.want(get(map[string]string{"Sec-Fetch-Site": "same-origin"}), 200).json(t)
	id, _ := s["board"].(string)
	if len(id) != 16 || id != store.BoardID(h.st.Root()) || s["project"] != filepath.Base(h.st.Root()) {
		t.Fatalf("session board %v", s)
	}
	if v := h.want(h.call("GET", "/api/board", nil), 200).json(t); v["board"] != id {
		t.Fatalf("board view id %v, session %s", v["board"], id)
	}
	if other := store.BoardID(filepath.Join(h.st.Root(), "other")); other == id {
		t.Fatalf("another folder got the same id %s", id)
	}
}

// TestBoardKey: one folder spelled two ways is one board, as the file system compares names.
func TestBoardKey(t *testing.T) {
	root := t.TempDir()
	if store.BoardID(root) != store.BoardID(root+string(filepath.Separator)+".") {
		t.Fatal("a cleaned path must give the same id")
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		if store.BoardID(strings.ToUpper(root)) != store.BoardID(strings.ToLower(root)) {
			t.Fatal("case must not matter here")
		}
	}
	if stablePort(strings.ToUpper(root)) != stablePort(root) && (runtime.GOOS == "windows" || runtime.GOOS == "darwin") {
		t.Fatal("the port follows the same key")
	}
}

// TestTabsLive: a named stream counts as a tab while its page answers the pings; one that stops
// is ended and its reconnects get 204; an unnamed one counts while open.
func TestTabsLive(t *testing.T) {
	h := serve(t, nil, func(o *Options) { o.iv.keepalive = 300 * time.Millisecond })
	tabs := func() float64 { return h.want(h.call("GET", "/api/health", nil), 200).json(t)["tabs"].(float64) }
	const id = "tab-abcdef12"
	named := h.open("&stream="+id, nil)
	hello := dataOf(t, named.next(isEvent("server.hello"), "hello"))
	if hello["stream"] != id || hello["instance"] != h.info.Instance {
		t.Fatalf("hello %v", hello)
	}
	plain := h.open("", nil)
	if hi := dataOf(t, plain.next(isEvent("server.hello"), "plain hello")); hi["stream"] != nil {
		t.Fatalf("plain hello %v", hi)
	}
	eventually(t, "two tabs", func() bool { return tabs() == 2 })

	// Answered pings keep it a tab, past several windows.
	for i := 0; i < 6; i++ {
		f := named.next(isEvent("server.ping"), "ping")
		if dataOf(t, f)["stream"] != id || f.id != "" {
			t.Fatalf("ping %+v", f)
		}
		h.want(h.call("GET", "/api/health?stream="+id, nil), 200)
	}
	if n := tabs(); n != 2 {
		t.Fatalf("answered tabs %v", n)
	}
	plain.next(func(f sseFrame) bool { return f.event == "comment" && f.data == "ping" }, "plain ping")

	// Silence: the stream stops counting, then the server ends it.
	eventually(t, "the silent tab no longer counts", func() bool { return tabs() == 1 })
	for end := time.Now().Add(5 * time.Second); ; {
		if _, open := <-named.frames; !open {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the server never ended the silent stream")
		}
	}
	// The browser's own reconnect with that id is told to stop; a new id is a new tab.
	if r := h.call("GET", "/api/events?stream="+id, nil); r.status != 204 {
		t.Fatalf("reconnect: %d %s", r.status, r.body)
	}
	again := h.open("&stream=tab-abcdef13", nil)
	again.next(isEvent("server.hello"), "new stream")
	eventually(t, "the new stream counts", func() bool { return tabs() == 2 })
	again.close()
	plain.close()
	eventually(t, "no tabs", func() bool { return tabs() == 0 })

	for _, bad := range []string{"short", strings.Repeat("a", 65), "tab%20space1"} {
		if r := h.call("GET", "/api/events?stream="+bad, nil); r.status != 400 {
			t.Fatalf("stream %q: %d", bad, r.status)
		}
	}
}

// TestStablePort: a project has its own port, a restart comes back on it, and a busy one moves
// to the next (a restart on a new port stranded the open tab).
func TestStablePort(t *testing.T) {
	root := t.TempDir()
	p := stablePort(root)
	if p < portLow || p >= portLow+portSpan || stablePort(root+string(filepath.Separator)) != p || stablePort(filepath.Join(root, ".")) != p {
		t.Fatalf("port %d", p)
	}
	if stablePort(filepath.Join(root, "other")) == p {
		t.Fatal("two projects share a port")
	}
	free := func(port int) bool {
		ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			ln.Close()
		}
		return err == nil
	}
	st, _, err := store.Init(root, store.InitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !free(p) || !free(p+1) {
		t.Skipf("port %d or %d is taken on this machine", p, p+1)
	}
	stable := func(o *Options) { o.AnyPort = false }
	h := serve(t, st, stable)
	if h.info.Port != p {
		t.Fatalf("listening on %d, want %d", h.info.Port, p)
	}
	h.want(h.call("GET", "/api/health", nil), 200)
	h.cancel()
	h.wait(10 * time.Second)

	// A restart comes back on the same port, with a new token and instance.
	h2 := serve(t, st, stable)
	if h2.info.Port != p || h2.info.Token == h.info.Token || h2.info.Instance == h.info.Instance {
		t.Fatalf("restart: %+v after %+v", h2.info, h.info)
	}
	h2.cancel()
	h2.wait(10 * time.Second)

	// Busy: the next one.
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()
	if h3 := serve(t, st, stable); h3.info.Port != p+1 {
		t.Fatalf("with %d busy: %d", p, h3.info.Port)
	}
}
