package store

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"
)

// Actor is who causes a change. By is "cli", "ui", "hook", "server", "card-agent", "git" (the git
// poller landing a merged branch), or "agent" (an agent's own brief starting its card). Session is
// the client session id when known (section 4 of the contract), Client "claude" or "codex", PID
// the client process when known.
type Actor struct {
	By      string
	Session string
	Client  string
	PID     int
}

// ActorFromEnv is a CLI or hook actor with the session identity from the environment.
func ActorFromEnv(by string) Actor { return actorFromEnv(by, os.Getenv) }

func actorFromEnv(by string, getenv func(string) string) Actor {
	a := Actor{By: by}
	pid := func(name string) int {
		n, _ := strconv.Atoi(strings.TrimSpace(getenv(name)))
		if n < 0 {
			return 0
		}
		return n
	}
	switch {
	case getenv("AGENT_KANBAN_SESSION") != "":
		a.Session, a.Client, a.PID = getenv("AGENT_KANBAN_SESSION"), getenv("AGENT_KANBAN_CLIENT"), pid("AGENT_KANBAN_PID")
	case getenv("CLAUDE_CODE_SESSION_ID") != "":
		a.Session, a.Client, a.PID = getenv("CLAUDE_CODE_SESSION_ID"), "claude", pid("CLAUDE_PID")
	case getenv("CODEX_THREAD_ID") != "":
		a.Session, a.Client = getenv("CODEX_THREAD_ID"), "codex"
	}
	a.Session = strings.TrimSpace(a.Session)
	return a
}

// leaseExempt actors never need the lease: the page and the server act for the user.
func (a Actor) leaseExempt() bool {
	return a.By == "ui" || a.By == "server" || a.By == "card-agent"
}

const leaseSchema = 1

// Lease limits (CONTRACT.md section 11).
const (
	leaseTTLKnownPID   = 12 * time.Hour
	leaseTTLUnknownPID = 30 * time.Minute
	heartbeatEvery     = 30 * time.Second
)

// Lease is runtime/orchestrator.json.
type Lease struct {
	Schema    int     `json:"schema"`
	Session   string  `json:"session"`
	Client    string  `json:"client"`
	PID       int     `json:"pid"`
	Acquired  string  `json:"acquired"`
	Heartbeat string  `json:"heartbeat"`
	Released  *string `json:"released"`
}

// LeaseStatus is the lease as the board view shows it.
type LeaseStatus struct {
	Connected bool   `json:"connected"`
	Session   string `json:"session"`
	Client    string `json:"client"`
	Since     string `json:"since"`
	Heartbeat string `json:"heartbeat"`
}

// HeldBy reports whether session holds the live lease.
func (ls LeaseStatus) HeldBy(session string) bool {
	return ls.Connected && session != "" && ls.Session == session
}

