package store

import "strings"

// LandMerged is the git poller's land (CONTRACT.md section 4.2, land): Land, but only while card
// id is still an In flight task whose branch is branch. Anything else, such as a manual land,
// requeue, or new dispatch that got there first, is no change and returns a nil view with no
// error, so the poller and a manual land can race safely under the board lock.
func (s *Store) LandMerged(a Actor, id int, branch, commit string) (*View, error) {
	commit = strings.ToLower(strings.TrimSpace(commit))
	if !shaRE.MatchString(commit) {
		return nil, errorf(CodeBadRequest, "commit must be a commit sha (7 to 64 hex characters), got %q", commit)
	}
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if CodeOf(err) == CodeNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		if c.Kind != KindTask || lane != InFlight || c.Branch == nil || *c.Branch != branch {
			return nil
		}
		if err := t.claimLease(); err != nil {
			return err
		}
		next := c.clone()
		next.Landed = strPtr(commit)
		next.Outcome = strPtr(OutcomeLanded)
		next.Ask = nil
		to := t.landLane()
		if err := invalidFrom(id, validateCard(next, to)); err != nil {
			return err
		}
		*c = *next
		t.finish(c, lane, to, OutcomeLanded, "land", map[string]any{"commit": commit})
		v = t.view(id)
		return nil
	})
	return v, err
}
