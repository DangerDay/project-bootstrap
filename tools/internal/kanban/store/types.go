package store

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Lane is one of the board's five columns.
type Lane string

const (
	Ready       Lane = "ready"
	InFlight    Lane = "in_flight"
	WaitingOnMe Lane = "waiting_on_me"
	// Review holds landed tasks the user can look at, or not: it blocks nothing. Schema 3.
	Review Lane = "review"
	Done   Lane = "done"
)

// AllLanes in board order.
var AllLanes = []Lane{Ready, InFlight, WaitingOnMe, Review, Done}

// Kind is a card's kind.
type Kind string

const (
	KindTask     Kind = "task"
	KindDecision Kind = "decision"
)

// Board is board.json. Field order is the serialization order.
type Board struct {
	Schema   int      `json:"schema"`
	NextID   int      `json:"next_id"`
	Lanes    Lanes    `json:"lanes"`
	Settings Settings `json:"settings"`
	Cats     []Cat    `json:"cats"`
}

// Lanes holds each lane's ids in display order.
type Lanes struct {
	Ready       []int `json:"ready"`
	InFlight    []int `json:"in_flight"`
	WaitingOnMe []int `json:"waiting_on_me"`
	Review      []int `json:"review"`
	Done        []int `json:"done"`
}

// Get is the id order of lane.
func (l *Lanes) Get(lane Lane) []int {
	switch lane {
	case Ready:
		return l.Ready
	case InFlight:
		return l.InFlight
	case WaitingOnMe:
		return l.WaitingOnMe
	case Review:
		return l.Review
	case Done:
		return l.Done
	}
	return nil
}

func (l *Lanes) set(lane Lane, ids []int) {
	if ids == nil {
		ids = []int{}
	}
	switch lane {
	case Ready:
		l.Ready = ids
	case InFlight:
		l.InFlight = ids
	case WaitingOnMe:
		l.WaitingOnMe = ids
	case Review:
		l.Review = ids
	case Done:
		l.Done = ids
	}
}

// Landed reports whether lane holds finished work: Review (landed, not yet looked at) or Done.
// Waits-on, blocked status, and what an agent may work on treat both alike.
func Landed(lane Lane) bool { return lane == Review || lane == Done }

// Find is the lane and position holding id.
func (l *Lanes) Find(id int) (Lane, int, bool) {
	for _, lane := range AllLanes {
		for i, x := range l.Get(lane) {
			if x == id {
				return lane, i, true
			}
		}
	}
	return "", 0, false
}

func (l Lanes) clone() Lanes {
	var c Lanes
	for _, lane := range AllLanes {
		c.set(lane, append([]int{}, l.Get(lane)...))
	}
	return c
}

// Settings is board.json's settings object.
type Settings struct {
	CardAgent          CardAgent   `json:"card_agent"`
	NotificationsAsked bool        `json:"notifications_asked"`
	Cats               CatSettings `json:"cats"`
	// Review sends landed tasks to the Review lane instead of Done. Schema 3; on by default.
	Review bool `json:"review"`
}

// CardAgent picks the client and model that answer card chats.
type CardAgent struct {
	Client string `json:"client"`
	Model  string `json:"model"`
}

// Card agent model settings other than a concrete model name (CONTRACT.md section 10). The server
// resolves both before a turn runs.
const (
	ModelFast         = "fast"         // the cheap default: sonnet on Claude, gpt-6-luna on Codex; new boards
	ModelOrchestrator = "orchestrator" // the model the orchestrator lease holder runs
)

// CatSettings are the page's cat switches.
type CatSettings struct {
	Enabled bool `json:"enabled"`
	Calm    bool `json:"calm"`
	Sound   bool `json:"sound"`
}

// Cat is one of the project's named cats.
type Cat struct {
	Name        string `json:"name"`
	Coat        string `json:"coat"`
	Personality string `json:"personality"`
}

// DefaultSettings are a new board's settings.
func DefaultSettings() Settings {
	return Settings{
		CardAgent: CardAgent{Client: "auto", Model: ModelFast},
		Cats:      CatSettings{Enabled: true},
		Review:    true,
	}
}

// Constraint is one product-contract item a task touches, with where it is written down.
type Constraint struct {
	Text   string `json:"text"`
	Source string `json:"source"`
}

// Option is one answer a decision card offers.
type Option struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Consequence string `json:"consequence"`
}

// Answer is the user's answer to a decision.
type Answer struct {
	Option     string  `json:"option"`
	Note       string  `json:"note"`
	Answered   string  `json:"answered"`
	RecordedIn *string `json:"recorded_in"`
}

