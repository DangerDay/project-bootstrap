package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Rejection is one card-patch key that was not applied, with why.
type Rejection struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// PatchResult is what ApplyPatch did: the keys it accepted, the keys it refused, and the card
// afterwards.
type PatchResult struct {
	Applied  []string    `json:"applied"`
	Rejected []Rejection `json:"rejected"`
	View     *View       `json:"-"`
}

// ReasonChanged is the rejection a card-patch key gets when the user changed that field while
// the card agent was replying.
const ReasonChanged = "changed while the agent was replying"

// patchKeys are the keys a card-patch block may set, in card order (CONTRACT.md section 10).
var patchKeys = []string{"title", "why", "goal", "done_when", "constraints", "scope", "start_here", "waits_on"}

// ApplyPatch applies a card agent's card-patch block to a task in Ready, key by key (CONTRACT.md
// section 10). Each key is decoded, checked against base (the card when the agent's turn
// started; nil skips that check), screened for secrets, and validated on its own: good keys
// apply and bad ones are rejected with a reason. "ready": true sets the live suggestion; only
// the user's click marks the card ready. The whole patch fails only when the card is missing or
// is not a task in Ready.
func (s *Store) ApplyPatch(a Actor, id int, patch map[string]json.RawMessage, base *Card) (*PatchResult, error) {
	res := &PatchResult{Applied: []string{}, Rejected: []Rejection{}}
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if c.Kind != KindTask || lane != Ready {
			return errorf(CodeInvalid, "k%d is a %s in %s; card-patch applies only to tasks in ready", id, c.Kind, lane)
		}
		reject := func(field, format string, args ...any) {
			res.Rejected = append(res.Rejected, Rejection{field, fmt.Sprintf(format, args...)})
		}
		baseline := problemSet(validateCard(c, lane))
		work := c.clone()
		for _, key := range orderedPatchKeys(patch) {
			raw := patch[key]
			if key == "ready" {
				var on bool
				if err := json.Unmarshal(raw, &on); err != nil {
					reject(key, "must be true or false")
					continue
				}
				if on && !c.HasBadge(BadgeDraft) {
					reject(key, "the card is already ready")
					continue
				}
				if on {
					lc := t.liveCard(id)
					if !lc.SuggestReady {
						lc.SuggestReady = true
						t.emit("card.updated", id, map[string]any{"fields": []string{"suggest_ready"}, "cause": "suggest"}, true)
					}
				}
				res.Applied = append(res.Applied, key)
				continue
			}
			if !contains(patchKeys, key) {
				reject(key, "not a card-patch key; allowed: %s, ready", strings.Join(patchKeys, ", "))
				continue
			}
			next := work.clone()
			if err := decodePatchValue(key, raw, next); err != nil {
				reject(key, "%v", err)
				continue
			}
			next.normalize()
			if base != nil && fieldJSON(current(c, key)) != fieldJSON(current(base, key)) {
				reject(key, ReasonChanged)
				continue
			}
			if what, ok := SecretIn(fieldJSON(current(next, key))); ok {
				reject(key, "looks like %s; no secrets in cards", what)
				continue
			}
			var fresh []string
			for _, p := range validateCard(next, lane) {
				if !baseline[p.msg] {
					fresh = append(fresh, p.msg)
				}
			}
			if len(fresh) > 0 {
				reject(key, "%s", strings.Join(fresh, "; "))
				continue
			}
			if key == "waits_on" {
				if err := t.checkWaitsOn(next); err != nil {
					reject(key, "%s", strings.TrimPrefix(err.Error(), fmt.Sprintf("k%d: ", id)))
					continue
				}
			}
			work = next
			res.Applied = append(res.Applied, key)
		}
		var changed []string
		for _, key := range patchKeys {
			if fieldJSON(current(work, key)) != fieldJSON(current(c, key)) {
				changed = append(changed, key)
			}
		}
		if len(changed) > 0 {
			if contains(changed, "waits_on") {
				t.depsChanged = true
			}
			*c = *work
			t.touch(c)
			t.emit("card.updated", id, map[string]any{"fields": changed, "cause": "patch"}, true)
		}
		res.View = t.view(id)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// orderedPatchKeys is patch's keys in card order, then ready, then anything else sorted.
func orderedPatchKeys(patch map[string]json.RawMessage) []string {
	var out, extra []string
	for _, k := range append(append([]string{}, patchKeys...), "ready") {
		if _, ok := patch[k]; ok {
			out = append(out, k)
		}
	}
	for k := range patch {
		if !contains(patchKeys, k) && k != "ready" {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	return append(out, extra...)
}

// decodePatchValue decodes one card-patch value into c's field.
func decodePatchValue(key string, raw json.RawMessage, c *Card) error {
	if t := bytes.TrimSpace(raw); len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return fmt.Errorf("must not be null; send an empty value to clear it")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var err error
	switch key {
	case "title", "why", "goal":
		var v string
		if err = dec.Decode(&v); err == nil {
			switch key {
			case "title":
				c.Title = v
			case "why":
				c.Why = v
			case "goal":
				c.Goal = v
			}
		} else {
			err = fmt.Errorf("must be a string")
		}
	case "done_when", "scope", "start_here":
		var v []string
		if err = dec.Decode(&v); err == nil && v != nil {
			switch key {
			case "done_when":
				c.DoneWhen = v
			case "scope":
				c.Scope = v
			default:
				c.StartHere = v
			}
		} else {
			err = fmt.Errorf("must be an array of strings")
		}
	case "constraints":
		var v []Constraint
		if err = dec.Decode(&v); err == nil && v != nil {
			c.Constraints = v
		} else {
			err = fmt.Errorf("must be an array of {text, source} objects")
		}
	case "waits_on":
		var v []int
		if err = dec.Decode(&v); err == nil && v != nil {
			c.WaitsOn = v
		} else {
			err = fmt.Errorf("must be an array of card ids")
		}
	}
	return err
}

func problemSet(ps []problem) map[string]bool {
	m := map[string]bool{}
	for _, p := range ps {
		m[p.msg] = true
	}
	return m
}
