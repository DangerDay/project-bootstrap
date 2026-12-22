package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// Watch timings (CONTRACT.md section 7). Variables so tests can shorten them.
var (
	watchSettle  = 3 * time.Second
	watchMaxWait = 30 * time.Second
	watchPoll    = 250 * time.Millisecond
	watchBeat    = 60 * time.Second
)

const (
	watchLineMax  = 800
	watchTitleMax = 60
	watchTextMax  = 200
)

// quietExit ends a command with a code and no further message: what it had to say is printed.
type quietExit int

func (q quietExit) Error() string { return fmt.Sprintf("exit status %d", int(q)) }

// watchItem is one thing the orchestrator must act on, from the event at seq. Items for the same
// card and kind keep only the newest.
type watchItem struct {
	card int
	kind string
	text string
	seq  int64
}

// batch collects items until the user's edits settle.
type batch struct {
	items    []watchItem
	first    time.Time
	settleAt time.Time
}

func (b *batch) pending() bool { return len(b.items) > 0 }

func (b *batch) add(it watchItem, now time.Time) {
	if !b.pending() {
		b.first = now
	}
	b.settleAt = now.Add(watchSettle)
	for i := range b.items {
		if b.items[i].card == it.card && b.items[i].kind == it.kind {
			b.items[i].text, b.items[i].seq = it.text, it.seq
			return
		}
	}
	b.items = append(b.items, it)
}

// touch restarts the settle timer: the user is still editing.
func (b *batch) touch(now time.Time) {
	if b.pending() {
		b.settleAt = now.Add(watchSettle)
	}
}

// due reports whether the batch should print: settled, or 30 s after its first item.
func (b *batch) due(now time.Time) bool {
	return b.pending() && (!now.Before(b.settleAt) || !now.Before(b.first.Add(watchMaxWait)))
}

// watchLine is the batch as one line under 800 characters.
func watchLine(items []watchItem) string {
	const reserve = len("; and 999 more (run list)")
	s := "agent-kanban: "
	for i, it := range items {
		add := it.text
		if i > 0 {
			add = "; " + add
		}
		limit := watchLineMax - 1
		if i < len(items)-1 {
			limit -= reserve
		}
		if len(s)+len(add) > limit {
			return s + fmt.Sprintf("; and %d more (run list)", len(items)-i)
		}
		s += add
	}
	return s
}

// eventView is the part of an event's data watch reads.
type eventView struct {
	View *struct {
		Title  string     `json:"title"`
		Lane   store.Lane `json:"lane"`
		Badges []string   `json:"badges"`
	} `json:"view"`
	Cause  string     `json:"cause"`
	From   store.Lane `json:"from"`
	Then   string     `json:"then"`
	Answer *struct {
		Option string `json:"option"`
		Label  string `json:"label"`
		Note   string `json:"note"`
	} `json:"answer"`
	Reply *struct {
		Label string `json:"label"`
		Note  string `json:"note"`
	} `json:"reply"`
	Message *chatMessage `json:"message"`
}

// actionable turns an event into a watch item (CONTRACT.md section 7). Nothing the hooks or the
// git poller do on their own is actionable: an auto-start is a card.moved with cause start, an
// auto-land one with cause land, and the cards a landing unblocks get card.updated with cause
// unblocked.
func actionable(ev store.Event) (watchItem, bool) {
	it, ok := actionableItem(ev)
	it.seq = ev.Seq
	return it, ok
}

