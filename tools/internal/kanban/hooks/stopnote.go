package hooks

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// A named Claude Code agent stays as an idle teammate after it reports, until it is stopped, so
// an orchestrator that forgets piles up idle agents. When a card leaves In flight (landed by any
// path, requeued, dropped, or parked waiting on the user), the orchestrator's next hook context
// says once to stop that card's agent (CONTRACT.md section 8, stop notes). Only Claude Code
// sessions get them: the note names TaskStop's way of stopping an agent by its name.

// stopNoteCursor is runtime/stopnotes/<session>.json: the last event seq whose stop notes the
// session was given.
type stopNoteCursor struct {
	Schema  int   `json:"schema"`
	LastSeq int64 `json:"last_seq"`
}

// stopNoteVerbs says what happened to a card that left In flight, by its card.moved cause.
var stopNoteVerbs = map[string]string{
	"land": "landed", "requeue": "requeued", "drop": "dropped", "wait-on-me": "is waiting on you",
}

// stopNotes is the text for the orchestrator's next hook context: one line per Claude agent whose
// card left In flight since the session last heard, or "". Each note is given once: the cursor
// moves past what it read. A session with no cursor starts at the current end, so nothing old is
// raised. Only the main session of a Claude Code orchestrator (the lease holder) gets notes.
func (h *hook) stopNotes() string {
	a := h.actor()
	if h.client != "claude" || a.Session == "" || h.agentID() != "" {
		return ""
	}
	var l store.Lease
	if err := h.st.ReadRuntime("orchestrator.json", &l); err != nil || l.Session != a.Session || l.Released != nil {
		return ""
	}
	name := "stopnotes/" + safeName(a.Session) + ".json"
	last, err := h.st.LastSeq()
	if err != nil {
		return ""
	}
	var cur stopNoteCursor
	if err := h.st.ReadRuntime(name, &cur); err != nil || cur.Schema != 1 || cur.LastSeq > last {
		h.st.WriteRuntime(name, stopNoteCursor{Schema: 1, LastSeq: last})
		return ""
	}
	if cur.LastSeq == last {
		return ""
	}
	tail := h.st.NewTailer(cur.LastSeq)
	evs, _, err := tail.Poll()
	if err != nil {
		return ""
	}
	var notes []string
	seen := map[string]bool{}
	for _, ev := range evs {
		if note := stopNote(ev); note != "" && !seen[note] {
			seen[note] = true
			notes = append(notes, note)
		}
	}
	// Moving the cursor is what makes a note once-only; a failed write gives none rather than
	// the same notes again on every tool call.
	if err := h.st.WriteRuntime(name, stopNoteCursor{Schema: 1, LastSeq: tail.Last()}); err != nil {
		return ""
	}
	return strings.Join(notes, "\n")
}

// stopNote is ev's line when it moved a card out of In flight that a Claude agent worked:
// "k84 landed: stop its agent k84-landing-sonnet if it's idle".
func stopNote(ev store.Event) string {
	if ev.Type != "card.moved" {
		return ""
	}
	var d struct {
		From  store.Lane `json:"from"`
		Cause string     `json:"cause"`
		Agent *struct {
			Label  string `json:"label"`
			Client string `json:"client"`
		} `json:"agent"`
	}
	if json.Unmarshal(ev.Data, &d) != nil || d.From != store.InFlight || d.Agent == nil ||
		d.Agent.Label == "" || d.Agent.Client != "claude" {
		return ""
	}
	verb := stopNoteVerbs[d.Cause]
	if verb == "" {
		verb = "left in flight"
	}
	return fmt.Sprintf("k%d %s: stop its agent %s if it's idle (TaskStop with that name).", ev.Card, verb, d.Agent.Label)
}

// safeName is a session id as a file name: every character outside [A-Za-z0-9_-] becomes _.
func safeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// withNotes adds the stop notes, when there are any, on lines after text; text alone is kept
// byte for byte.
func withNotes(text, notes string) string {
	if notes == "" {
		return text
	}
	if strings.TrimSpace(text) == "" {
		return notes
	}
	return strings.TrimRight(text, "\n") + "\n" + notes
}
