package store

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// NewTask is a task card to add.
type NewTask struct {
	Title       string
	Why         string
	Goal        string
	DoneWhen    []string
	Constraints []Constraint
	Scope       []string
	StartHere   []string
	WaitsOn     []int
	Draft       bool
	Top         bool
}

// NewOption is one option of a new decision; ids are assigned a, b, c in order.
type NewOption struct {
	Label       string
	Consequence string
}

// NewDecision is a decision card to post to Waiting on me.
type NewDecision struct {
	Title     string
	Why       string
	Question  string
	Options   []NewOption
	Recommend string // an option id or label; empty for none
}

// Patch is an edit: nil fields are left alone. Decode request bodies into it with unknown keys
// disallowed. An empty string clears ask, branch, and recommendation.
type Patch struct {
	Title          *string       `json:"title,omitempty"`
	Why            *string       `json:"why,omitempty"`
	Goal           *string       `json:"goal,omitempty"`
	DoneWhen       *[]string     `json:"done_when,omitempty"`
	Constraints    *[]Constraint `json:"constraints,omitempty"`
	Scope          *[]string     `json:"scope,omitempty"`
	StartHere      *[]string     `json:"start_here,omitempty"`
	WaitsOn        *[]int        `json:"waits_on,omitempty"`
	Ask            *string       `json:"ask,omitempty"`
	Branch         *string       `json:"branch,omitempty"`
	Question       *string       `json:"question,omitempty"`
	Options        *[]Option     `json:"options,omitempty"`
	Recommendation *string       `json:"recommendation,omitempty"`
}

// Fields are the keys the patch sets, in card order.
func (p *Patch) Fields() []string {
	var out []string
	for _, f := range p.fields() {
		if f.set {
			out = append(out, f.name)
		}
	}
	return out
}

type patchField struct {
	name  string
	set   bool
	value func() any // the patch's value, normalized as stored
}

func (p *Patch) fields() []patchField {
	return []patchField{
		{"title", p.Title != nil, func() any { return OneLine(*p.Title) }},
		{"why", p.Why != nil, func() any { return OneLine(*p.Why) }},
		{"goal", p.Goal != nil, func() any { return OneLine(*p.Goal) }},
		{"done_when", p.DoneWhen != nil, func() any { return oneLineList(*p.DoneWhen) }},
		{"constraints", p.Constraints != nil, func() any {
			c := Card{Constraints: *p.Constraints}
			c.normalize()
			return c.Constraints
		}},
		{"scope", p.Scope != nil, func() any { return oneLineList(*p.Scope) }},
		{"start_here", p.StartHere != nil, func() any { return oneLineList(*p.StartHere) }},
		{"waits_on", p.WaitsOn != nil, func() any { return nonNilI(append([]int{}, (*p.WaitsOn)...)) }},
		{"ask", p.Ask != nil, func() any { return oneLinePtr(p.Ask) }},
		{"branch", p.Branch != nil, func() any { return oneLinePtr(p.Branch) }},
		{"question", p.Question != nil, func() any { return OneLine(*p.Question) }},
		{"options", p.Options != nil, func() any {
			c := Card{Options: *p.Options}
			c.normalize()
			return c.Options
		}},
		{"recommendation", p.Recommendation != nil, func() any {
			c := Card{Recommendation: cloneStr(p.Recommendation)}
			c.normalize()
			return c.Recommendation
		}},
	}
}

// current is the card's stored value of field, for stale comparison.
func current(c *Card, field string) any {
	switch field {
	case "title":
		return c.Title
	case "why":
		return c.Why
	case "goal":
		return c.Goal
	case "done_when":
		return nonNil(c.DoneWhen)
	case "constraints":
		return nonNilC(c.Constraints)
	case "scope":
		return nonNil(c.Scope)
	case "start_here":
		return nonNil(c.StartHere)
	case "waits_on":
		return nonNilI(c.WaitsOn)
	case "ask":
		return c.Ask
	case "branch":
		return c.Branch
	case "question":
		return c.Question
	case "options":
		return nonNilO(c.Options)
	case "recommendation":
		return c.Recommendation
	}
	return nil
}

var (
	taskFields     = map[string]bool{"title": true, "why": true, "goal": true, "done_when": true, "constraints": true, "scope": true, "start_here": true, "waits_on": true, "ask": true, "branch": true, "options": true, "recommendation": true}
	decisionFields = map[string]bool{"title": true, "why": true, "question": true, "options": true, "recommendation": true}
)

// allocate is the next card id: next_id, moved past any card file already on disk (a merge can
// bring one in).
func (t *tx) allocate() int {
	id := t.board.NextID
	if id < 1 {
		id = 1
	}
	for _, lane := range AllLanes {
		for _, x := range t.board.Lanes.Get(lane) {
			if x >= id {
				id = x + 1
			}
		}
	}
	if entries, err := os.ReadDir(t.s.path("cards")); err == nil {
		for _, e := range entries {
			if n, ok := cardFileID(e.Name()); ok && n >= id {
				id = n + 1
			}
		}
	}
	t.board.NextID = id + 1
	t.boardDirty = true
	return id
}

