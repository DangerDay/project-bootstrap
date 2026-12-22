package hooks

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// The address notice (CONTRACT.md section 8). Neither client lets a skill add to its status bar
// (Claude Code only through the user's own statusLine setting; Codex not at all), so the hooks
// show the page's address as a systemMessage: both clients show it to the user and keep it out
// of the model's context (observed: Claude Code 2.1.289 and codex-cli 0.158.0), so it costs no
// tokens.

const (
	shownFile   = "shown.json"
	shownMax    = 100
	shownMaxAge = 7 * 24 * time.Hour
)

// shownAddresses is runtime/shown.json: the last address each session was shown.
type shownAddresses struct {
	Schema   int                  `json:"schema"`
	Sessions map[string]shownAddr `json:"sessions"`
}

type shownAddr struct {
	URL string `json:"url"`
	At  string `json:"at"`
}

// showAddress sets the notice to the page's address when the server runs and session a has not
// seen that address yet: a new session, a server that started since, or one that came back on
// another port. always shows it even when seen, for a session's startup or resume. other adds
// that another session orchestrates, so a second session knows it is not the one dispatching.
func (h *hook) showAddress(a store.Actor, always, other bool) {
	if h.o.Address == nil || a.Session == "" || h.agentID() != "" {
		return
	}
	url := h.o.Address(h.st)
	if url == "" {
		return
	}
	var shown shownAddresses
	if h.st.ReadRuntime(shownFile, &shown) != nil || shown.Sessions == nil {
		shown = shownAddresses{Sessions: map[string]shownAddr{}}
	}
	last := shown.Sessions[a.Session].URL
	if last == url && !always {
		return
	}
	shown.Schema = 1
	shown.Sessions[a.Session] = shownAddr{URL: url, At: stamp(h.now)}
	pruneShown(shown.Sessions, h.now)
	h.st.WriteRuntime(shownFile, shown)

	text := "agent-kanban board: " + url
	if last != "" && last != url {
		text = "agent-kanban board moved to " + url
	}
	if other {
		text += " (another session orchestrates; this one can read and add cards)"
	}
	h.notice = text
}

// pruneShown drops sessions not seen for a week, then the oldest past shownMax.
func pruneShown(m map[string]shownAddr, now time.Time) {
	type entry struct {
		id string
		at time.Time
	}
	var all []entry
	for id, s := range m {
		at, err := time.Parse("2006-01-02T15:04:05.000Z", s.At)
		if err != nil || now.Sub(at) > shownMaxAge {
			delete(m, id)
			continue
		}
		all = append(all, entry{id, at})
	}
	if len(all) <= shownMax {
		return
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })
	for _, e := range all[:len(all)-shownMax] {
		delete(m, e.id)
	}
}

// withNotice adds the notice to the event's output as systemMessage, beside any
// hookSpecificOutput, or as the whole output when there is none.
func withNotice(out, notice string) string {
	m := map[string]any{}
	if strings.TrimSpace(out) != "" {
		if json.Unmarshal([]byte(out), &m) != nil {
			return out
		}
	}
	m["systemMessage"] = notice
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(m) != nil {
		return out
	}
	return b.String()
}
