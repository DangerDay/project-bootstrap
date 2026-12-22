package worktrees

// The minimal agent-kanban board contract: the only part of the board the audits and the sweep
// read. The board's own binary owns everything else and is never called here, so the audit stays
// self-contained. The scaffold reference's manifest section (work_queue) documents this
// contract for the board's builders:
//
//	.agent-kanban/board.json        schema (integer, 1 or higher)
//	                                lanes.in_flight (array of card ids, positive integers)
//	                                lanes.waiting_on_me (optional; the same when present)
//	.agent-kanban/cards/NNNN.json   id (the file's id), branch (string or null; required In
//	                                flight, optional in Waiting on me, where decisions have none)
//
// Card files are named by id, zero-padded to four digits (0012.json; 12345.json past 9999).
// Unknown fields are ignored, so a newer board schema that keeps these passes: schema 3 adds a
// review lane of landed cards, which hold no work in progress and stay outside the contract.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// BoardDir is the board's folder at the main checkout's root.
	BoardDir = ".agent-kanban"
	// BoardFile is the board index the contract covers, relative to the project root.
	BoardFile = BoardDir + "/board.json"
	// QueueBacklog and QueueBoard are the manifest's work_queue values.
	QueueBacklog = "backlog"
	QueueBoard   = "agent-kanban"
	// LaneInFlight and LaneWaitingOnMe are the lanes whose cards can hold an agent's work.
	LaneInFlight    = "in_flight"
	LaneWaitingOnMe = "waiting_on_me"
)

// BacklogFile is the backlog's path relative to the project root.
const BacklogFile = "docs/BACKLOG.md"

// Failure codes both audits report for a declared work queue.
const (
	CodeQueueMissing = "WORK_QUEUE_MISSING"
	CodeQueueInvalid = "WORK_QUEUE_INVALID"
)

// maxCardID bounds a card id so its file name stays sane; ids are sequential per project.
const maxCardID = 999999999

// ErrNoBoard reports that the project has no board index.
var ErrNoBoard = errors.New(BoardFile + " does not exist")

// CheckQueue checks that the work queue a manifest declares exists at root and, for the board,
// keeps the minimal contract. It returns an empty code when it does; otherwise a failure code,
// the file it concerns, and a message that names the fix.
func CheckQueue(root, queue string) (code, path, message string) {
	switch queue {
	case QueueBacklog:
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(BacklogFile)))
		if err != nil || info.IsDir() {
			return CodeQueueMissing, BacklogFile, "the manifest declares the backlog work queue but " + BacklogFile +
				" does not exist; write it per orchestration.md's Work queue, or declare the queue the project uses"
		}
	case QueueBoard:
		_, err := ReadCards(root)
		if errors.Is(err, ErrNoBoard) {
			return CodeQueueMissing, BoardFile, "the manifest declares the agent-kanban work queue but " + BoardFile +
				" does not exist; run `agent-kanban init` in the main checkout, or declare the queue the project uses"
		}
		if err != nil {
			return CodeQueueInvalid, BoardFile, err.Error() +
				"; the worktree sweep reads card branches from these files (the contract is in the scaffold reference's manifest section, under work_queue)"
		}
	}
	return "", "", ""
}

// Card is a card in a lane that can hold an agent's work, as the minimal contract describes it.
type Card struct {
	ID     int
	Lane   string // LaneInFlight or LaneWaitingOnMe
	Branch string // "" when the card names no branch: a read-only task, or a decision
}

// CardFile is the card's path relative to the project root.
func CardFile(id int) string { return fmt.Sprintf("%s/cards/%04d.json", BoardDir, id) }

// ReadCards reads the In flight cards, then the Waiting on me cards, from the board at root. It
// returns ErrNoBoard when board.json does not exist, and a descriptive error for anything else
// that breaks the contract. It never panics on malformed input.
func ReadCards(root string) ([]Card, error) {
	path := filepath.Join(root, filepath.FromSlash(BoardFile))
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoBoard
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %v", BoardFile, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a folder, not the board index", BoardFile)
	}
	board, err := readObject(path, BoardFile)
	if err != nil {
		return nil, err
	}
	if _, ok := positiveInt(board["schema"]); !ok {
		return nil, fmt.Errorf("%s: schema must be an integer, 1 or higher, got %s", BoardFile, describe(board["schema"]))
	}
	lanes, ok := board["lanes"].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("%s: lanes must be an object holding in_flight, got %s", BoardFile, describe(board["lanes"]))
	}
	var cards []Card
	seen := map[int]bool{}
	for _, lane := range []string{LaneInFlight, LaneWaitingOnMe} {
		raw, present := lanes[lane]
		if !present && lane == LaneWaitingOnMe {
			continue // optional: a board without the lane holds no waiting work
		}
		ids, ok := raw.([]interface{})
		if !ok {
			return nil, fmt.Errorf("%s: lanes.%s must be an array of card ids, got %s", BoardFile, lane, describe(raw))
		}
		for _, rawID := range ids {
			id, ok := positiveInt(rawID)
			if !ok {
				return nil, fmt.Errorf("%s: lanes.%s holds %s, not a card id (a positive integer)", BoardFile, lane, describe(rawID))
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			card, err := readCard(root, id, lane)
			if err != nil {
				return nil, err
			}
			cards = append(cards, card)
		}
	}
	return cards, nil
}