// Reply is the user's answer to a task that waited on them: one of its options, a one-line note,
// or both. Schema 4.
type Reply struct {
	Option   *string `json:"option"`
	Note     string  `json:"note"`
	Answered string  `json:"answered"`
}

// AgentRef is the agent `start` registered on a card.
type AgentRef struct {
	Label   string `json:"label"`
	Model   string `json:"model"`
	Client  string `json:"client"`
	Started string `json:"started"`
}

// Cost is a card's running token and dollar total. USD stays nil where no dollar figure is
// available (Codex).
type Cost struct {
	Tokens int64    `json:"tokens"`
	USD    *float64 `json:"usd"`
}

// Outcomes a Done card can have.
const (
	OutcomeLanded   = "landed"
	OutcomeDropped  = "dropped"
	OutcomeAnswered = "answered"
)

// Badges. Only BadgeDraft is ever stored; the others are derived for views.
const (
	BadgeDraft     = "draft"
	BadgeBlocked   = "blocked"
	BadgeVerifying = "verifying"
	BadgeStopping  = "stopping"
)

// Card is a card in memory, both kinds in one struct. Which keys reach the file depends on
// Kind (taskFile and decisionFile).
type Card struct {
	Schema int
	ID     int
	Kind   Kind
	Title  string
	Badges []string
	Why    string

	// Task keys.
	Goal         string
	DoneWhen     []string
	Constraints  []Constraint
	Scope        []string
	StartHere    []string
	WaitsOn      []int
	Ask          *string
	Reply        *Reply
	Agent        *AgentRef
	Branch       *string
	Landed       *string
	ReopenedFrom *int
	Cost         Cost

	// Decision keys. Options and Recommendation are also a task's while it asks the user to
	// choose (schema 4).
	Question       string
	Options        []Option
	Recommendation *string
	Answer         *Answer

	Outcome *string
	Created string
	Updated string
}

// HasBadge reports whether the stored badges include b.
func (c *Card) HasBadge(b string) bool {
	for _, x := range c.Badges {
		if x == b {
			return true
		}
	}
	return false
}

func (c *Card) clone() *Card {
	if c == nil {
		return nil
	}
	d := *c
	d.Badges = append([]string{}, c.Badges...)
	d.DoneWhen = append([]string{}, c.DoneWhen...)
	d.Constraints = append([]Constraint{}, c.Constraints...)
	d.Scope = append([]string{}, c.Scope...)
	d.StartHere = append([]string{}, c.StartHere...)
	d.WaitsOn = append([]int{}, c.WaitsOn...)
	d.Options = append([]Option{}, c.Options...)
	d.Ask = cloneStr(c.Ask)
	d.Branch = cloneStr(c.Branch)
	d.Landed = cloneStr(c.Landed)
	d.Recommendation = cloneStr(c.Recommendation)
	d.Outcome = cloneStr(c.Outcome)
	if c.Agent != nil {
		a := *c.Agent
		d.Agent = &a
	}
	if c.ReopenedFrom != nil {
		v := *c.ReopenedFrom
		d.ReopenedFrom = &v
	}
	if c.Cost.USD != nil {
		v := *c.Cost.USD
		d.Cost.USD = &v
	}
	if c.Answer != nil {
		a := *c.Answer
		a.RecordedIn = cloneStr(c.Answer.RecordedIn)
		d.Answer = &a
	}
	if c.Reply != nil {
		r := *c.Reply
		r.Option = cloneStr(c.Reply.Option)
		d.Reply = &r
	}
	return &d
}

func cloneStr(s *string) *string {
	if s == nil {
		return nil
	}
	v := *s
	return &v
}

func strPtr(s string) *string { return &s }

