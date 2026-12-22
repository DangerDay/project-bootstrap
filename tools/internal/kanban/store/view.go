package store

import (
	"path/filepath"
	"sort"
	"time"
)

// View is a card as every API response, --json output, and event shows it (CONTRACT.md section
// 3.4): the stored card with effective badges, plus its lane, position, revision, unmet
// dependencies, and live state.
type View struct {
	Card      *Card
	Lane      Lane
	Index     int
	Rev       string
	Badges    []string
	BlockedBy []int
	Live      LiveView
}

// LiveView is the live part of a card view. Fields are empty when unknown.
type LiveView struct {
	Phase        string       `json:"phase"`
	Note         string       `json:"note"`
	NoteAt       string       `json:"note_at"`
	Verify       *Verify      `json:"verify"`
	LastActivity string       `json:"last_activity"`
	Stale        bool         `json:"stale"`
	Stop         *StopRequest `json:"stop"`
	SuggestReady bool         `json:"suggest_ready"`
	Agents       []AgentView  `json:"agents"`
}

// AgentView is one hook-reported agent working on a card.
type AgentView struct {
	Key        string  `json:"key"`
	Label      string  `json:"label"`
	AgentType  string  `json:"agent_type"`
	Model      string  `json:"model"`
	Started    string  `json:"started"`
	Stopped    *string `json:"stopped"`
	LastTool   string  `json:"last_tool"`
	LastTarget string  `json:"last_target"`
	LastSeen   string  `json:"last_seen"`
	Tokens     int64   `json:"tokens"`
	Said       string  `json:"said"`
	SaidAt     string  `json:"said_at"`
	RunTokens  int64   `json:"run_tokens"`
}

type viewExtra struct {
	Lane      Lane     `json:"lane"`
	Index     int      `json:"index"`
	Rev       string   `json:"rev"`
	BlockedBy []int    `json:"blocked_by"`
	Live      LiveView `json:"live"`
}

type taskView struct {
	taskFile
	viewExtra
}

type decisionView struct {
	decisionFile
	viewExtra
}

// MarshalJSON writes the card's keys in file order, then lane, index, rev, blocked_by, live.
func (v View) MarshalJSON() ([]byte, error) {
	extra := viewExtra{Lane: v.Lane, Index: v.Index, Rev: v.Rev, BlockedBy: nonNilI(v.BlockedBy), Live: v.Live}
	if extra.Live.Agents == nil {
		extra.Live.Agents = []AgentView{}
	}
	if v.Card.Kind == KindDecision {
		f := v.Card.decisionFile()
		f.Badges = nonNil(v.Badges)
		return encodeCompact(decisionView{f, extra})
	}
	f := v.Card.taskFile()
	f.Badges = nonNil(v.Badges)
	return encodeCompact(taskView{f, extra})
}

// viewSource is what building a view needs, from a transaction or a snapshot.
type viewSource interface {
	lanesNow() *Lanes
	cardNow(id int) *Card
	liveNow() *Live
	costsNow() *DayCosts
	clock() time.Time
}

func (t *tx) lanesNow() *Lanes            { return &t.board.Lanes }
func (t *tx) cardNow(id int) *Card        { return t.cardState(id, false) }
func (t *tx) liveNow() *Live              { return t.loadLive() }
func (t *tx) costsNow() *DayCosts         { return t.loadCosts() }
func (t *tx) clock() time.Time            { return t.now }
func (t *tx) view(id int) *View           { return buildView(t, id) }
func (sn *Snapshot) lanesNow() *Lanes     { return &sn.Board.Lanes }
func (sn *Snapshot) cardNow(id int) *Card { return sn.Cards[id] }
func (sn *Snapshot) liveNow() *Live       { return sn.Live }
func (sn *Snapshot) costsNow() *DayCosts  { return sn.Costs }
func (sn *Snapshot) clock() time.Time     { return sn.Now }