var cardFileRE = regexp.MustCompile(`^([0-9]{4,})\.json$`)

// cardFileID is the id a card file name stands for, when it is a canonical card file name.
func cardFileID(name string) (int, bool) {
	m := cardFileRE.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 || n > maxID || CardFileName(n) != name {
		return 0, false
	}
	return n, true
}

func (t *tx) newCard(kind Kind) *Card {
	id := t.allocate()
	stamp := stampSec(t.now)
	c := &Card{Schema: schemaVersion, ID: id, Kind: kind, Badges: []string{}, DoneWhen: []string{},
		Constraints: []Constraint{}, Scope: []string{}, StartHere: []string{}, WaitsOn: []int{}, Options: []Option{},
		Created: stamp, Updated: stamp}
	t.cards[id] = c
	t.cardOrig[id] = nil
	t.created[id] = true
	t.dirty[id] = true
	return c
}

// checkWaitsOn validates a card's dependencies against the board.
func (t *tx) checkWaitsOn(c *Card) error {
	for _, w := range c.WaitsOn {
		if w == c.ID {
			return errorf(CodeInvalid, "k%d cannot wait on itself", c.ID)
		}
		if _, _, ok := t.board.Lanes.Find(w); !ok {
			return errorf(CodeInvalid, "k%d cannot wait on k%d: no such card", c.ID, w)
		}
	}
	return t.checkCycle(c)
}

// Add creates a task in Ready: at the bottom, or the top with Top. A non-draft needs a goal and
// at least one done-when.
func (s *Store) Add(a Actor, in NewTask) (*View, error) {
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c := t.newCard(KindTask)
		c.Title, c.Why, c.Goal = in.Title, in.Why, in.Goal
		c.DoneWhen = append([]string{}, in.DoneWhen...)
		c.Constraints = append([]Constraint{}, in.Constraints...)
		c.Scope = append([]string{}, in.Scope...)
		c.StartHere = append([]string{}, in.StartHere...)
		c.WaitsOn = append([]int{}, in.WaitsOn...)
		if in.Draft {
			c.Badges = []string{BadgeDraft}
		}
		c.normalize()
		if err := invalidFrom(c.ID, validateCard(c, Ready)); err != nil {
			return err
		}
		if err := t.checkWaitsOn(c); err != nil {
			return err
		}
		t.moveTo(c.ID, Ready, in.Top)
		t.emit("card.created", c.ID, map[string]any{"cause": "add"}, true, Ready)
		v = t.view(c.ID)
		return nil
	})
	return v, err
}

// Decide posts a decision card to the bottom of Waiting on me.
func (s *Store) Decide(a Actor, in NewDecision) (*View, error) {
	if len(in.Options) < minOptions || len(in.Options) > maxOptions {
		return nil, errorf(CodeBadRequest, "a decision needs %d to %d options, got %d", minOptions, maxOptions, len(in.Options))
	}
	opts, rec, err := askOptions(in.Options, in.Recommend)
	if err != nil {
		return nil, err
	}
	var v *View
	_, err = s.update(a, func(t *tx) error {
		c := t.newCard(KindDecision)
		c.Question, c.Why = in.Question, in.Why
		c.Title = in.Title
		if strings.TrimSpace(c.Title) == "" {
			c.Title = in.Question
			if r := []rune(OneLine(c.Title)); len(r) > maxTitle {
				c.Title = string(r[:maxTitle-3]) + "..."
			}
		}
		c.Options, c.Recommendation = opts, rec
		c.normalize()
		if err := invalidFrom(c.ID, validateCard(c, WaitingOnMe)); err != nil {
			return err
		}
		t.moveTo(c.ID, WaitingOnMe, false)
		t.emit("card.created", c.ID, map[string]any{"cause": "decide"}, true, WaitingOnMe)
		v = t.view(c.ID)
		return nil
	})
	return v, err
}

