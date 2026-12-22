package server

import (
	"hash/fnv"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// Tabs (contract section 6.3). A tab is a live event stream, not an open connection: a leaked
// EventSource in a page that moved on, or a tab the browser froze, keeps its connection open but
// is nobody's board. A page names each stream it opens (?stream=<id>) and answers the server.ping
// sent on it every keepalive with GET /api/health?stream=<id>. A named stream counts while its
// last answer, or its opening, is within about two keepalives; the ping after that ends it, and
// its id is remembered so the browser's own reconnects with it get 204, which stops EventSource
// for good. An unnamed stream (an older page) counts while its connection is open.

// tabStream is one open event stream.
type tabStream struct {
	id   string
	beat atomic.Int64 // unix nanoseconds of its last answer, or of its opening
}

// tabSet is the open streams and the ids of named streams the server ended.
type tabSet struct {
	mu   sync.Mutex
	open map[*tabStream]struct{}
	dead map[string]time.Time
}

const (
	// deadKeep is how long an ended stream's id is answered with 204; deadMax caps the memory.
	deadKeep = 10 * time.Minute
	deadMax  = 1024
)

// tabWindow is how long a named stream counts after its last answer: two keepalives and a half.
func (s *server) tabWindow() time.Duration { return 2*s.iv.keepalive + s.iv.keepalive/2 }

// validStreamID is a page's stream name: 8 to 64 of A-Z, a-z, 0-9, _ and -.
func validStreamID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// addStream records an opening stream; false when id names a stream the server ended.
func (s *server) addStream(id string) (*tabStream, bool) {
	s.tabs.mu.Lock()
	defer s.tabs.mu.Unlock()
	if _, gone := s.tabs.dead[id]; id != "" && gone {
		return nil, false
	}
	t := &tabStream{id: id}
	t.beat.Store(time.Now().UnixNano())
	s.tabs.open[t] = struct{}{}
	return t, true
}

// removeStream forgets a stream whose connection ended.
func (s *server) removeStream(t *tabStream) {
	s.tabs.mu.Lock()
	delete(s.tabs.open, t)
	s.tabs.mu.Unlock()
}

// endStream ends a named stream that stopped answering: its id gets 204 from now on.
func (s *server) endStream(t *tabStream) {
	now := time.Now()
	s.tabs.mu.Lock()
	defer s.tabs.mu.Unlock()
	delete(s.tabs.open, t)
	for id, at := range s.tabs.dead {
		if now.Sub(at) > deadKeep || len(s.tabs.dead) >= deadMax {
			delete(s.tabs.dead, id)
		}
	}
	s.tabs.dead[t.id] = now
}

// beatStream records a page's answer on its stream.
func (s *server) beatStream(id string) {
	now := time.Now().UnixNano()
	s.tabs.mu.Lock()
	defer s.tabs.mu.Unlock()
	for t := range s.tabs.open {
		if t.id == id {
			t.beat.Store(now)
		}
	}
}

// stale says a named stream has gone unanswered past the window.
func (s *server) stale(t *tabStream) bool {
	return t.id != "" && time.Since(time.Unix(0, t.beat.Load())) > s.tabWindow()
}

// liveTabs counts the connected tabs: unnamed open streams, and named ones still answering.
func (s *server) liveTabs() int64 {
	s.tabs.mu.Lock()
	defer s.tabs.mu.Unlock()
	var n int64
	for t := range s.tabs.open {
		if !s.stale(t) {
			n++
		}
	}
	return n
}

// The page's session (GET /api/session, contract section 5.1): the token for a page this server
// served, so a tab recovers from a restart without the user. Only the browser's own same-origin
// requests get it.

// sameOrigin says r comes from a page this server served: the browser's Sec-Fetch-Site when it
// sends one (a page cannot set it), else a matching Origin or Referer.
func (s *server) sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	if o := r.Header.Get("Origin"); o != "" {
		return s.originAllowed(o)
	}
	if ref := r.Header.Get("Referer"); ref != "" {
		u, err := url.Parse(ref)
		return err == nil && s.originAllowed(u.Scheme+"://"+u.Host)
	}
	return false
}

type sessionBody struct {
	Token    string `json:"token"`
	PID      int    `json:"pid"`
	Instance string `json:"instance"`
	Board    string `json:"board"`
	Project  string `json:"project"`
}

func (s *server) session(w http.ResponseWriter, r *http.Request) error {
	s.writeJSON(w, http.StatusOK, sessionBody{Token: s.token, PID: s.pid, Instance: s.instance,
		Board: store.BoardID(s.st.Root()), Project: filepath.Base(s.st.Root())})
	return nil
}

// The port (contract section 5.1). Each project has its own stable port, so a restarted server
// comes back where its open tabs are.

const (
	portLow   = 20000
	portSpan  = 10000
	portTries = 8
)

// stablePort is the project's port: a hash of its board root into 20000 to 29999. The root is
// compared as the file system does, so another spelling of the same folder gets the same port.
func stablePort(root string) int {
	h := fnv.New32a()
	h.Write([]byte(store.BoardKey(root)))
	return portLow + int(h.Sum32()%portSpan)
}

// listen binds 127.0.0.1: an exact --port when given (0 with AnyPort: any free port), else the
// project's stable port or one of the next few in the range, else any free port.
func (s *server) listen() (net.Listener, error) {
	if s.opts.Port > 0 || s.opts.AnyPort {
		return net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.opts.Port)))
	}
	first := stablePort(s.st.Root())
	for i := 0; i < portTries; i++ {
		port := portLow + (first-portLow+i)%portSpan
		if ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
			return ln, nil
		}
	}
	return net.Listen("tcp", "127.0.0.1:0")
}
