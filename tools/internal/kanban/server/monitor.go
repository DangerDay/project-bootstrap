package server

import (
	"encoding/json"
	"os/exec"
	"runtime"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// tailLoop follows the event log for what the server itself reacts to: a card deleted by
// anyone stops its chat turn, and lane changes recount leftover worktrees.
func (s *server) tailLoop() {
	after, _ := s.st.LastSeq()
	t := s.st.NewTailer(after)
	for s.sleep(s.iv.tail) {
		evs, _, err := t.Poll()
		if err != nil {
			continue
		}
		for _, ev := range evs {
			switch ev.Type {
			case "card.deleted":
				if ev.Card > 0 {
					s.cancelTurn(ev.Card)
				}
				s.kickLeftovers()
			case "card.moved", "card.created":
				s.kickLeftovers()
			case "card.updated":
				var d struct {
					Fields []string `json:"fields"`
				}
				if json.Unmarshal(ev.Data, &d) == nil {
					for _, f := range d.Fields {
						if f == "branch" {
							s.kickLeftovers()
						}
					}
				}
			}
		}
	}
}

// watchCursor is runtime/watch/<session>.json, written by the orchestrator's watch.
type watchCursor struct {
	Schema  int    `json:"schema"`
	Session string `json:"session"`
	LastSeq int64  `json:"last_seq"`
}

// cursorName is a session's watch cursor file (contract section 1.4): the session id with every
// character outside [A-Za-z0-9_-] replaced by _, or anonymous.
func cursorName(session string) string {
	if session == "" {
		return "watch/anonymous.json"
	}
	var b strings.Builder
	for _, r := range session {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return "watch/" + b.String() + ".json"
}

// seenState is how far the lease holder's watch has read the event log: every event at or
// below seq was handed to the orchestrator (Claude's watch under Monitor, or Codex's
// watch --once on its next turn).
type seenState struct {
	session string
	seq     int64
}

func (s *server) seenLoop() {
	for {
		s.checkSeen()
		if !s.sleep(s.iv.seen) {
			return
		}
	}
}

// checkSeen follows the lease holder's watch cursor and tells pages when it moves, with the
// ephemeral orchestrator.seen event; the board view carries the latest value.
func (s *server) checkSeen() {
	var l store.Lease
	if err := s.st.ReadRuntime("orchestrator.json", &l); err != nil || l.Schema != 1 || l.Released != nil || l.Session == "" {
		return
	}
	var c watchCursor
	if err := s.st.ReadRuntime(cursorName(l.Session), &c); err != nil || c.LastSeq <= 0 {
		return
	}
	next := seenState{session: l.Session, seq: c.LastSeq}
	s.trackMu.Lock()
	changed := next != s.seen
	s.seen = next
	s.trackMu.Unlock()
	if changed {
		s.hub.send("orchestrator.seen", map[string]any{"session": next.session, "seq": next.seq})
	}
}

// checkLoop is the 30-second check of contract section 11: expire a stale orchestrator lease
// and emit agent.stale when an In flight card's staleness flips.
func (s *server) checkLoop() {
	prev := map[int]bool{}
	for {
		s.checkOnce(prev)
		if !s.sleep(s.iv.checks) {
			return
		}
	}
}

func (s *server) checkOnce(prev map[int]bool) {
	if _, err := s.st.ExpireLease(actor("server")); err != nil {
		s.log.Debug("lease check", "err", err)
	}
	sn, err := s.st.Snapshot()
	if err != nil {
		return
	}
	seen := map[int]bool{}
	for _, id := range sn.Board.Lanes.InFlight {
		v, ok := sn.View(id)
		if !ok {
			continue
		}
		seen[id] = true
		was, known := prev[id]
		prev[id] = v.Live.Stale
		if known && was != v.Live.Stale {
			if _, err := s.st.Emit(actor("server"), "agent.stale", id,
				map[string]any{"stale": v.Live.Stale, "last_activity": v.Live.LastActivity}); err != nil {
				s.log.Debug("agent.stale", "card", id, "err", err)
			}
		}
	}
	for id := range prev {
		if !seen[id] {
			delete(prev, id)
		}
	}
}

// openBrowser opens the tokenized board URL. The token rides in the fragment, which never
// reaches a server or a Referer.
func (s *server) openBrowser() {
	target := s.url + "#token=" + s.token
	open := s.opts.OpenBrowser
	if open == nil {
		open = defaultOpen
	}
	if err := open(target); err != nil {
		s.log.Warn("could not open a browser", "err", err)
	}
}

func defaultOpen(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