// Edit changes the fields set holds. With base, every set field must equal its base value in the
// current card or the edit is refused as stale with the current view; without base it applies.
// cause is the card.updated cause: "edit" (the default) or "patch" for card agents.
func (s *Store) Edit(a Actor, id int, set Patch, base *Patch, cause string) (*View, error) {
	if cause == "" {
		cause = "edit"
	}
	fields := set.Fields()
	if len(fields) == 0 {
		return nil, errorf(CodeBadRequest, "an edit needs at least one field")
	}
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if lane == Done {
			return errorf(CodeInvalid, "k%d is in done and read-only; reopen it to change it", id)
		}
		if lane == Review {
			return errorf(CodeInvalid, "k%d is in review and read-only; send it back to change it", id)
		}
		allowed := taskFields
		if c.Kind == KindDecision {
			allowed = decisionFields
			if c.Answer != nil {
				return errorf(CodeInvalid, "k%d is answered and read-only", id)
			}
		}
		for _, f := range fields {
			if !allowed[f] {
				return errorf(CodeInvalid, "k%d is a %s card; %s cannot be edited on it", id, c.Kind, f)
			}
		}
		if set.Ask != nil && lane != WaitingOnMe && OneLine(*set.Ask) != "" {
			return errorf(CodeInvalid, "k%d is in %s, and only a card waiting on you has an ask. To ask the user, move it there: wait-on-me %d --reason \"<what you need>\"", id, lane, id)
		}
		if c.Kind == KindTask && lane != WaitingOnMe &&
			((set.Options != nil && len(*set.Options) > 0) || (set.Recommendation != nil && OneLine(*set.Recommendation) != "")) {
			return errorf(CodeInvalid, "k%d is in %s, and only a task waiting on you offers options. To ask the user to choose: wait-on-me %d --reason \"<question>\" --option <label> --option <label>", id, lane, id)
		}
		if base != nil {
			baseFields := map[string]patchField{}
			for _, f := range base.fields() {
				if f.set {
					baseFields[f.name] = f
				}
			}
			var stale []string
			for _, f := range set.fields() {
				if !f.set {
					continue
				}
				b, ok := baseFields[f.name]
				if !ok {
					return errorf(CodeBadRequest, "base must hold every edited field; %s is missing", f.name)
				}
				if fieldJSON(b.value()) != fieldJSON(current(c, f.name)) {
					stale = append(stale, f.name)
				}
			}
			if len(stale) > 0 {
				return &Error{Code: CodeStale, Card: t.view(id), Message: fmt.Sprintf(
					"k%d changed since you loaded it (%s); here is the current card", id, strings.Join(stale, ", "))}
			}
		}

		next := c.clone()
		if set.Title != nil {
			next.Title = *set.Title
		}
		if set.Why != nil {
			next.Why = *set.Why
		}
		if set.Goal != nil {
			next.Goal = *set.Goal
		}
		if set.DoneWhen != nil {
			next.DoneWhen = append([]string{}, (*set.DoneWhen)...)
		}
		if set.Constraints != nil {
			next.Constraints = append([]Constraint{}, (*set.Constraints)...)
		}
		if set.Scope != nil {
			next.Scope = append([]string{}, (*set.Scope)...)
		}
		if set.StartHere != nil {
			next.StartHere = append([]string{}, (*set.StartHere)...)
		}
		if set.WaitsOn != nil {
			next.WaitsOn = append([]int{}, (*set.WaitsOn)...)
		}
		if set.Ask != nil {
			next.Ask = cloneStr(set.Ask)
		}
		if set.Branch != nil {
			next.Branch = cloneStr(set.Branch)
		}
		if set.Question != nil {
			next.Question = *set.Question
		}
		if set.Options != nil {
			next.Options = append([]Option{}, (*set.Options)...)
		}
		if set.Recommendation != nil {
			next.Recommendation = cloneStr(set.Recommendation)
		}
		next.normalize()
		if lane == WaitingOnMe && c.Kind == KindTask && next.Ask == nil {
			return errorf(CodeInvalid, "k%d is waiting on you and needs an ask; requeue it to clear the ask", id)
		}
		if err := invalidFrom(id, validateCard(next, lane)); err != nil {
			return err
		}
		var changed []string
		for _, f := range fields {
			if fieldJSON(current(next, f)) != fieldJSON(current(c, f)) {
				changed = append(changed, f)
			}
		}
		if len(changed) == 0 {
			v = t.view(id)
			return nil
		}
		if set.WaitsOn != nil {
			if err := t.checkWaitsOn(next); err != nil {
				return err
			}
			t.depsChanged = true
		}
		*c = *next
		t.touch(c)
		t.emit("card.updated", id, map[string]any{"fields": changed, "cause": cause}, true)
		v = t.view(id)
		return nil
	})
	return v, err
}

// MarkReady removes draft from a Ready task; it then needs a goal and a done-when. A card that
// is already ready is left alone.
func (s *Store) MarkReady(a Actor, id int) (*View, error) {
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if lane != Ready || c.Kind != KindTask {
			return errorf(CodeInvalid, "k%d is a %s in %s; only ready tasks are marked ready", id, c.Kind, lane)
		}
		if !c.HasBadge(BadgeDraft) {
			v = t.view(id)
			return nil
		}
		next := c.clone()
		next.Badges = removeStr(next.Badges, BadgeDraft)
		if err := invalidFrom(id, validateCard(next, Ready)); err != nil {
			return err
		}
		*c = *next
		t.touch(c)
		if lc := t.loadLive().Cards[idKey(id)]; lc != nil && lc.SuggestReady {
			lc.SuggestReady = false
			t.liveDirty = true
		}
		t.emit("card.updated", id, map[string]any{"fields": []string{"badges"}, "cause": "ready"}, true)
		v = t.view(id)
		return nil
	})
	return v, err
}