func strVal(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// taskFile is a task card on disk, in its fixed key order.
type taskFile struct {
	Schema         int          `json:"schema"`
	ID             int          `json:"id"`
	Kind           Kind         `json:"kind"`
	Title          string       `json:"title"`
	Badges         []string     `json:"badges"`
	Why            string       `json:"why"`
	Goal           string       `json:"goal"`
	DoneWhen       []string     `json:"done_when"`
	Constraints    []Constraint `json:"constraints"`
	Scope          []string     `json:"scope"`
	StartHere      []string     `json:"start_here"`
	WaitsOn        []int        `json:"waits_on"`
	Ask            *string      `json:"ask"`
	Options        []Option     `json:"options"`
	Recommendation *string      `json:"recommendation"`
	Reply          *Reply       `json:"reply"`
	Agent          *AgentRef    `json:"agent"`
	Branch         *string      `json:"branch"`
	Landed         *string      `json:"landed"`
	Outcome        *string      `json:"outcome"`
	ReopenedFrom   *int         `json:"reopened_from"`
	Cost           Cost         `json:"cost"`
	Created        string       `json:"created"`
	Updated        string       `json:"updated"`
}

// decisionFile is a decision card on disk, in its fixed key order.
type decisionFile struct {
	Schema         int      `json:"schema"`
	ID             int      `json:"id"`
	Kind           Kind     `json:"kind"`
	Title          string   `json:"title"`
	Badges         []string `json:"badges"`
	Why            string   `json:"why"`
	Question       string   `json:"question"`
	Options        []Option `json:"options"`
	Recommendation *string  `json:"recommendation"`
	Answer         *Answer  `json:"answer"`
	Outcome        *string  `json:"outcome"`
	Created        string   `json:"created"`
	Updated        string   `json:"updated"`
}

func (c *Card) taskFile() taskFile {
	return taskFile{
		Schema: c.Schema, ID: c.ID, Kind: c.Kind, Title: c.Title, Badges: nonNil(c.Badges),
		Why: c.Why, Goal: c.Goal, DoneWhen: nonNil(c.DoneWhen), Constraints: nonNilC(c.Constraints),
		Scope: nonNil(c.Scope), StartHere: nonNil(c.StartHere), WaitsOn: nonNilI(c.WaitsOn), Ask: c.Ask,
		Options: nonNilO(c.Options), Recommendation: c.Recommendation, Reply: c.Reply, Agent: c.Agent,
		Branch: c.Branch, Landed: c.Landed, Outcome: c.Outcome, ReopenedFrom: c.ReopenedFrom,
		Cost: c.Cost, Created: c.Created, Updated: c.Updated,
	}
}

func (c *Card) decisionFile() decisionFile {
	return decisionFile{
		Schema: c.Schema, ID: c.ID, Kind: c.Kind, Title: c.Title, Badges: nonNil(c.Badges),
		Why: c.Why, Question: c.Question, Options: nonNilO(c.Options),
		Recommendation: c.Recommendation, Answer: c.Answer, Outcome: c.Outcome,
		Created: c.Created, Updated: c.Updated,
	}
}

func cardFromTask(f taskFile) *Card {
	return &Card{
		Schema: f.Schema, ID: f.ID, Kind: f.Kind, Title: f.Title, Badges: nonNil(f.Badges),
		Why: f.Why, Goal: f.Goal, DoneWhen: nonNil(f.DoneWhen), Constraints: nonNilC(f.Constraints),
		Scope: nonNil(f.Scope), StartHere: nonNil(f.StartHere), WaitsOn: nonNilI(f.WaitsOn), Ask: f.Ask,
		Options: nonNilO(f.Options), Recommendation: f.Recommendation, Reply: f.Reply, Agent: f.Agent,
		Branch: f.Branch, Landed: f.Landed, Outcome: f.Outcome, ReopenedFrom: f.ReopenedFrom,
		Cost: f.Cost, Created: f.Created, Updated: f.Updated,
	}
}

func cardFromDecision(f decisionFile) *Card {
	return &Card{
		Schema: f.Schema, ID: f.ID, Kind: f.Kind, Title: f.Title, Badges: nonNil(f.Badges),
		Why: f.Why, Question: f.Question, Options: nonNilO(f.Options),
		Recommendation: f.Recommendation, Answer: f.Answer, Outcome: f.Outcome,
		Created: f.Created, Updated: f.Updated,
		DoneWhen: []string{}, Constraints: []Constraint{}, Scope: []string{}, StartHere: []string{}, WaitsOn: []int{},
	}
}

// encode is the card's canonical file bytes.
func (c *Card) encode() ([]byte, error) {
	if c.Kind == KindDecision {
		return encodeCanonical(c.decisionFile())
	}
	return encodeCanonical(c.taskFile())
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilI(s []int) []int {
	if s == nil {
		return []int{}
	}
	return s
}

func nonNilC(s []Constraint) []Constraint {
	if s == nil {
		return []Constraint{}
	}
	return s
}

func nonNilO(s []Option) []Option {
	if s == nil {
		return []Option{}
	}
	return s
}

// Limits from CONTRACT.md section 1.2.
const (
	maxTitle = 200
	// MaxStartHere and MaxStartHereLen bound start_here: a few one-line pointers, not a plan.
	MaxStartHere    = 6
	MaxStartHereLen = 200
	maxText         = 2000
	maxListLen      = 50
	maxOptions      = 6
	minOptions      = 2
	maxCats         = 3
	maxCatName      = 24
	optionIDSet     = "abcdef"
)

// OneLine is the store's normalization of every stored string: a whitespace run holding a line
// break becomes one space, tabs become spaces, other control characters are dropped, and both
// ends are trimmed. Callers that show text the store will store can use it to preview.
func OneLine(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, string(utf8.RuneError))
	}
	var b strings.Builder
	var run []rune
	flush := func() {
		if len(run) == 0 {
			return
		}
		breaks := false
		for _, r := range run {
			if isLineBreak(r) {
				breaks = true
				break
			}
		}
		if breaks {
			b.WriteByte(' ')
		} else {
			for _, r := range run {
				if r == '\t' {
					r = ' '
				}
				b.WriteRune(r)
			}
		}
		run = run[:0]
	}
	for _, r := range s {
		switch {
		case isLineBreak(r) || r == '\t' || r == ' ' || r == '\v' || r == '\f':
			if r == '\v' || r == '\f' {
				r = '\n'
			}
			run = append(run, r)
		case unicode.IsControl(r):
			// dropped
		default:
			flush()
			b.WriteRune(r)
		}
	}
	flush()
	return strings.TrimSpace(b.String())
}

