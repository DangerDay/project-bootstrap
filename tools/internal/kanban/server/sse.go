package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// hub fans ephemeral events (chat.delta, chat.state) out to every connected stream. They are
// never logged, so a slow tab that misses one recovers from the logged chat.message.
type hub struct {
	mu   sync.Mutex
	subs map[chan []byte]struct{}
}

func newHub() *hub { return &hub{subs: map[chan []byte]struct{}{}} }

func (h *hub) subscribe() chan []byte {
	ch := make(chan []byte, 512)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *hub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
}

// send formats one ephemeral event and offers it to every subscriber without blocking.
func (h *hub) send(typ string, data any) {
	frame, err := ephemeralFrame(typ, data)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- frame:
		default:
		}
	}
}

func ephemeralFrame(typ string, data any) ([]byte, error) {
	body, err := store.MarshalCompact(data)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("event: " + typ + "\ndata: ")
	b.Write(body)
	b.WriteString("\n\n")
	return b.Bytes(), nil
}

// eventFrame is a logged event as the stream sends it: the log line, with the Status panel's feed
// item added as data.activity when the event is one (activity.go), so the page appends to its feed
// as it happens. data is re-encoded only for those events; its other keys stay as logged.
func eventFrame(ev store.Event) ([]byte, error) {
	if it, ok := feedItem(ev); ok {
		var data map[string]json.RawMessage
		if json.Unmarshal(ev.Data, &data) == nil && data != nil {
			if raw, err := store.MarshalCompact(it); err == nil {
				data["activity"] = raw
				if b, err := store.MarshalCompact(data); err == nil {
					ev.Data = b
				}
			}
		}
	}
	line, err := store.MarshalCompact(ev)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("id: " + strconv.FormatInt(ev.Seq, 10) + "\nevent: " + ev.Type + "\ndata: ")
	b.Write(line)
	b.WriteString("\n\n")
	return b.Bytes(), nil
}

// resumePoint is where a stream starts: after the larger of Last-Event-ID and ?after=, else at
// the log's end. A page rebuilds its stream with after=<last seq it handled>, but EventSource
// reconnects to that same URL on its own with a newer Last-Event-ID; both mean "I have
// everything up to here", so the larger one neither replays nor skips an event.
func (s *server) resumePoint(r *http.Request) (int64, error) {
	resume, found := int64(0), false
	for _, v := range []string{r.Header.Get("Last-Event-ID"), r.URL.Query().Get("after")} {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return 0, badRequest("bad resume point %q", v)
		}
		if !found || n > resume {
			resume, found = n, true
		}
	}
	if found {
		return resume, nil
	}
	return s.st.LastSeq()
}

// events is GET /api/events (contract section 6.3): logged events tailed from events.jsonl with
// their seq as the SSE id, ephemeral events without one, and a ping every 15 s. A stream is a
// connected tab while it lives (tabs.go): a named one (?stream=<id>) while its page answers the
// pings, and the server ends it when the page stops.
func (s *server) events(w http.ResponseWriter, r *http.Request) error {
	id := r.URL.Query().Get("stream")
	if id != "" && !validStreamID(id) {
		return badRequest("bad stream id %q: 8 to 64 of A-Z, a-z, 0-9, _ and -", id)
	}
	after, err := s.resumePoint(r)
	if err != nil {
		return err
	}
	head, err := s.st.LastSeq()
	if err != nil {
		return err
	}
	tab, ok := s.addStream(id)
	if !ok {
		// The server ended this stream: 204 stops the browser's EventSource from reconnecting.
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	defer s.removeStream(tab)
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	sub := s.hub.subscribe()
	defer s.hub.unsubscribe(sub)
	s.touch()
	defer s.touch()

	write := func(frame []byte) bool {
		rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := w.Write(frame); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	hi := map[string]any{"seq": head, "pid": s.pid, "instance": s.instance}
	if id != "" {
		hi["stream"] = id
	}
	hello, _ := ephemeralFrame("server.hello", hi)
	if !write(hello) {
		return nil
	}

	tailer := s.st.NewTailer(after)
	last := after
	resync, _ := ephemeralFrame("server.resync", map[string]any{})
	poll := func() bool {
		evs, reset, err := tailer.Poll()
		if err != nil {
			s.log.Debug("event tail", "err", err)
			return true
		}
		if reset {
			if !write(resync) {
				return false
			}
			last = 0
		}
		var buf bytes.Buffer
		for _, ev := range evs {
			// A gap means the log was trimmed past what this tab saw: tell it to refetch.
			if last > 0 && ev.Seq > last+1 && !reset {
				buf.Write(resync)
			}
			reset = false
			if frame, err := eventFrame(ev); err == nil {
				buf.Write(frame)
			}
			last = ev.Seq
		}
		return buf.Len() == 0 || write(buf.Bytes())
	}
	if !poll() {
		return nil
	}

	tick := time.NewTicker(s.iv.tail)
	defer tick.Stop()
	ping := time.NewTicker(s.iv.keepalive)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-s.quit:
			return nil
		case frame := <-sub:
			if !write(frame) {
				return nil
			}
		case <-ping.C:
			frame := []byte(": ping\n\n")
			if id != "" {
				if s.stale(tab) {
					s.endStream(tab)
					return nil
				}
				frame, _ = ephemeralFrame("server.ping", map[string]any{"stream": id})
			}
			if !write(frame) {
				return nil
			}
		case <-tick.C:
			if !poll() {
				return nil
			}
		}
	}
}