func removeStr(list []string, v string) []string {
	out := []string{}
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// Delete removes a card from any lane and deletes its file. Deleting an In flight card needs the
// lease; watch tells the orchestrator to stop its agent.
func (s *Store) Delete(a Actor, id int) error {
	_, err := s.update(a, func(t *tx) error {
		lane, _, ok := t.board.Lanes.Find(id)
		if !ok {
			return errorf(CodeNotFound, "no card k%d on the board", id)
		}
		if lane == InFlight {
			if err := t.claimLease(); err != nil {
				return err
			}
		}
		title := ""
		if c := t.cardState(id, false); c != nil {
			title = c.Title
		}
		t.removeFromLanes(id)
		t.deleted[id] = true
		delete(t.dirty, id)
		t.clearLive(id)
		t.emit("card.deleted", id, map[string]any{"from": lane, "title": title, "cause": "delete"}, false, lane)
		t.scrubWaitsOn([]int{id})
		return nil
	})
	return err
}

// Reorder places id before another card in the same lane (before 0: at the end). Only Ready and
// Waiting on me are ordered by hand. It returns the lane's new order.
func (s *Store) Reorder(a Actor, id, before int) ([]int, error) {
	var order []int
	_, err := s.update(a, func(t *tx) error {
		lane, _, ok := t.board.Lanes.Find(id)
		if !ok {
			return errorf(CodeNotFound, "no card k%d on the board", id)
		}
		if lane != Ready && lane != WaitingOnMe {
			return errorf(CodeInvalid, "k%d is in %s; only ready and waiting_on_me are reordered by hand", id, lane)
		}
		if before == id {
			return errorf(CodeBadRequest, "a card cannot move before itself")
		}
		if before != 0 {
			if bl, _, ok := t.board.Lanes.Find(before); !ok || bl != lane {
				return errorf(CodeInvalid, "k%d is not in %s with k%d", before, lane, id)
			}
		}
		old := append([]int{}, t.board.Lanes.Get(lane)...)
		ids := []int{}
		for _, x := range old {
			if x != id {
				ids = append(ids, x)
			}
		}
		pos := len(ids)
		for i, x := range ids {
			if x == before {
				pos = i
			}
		}
		ids = append(ids[:pos], append([]int{id}, ids[pos:]...)...)
		order = ids
		if fieldJSON(ids) == fieldJSON(old) {
			return nil
		}
		t.board.Lanes.set(lane, ids)
		t.boardDirty = true
		t.emit("card.moved", id, map[string]any{"from": lane, "to": lane, "cause": "reorder"}, true, lane)
		return nil
	})
	return order, err
}

// Start moves a task to In flight and registers its agent. The card must be ready (not draft,
// not blocked) or waiting on the user. Needs the lease.
func (s *Store) Start(a Actor, id int, agent AgentRef, branch string) (*View, error) {
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if c.Kind != KindTask || (lane != Ready && lane != WaitingOnMe) {
			return errorf(CodeInvalid, "k%d is a %s in %s; start takes a ready or waiting task", id, c.Kind, lane)
		}
		if c.HasBadge(BadgeDraft) {
			return errorf(CodeInvalid, "k%d is a draft; it is started once marked ready", id)
		}
		if b := blockedBy(c, &t.board.Lanes, t.cardNow); len(b) > 0 {
			return errorf(CodeInvalid, "k%d is blocked by %s", id, idList(b))
		}
		if err := t.claimLease(); err != nil {
			return err
		}
		if agent.Client == "" {
			agent.Client = a.Client
		}
		if agent.Client == "" {
			agent.Client = "claude"
		}
		agent.Started = stampSec(t.now)
		next := c.clone()
		next.Agent = &agent
		if strings.TrimSpace(branch) != "" {
			next.Branch = strPtr(branch)
		}
		next.clearAsk()
		next.normalize()
		if err := invalidFrom(id, validateCard(next, InFlight)); err != nil {
			return err
		}
		*c = *next
		t.touch(c)
		t.moveTo(id, InFlight, false)
		t.clearLive(id)
		t.emit("card.moved", id, map[string]any{"from": lane, "to": InFlight, "cause": "start"}, true, lane, InFlight)
		v = t.view(id)
		return nil
	})
	return v, err
}

func idList(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = "k" + strconv.Itoa(id)
	}
	return strings.Join(parts, ", ")
}

// finish moves a card to the top of lane to (Review or Done) with an outcome. Its live state goes,
// except, into Review, the agent's last verify result: the user reviews with it in view.
func (t *tx) finish(c *Card, from, to Lane, outcome, cause string, extra map[string]any) {
	c.Outcome = strPtr(outcome)
	c.clearAsk()
	c.Badges = removeStr(c.Badges, BadgeDraft)
	t.touch(c)
	t.moveTo(c.ID, to, true)
	var verify *Verify
	if lc := t.loadLive().Cards[idKey(c.ID)]; to == Review && lc != nil && lc.Verify != nil {
		v := *lc.Verify
		verify = &v
	}
	t.clearLive(c.ID)
	if verify != nil {
		t.loadLive().Card(c.ID).Verify = verify
		t.liveDirty = true
	}
	t.depsChanged = true
	data := map[string]any{"from": from, "to": to, "cause": cause}
	for k, v := range extra {
		data[k] = v
	}
	t.emit("card.moved", c.ID, data, true, from, to)
}

// landLane is where a landed task goes: the top of Review while settings.review is on, else Done.
func (t *tx) landLane() Lane {
	if t.board.Settings.Review {
		return Review
	}
	return Done
}