func isLineBreak(r rune) bool {
	return r == '\n' || r == '\r' || r == 0x85 || r == 0x2028 || r == 0x2029
}

func oneLineList(items []string) []string {
	out := []string{}
	for _, it := range items {
		if v := OneLine(it); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func oneLinePtr(s *string) *string {
	if s == nil {
		return nil
	}
	v := OneLine(*s)
	if v == "" {
		return nil
	}
	return &v
}

// normalize applies the serialization rules to every stored string and list.
func (c *Card) normalize() {
	c.Title = OneLine(c.Title)
	c.Badges = oneLineList(c.Badges)
	c.Why = OneLine(c.Why)
	c.Goal = OneLine(c.Goal)
	c.DoneWhen = oneLineList(c.DoneWhen)
	cs := []Constraint{}
	for _, k := range c.Constraints {
		k.Text, k.Source = OneLine(k.Text), OneLine(k.Source)
		if k.Text != "" || k.Source != "" {
			cs = append(cs, k)
		}
	}
	c.Constraints = cs
	c.Scope = oneLineList(c.Scope)
	c.StartHere = oneLineList(c.StartHere)
	c.WaitsOn = nonNilI(c.WaitsOn)
	c.Ask = oneLinePtr(c.Ask)
	c.Branch = oneLinePtr(c.Branch)
	if c.Landed != nil {
		v := strings.ToLower(OneLine(*c.Landed))
		c.Landed = &v
	}
	if c.Agent != nil {
		c.Agent.Label = OneLine(c.Agent.Label)
		c.Agent.Model = OneLine(c.Agent.Model)
		c.Agent.Client = OneLine(c.Agent.Client)
	}
	c.Question = OneLine(c.Question)
	opts := []Option{}
	for _, o := range c.Options {
		o.ID, o.Label, o.Consequence = strings.ToLower(OneLine(o.ID)), OneLine(o.Label), OneLine(o.Consequence)
		opts = append(opts, o)
	}
	c.Options = opts
	c.Recommendation = oneLinePtr(c.Recommendation)
	if c.Recommendation != nil {
		v := strings.ToLower(*c.Recommendation)
		c.Recommendation = &v
	}
	if c.Answer != nil {
		c.Answer.Option = strings.ToLower(OneLine(c.Answer.Option))
		c.Answer.Note = OneLine(c.Answer.Note)
		c.Answer.RecordedIn = oneLinePtr(c.Answer.RecordedIn)
	}
	if c.Reply != nil {
		c.Reply.Option = oneLinePtr(c.Reply.Option)
		if c.Reply.Option != nil {
			v := strings.ToLower(*c.Reply.Option)
			c.Reply.Option = &v
		}
		c.Reply.Note = OneLine(c.Reply.Note)
	}
}

// clearAsk drops a task's question (ask, options, recommendation) unless a reply answered it:
// then the question stays beside the reply as the record of what the user chose. Decisions keep
// theirs.
func (c *Card) clearAsk() {
	if c.Kind != KindTask || c.Reply != nil {
		return
	}
	c.Ask, c.Options, c.Recommendation = nil, []Option{}, nil
}

// OptionLabel is the label of option id on c, or the id itself when c has no such option.
func (c *Card) OptionLabel(id string) string {
	for _, o := range c.Options {
		if o.ID == id {
			return o.Label
		}
	}
	return id
}

// fieldJSON is the canonical JSON of one editable field's value, used to compare an edit's
// base with the current card.
func fieldJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}
