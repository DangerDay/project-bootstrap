package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
)

// Event is one line of runtime/events.jsonl (CONTRACT.md section 6.1).
type Event struct {
	Seq     int64           `json:"seq"`
	At      string          `json:"at"`
	Type    string          `json:"type"`
	Card    int             `json:"card,omitempty"`
	By      string          `json:"by"`
	Session string          `json:"session,omitempty"`
	Data    json.RawMessage `json:"data"`
}

// Event log limits. Variables only so tests can make them small.
var (
	eventsMaxBytes int64 = 4 << 20
	eventsKeep           = 2000
	eventLineMax         = 32 << 10
)

// appendEvents gives the transaction's events their sequence numbers, attaches views and lane
// orders, and appends them. Runs under the lock, after the files are written.
func (t *tx) appendEvents() error {
	if len(t.events) == 0 {
		return nil
	}
	path := t.s.path("runtime", "events.jsonl")
	seq, err := lastSeqOf(path)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, pe := range t.events {
		seq++
		data := pe.data
		if pe.view {
			if v := t.view(pe.card); v != nil {
				data["view"] = v
			}
		}
		if len(pe.lanes) > 0 {
			lanes := map[string][]int{}
			for _, lane := range pe.lanes {
				lanes[string(lane)] = append([]int{}, t.board.Lanes.Get(lane)...)
			}
			data["lanes"] = lanes
		}
		raw, err := encodeCompact(data)
		if err != nil {
			return err
		}
		if len(raw) > eventLineMax {
			delete(data, "view")
			data["truncated"] = true
			if raw, err = encodeCompact(data); err != nil || len(raw) > eventLineMax {
				raw = []byte(`{"truncated":true}`)
			}
		}
		ev := Event{Seq: seq, At: stampMs(t.now), Type: pe.typ, Card: pe.card, By: t.a.By,
			Session: t.a.Session, Data: raw}
		line, err := encodeCompact(ev)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
		t.out = append(t.out, ev)
	}
	if err := os.MkdirAll(t.s.path("runtime"), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err == nil && info.Size() > 0 {
		// A crash mid-append can leave a line without its newline; never glue onto it.
		last := make([]byte, 1)
		if _, rerr := f.ReadAt(last, info.Size()-1); rerr == nil && last[0] != '\n' {
			f.Write([]byte{'\n'})
		}
	}
	_, werr := f.Write(buf.Bytes())
	info, serr := f.Stat()
	f.Close()
	if werr != nil {
		return werr
	}
	if serr == nil && info.Size() > eventsMaxBytes {
		return trimEvents(path)
	}
	return nil
}

// trimEvents rewrites the log keeping the newest eventsKeep lines.
func trimEvents(path string) error {
	data, err := readFile(path)
	if err != nil {
		return err
	}
	lines := bytes.Split(bytes.TrimRight(data, "\n"), []byte{'\n'})
	if len(lines) > eventsKeep {
		lines = lines[len(lines)-eventsKeep:]
	}
	out := append(bytes.Join(lines, []byte{'\n'}), '\n')
	return writeFileAtomic(path, out, 0o644)
}

// lastSeqOf is the newest sequence number in the log, 0 when there is none. It reads only the
// tail unless the tail holds no whole event.
func lastSeqOf(path string) (int64, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	size := info.Size()
	for _, window := range []int64{64 << 10, size} {
		start := size - window
		if start < 0 {
			start = 0
		}
		buf := make([]byte, size-start)
		if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
			return 0, err
		}
		lines := bytes.Split(buf, []byte{'\n'})
		for i := len(lines) - 1; i >= 0; i-- {
			if i == 0 && start > 0 {
				break // possibly cut mid-line
			}
			var probe struct {
				Seq int64 `json:"seq"`
			}
			if line := bytes.TrimSpace(lines[i]); len(line) > 0 && json.Unmarshal(line, &probe) == nil && probe.Seq > 0 {
				return probe.Seq, nil
			}
		}
		if start == 0 {
			break
		}
	}
	return 0, nil
}

// LastSeq is the newest event sequence number, read without the lock.
func (s *Store) LastSeq() (int64, error) { return lastSeqOf(s.path("runtime", "events.jsonl")) }