// Land moves a task from In flight (or Waiting on me) to Review (Done with settings.review off)
// with its landing commit. Needs the lease.
func (s *Store) Land(a Actor, id int, commit string) (*View, error) {
	commit = strings.ToLower(strings.TrimSpace(commit))
	if !shaRE.MatchString(commit) {
		return nil, errorf(CodeBadRequest, "--commit must be a commit sha (7 to 64 hex characters), got %q", commit)
	}
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if c.Kind != KindTask || (lane != InFlight && lane != WaitingOnMe) {
			return errorf(CodeInvalid, "k%d is a %s in %s; land takes an in_flight or waiting task", id, c.Kind, lane)
		}
		if err := t.claimLease(); err != nil {
			return err
		}
		next := c.clone()
		next.Landed = strPtr(commit)
		next.Outcome = strPtr(OutcomeLanded)
		next.clearAsk()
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

// Reviewed moves a card from Review to the top of Done: the user looked at it, or chose not to.
// Its file does not change.
func (s *Store) Reviewed(a Actor, id int) (*View, error) {
	var v *View
	_, err := s.update(a, func(t *tx) error {
		if _, lane, err := t.mustCard(id); err != nil {
			return err
		} else if lane != Review {
			return errorf(CodeInvalid, "k%d is in %s; only cards in review are marked reviewed", id, lane)
		}
		t.reviewed(id, "reviewed")
		v = t.view(id)
		return nil
	})
	return v, err
}

// ReviewedAll moves every card in Review to the top of Done, keeping their order, and returns
// their ids. An empty Review is no change.
func (s *Store) ReviewedAll(a Actor) ([]int, error) {
	var ids []int
	_, err := s.update(a, func(t *tx) error {
		ids = append([]int{}, t.board.Lanes.Review...)
		for i := len(ids) - 1; i >= 0; i-- {
			t.reviewed(ids[i], "reviewed")
		}
		return nil
	})
	if ids == nil {
		ids = []int{}
	}
	return ids, err
}

// reviewed moves id from Review to the top of Done with one card.moved event. Its verify result
// and git summary go with it.
func (t *tx) reviewed(id int, cause string) {
	t.moveTo(id, Done, true)
	t.clearLive(id)
	t.emit("card.moved", id, map[string]any{"from": Review, "to": Done, "cause": cause}, true, Review, Done)
}

// RecordLanding keeps what card id's landing brought into main on its live entry while it sits in
// Review, and emits git.activity (merged) so the page shows it at once. Every landing path calls it
// after the landing, when git could tell in time. A card no longer in Review is left alone.
func (s *Store) RecordLanding(a Actor, id int, g GitSummary) error {
	_, err := s.update(a, func(t *tx) error {
		if lane, _, ok := t.board.Lanes.Find(id); !ok || lane != Review {
			return nil
		}
		t.loadLive().Card(id).Git = &g
		t.liveDirty = true
		t.emit("git.activity", id, map[string]any{"branch": g.Branch, "ahead": g.Ahead,
			"files_changed": g.FilesChanged, "merged": true}, true)
		return nil
	})
	return err
}

// SendBack returns a card in Review for more work: a new task at the top of Ready made as reopen
// makes it (reopened_from the original, the rest copied), with the user's note as its why (the
// original's when the note is empty), a draft unless ready. The original moves to the top of Done.
// It returns the new card.
func (s *Store) SendBack(a Actor, id int, note string, ready bool) (*View, error) {
	note = OneLine(note)
	var v *View
	_, err := s.update(a, func(t *tx) error {
		old, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if lane != Review || old.Kind != KindTask {
			return errorf(CodeInvalid, "k%d is a %s in %s; send back takes a card in review", id, old.Kind, lane)
		}
		c := t.reopen(old)
		if note != "" {
			c.Why = note
		}
		if ready {
			c.Badges = []string{}
		}
		if err := invalidFrom(c.ID, validateCard(c, Ready)); err != nil {
			return err
		}
		t.reviewed(id, "sendback")
		t.emit("card.created", c.ID, map[string]any{"cause": "sendback"}, true, Ready)
		v = t.view(c.ID)
		return nil
	})
	return v, err
}

// Record notes where the orchestrator recorded an answered decision.
func (s *Store) Record(a Actor, id int, path string) (*View, error) {
	path = OneLine(path)
	if path == "" {
		return nil, errorf(CodeBadRequest, "--recorded-in needs the path the decision was recorded in")
	}
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if c.Kind != KindDecision || lane != Done || c.Answer == nil {
			return errorf(CodeInvalid, "k%d is not an answered decision; land --recorded-in takes one", id)
		}
		if strVal(c.Answer.RecordedIn) == path {
			v = t.view(id)
			return nil
		}
		c.Answer.RecordedIn = strPtr(path)
		t.touch(c)
		t.emit("card.updated", id, map[string]any{"fields": []string{"answer"}, "cause": "recorded"}, true)
		v = t.view(id)
		return nil
	})
	return v, err
}