func (t *tx) loadLease() (*Lease, error) {
	if t.leaseLoaded {
		return t.lease, nil
	}
	t.leaseLoaded = true
	data, err := readFile(t.s.path("runtime", "orchestrator.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l Lease
	if json.Unmarshal(data, &l) != nil || l.Schema != leaseSchema {
		return nil, nil
	}
	t.lease = &l
	return t.lease, nil
}

// leaseLive applies the staleness rule: a released lease is dead; a known pid must be running
// and the heartbeat under 12 hours old; an unknown pid needs a heartbeat under 30 minutes old.
func (s *Store) leaseLive(l *Lease, now time.Time) bool {
	if l == nil || l.Session == "" || l.Released != nil {
		return false
	}
	hb, ok := parseStamp(l.Heartbeat)
	if !ok {
		return false
	}
	age := now.Sub(hb)
	if l.PID > 0 {
		return age < leaseTTLKnownPID && s.alive(l.PID)
	}
	return age < leaseTTLUnknownPID
}

func (s *Store) leaseStatus(l *Lease, now time.Time) LeaseStatus {
	if !s.leaseLive(l, now) {
		return LeaseStatus{}
	}
	return LeaseStatus{Connected: true, Session: l.Session, Client: l.Client, Since: l.Acquired, Heartbeat: l.Heartbeat}
}

// claimLease is the lease rule for one operation: exempt and anonymous actors pass; the holder
// heartbeats; anyone else takes a free or stale lease, or gets lease_held.
func (t *tx) claimLease() error {
	a := t.a
	if a.leaseExempt() || a.Session == "" {
		return nil
	}
	l, err := t.loadLease()
	if err != nil {
		return err
	}
	live := t.s.leaseLive(l, t.now)
	switch {
	case live && l.Session == a.Session:
		if hb, ok := parseStamp(l.Heartbeat); !ok || t.now.Sub(hb) >= heartbeatEvery {
			l.Heartbeat = stampMs(t.now)
			t.leaseDirty = true
		}
		return nil
	case live:
		return errorf(CodeLeaseHeld, "another session (%s, since %s) is the orchestrator; you can read and add cards here",
			orUnknown(l.Client), l.Acquired)
	}
	if l != nil && l.Released == nil && l.Session != "" {
		t.emit("orchestrator.disconnected", 0, map[string]any{"session": l.Session, "reason": "replaced"}, false)
	}
	at := stampMs(t.now)
	t.lease = &Lease{Schema: leaseSchema, Session: a.Session, Client: a.Client, PID: a.PID, Acquired: at, Heartbeat: at}
	t.leaseDirty = true
	t.emit("orchestrator.connected", 0, map[string]any{"session": a.Session, "client": a.Client}, false)
	return nil
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown client"
	}
	return s
}

// Lease is the lease as the board view shows it.
func (s *Store) Lease() (LeaseStatus, error) {
	var ls LeaseStatus
	err := s.read(func(t *tx) error {
		l, err := t.loadLease()
		ls = s.leaseStatus(l, t.now)
		return err
	})
	return ls, err
}

// AcquireLease takes the lease for a's session if it is free or stale, heartbeats it if a
// already holds it, and fails with lease_held otherwise. Anonymous actors get the current
// status and no lease.
func (s *Store) AcquireLease(a Actor) (LeaseStatus, error) {
	var ls LeaseStatus
	_, err := s.update(a, func(t *tx) error {
		if err := t.claimLease(); err != nil {
			return err
		}
		l, err := t.loadLease()
		ls = s.leaseStatus(l, t.now)
		return err
	})
	return ls, err
}

// Heartbeat refreshes the lease when a's session holds it, at most every 30 seconds, and does
// nothing otherwise. Every CLI call and the holder's hook events call it.
func (s *Store) Heartbeat(a Actor) error {
	if a.Session == "" {
		return nil
	}
	if l := s.peekLease(); l == nil || l.Session != a.Session {
		return nil
	} else if hb, ok := parseStamp(l.Heartbeat); ok && s.now().Sub(hb) < heartbeatEvery && l.Released == nil {
		return nil
	}
	_, err := s.update(a, func(t *tx) error {
		l, err := t.loadLease()
		if err != nil || l == nil || l.Session != a.Session || !s.leaseLive(l, t.now) {
			return err
		}
		l.Heartbeat = stampMs(t.now)
		t.leaseDirty = true
		return nil
	})
	return err
}

// ReleaseLease gives the lease up when a's session holds it.
func (s *Store) ReleaseLease(a Actor) error {
	if a.Session == "" {
		return nil
	}
	_, err := s.update(a, func(t *tx) error {
		l, err := t.loadLease()
		if err != nil || l == nil || l.Session != a.Session || l.Released != nil {
			return err
		}
		at := stampMs(t.now)
		l.Released = &at
		t.leaseDirty = true
		t.emit("orchestrator.disconnected", 0, map[string]any{"session": l.Session, "reason": "released"}, false)
		return nil
	})
	return err
}

// ExpireLease is the server's 30-second check: when a lease that was not released has gone
// stale it is marked released and orchestrator.disconnected (stale) is emitted once.
func (s *Store) ExpireLease(a Actor) (bool, error) {
	l := s.peekLease()
	if l == nil || l.Released != nil || s.leaseLive(l, s.now()) {
		return false, nil
	}
	expired := false
	_, err := s.update(a, func(t *tx) error {
		l, err := t.loadLease()
		if err != nil || l == nil || l.Released != nil || s.leaseLive(l, t.now) {
			return err
		}
		at := stampMs(t.now)
		l.Released = &at
		t.leaseDirty = true
		expired = true
		t.emit("orchestrator.disconnected", 0, map[string]any{"session": l.Session, "reason": "stale"}, false)
		return nil
	})
	return expired, err
}

func (s *Store) peekLease() *Lease {
	data, err := readFile(s.path("runtime", "orchestrator.json"))
	if err != nil {
		return nil
	}
	var l Lease
	if json.Unmarshal(data, &l) != nil || l.Schema != leaseSchema {
		return nil
	}
	return &l
}