// Emit appends one event in its own transaction: the server's agent.stale, git.activity,
// worktree.leftovers, chat.message, and orchestrator.disconnected. The card view is attached for
// the types whose data carries one.
func (s *Store) Emit(a Actor, typ string, card int, data map[string]any) (Event, error) {
	var ev Event
	t, err := s.update(a, func(t *tx) error {
		if card > 0 && viewTypes[typ] {
			if _, _, err := t.mustCard(card); err != nil {
				return err
			}
		}
		copied := map[string]any{}
		for k, v := range data {
			copied[k] = v
		}
		t.emit(typ, card, copied, viewTypes[typ])
		return nil
	})
	if err == nil && len(t.out) > 0 {
		ev = t.out[0]
	}
	return ev, err
}

// TailEvents is the newest events in the log, oldest first, read from at most its last maxBytes
// (a partial first line is skipped): a bounded look back for the page's activity feed.
func (s *Store) TailEvents(maxBytes int64) ([]Event, error) {
	f, err := os.Open(s.path("runtime", "events.jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return []Event{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	start := info.Size() - maxBytes
	if start < 0 {
		start = 0
	}
	buf := make([]byte, info.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
		return nil, err
	}
	lines := bytes.Split(buf, []byte{'\n'})
	if start > 0 && len(lines) > 0 {
		lines = lines[1:]
	}
	evs := []Event{}
	for _, line := range lines {
		var ev Event
		if len(bytes.TrimSpace(line)) == 0 || json.Unmarshal(line, &ev) != nil || ev.Seq <= 0 {
			continue
		}
		evs = append(evs, ev)
	}
	return evs, nil
}

// ReadEvents is every logged event after seq, in order.
func (s *Store) ReadEvents(after int64) ([]Event, error) {
	t := s.NewTailer(after)
	evs, _, err := t.Poll()
	return evs, err
}

// Tailer follows events.jsonl the way the server and watch do: it remembers its offset and the
// last sequence it delivered, notices when the log is trimmed or replaced, and never delivers an
// event twice.
type Tailer struct {
	path    string
	offset  int64
	last    int64
	partial []byte
	ident   os.FileInfo
}

// NewTailer follows the log from after: Poll delivers events with a greater seq.
func (s *Store) NewTailer(after int64) *Tailer {
	return &Tailer{path: s.path("runtime", "events.jsonl"), last: after}
}

// Last is the newest sequence number delivered.
func (t *Tailer) Last() int64 { return t.last }

// Poll returns the events appended since the last call. resync is true when the log was reset
// (its newest seq went below what was delivered); every event in the new log is then returned
// and pages should refetch the board.
func (t *Tailer) Poll() (events []Event, resync bool, err error) {
	info, err := os.Stat(t.path)
	if errors.Is(err, fs.ErrNotExist) {
		t.offset, t.partial, t.ident = 0, nil, nil
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	// On Windows SameFile loads the file id lazily from the path; load it now, while the path
	// still names this file.
	os.SameFile(info, info)
	if t.ident != nil && (!os.SameFile(t.ident, info) || info.Size() < t.offset) {
		t.offset, t.partial = 0, nil
	}
	t.ident = info
	// Reading from the start (a new tailer, or the log was trimmed, replaced, or deleted) is
	// when a reset shows: the newest seq in the file is below what was delivered.
	reread := t.offset == 0
	if info.Size() == t.offset {
		return nil, false, nil
	}
	f, err := os.Open(t.path)
	if err != nil {
		return nil, false, err
	}
	data, err := io.ReadAll(io.NewSectionReader(f, t.offset, info.Size()-t.offset))
	f.Close()
	if err != nil {
		return nil, false, err
	}
	t.offset += int64(len(data))
	data = append(t.partial, data...)
	cut := bytes.LastIndexByte(data, '\n')
	if cut < 0 {
		t.partial = data
		return nil, false, nil
	}
	t.partial = append([]byte{}, data[cut+1:]...)
	var all []Event
	var newest int64
	for _, line := range bytes.Split(data[:cut], []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var ev Event
		if json.Unmarshal(line, &ev) != nil || ev.Seq <= 0 {
			continue
		}
		all = append(all, ev)
		if ev.Seq > newest {
			newest = ev.Seq
		}
	}
	if reread && newest < t.last {
		resync = true
		t.last = 0
	}
	for _, ev := range all {
		if ev.Seq > t.last {
			events = append(events, ev)
		}
	}
	for _, ev := range events {
		if ev.Seq > t.last {
			t.last = ev.Seq
		}
	}
	return events, resync, nil
}