// Requeue puts a task back at the top of Ready, clearing its agent and its ask (kept with a reply
// that answered it). Needs the lease when the card is In flight.
func (s *Store) Requeue(a Actor, id int) (*View, error) {
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if c.Kind != KindTask || (lane != InFlight && lane != WaitingOnMe) {
			return errorf(CodeInvalid, "k%d is a %s in %s; requeue takes an in_flight or waiting task", id, c.Kind, lane)
		}
		if lane == InFlight {
			if err := t.claimLease(); err != nil {
				return err
			}
		}
		next := c.clone()
		next.Agent = nil
		next.clearAsk()
		if err := invalidFrom(id, validateCard(next, Ready)); err != nil {
			return err
		}
		*c = *next
		t.touch(c)
		t.moveTo(id, Ready, true)
		t.clearLive(id)
		t.emit("card.moved", id, map[string]any{"from": lane, "to": Ready, "cause": "requeue"}, true, lane, Ready)
		v = t.view(id)
		return nil
	})
	return v, err
}

// Drop abandons a card: it goes to the top of Done with outcome dropped. Needs the lease when
// the card is In flight.
func (s *Store) Drop(a Actor, id int) (*View, error) {
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if lane == Done {
			return errorf(CodeInvalid, "k%d is already in done", id)
		}
		if lane == Review {
			return errorf(CodeInvalid, "k%d landed and is in review; mark it reviewed or send it back", id)
		}
		if lane == InFlight {
			if err := t.claimLease(); err != nil {
				return err
			}
		}
		t.finish(c, lane, Done, OutcomeDropped, "drop", nil)
		v = t.view(id)
		return nil
	})
	return v, err
}

// NewAsk is what a task waiting on the user asks: the question, and optionally 2 to 6 options
// (ids a, b, c in order) with a recommended one, as a decision offers them.
type NewAsk struct {
	Reason    string
	Options   []NewOption
	Recommend string // an option id or label; empty for none
}

// askOptions builds a question's options, ids assigned a, b, c in order, and finds the recommended
// one by id or label.
func askOptions(in []NewOption, recommend string) ([]Option, *string, error) {
	c := Card{Options: []Option{}}
	for i, o := range in {
		c.Options = append(c.Options, Option{ID: string(optionIDSet[i]), Label: o.Label, Consequence: o.Consequence})
	}
	c.normalize()
	rec := strings.TrimSpace(recommend)
	if rec == "" {
		return c.Options, nil, nil
	}
	for _, o := range c.Options {
		if strings.EqualFold(rec, o.ID) || strings.EqualFold(OneLine(rec), o.Label) {
			return c.Options, strPtr(o.ID), nil
		}
	}
	return nil, nil, errorf(CodeBadRequest, "--recommend %q is not an option id or label", rec)
}

// WaitOnMe moves a task to the bottom of Waiting on me with what it waits on the user for. On a
// card already waiting it only updates the ask. Needs the lease when the card is In flight.
func (s *Store) WaitOnMe(a Actor, id int, reason string) (*View, error) {
	return s.WaitOnMeWith(a, id, NewAsk{Reason: reason})
}

// WaitOnMeWith is WaitOnMe with options the user can pick from on the board (Reply). On a card
// already waiting it replaces the question, options, and recommendation. A reply left from an
// earlier question goes: this is a new one.
func (s *Store) WaitOnMeWith(a Actor, id int, in NewAsk) (*View, error) {
	reason := OneLine(in.Reason)
	if reason == "" {
		return nil, errorf(CodeBadRequest, "--reason is required: what the card waits on you for")
	}
	if n := len(in.Options); n == 1 || n > maxOptions {
		return nil, errorf(CodeBadRequest, "a question offers %d to %d options, got %d", minOptions, maxOptions, n)
	}
	if len(in.Options) == 0 && strings.TrimSpace(in.Recommend) != "" {
		return nil, errorf(CodeBadRequest, "--recommend needs the --option it names")
	}
	opts, rec, err := askOptions(in.Options, in.Recommend)
	if err != nil {
		return nil, err
	}
	var v *View
	_, err = s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if c.Kind != KindTask || Landed(lane) {
			return errorf(CodeInvalid, "k%d is a %s in %s; wait-on-me takes a ready, in_flight, or waiting task", id, c.Kind, lane)
		}
		if c.HasBadge(BadgeDraft) {
			return errorf(CodeInvalid, "k%d is a draft the user is still shaping; mark it ready first", id)
		}
		if lane == InFlight {
			if err := t.claimLease(); err != nil {
				return err
			}
		}
		next := c.clone()
		next.Ask, next.Options, next.Recommendation, next.Reply = strPtr(reason), opts, rec, nil
		if err := invalidFrom(id, validateCard(next, WaitingOnMe)); err != nil {
			return err
		}
		if lane == WaitingOnMe {
			var changed []string
			for _, f := range []string{"ask", "options", "recommendation"} {
				if fieldJSON(current(next, f)) != fieldJSON(current(c, f)) {
					changed = append(changed, f)
				}
			}
			if len(changed) > 0 {
				*c = *next
				t.touch(c)
				t.emit("card.updated", id, map[string]any{"fields": changed, "cause": "edit"}, true)
			}
			v = t.view(id)
			return nil
		}
		*c = *next
		t.touch(c)
		t.moveTo(id, WaitingOnMe, false)
		t.clearLive(id)
		t.emit("card.moved", id, map[string]any{"from": lane, "to": WaitingOnMe, "cause": "wait-on-me"}, true, lane, WaitingOnMe)
		v = t.view(id)
		return nil
	})
	return v, err
}

