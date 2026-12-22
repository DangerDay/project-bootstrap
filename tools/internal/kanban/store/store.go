// Package store is agent-kanban's only reader and writer of .agent-kanban/: the committed board
// and cards, the runtime files, the event log, and the orchestrator lease. The CLI, the server,
// and hooks all write through it under one OS file lock, and every write appends its events to
// runtime/events.jsonl in the same transaction, which is how the server learns of changes made
// elsewhere. tools/internal/kanban/CONTRACT.md is the specification this package implements.
package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

const (
	// Schema is the committed-file schema this binary reads and writes.
	Schema = 4
	// DoneLimit is how many cards Done keeps; older ones are pruned. Review is never pruned.
	DoneLimit = 50
	// DirName is the board folder at the project root.
	DirName = ".agent-kanban"

	maxID      = 999999999
	staleAfter = 10 * time.Minute
	// agentWindow is how long before `start` a hook-reported agent may have started and still
	// count as the card's current agent: dispatch and `start` race.
	agentWindow = 10 * time.Minute
)

// Store is one project's board. Methods are safe across goroutines and processes.
type Store struct {
	root string
	dir  string
	mu   sync.Mutex

	// Now is the clock; tests replace it.
	Now func() time.Time
	// LockTimeout bounds the wait for board.lock; hooks set it to one second.
	LockTimeout time.Duration
	// alive reports whether a process is running; tests replace it.
	alive func(int) bool
}

func newStore(root string) *Store {
	return &Store{
		root:        root,
		dir:         filepath.Join(root, DirName),
		Now:         time.Now,
		LockTimeout: 10 * time.Second,
		alive:       processAlive,
	}
}

// Open is the board whose project folder is root (the folder holding .agent-kanban/). Use
// Resolve to find root from a working folder.
func Open(root string) (*Store, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	s := newStore(abs)
	info, err := os.Stat(s.path("board.json"))
	if err != nil || info.IsDir() {
		return nil, errorf(CodeNoBoard, "no board at %s; run agent-kanban init", abs)
	}
	return s, nil
}

// Root is the project folder.
func (s *Store) Root() string { return s.root }

// Dir is the .agent-kanban folder.
func (s *Store) Dir() string { return s.dir }

func (s *Store) path(parts ...string) string {
	return filepath.Join(append([]string{s.dir}, parts...)...)
}

func (s *Store) cardPath(id int) string { return s.path("cards", CardFileName(id)) }

// CardFileName is a card's file name: the id zero-padded to four digits.
func CardFileName(id int) string { return fmt.Sprintf("%04d.json", id) }

func (s *Store) now() time.Time { return s.Now().UTC() }

// stampSec is a committed-file time: UTC, whole seconds.
func stampSec(t time.Time) string { return t.UTC().Truncate(time.Second).Format(time.RFC3339) }

