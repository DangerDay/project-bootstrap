package server

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/web"
)

const (
	tokenHeader = "X-Agent-Kanban-Token"
	maxBody     = 1 << 20
	pageCSP     = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'"
)

// httpError is a failure the HTTP layer makes itself, with a status the store does not map.
type httpError struct {
	status int
	code   string
	msg    string
}

func (e *httpError) Error() string { return e.msg }

func badRequest(format string, args ...any) error {
	return &store.Error{Code: store.CodeBadRequest, Message: fmt.Sprintf(format, args...)}
}

func notFound(msg string) error { return &store.Error{Code: store.CodeNotFound, Message: msg} }

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.HandleFunc("GET /assets/{name}", s.asset)

	api := func(pattern string, h func(w http.ResponseWriter, r *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := h(w, r); err != nil {
				s.writeError(w, err)
			}
		})
	}
	api("GET /api/health", s.health)
	api("GET /api/session", s.session)
	api("GET /api/board", s.board)
	api("POST /api/cards", s.createCard)
	api("GET /api/cards/{id}", s.getCard)
	api("PATCH /api/cards/{id}", s.editCard)
	api("DELETE /api/cards/{id}", s.deleteCard)
	api("POST /api/cards/{id}/ready", s.markReady)
	api("POST /api/cards/{id}/move", s.moveCard)
	api("POST /api/cards/{id}/stop", s.stopCard)
	api("POST /api/cards/{id}/reopen", s.reopenCard)
	api("POST /api/cards/{id}/reviewed", s.reviewedCard)
	api("POST /api/cards/{id}/send-back", s.sendBackCard)
	api("POST /api/review/reviewed-all", s.reviewedAll)
	api("POST /api/cards/{id}/answer", s.answerCard)
	api("POST /api/cards/{id}/reply", s.replyCard)
	api("GET /api/cards/{id}/chat", s.getChat)
	api("POST /api/cards/{id}/chat", s.postChat)
	api("GET /api/cards/{id}/activity", s.cardActivity)
	api("GET /api/cards/{id}/changes", s.changes)
	api("GET /api/cards/{id}/changes/file", s.changesFile)
	api("PATCH /api/settings", s.patchSettings)
	api("GET /api/activity", s.activity)
	api("GET /api/events", s.events)
	api("POST /api/shutdown", s.shutdown)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.writeError(w, &store.Error{Code: store.CodeNotFound, Message: "no such route: " + r.Method + " " + r.URL.Path})
	})
	return s.guard(mux)
}