// Reply records the user's answer to a task waiting on them, an option, a note, or both, and
// moves it to the top of Ready with its agent and live state cleared, as requeue does. The ask
// and options stay beside the reply as the question it answered. The orchestrator hears it as it
// hears a decision's answer, and the card's next agent reads it in its brief.
func (s *Store) Reply(a Actor, id int, option, note string) (*View, error) {
	option = strings.ToLower(strings.TrimSpace(option))
	note = OneLine(note)
	if option == "" && note == "" {
		return nil, errorf(CodeBadRequest, "a reply needs an option, a note, or both")
	}
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if c.Kind != KindTask || lane != WaitingOnMe {
			return errorf(CodeInvalid, "k%d is a %s in %s; a reply answers a task waiting on you", id, c.Kind, lane)
		}
		reply := &Reply{Note: note, Answered: stampSec(t.now)}
		data := map[string]any{"option": nil, "label": "", "note": note}
		if option != "" {
			label := ""
			for _, o := range c.Options {
				if o.ID == option {
					label = o.Label
				}
			}
			if label == "" {
				return errorf(CodeBadRequest, "k%d has no option %q", id, option)
			}
			reply.Option = strPtr(option)
			data["option"], data["label"] = option, label
		}
		next := c.clone()
		next.Reply, next.Agent = reply, nil
		if err := invalidFrom(id, validateCard(next, Ready)); err != nil {
			return err
		}
		*c = *next
		t.touch(c)
		t.moveTo(id, Ready, true)
		t.clearLive(id)
		t.emit("card.moved", id, map[string]any{"from": lane, "to": Ready, "cause": "reply", "reply": data}, true, lane, Ready)
		v = t.view(id)
		return nil
	})
	return v, err
}

// Answer records the user's answer to a decision and moves it to the top of Done. The
// orchestrator then records it and calls Record.
func (s *Store) Answer(a Actor, id int, option, note string) (*View, error) {
	option = strings.ToLower(strings.TrimSpace(option))
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if c.Kind != KindDecision || lane != WaitingOnMe || c.Answer != nil {
			return errorf(CodeInvalid, "k%d is not an open decision", id)
		}
		var picked *Option
		for i := range c.Options {
			if c.Options[i].ID == option {
				picked = &c.Options[i]
			}
		}
		if picked == nil {
			return errorf(CodeBadRequest, "k%d has no option %q", id, option)
		}
		c.Answer = &Answer{Option: option, Note: OneLine(note), Answered: stampSec(t.now)}
		answer := map[string]any{"option": option, "label": picked.Label, "note": c.Answer.Note}
		t.finish(c, lane, Done, OutcomeAnswered, "answer", map[string]any{"answer": answer})
		v = t.view(id)
		return nil
	})
	return v, err
}

// Reopen makes a new draft task at the top of Ready from a Done task, linked by reopened_from.
func (s *Store) Reopen(a Actor, id int) (*View, error) {
	var v *View
	_, err := s.update(a, func(t *tx) error {
		old, lane, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if lane != Done || old.Kind != KindTask {
			return errorf(CodeInvalid, "k%d is a %s in %s; reopen takes a done task", id, old.Kind, lane)
		}
		c := t.reopen(old)
		t.emit("card.created", c.ID, map[string]any{"cause": "reopen"}, true, Ready)
		v = t.view(c.ID)
		return nil
	})
	return v, err
}

// reopen makes a new draft task at the top of Ready from task old: its title, why, goal,
// done_when, constraints, scope, and start_here, linked by reopened_from. The caller emits.
func (t *tx) reopen(old *Card) *Card {
	c := t.newCard(KindTask)
	c.Title, c.Why, c.Goal = old.Title, old.Why, old.Goal
	c.DoneWhen = append([]string{}, old.DoneWhen...)
	c.Constraints = append([]Constraint{}, old.Constraints...)
	c.Scope = append([]string{}, old.Scope...)
	c.StartHere = append([]string{}, old.StartHere...)
	c.Badges = []string{BadgeDraft}
	from := old.ID
	c.ReopenedFrom = &from
	c.normalize()
	t.moveTo(c.ID, Ready, true)
	return c
}