// stampMs is a runtime and event time: UTC, milliseconds.
func stampMs(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func parseStamp(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

// tx is one transaction: everything it reads is read under board.lock, and a write
// transaction writes cards, then board.json, then runtime files, then appends events.
type tx struct {
	s     *Store
	a     Actor
	now   time.Time
	write bool

	board      *Board
	origLanes  Lanes
	boardDirty bool
	migrate    bool

	cards    map[int]*Card
	cardOrig map[int]*Card // the card before this transaction; nil for one created in it
	dirty    map[int]bool
	deleted  map[int]bool
	created  map[int]bool

	live      *Live
	liveDirty bool

	costs      *DayCosts // runtime/costs.json, loaded on first use
	costsDirty bool

	lease       *Lease
	leaseLoaded bool
	leaseDirty  bool

	depsChanged bool
	events      []*pendingEvent
	out         []Event
}

type pendingEvent struct {
	typ   string
	card  int
	data  map[string]any
	view  bool
	lanes []Lane
}

func (s *Store) lockTimeout() time.Duration {
	if s.LockTimeout <= 0 {
		return 10 * time.Second
	}
	return s.LockTimeout
}

// update runs fn as a write transaction.
func (s *Store) update(a Actor, fn func(t *tx) error) (*tx, error) {
	return s.run(a, true, fn)
}

// read runs fn under the lock without writing anything.
func (s *Store) read(fn func(t *tx) error) error {
	_, err := s.run(Actor{By: "cli"}, false, fn)
	return err
}

// ensureRuntime creates runtime/ and its "*" .gitignore. A fresh clone has neither: the folder is
// ignored, so its own .gitignore is never committed.
func (s *Store) ensureRuntime() error {
	ignore := s.path("runtime", ".gitignore")
	if _, err := os.Stat(ignore); err == nil {
		return nil
	}
	if err := os.MkdirAll(s.path("runtime"), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(ignore, []byte("*\n"), 0o644)
}

// LockServer takes runtime/server.lock without waiting and holds it until release is called.
// serve holds it for its whole life, so two racing `up` calls never start two servers.
func (s *Store) LockServer() (release func(), err error) {
	if err := s.ensureRuntime(); err != nil {
		return nil, err
	}
	release, ok, err := tryLockFile(s.path("runtime", "server.lock"), 0)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errorf(CodeInternal, "another agent-kanban server already runs for %s (see runtime/server.json)", s.root)
	}
	return release, nil
}

func (s *Store) run(a Actor, write bool, fn func(t *tx) error) (*tx, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !hasBoard(s.root) {
		return nil, errorf(CodeNoBoard, "no board at %s; run agent-kanban init", s.root)
	}
	if err := s.ensureRuntime(); err != nil {
		return nil, err
	}
	release, err := lockFile(s.path("runtime", "board.lock"), s.lockTimeout())
	if err != nil {
		return nil, err
	}
	defer release()
	if a.By == "" {
		a.By = "cli"
	}
	t := &tx{
		s: s, a: a, now: s.now(), write: write,
		cards: map[int]*Card{}, cardOrig: map[int]*Card{}, dirty: map[int]bool{},
		deleted: map[int]bool{}, created: map[int]bool{},
	}
	if err := t.loadBoard(); err != nil {
		return nil, err
	}
	if err := fn(t); err != nil {
		return nil, err
	}
	if !write {
		return t, nil
	}
	return t, t.commit()
}

func (t *tx) loadBoard() error {
	data, err := readFile(t.s.path("board.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return errorf(CodeNoBoard, "no board at %s; run agent-kanban init", t.s.root)
	}
	if err != nil {
		return err
	}
	b, from, err := decodeBoard(data)
	if err != nil {
		return err
	}
	if from < schemaVersion && t.write {
		t.migrate = true
	}
	t.board = b
	t.origLanes = b.Lanes.clone()
	return nil
}

// card loads a card file by id, whatever lane lists it.
func (t *tx) card(id int) (*Card, error) {
	if t.deleted[id] {
		return nil, errorf(CodeNotFound, "no card k%d", id)
	}
	if c, ok := t.cards[id]; ok {
		return c, nil
	}
	rel := DirName + "/cards/" + CardFileName(id)
	data, err := readFile(t.s.cardPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errorf(CodeNotFound, "k%d has no card file (%s); run agent-kanban check", id, rel)
	}
	if err != nil {
		return nil, err
	}
	c, from, err := decodeCard(data, rel)
	if err != nil {
		return nil, err
	}
	if c.ID != id {
		return nil, errorf(CodeInternal, "%s holds id %d; run agent-kanban check", rel, c.ID)
	}
	if from < schemaVersion && t.write {
		t.migrate = true
	}
	t.cards[id] = c
	t.cardOrig[id] = c.clone()
	return c, nil
}

// mustCard is a card listed in a lane, with its lane.
func (t *tx) mustCard(id int) (*Card, Lane, error) {
	lane, _, ok := t.board.Lanes.Find(id)
	if !ok {
		return nil, "", errorf(CodeNotFound, "no card k%d on the board", id)
	}
	c, err := t.card(id)
	if err != nil {
		return nil, "", err
	}
	return c, lane, nil
}

// cardState is a card as it was before the transaction (orig) or as it is now; nil when it
// did not exist then, does not exist now, or cannot be read.
func (t *tx) cardState(id int, orig bool) *Card {
	if _, loaded := t.cards[id]; !loaded && !t.deleted[id] {
		if _, err := t.card(id); err != nil {
			return nil
		}
	}
	if orig {
		return t.cardOrig[id]
	}
	if t.deleted[id] {
		return nil
	}
	return t.cards[id]
}

// loadAll loads every card listed in any lane, skipping files that cannot be read.
func (t *tx) loadAll() {
	for _, lane := range AllLanes {
		for _, id := range t.board.Lanes.Get(lane) {
			t.cardState(id, false)
		}
	}
}

// touch marks c changed now.
func (t *tx) touch(c *Card) {
	c.Updated = stampSec(t.now)
	t.dirty[c.ID] = true
}

// moveTo moves id to lane, at the top or the bottom.
func (t *tx) moveTo(id int, lane Lane, top bool) {
	t.removeFromLanes(id)
	ids := t.board.Lanes.Get(lane)
	if top {
		ids = append([]int{id}, ids...)
	} else {
		ids = append(append([]int{}, ids...), id)
	}
	t.board.Lanes.set(lane, ids)
	t.boardDirty = true
}

func (t *tx) removeFromLanes(id int) {
	for _, lane := range AllLanes {
		ids := t.board.Lanes.Get(lane)
		out := make([]int, 0, len(ids))
		for _, x := range ids {
			if x != id {
				out = append(out, x)
			}
		}
		if len(out) != len(ids) {
			t.board.Lanes.set(lane, out)
			t.boardDirty = true
		}
	}
}

func (t *tx) emit(typ string, card int, data map[string]any, view bool, lanes ...Lane) {
	if data == nil {
		data = map[string]any{}
	}
	// A card leaving In flight names the agent that worked it, as it was before this transaction
	// (requeue clears it), so the orchestrator's hooks can say to stop that agent (section 8).
	if from, _ := data["from"].(Lane); typ == "card.moved" && from == InFlight {
		if o := t.cardOrig[card]; o != nil && o.Agent != nil {
			data["agent"] = map[string]any{"label": o.Agent.Label, "client": o.Agent.Client}
		}
	}
	t.events = append(t.events, &pendingEvent{typ: typ, card: card, data: data, view: view, lanes: lanes})
}

func (t *tx) hasViewEvent(id int) bool {
	for _, e := range t.events {
		if e.card == id && e.view {
			return true
		}
	}
	return false
}

// commit writes what changed. Cards first, board.json last among committed files, so a crash
// leaves at worst an orphan card file, which check reports.
func (t *tx) commit() error {
	if t.migrate {
		t.loadAll()
		for id := range t.cards {
			if !t.deleted[id] {
				t.dirty[id] = true
			}
		}
		t.boardDirty = true
	}
	t.prune()
	if t.depsChanged {
		t.recomputeBlocked()
	}
	if t.live != nil {
		t.cleanLive()
	}

	ids := make([]int, 0, len(t.dirty))
	for id := range t.dirty {
		if !t.deleted[id] {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	t.foldCosts(ids)
	for _, id := range ids {
		c := t.cards[id]
		c.Schema = schemaVersion
		data, err := c.encode()
		if err != nil {
			return err
		}
		if err := writeFileAtomic(t.s.cardPath(id), data, 0o644); err != nil {
			return err
		}
	}
	gone := make([]int, 0, len(t.deleted))
	for id := range t.deleted {
		gone = append(gone, id)
	}
	sort.Ints(gone)
	for _, id := range gone {
		if err := removeFile(t.s.cardPath(id)); err != nil {
			return err
		}
		for _, ext := range []string{".json", ".jsonl"} {
			removeFile(t.s.path("runtime", "chat", fmt.Sprintf("%04d%s", id, ext)))
		}
	}
	if t.migrate {
		// Boards from before schema 2 lack the search ignore file; the migration adds it.
		if _, err := t.s.ensureSearchIgnore(); err != nil {
			return err
		}
	}
	if t.boardDirty {
		t.board.Schema = schemaVersion
		data, err := encodeCanonical(t.board)
		if err != nil {
			return err
		}
		if err := writeFileAtomic(t.s.path("board.json"), data, 0o644); err != nil {
			return err
		}
	}
	if t.liveDirty {
		if err := t.s.writeRuntimeJSON("live.json", t.live); err != nil {
			return err
		}
	}
	if t.costsDirty {
		if err := t.s.writeRuntimeJSON("costs.json", t.costs); err != nil {
			return err
		}
	}
	if t.leaseDirty {
		if err := t.s.writeRuntimeJSON("orchestrator.json", t.lease); err != nil {
			return err
		}
	}
	return t.appendEvents()
}

// prune keeps Done at DoneLimit: the oldest cards are removed from the end of the lane and their
// files deleted.
func (t *tx) prune() {
	done := t.board.Lanes.Done
	if len(done) <= DoneLimit {
		return
	}
	victims := append([]int{}, done[DoneLimit:]...)
	t.board.Lanes.set(Done, append([]int{}, done[:DoneLimit]...))
	t.boardDirty = true
	for _, id := range victims {
		title := ""
		if c := t.cardState(id, false); c != nil {
			title = c.Title
		}
		t.deleted[id] = true
		t.clearLive(id)
		t.emit("card.deleted", id, map[string]any{"from": Done, "title": title, "cause": "prune"}, false, Done)
	}
	t.scrubWaitsOn(victims)
}

// scrubWaitsOn removes ids from every remaining card's waits_on.
func (t *tx) scrubWaitsOn(ids []int) {
	gone := map[int]bool{}
	for _, id := range ids {
		gone[id] = true
	}
	t.loadAll()
	keys := make([]int, 0, len(t.cards))
	for id := range t.cards {
		keys = append(keys, id)
	}
	sort.Ints(keys)
	for _, id := range keys {
		c := t.cards[id]
		if t.deleted[id] || len(c.WaitsOn) == 0 {
			continue
		}
		kept := []int{}
		for _, w := range c.WaitsOn {
			if !gone[w] {
				kept = append(kept, w)
			}
		}
		if len(kept) != len(c.WaitsOn) {
			c.WaitsOn = kept
			t.touch(c)
			t.emit("card.updated", id, map[string]any{"fields": []string{"waits_on"}, "cause": "edit"}, true)
		}
	}
	t.depsChanged = true
}

// recomputeBlocked emits card.updated for every card whose derived blocked badge flipped in
// this transaction and has no other event carrying its view.
func (t *tx) recomputeBlocked() {
	cands := map[int]bool{}
	for _, lanes := range []Lanes{t.origLanes, t.board.Lanes} {
		for _, lane := range []Lane{Ready, InFlight, WaitingOnMe} {
			for _, id := range lanes.Get(lane) {
				cands[id] = true
			}
		}
	}
	ids := make([]int, 0, len(cands))
	for id := range cands {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		if t.deleted[id] || t.created[id] || t.hasViewEvent(id) {
			continue
		}
		if lane, _, ok := t.board.Lanes.Find(id); !ok || Landed(lane) {
			continue
		}
		before := t.cardState(id, true)
		after := t.cardState(id, false)
		if before == nil || after == nil {
			continue
		}
		wasBlocked := false
		if lane, _, ok := t.origLanes.Find(id); ok && !Landed(lane) {
			wasBlocked = len(blockedBy(before, &t.origLanes, func(w int) *Card { return t.cardState(w, true) })) > 0
		}
		isBlocked := len(blockedBy(after, &t.board.Lanes, func(w int) *Card { return t.cardState(w, false) })) > 0
		if wasBlocked != isBlocked {
			cause := "unblocked"
			if isBlocked {
				cause = "blocked"
			}
			t.emit("card.updated", id, map[string]any{"fields": []string{"badges"}, "cause": cause}, true)
		}
	}
}

// blockedBy lists the waits_on ids of c that are not satisfied: still on the board outside
// Review and Done, or in Done as dropped work. A card that is gone counts as satisfied, and so
// does one in Review: it landed.
func blockedBy(c *Card, lanes *Lanes, cardAt func(int) *Card) []int {
	out := []int{}
	for _, w := range c.WaitsOn {
		lane, _, ok := lanes.Find(w)
		if !ok || lane == Review {
			continue
		}
		if lane == Done {
			d := cardAt(w)
			if d == nil || strVal(d.Outcome) != OutcomeDropped {
				continue
			}
		}
		out = append(out, w)
	}
	return out
}

// checkCycle refuses waits_on edges that would close a loop through c.
func (t *tx) checkCycle(c *Card) error {
	t.loadAll()
	edges := func(id int) []int {
		if id == c.ID {
			return c.WaitsOn
		}
		if d := t.cardState(id, false); d != nil {
			return d.WaitsOn
		}
		return nil
	}
	seen := map[int]bool{}
	var walk func(id int) bool
	walk = func(id int) bool {
		for _, w := range edges(id) {
			if w == c.ID {
				return true
			}
			if !seen[w] {
				seen[w] = true
				if walk(w) {
					return true
				}
			}
		}
		return false
	}
	if walk(c.ID) {
		return errorf(CodeInvalid, "k%d: waits_on would make a cycle", c.ID)
	}
	return nil
}

// cardRev is the first 16 hex characters of the SHA-256 of the card's canonical bytes.
func cardRev(c *Card) string {
	data, err := c.encode()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:16]
}

func idKey(id int) string { return strconv.Itoa(id) }