func actionableItem(ev store.Event) (watchItem, bool) {
	var d eventView
	if json.Unmarshal(ev.Data, &d) != nil {
		return watchItem{}, false
	}
	title := func() string {
		if d.View == nil || d.View.Title == "" {
			return ""
		}
		return " " + quote(cut(d.View.Title, watchTitleMax))
	}
	ready := watchItem{card: ev.Card, kind: "ready"}
	switch ev.Type {
	case "card.updated":
		if d.Cause == "ready" {
			ready.text = fmt.Sprintf("ready k%d%s", ev.Card, title())
			return ready, true
		}
	case "card.created":
		if d.View != nil && d.View.Lane == store.Ready && !contains(d.View.Badges, store.BadgeDraft) {
			ready.text = fmt.Sprintf("ready k%d%s", ev.Card, title())
			return ready, true
		}
	case "card.moved":
		if d.Cause == "answer" && d.Answer != nil {
			label := d.Answer.Label
			if label == "" {
				label = d.Answer.Option
			}
			text := fmt.Sprintf("answered k%d %s", ev.Card, quote(cut(label, watchTitleMax)))
			if d.Answer.Note != "" {
				text += " note: " + quote(cut(d.Answer.Note, watchTextMax))
			}
			return watchItem{card: ev.Card, kind: "answered", text: text}, true
		}
		// A task answered on the board is back in Ready with the reply; its brief carries it.
		if d.Cause == "reply" && d.Reply != nil {
			text := fmt.Sprintf("answered k%d", ev.Card)
			if d.Reply.Label != "" {
				text += " " + quote(cut(d.Reply.Label, watchTitleMax))
			}
			if d.Reply.Note != "" {
				text += " note: " + quote(cut(d.Reply.Note, watchTextMax))
			}
			return watchItem{card: ev.Card, kind: "answered", text: text}, true
		}
	case "chat.message":
		if m := d.Message; m != nil && m.To == "orchestrator" && m.Role == "user" {
			return watchItem{card: ev.Card, kind: "message",
				text: fmt.Sprintf("message k%d: %s", ev.Card, quote(cut(store.OneLine(m.Text), watchTextMax)))}, true
		}
	case "stop.requested":
		if d.Then != "" {
			return watchItem{card: ev.Card, kind: "stop", text: fmt.Sprintf("stop k%d then %s", ev.Card, d.Then)}, true
		}
	case "card.deleted":
		if d.From == store.InFlight && d.Cause == "delete" {
			return watchItem{card: ev.Card, kind: "deleted",
				text: fmt.Sprintf("deleted k%d while in flight: stop its agent", ev.Card)}, true
		}
	}
	return watchItem{}, false
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// watchCursor is runtime/watch/<session>.json.
type watchCursor struct {
	Schema  int    `json:"schema"`
	Session string `json:"session"`
	LastSeq int64  `json:"last_seq"`
}

// cursorName is the session's cursor file: the session id with every character outside
// [A-Za-z0-9_-] replaced by _, or anonymous.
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

// readCursor is the session cursor's last seq; ok is false when there is none yet.
func readCursor(st *store.Store, name string) (int64, bool) {
	var cur watchCursor
	if err := st.ReadRuntime(name, &cur); err != nil || cur.Schema != 1 || cur.LastSeq < 0 {
		return 0, false
	}
	return cur.LastSeq, true
}

// saveCursor moves the session's cursor to seq, never back: watch and the prompt-submit hook
// share it, and whichever read further wins.
func saveCursor(st *store.Store, name, session string, seq int64) (int64, error) {
	if cur, ok := readCursor(st, name); ok && cur >= seq {
		return cur, nil
	}
	return seq, st.WriteRuntime(name, watchCursor{Schema: 1, Session: session, LastSeq: seq})
}

// startCursor gives a session with no cursor one at seq, so its first watch or prompt-submit
// reports only what happened after it.
func startCursor(st *store.Store, session string, seq int64) {
	name := cursorName(session)
	if _, ok := readCursor(st, name); !ok {
		saveCursor(st, name, session, seq)
	}
}

// pendingItems are the actionable items among evs that session did not cause itself.
func pendingItems(evs []store.Event, session string) []watchItem {
	b := &batch{}
	now := time.Now()
	for _, ev := range evs {
		if it, ok := actionable(ev); ok && !(session != "" && ev.Session == session) {
			b.add(it, now)
		}
	}
	return b.items
}

// pendingLine is the prompt-submit hook's text: what watch --once would print, the actionable
// items since the session's cursor as one line, advancing the cursor. A session with no cursor
// gets one at the current end and nothing to report.
func pendingLine(st *store.Store, session string) (string, error) {
	name := cursorName(session)
	from, ok := readCursor(st, name)
	if !ok {
		last, err := st.LastSeq()
		if err != nil {
			return "", err
		}
		_, err = saveCursor(st, name, session, last)
		return "", err
	}
	tail := st.NewTailer(from)
	evs, _, err := tail.Poll()
	if err != nil {
		return "", err
	}
	items := pendingItems(evs, session)
	if _, err := saveCursor(st, name, session, tail.Last()); err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", nil
	}
	return watchLine(items), nil
}