// AddCost adds a cost increment to a card in any lane. usd nil adds no dollars (Codex). Per-day
// totals go to runtime/costs.json. Decision cards keep no cost of their own: a chat on one
// still counts toward the day totals and emits cost.updated.
//
// A task's increment waits in costs.json too (cards), and joins the card file's cost the next
// time that file is written anyway: a lane change, a landing, an edit (tx.commit). So a cost never
// rewrites a card file by itself, and board files change only when the work does.
// Views add the waiting part, so the cost shown is always the whole.
//
// A zero-dollar increment counts as no dollar figure: it never turns a card's null usd into 0,
// so a card whose only spend came without dollars (Codex) shows tokens only. An increment of no
// tokens and no dollars (a failed turn) changes nothing and emits nothing.
func (s *Store) AddCost(a Actor, id int, tokens int64, usd *float64) (*View, error) {
	if tokens < 0 || (usd != nil && *usd < 0) {
		return nil, errorf(CodeBadRequest, "cost increments must not be negative")
	}
	if usd != nil && *usd == 0 {
		usd = nil
	}
	var v *View
	_, err := s.update(a, func(t *tx) error {
		c, _, err := t.mustCard(id)
		if err != nil {
			return err
		}
		if tokens == 0 && usd == nil {
			v = t.view(id)
			return nil
		}
		dc := t.loadCosts()
		if c.Kind == KindTask {
			key := strconv.Itoa(id)
			dc.Cards[key] = dc.Cards[key].plus(Cost{Tokens: tokens, USD: usd})
		}
		day := t.now.Local().Format("2006-01-02")
		d := dc.Days[day]
		d.Tokens += tokens
		if usd != nil {
			d.USD += *usd
		}
		dc.Days[day] = d
		t.costsDirty = true
		data := map[string]any{"tokens": tokens, "usd": usd}
		t.emit("cost.updated", id, data, true)
		v = t.view(id)
		return nil
	})
	return v, err
}

// DayCosts is runtime/costs.json: token and dollar totals per local date, and each task's cost
// not yet in its card file, keyed by card id (AddCost).
type DayCosts struct {
	Schema int                `json:"schema"`
	Days   map[string]DayCost `json:"days"`
	Cards  map[string]Cost    `json:"cards,omitempty"`
}

// plus is c with more added; dollars stay nil while neither side has any.
func (c Cost) plus(more Cost) Cost {
	c.Tokens += more.Tokens
	if more.USD != nil {
		total := *more.USD
		if c.USD != nil {
			total += *c.USD
		}
		c.USD = &total
	}
	return c
}

// loadCosts reads costs.json once per transaction; a missing or unknown file starts empty.
func (t *tx) loadCosts() *DayCosts {
	if t.costs == nil {
		var dc DayCosts
		if err := t.s.ReadRuntime("costs.json", &dc); err != nil || dc.Schema != 1 {
			dc = DayCosts{Schema: 1}
		}
		if dc.Days == nil {
			dc.Days = map[string]DayCost{}
		}
		if dc.Cards == nil {
			dc.Cards = map[string]Cost{}
		}
		t.costs = &dc
	}
	return t.costs
}

// foldCosts moves the waiting cost of each card file this transaction writes into that file, and
// drops the waiting cost of cards it deletes.
func (t *tx) foldCosts(ids []int) {
	if len(ids) == 0 && len(t.deleted) == 0 {
		return
	}
	dc := t.loadCosts()
	if len(dc.Cards) == 0 {
		return
	}
	for _, id := range ids {
		key := strconv.Itoa(id)
		if more, ok := dc.Cards[key]; ok {
			if c := t.cards[id]; c != nil && c.Kind == KindTask {
				c.Cost = c.Cost.plus(more)
			}
			delete(dc.Cards, key)
			t.costsDirty = true
		}
	}
	for id := range t.deleted {
		if _, ok := dc.Cards[strconv.Itoa(id)]; ok {
			delete(dc.Cards, strconv.Itoa(id))
			t.costsDirty = true
		}
	}
}

// waitingCost is the cost of card id not yet in its file.
func waitingCost(dc *DayCosts, id int) (Cost, bool) {
	if dc == nil {
		return Cost{}, false
	}
	c, ok := dc.Cards[strconv.Itoa(id)]
	return c, ok
}

// DayCost is one day's totals.
type DayCost struct {
	Tokens int64   `json:"tokens"`
	USD    float64 `json:"usd"`
}

// UpdateSettings replaces the board's settings and/or cat roster; nil leaves one alone.
func (s *Store) UpdateSettings(a Actor, settings *Settings, cats *[]Cat) error {
	_, err := s.update(a, func(t *tx) error {
		next, nextCats := t.board.Settings, t.board.Cats
		if settings != nil {
			next = *settings
			next.CardAgent.Model = OneLine(next.CardAgent.Model)
		}
		if cats != nil {
			nextCats = []Cat{}
			for _, c := range *cats {
				c.Name = OneLine(c.Name)
				nextCats = append(nextCats, c)
			}
		}
		if ps := validateSettings(next, nextCats); len(ps) > 0 {
			msgs := make([]string, len(ps))
			for i, p := range ps {
				msgs[i] = p.msg
			}
			return errorf(CodeInvalid, "%s", strings.Join(msgs, "; "))
		}
		t.board.Settings, t.board.Cats = next, nextCats
		t.boardDirty = true
		t.emit("settings.updated", 0, map[string]any{"settings": next, "cats": nextCats}, false)
		return nil
	})
	return err
}