// buildView is the view of card id, or nil when it is on no lane or unreadable.
func buildView(src viewSource, id int) *View {
	lanes := src.lanesNow()
	lane, idx, ok := lanes.Find(id)
	if !ok {
		return nil
	}
	c := src.cardNow(id)
	if c == nil {
		return nil
	}
	v := &View{Card: c.clone(), Lane: lane, Index: idx, Rev: cardRev(c), BlockedBy: []int{}}
	if more, ok := waitingCost(src.costsNow(), id); ok && c.Kind == KindTask {
		v.Card.Cost = v.Card.Cost.plus(more)
	}
	if !Landed(lane) {
		v.BlockedBy = blockedBy(c, lanes, src.cardNow)
	}
	v.Live = liveView(src.liveNow(), c, lane, src.clock())

	v.Badges = []string{}
	if c.HasBadge(BadgeDraft) {
		v.Badges = append(v.Badges, BadgeDraft)
	}
	if len(v.BlockedBy) > 0 {
		v.Badges = append(v.Badges, BadgeBlocked)
	}
	if lane == InFlight && v.Live.Phase == PhaseVerifying {
		v.Badges = append(v.Badges, BadgeVerifying)
	}
	if lane == InFlight && v.Live.Stop != nil {
		v.Badges = append(v.Badges, BadgeStopping)
	}
	return v
}

func liveView(l *Live, c *Card, lane Lane, now time.Time) LiveView {
	lv := LiveView{Agents: []AgentView{}}
	if l == nil {
		return lv
	}
	lc := l.Cards[idKey(c.ID)]
	if lane == Ready && lc != nil && c.HasBadge(BadgeDraft) {
		lv.SuggestReady = lc.SuggestReady
	}
	if lane == Review && lc != nil && lc.Verify != nil {
		v := *lc.Verify
		lv.Verify = &v
	}
	if lane != InFlight && lane != WaitingOnMe {
		return lv
	}
	var latest time.Time
	seen := func(s string) {
		if t, ok := parseStamp(s); ok && t.After(latest) {
			latest = t
		}
	}
	var started time.Time
	if c.Agent != nil {
		seen(c.Agent.Started)
		started, _ = parseStamp(c.Agent.Started)
	}
	if lane == InFlight && lc != nil {
		lv.Phase, lv.Note, lv.NoteAt, lv.Stop = lc.Phase, lc.Note, lc.NoteAt, lc.Stop
		if lc.Verify != nil {
			v := *lc.Verify
			lv.Verify = &v
			seen(v.At)
		}
		seen(lc.LastActivity)
		seen(lc.NoteAt)
	}
	if c.Agent != nil {
		keys := make([]string, 0, len(l.Agents))
		for k, a := range l.Agents {
			if a.Card != c.ID {
				continue
			}
			if st, ok := parseStamp(a.Started); ok && !started.IsZero() && st.Before(started.Add(-agentWindow)) {
				continue
			}
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := l.Agents[keys[i]], l.Agents[keys[j]]
			if a.Started != b.Started {
				return a.Started < b.Started
			}
			return keys[i] < keys[j]
		})
		for _, k := range keys {
			a := l.Agents[k]
			if lane == InFlight {
				seen(a.Started)
				seen(a.LastSeen)
			}
			lv.Agents = append(lv.Agents, AgentView{Key: k, Label: a.Label, AgentType: a.AgentType,
				Model: a.Model, Started: a.Started, Stopped: cloneStr(a.Stopped), LastTool: a.LastTool,
				LastTarget: a.LastTarget, LastSeen: a.LastSeen, Tokens: a.Tokens, Said: a.Said, SaidAt: a.SaidAt,
				RunTokens: a.RunTokens})
		}
	}
	if lane == InFlight && !latest.IsZero() {
		lv.LastActivity = stampMs(latest)
		lv.Stale = now.Sub(latest) > staleAfter
	}
	return lv
}

// Snapshot is the whole board read under one lock: the board, every listed card, live state,
// and the lease. Seq is the last event sequence, read before the files, so a page that loads a
// snapshot and then subscribes from Seq misses nothing.
type Snapshot struct {
	Root       string
	Seq        int64
	Board      *Board
	Cards      map[int]*Card
	Unreadable map[int]string // listed ids whose file is missing or broken, with the reason
	Live       *Live
	Costs      *DayCosts // runtime/costs.json: day totals, and the cost not yet in card files
	Lease      LeaseStatus
	Now        time.Time
}

