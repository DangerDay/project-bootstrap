package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"sort"
	"strings"
)

// The activity log, runtime/activity/NNNN.jsonl (CONTRACT.md section 1.4): what the agents on a
// card did and said, from the hooks. No model call writes any of it.

// Activity entry kinds.
const (
	ActivityTool    = "tool"
	ActivitySaid    = "said"
	ActivityReport  = "report"
	ActivityStopped = "stopped"
)

// activityCap bounds one card's log; AppendRuntime keeps the newest half past it.
const activityCap = 48 << 10

// ActivityEntry is one line of a card's activity log. Agent is the live key, <client>:<agent_id>.
// Each kind writes only its own keys: tool has tool and target, said and report have text,
// stopped has tokens.
type ActivityEntry struct {
	At     string
	Agent  string
	Kind   string
	Tool   string
	Target string
	Text   string
	Tokens int64
}

// MarshalJSON writes the keys of the entry's kind, in the contract's order.
func (e ActivityEntry) MarshalJSON() ([]byte, error) {
	switch e.Kind {
	case ActivityTool:
		return encodeCompact(struct {
			At     string `json:"at"`
			Agent  string `json:"agent"`
			Kind   string `json:"kind"`
			Tool   string `json:"tool"`
			Target string `json:"target"`
		}{e.At, e.Agent, e.Kind, e.Tool, e.Target})
	case ActivityStopped:
		return encodeCompact(struct {
			At     string `json:"at"`
			Agent  string `json:"agent"`
			Kind   string `json:"kind"`
			Tokens int64  `json:"tokens"`
		}{e.At, e.Agent, e.Kind, e.Tokens})
	}
	return encodeCompact(struct {
		At    string `json:"at"`
		Agent string `json:"agent"`
		Kind  string `json:"kind"`
		Text  string `json:"text"`
	}{e.At, e.Agent, e.Kind, e.Text})
}

// UnmarshalJSON reads any kind's keys.
func (e *ActivityEntry) UnmarshalJSON(data []byte) error {
	var raw struct {
		At     string `json:"at"`
		Agent  string `json:"agent"`
		Kind   string `json:"kind"`
		Tool   string `json:"tool"`
		Target string `json:"target"`
		Text   string `json:"text"`
		Tokens int64  `json:"tokens"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*e = ActivityEntry{At: raw.At, Agent: raw.Agent, Kind: raw.Kind, Tool: raw.Tool, Target: raw.Target,
		Text: raw.Text, Tokens: raw.Tokens}
	return nil
}

// ActivityFile is card id's log under runtime/, named as its chat transcript is.
func ActivityFile(id int) string {
	return "activity/" + strings.TrimSuffix(CardFileName(id), ".json") + ".jsonl"
}

// AppendActivity adds entries to card id's log without the board lock (O_APPEND); the log is
// trimmed to its newest half past 48 KiB. Hooks call it, so it never blocks a tool call for long.
func (s *Store) AppendActivity(id int, entries ...ActivityEntry) error {
	if id <= 0 {
		return nil
	}
	for _, e := range entries {
		line, err := encodeCompact(e)
		if err != nil {
			return err
		}
		if err := s.AppendRuntime(ActivityFile(id), line, activityCap); err != nil {
			return err
		}
	}
	return nil
}

// ReadActivity is card id's log, oldest first by at (a stable sort: the hooks log a message
// with its transcript time, which can come before tool entries already written). Unreadable
// lines are skipped; a missing log is empty.
func (s *Store) ReadActivity(id int) ([]ActivityEntry, error) {
	p, err := s.RuntimePath(ActivityFile(id))
	if err != nil {
		return nil, err
	}
	data, err := readFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return []ActivityEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []ActivityEntry{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), activityCap)
	for sc.Scan() {
		var e ActivityEntry
		if json.Unmarshal(bytes.TrimSpace(sc.Bytes()), &e) != nil || e.Kind == "" || e.At == "" {
			continue
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		ti, oki := parseStamp(out[i].At)
		tj, okj := parseStamp(out[j].At)
		if oki && okj {
			return ti.Before(tj)
		}
		return out[i].At < out[j].At
	})
	return out, nil
}