func readCard(root string, id int, lane string) (Card, error) {
	rel := CardFile(id)
	path := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return Card{}, fmt.Errorf("card %d in lanes.%s has no file %s", id, lane, rel)
	}
	if err != nil {
		return Card{}, fmt.Errorf("%s: %v", rel, err)
	}
	if info.IsDir() {
		return Card{}, fmt.Errorf("%s is a folder, not a card", rel)
	}
	card, err := readObject(path, rel)
	if err != nil {
		return Card{}, err
	}
	if got, ok := positiveInt(card["id"]); !ok || got != id {
		return Card{}, fmt.Errorf("%s: id must be %d, the id its file is named for, got %s", rel, id, describe(card["id"]))
	}
	raw, present := card["branch"]
	if !present {
		if lane == LaneWaitingOnMe {
			return Card{ID: id, Lane: lane}, nil // a decision card carries no branch
		}
		return Card{}, fmt.Errorf("%s: branch is missing; an In flight card has a branch name, or null for work with no branch", rel)
	}
	switch b := raw.(type) {
	case nil:
		return Card{ID: id, Lane: lane}, nil
	case string:
		return Card{ID: id, Lane: lane, Branch: strings.TrimPrefix(strings.TrimSpace(b), "refs/heads/")}, nil
	}
	return Card{}, fmt.Errorf("%s: branch must be a branch name or null, got %s", rel, describe(raw))
}

// readObject parses one JSON object from a file, tolerating a UTF-8 byte-order mark and
// rejecting anything after the value.
func readObject(path, rel string) (map[string]interface{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", rel, err)
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var value interface{}
	if err := dec.Decode(&value); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %v", rel, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%s is not valid JSON: more data after the top-level value", rel)
	}
	obj, ok := value.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("%s: the top level must be an object, got %s", rel, describe(value))
	}
	return obj, nil
}

func positiveInt(v interface{}) (int, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := n.Int64()
	if err != nil || i < 1 || i > maxCardID {
		return 0, false
	}
	return int(i), true
}

// describe names a JSON value for a message without echoing large or hostile content.
func describe(v interface{}) string {
	switch x := v.(type) {
	case nil:
		return "null or nothing"
	case json.Number:
		return x.String()
	case string:
		if len(x) > 40 {
			x = x[:40] + "..."
		}
		return fmt.Sprintf("the string %q", x)
	case bool:
		return fmt.Sprintf("%t", x)
	case []interface{}:
		return "an array"
	case map[string]interface{}:
		return "an object"
	}
	return "an unexpected value"
}

// cardsByBranch maps each branch a card names to that card; the first card wins, In flight
// before Waiting on me.
func cardsByBranch(cards []Card) map[string]Card {
	out := map[string]Card{}
	for _, c := range cards {
		if _, dup := out[c.Branch]; c.Branch != "" && !dup {
			out[c.Branch] = c
		}
	}
	return out
}

// Reasons the sweep appends to an agent worktree's line in board mode. report counts kept
// worktrees by them, so they are matched as written. A card in flight at session start may
// have lost its agent with the earlier session; reconciling the card is the orchestrator's.
const (
	onCardReason   = "; holds the work of card %d (%s)"
	onCardMarker   = "; holds the work of card "
	leftoverReason = "; no In flight or Waiting on me card names its branch: a leftover unless just dispatched; land it or remove it with --only"
)

// laneName is how a lane reads in the sweep's output.
func laneName(lane string) string {
	if lane == LaneWaitingOnMe {
		return "Waiting on me"
	}
	return "In flight"
}

// annotate marks each agent-owned worktree line in board mode: one whose branch an In flight or
// Waiting on me card names holds that card's work, and a kept one that no card names is a
// leftover. ownedBranch maps an agent-owned worktree's display name to its branch. An
// unreadable board leaves the lines as they are and adds a note, since the audit reports the
// board itself.
func annotate(items []item, ownedBranch map[string]string, cards []Card, boardErr error) []item {
	if boardErr != nil {
		why := "cannot be read: " + boardErr.Error()
		if errors.Is(boardErr, ErrNoBoard) {
			why = "missing, though the manifest declares the agent-kanban work queue"
		}
		return append(items, item{note, "board", BoardFile, why + "; kept agent worktrees were not matched to cards, so check them against the board by hand"})
	}
	cardFor := cardsByBranch(cards)
	for i := range items {
		it := &items[i]
		branch, owned := ownedBranch[it.name]
		if it.what != "worktree" || !owned || (it.kind != keep && it.kind != ask) {
			continue
		}
		if c, ok := cardFor[branch]; ok && branch != "" {
			it.reason += fmt.Sprintf(onCardReason, c.ID, laneName(c.Lane))
		} else if it.kind == keep {
			it.reason += leftoverReason
		}
	}
	return items
}

// ProjectQueue is the work queue the project's scaffold manifests declare at root: QueueBoard
// when either client's manifest says agent-kanban, else QueueBacklog. A missing or unreadable
// manifest counts as backlog; the audit reports manifest problems itself.
func ProjectQueue(root string) string {
	for _, rel := range []string{".claude/scaffold.json", ".codex/scaffold.json"} {
		obj, err := readObject(filepath.Join(root, filepath.FromSlash(rel)), rel)
		if err != nil {
			continue
		}
		if q, _ := obj["work_queue"].(string); q == QueueBoard {
			return QueueBoard
		}
	}
	return QueueBacklog
}