// guard applies contract section 5.1 to every request before routing: response headers, the
// Host check, no CORS, the Origin check on state-changing requests, the token on /api/, and the
// body type and size limits.
func (s *server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")

		if !s.hostAllowed(r.Host) {
			s.writeError(w, &httpError{http.StatusForbidden, "forbidden", "bad Host header"})
			return
		}
		if r.Method == http.MethodOptions {
			s.writeError(w, &httpError{http.StatusMethodNotAllowed, store.CodeBadRequest, "OPTIONS is not supported"})
			return
		}
		safe := r.Method == http.MethodGet || r.Method == http.MethodHead
		if origin := r.Header.Get("Origin"); !safe && origin != "" && !s.originAllowed(origin) {
			s.writeError(w, &httpError{http.StatusForbidden, "forbidden", "cross-origin request refused"})
			return
		}
		if r.URL.Path == "/api/session" {
			// No token: the page asks for it. Only the browser's same-origin requests get it.
			if !s.sameOrigin(r) {
				s.writeError(w, &httpError{http.StatusForbidden, "forbidden", "the session is only for the board page"})
				return
			}
			s.touch()
		} else if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			if !s.authorized(r) {
				s.writeError(w, &httpError{http.StatusUnauthorized, "unauthorized",
					"missing or wrong token; reopen the board with agent-kanban up"})
				return
			}
			s.touch()
		}
		if !safe {
			if r.ContentLength > maxBody {
				s.writeError(w, &httpError{http.StatusRequestEntityTooLarge, store.CodeBadRequest, "body over 1 MiB"})
				return
			}
			if r.ContentLength != 0 || r.Header.Get("Content-Type") != "" {
				mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if err != nil || mt != "application/json" {
					s.writeError(w, &httpError{http.StatusUnsupportedMediaType, store.CodeBadRequest,
						"body must be Content-Type: application/json"})
					return
				}
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) hostAllowed(host string) bool {
	port := ":" + strconv.Itoa(s.port)
	return host == "127.0.0.1"+port || strings.EqualFold(host, "localhost"+port)
}

func (s *server) originAllowed(origin string) bool {
	port := ":" + strconv.Itoa(s.port)
	return origin == "http://127.0.0.1"+port || strings.EqualFold(origin, "http://localhost"+port)
}

// authorized checks the token: the header on every API route, and ?token= only on the SSE
// stream, because EventSource cannot set headers.
func (s *server) authorized(r *http.Request) bool {
	got := r.Header.Get(tokenHeader)
	if got == "" && r.Method == http.MethodGet && r.URL.Path == "/api/events" {
		got = r.URL.Query().Get("token")
	}
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

// page serves the embedded index.html; it holds no data, so it needs no token.
func (s *server) page(w http.ResponseWriter, r *http.Request) {
	s.serveFile(w, r, web.Index)
}

func (s *server) asset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == web.Index || name == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		s.writeError(w, notFound("no such asset"))
		return
	}
	s.serveFile(w, r, name)
}

func (s *server) serveFile(w http.ResponseWriter, r *http.Request, name string) {
	data, err := fs.ReadFile(web.FS(), name)
	if err != nil {
		s.writeError(w, notFound("no such asset"))
		return
	}
	h := w.Header()
	h.Set("Content-Type", web.ContentType(name))
	h.Set("Content-Security-Policy", pageCSP)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		w.Write(data)
	}
}

// writeJSON sends v with status.
func (s *server) writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := store.MarshalCompact(v)
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	w.Write(body)
	w.Write([]byte{'\n'})
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string      `json:"code"`
	Message string      `json:"message"`
	Card    *store.View `json:"card,omitempty"`
}

// writeError sends the contract's error body (section 5.2) with the store's status mapping.
func (s *server) writeError(w http.ResponseWriter, err error) {
	var he *httpError
	var mbe *http.MaxBytesError
	var d errorDetail
	status := http.StatusInternalServerError
	switch {
	case errors.As(err, &he):
		status, d.Code, d.Message = he.status, he.code, he.msg
	case errors.As(err, &mbe):
		status, d.Code, d.Message = http.StatusRequestEntityTooLarge, store.CodeBadRequest, "body over 1 MiB"
	default:
		status, d.Code, d.Message = store.HTTPStatus(err), store.CodeOf(err), err.Error()
		var se *store.Error
		if errors.As(err, &se) && se.Code == store.CodeStale {
			d.Card = se.Card
		}
		if d.Code == store.CodeInternal {
			s.log.Error("internal error", "err", err)
		}
	}
	body, merr := store.MarshalCompact(errorBody{d})
	if merr != nil {
		body = []byte(`{"error":{"code":"internal","message":"encoding failed"}}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	w.Write(body)
	w.Write([]byte{'\n'})
}

// decode reads a JSON body into v with unknown keys refused. An empty body decodes as {}.
func decode(r *http.Request, v any) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}")
	}
	return decodeBytes(data, v)
}

func decodeBytes(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return badRequest("malformed JSON: %v", err)
	}
	if dec.More() {
		return badRequest("malformed JSON: more than one value")
	}
	return nil
}

// cardID is the {id} path value; anything but a card id is no such card.
func cardID(r *http.Request) (int, error) {
	n, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || n <= 0 || n >= 1000000000 {
		return 0, notFound("no such card: " + r.PathValue("id"))
	}
	return n, nil
}