// Snapshot reads the whole board.
func (s *Store) Snapshot() (*Snapshot, error) {
	var sn *Snapshot
	err := s.read(func(t *tx) error {
		seq, err := lastSeqOf(s.path("runtime", "events.jsonl"))
		if err != nil {
			return err
		}
		sn = &Snapshot{Root: s.root, Seq: seq, Board: t.board, Cards: map[int]*Card{},
			Unreadable: map[int]string{}, Now: t.now}
		for _, lane := range AllLanes {
			for _, id := range t.board.Lanes.Get(lane) {
				c, err := t.card(id)
				if err != nil {
					sn.Unreadable[id] = err.Error()
					continue
				}
				sn.Cards[id] = c
			}
		}
		sn.Live = t.loadLive()
		sn.Costs = t.loadCosts()
		lease, err := t.loadLease()
		if err != nil {
			return err
		}
		sn.Lease = s.leaseStatus(lease, t.now)
		return nil
	})
	return sn, err
}

// View is the view of a listed, readable card.
func (sn *Snapshot) View(id int) (*View, bool) {
	v := buildView(sn, id)
	return v, v != nil
}

// LaneViews holds each lane's card views in order.
type LaneViews struct {
	Ready       []*View `json:"ready"`
	InFlight    []*View `json:"in_flight"`
	WaitingOnMe []*View `json:"waiting_on_me"`
	Review      []*View `json:"review"`
	Done        []*View `json:"done"`
}

// BoardView is GET /api/board and list --json (CONTRACT.md section 5.3). Server is filled by
// the server and stays null elsewhere.
type BoardView struct {
	Schema         int         `json:"schema"`
	Seq            int64       `json:"seq"`
	Project        string      `json:"project"`
	Root           string      `json:"root"`
	Board          string      `json:"board"`
	Lanes          LaneViews   `json:"lanes"`
	Settings       Settings    `json:"settings"`
	Cats           []Cat       `json:"cats"`
	Orchestrator   LeaseStatus `json:"orchestrator"`
	LastVerify     *LastVerify `json:"last_verify"`
	UnmappedAgents int         `json:"unmapped_agents"`
	Server         any         `json:"server"`
}

// BoardView builds the board view. Unreadable cards are left out; check reports them.
func (sn *Snapshot) BoardView() *BoardView {
	bv := &BoardView{
		Schema: Schema, Seq: sn.Seq, Project: filepath.Base(sn.Root), Root: filepath.ToSlash(sn.Root), Board: BoardID(sn.Root),
		Settings: sn.Board.Settings, Cats: append([]Cat{}, sn.Board.Cats...), Orchestrator: sn.Lease,
	}
	lanes := map[Lane]*[]*View{Ready: &bv.Lanes.Ready, InFlight: &bv.Lanes.InFlight,
		WaitingOnMe: &bv.Lanes.WaitingOnMe, Review: &bv.Lanes.Review, Done: &bv.Lanes.Done}
	for _, lane := range AllLanes {
		*lanes[lane] = []*View{}
		for _, id := range sn.Board.Lanes.Get(lane) {
			if v, ok := sn.View(id); ok {
				*lanes[lane] = append(*lanes[lane], v)
			}
		}
	}
	if sn.Live != nil {
		if sn.Live.LastVerify != nil {
			lv := *sn.Live.LastVerify
			bv.LastVerify = &lv
		}
		for _, a := range sn.Live.Agents {
			if a.Card == 0 && a.Stopped == nil {
				bv.UnmappedAgents++
			}
		}
	}
	return bv
}

// Get is one listed card's view.
func (s *Store) Get(id int) (*View, error) {
	var v *View
	err := s.read(func(t *tx) error {
		if _, _, err := t.mustCard(id); err != nil {
			return err
		}
		v = t.view(id)
		return nil
	})
	return v, err
}

// MarshalIndent is v (a view, a board view, an event) as two-space-indented JSON with key order
// kept and no HTML escaping, ending in a newline: the CLI's --json output.
func MarshalIndent(v any) ([]byte, error) { return encodeCanonical(v) }

// MarshalCompact is v as one JSON line without HTML escaping or a trailing newline: HTTP
// responses and SSE data.
func MarshalCompact(v any) ([]byte, error) { return encodeCompact(v) }
