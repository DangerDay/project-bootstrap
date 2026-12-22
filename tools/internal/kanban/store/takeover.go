package store

// TakeOverLease is AcquireLease for a session that replaced the holder inside the same client, as
// Claude Code's /clear does: the conversation gets a new session id while the old one's lease is
// still live. A live lease held by another session of the same client passes to a, unless both
// pids are known and differ (then it is another running client, and a gets lease_held as from
// AcquireLease). It emits orchestrator.disconnected (reason replaced) and orchestrator.connected,
// as taking a stale lease does. The session-start hook calls it for source "clear" only.
func (s *Store) TakeOverLease(a Actor) (LeaseStatus, error) {
	var ls LeaseStatus
	_, err := s.update(a, func(t *tx) error {
		l, err := t.loadLease()
		if err != nil {
			return err
		}
		if a.Session != "" && a.Client != "" && l != nil && l.Released == nil && l.Session != a.Session &&
			l.Client == a.Client && (l.PID == 0 || a.PID == 0 || l.PID == a.PID) && s.leaseLive(l, t.now) {
			at := stampMs(t.now)
			l.Released = &at
			t.leaseDirty = true
			t.emit("orchestrator.disconnected", 0, map[string]any{"session": l.Session, "reason": "replaced"}, false)
		}
		if err := t.claimLease(); err != nil {
			return err
		}
		l, err = t.loadLease()
		ls = s.leaseStatus(l, t.now)
		return err
	})
	return ls, err
}