type watcher struct {
	r     *runner
	st    *store.Store
	name  string
	saved int64
}

func (w *watcher) save(seq int64) {
	if seq == w.saved {
		return
	}
	if cur, err := saveCursor(w.st, w.name, w.r.actor.Session, seq); err == nil {
		w.saved = cur
	}
}

// unseen drops the items the prompt-submit hook already reported: it shares the cursor, so a
// cursor past what this watcher saved means another reader got there first.
func (w *watcher) unseen(items []watchItem) []watchItem {
	cur, ok := readCursor(w.st, w.name)
	if !ok || cur <= w.saved {
		return items
	}
	var out []watchItem
	for _, it := range items {
		if it.seq > cur {
			out = append(out, it)
		}
	}
	return out
}

// own reports whether the watcher's own session caused ev; those are never actionable.
func (w *watcher) own(ev store.Event) bool {
	return w.r.actor.Session != "" && ev.Session == w.r.actor.Session
}

// lease takes or heartbeats the lease; exit 5 when another live session holds it.
func (w *watcher) lease(first bool) error {
	ls, err := w.st.AcquireLease(w.r.actor)
	if store.CodeOf(err) == store.CodeLeaseHeld {
		client := "unknown client"
		if cur, e := w.st.Lease(); e == nil && cur.Client != "" {
			client = cur.Client
		}
		fmt.Fprintf(w.r.errw, "agent-kanban: another session (%s) is the orchestrator\n", client)
		return quietExit(5)
	}
	if err != nil {
		return err
	}
	if first && w.r.actor.Session == "" && ls.Connected {
		fmt.Fprintf(w.r.errw, "agent-kanban: note: another session (%s) is the orchestrator; this watch has no session id\n",
			orUnknown(ls.Client))
	}
	return nil
}

func cmdWatch(r *runner, p *parsed) error {
	if err := noArgs(p, "watch"); err != nil {
		return err
	}
	var dur time.Duration
	if v, ok := p.get("for"); ok {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return usagef("--for is a duration such as 29m, got %q", v)
		}
		dur = d
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	w := &watcher{r: r, st: st, name: cursorName(r.actor.Session), saved: -1}
	if err := w.lease(true); err != nil {
		return err
	}
	from, ok := readCursor(st, w.name)
	if ok {
		w.saved = from
	} else {
		// No cursor: start at the current end, so a session's first watch reports nothing old.
		if from, err = st.LastSeq(); err != nil {
			return err
		}
		w.save(from)
	}
	tail := st.NewTailer(from)
	if p.has("once") {
		return w.once(tail)
	}
	return w.loop(tail, dur)
}

// once prints what is pending since the cursor, without settling, and advances it.
func (w *watcher) once(tail *store.Tailer) error {
	evs, _, err := tail.Poll()
	if err != nil {
		return err
	}
	if items := pendingItems(evs, w.r.actor.Session); len(items) > 0 {
		w.r.printf("%s\n", watchLine(items))
	}
	w.save(tail.Last())
	return nil
}

// loop tails the log, printing one line per settled batch, until --for runs out.
func (w *watcher) loop(tail *store.Tailer, dur time.Duration) error {
	start := time.Now()
	nextBeat := start.Add(watchBeat)
	b := &batch{}
	for {
		evs, _, err := tail.Poll()
		now := time.Now()
		if err == nil {
			for _, ev := range evs {
				if it, ok := actionable(ev); ok && !w.own(ev) {
					b.add(it, now)
				} else if ev.By == "ui" {
					b.touch(now)
				}
			}
		}
		if b.due(now) {
			if items := w.unseen(b.items); len(items) > 0 {
				w.r.printf("%s\n", watchLine(items))
			}
			*b = batch{}
			w.save(tail.Last())
		}
		if dur > 0 && !now.Before(start.Add(dur)) {
			if !b.pending() {
				w.save(tail.Last())
			}
			return nil
		}
		if !now.Before(nextBeat) {
			nextBeat = now.Add(watchBeat)
			if err := w.lease(false); err == quietExit(5) {
				return err
			}
		}
		time.Sleep(watchPoll)
	}
}
