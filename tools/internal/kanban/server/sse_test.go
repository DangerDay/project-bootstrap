package server

import (
	"strconv"
	"strings"
	"testing"
)

func TestEventsDeliveryAndTabs(t *testing.T) {
	h := serve(t, nil, nil)
	s := h.open("", nil)
	hello := dataOf(t, s.next(isEvent("server.hello"), "hello"))
	if hello["pid"] != float64(h.info.PID) {
		t.Fatalf("hello = %v", hello)
	}
	eventually(t, "tab count 1", func() bool {
		return h.call("GET", "/api/health", nil).json(t)["tabs"] == float64(1)
	})
	if tabs := h.call("GET", "/api/board", nil).json(t)["server"].(map[string]any)["tabs"]; tabs != float64(1) {
		t.Fatalf("board tabs %v", tabs)
	}

	// A change made outside the server (the CLI writes through the store) reaches the page.
	id := addTask(t, h.st, "From the CLI", false)
	f := s.next(isEvent("card.created"), "card.created")
	ev := dataOf(t, f)
	if f.id == "" || f.id != strconv.Itoa(int(ev["seq"].(float64))) || ev["card"] != float64(id) || ev["by"] != "cli" {
		t.Fatalf("frame %+v", f)
	}
	view := ev["data"].(map[string]any)["view"].(map[string]any)
	if view["title"] != "From the CLI" {
		t.Fatalf("view = %v", view)
	}
	s.next(func(f sseFrame) bool { return f.event == "comment" && f.data == "ping" }, "keepalive ping")

	s.close()
	eventually(t, "tab count 0", func() bool {
		return h.call("GET", "/api/health", nil).json(t)["tabs"] == float64(0)
	})
}

func TestEventsResume(t *testing.T) {
	h := serve(t, nil, nil)
	a := addTask(t, h.st, "One", true)
	addTask(t, h.st, "Two", true)
	first, _ := h.st.ReadEvents(0)

	// Last-Event-ID resumes after that event.
	s := h.open("", map[string]string{"Last-Event-ID": strconv.FormatInt(first[0].Seq, 10)})
	f := s.next(isEvent("card.created"), "resumed event")
	if f.id != strconv.FormatInt(first[0].Seq+1, 10) {
		t.Fatalf("resumed at %s, want %d", f.id, first[0].Seq+1)
	}
	s.close()

	// ?after= works the same.
	s = h.open("&after=0", nil)
	f = s.next(isEvent("card.created"), "event after 0")
	if !strings.Contains(f.data, `"card":`+strconv.Itoa(a)) {
		t.Fatalf("first replayed event %s", f.data)
	}
	s.close()

	// A resume point past the log's end means the log was reset: the page must refetch.
	s = h.open("", map[string]string{"Last-Event-ID": "100000"})
	s.next(isEvent("server.resync"), "server.resync")
	s.close()

	if r := h.call("GET", "/api/events?after=x", nil); r.status != 400 {
		t.Fatalf("bad after: %d", r.status)
	}
}

func TestEventsHubEphemeral(t *testing.T) {
	h := serve(t, nil, nil)
	s := h.open("", nil)
	s.next(isEvent("server.hello"), "hello")
	eventually(t, "subscribed", func() bool {
		return h.call("GET", "/api/health", nil).json(t)["tabs"] == float64(1)
	})
	addTask(t, h.st, "sync point", true)
	s.next(isEvent("card.created"), "sync")
	// The hub has the stream subscribed once its first poll ran.
	srvHub(t, h).send("chat.state", map[string]any{"card": 3, "state": "running"})
	f := s.next(isEvent("chat.state"), "chat.state")
	if f.id != "" || dataOf(t, f)["state"] != "running" {
		t.Fatalf("ephemeral frame %+v", f)
	}
}

// srvHub is the running server's hub, recorded by the harness.
func srvHub(t *testing.T, h *harness) *hub {
	t.Helper()
	if h.srv == nil {
		t.Fatal("no server recorded")
	}
	return h.srv.hub
}
