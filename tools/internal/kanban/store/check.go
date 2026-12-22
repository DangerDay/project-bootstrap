package store

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Finding is one check result. Level is FAIL or WARN; Path is relative to the project folder.
type Finding struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// Report is check's output.
type Report struct {
	OK       bool      `json:"ok"`
	Failures int       `json:"failures"`
	Warnings int       `json:"warnings"`
	Cards    int       `json:"cards"`
	Findings []Finding `json:"findings"`
}

func (r *Report) add(level, code, path, format string, args ...any) {
	r.Findings = append(r.Findings, Finding{level, code, path, fmt.Sprintf(format, args...)})
	if level == "FAIL" {
		r.Failures++
	} else {
		r.Warnings++
	}
	r.OK = r.Failures == 0
}

func (r *Report) fail(code, path, format string, args ...any) {
	r.add("FAIL", code, path, format, args...)
}
func (r *Report) warn(code, path, format string, args ...any) {
	r.add("WARN", code, path, format, args...)
}

// Has reports whether the report holds a finding with code.
func (r *Report) Has(code string) bool {
	for _, f := range r.Findings {
		if f.Code == code {
			return true
		}
	}
	return false
}

// Render writes one line per finding and the summary line.
func (r *Report) Render(w io.Writer) {
	for _, f := range r.Findings {
		fmt.Fprintf(w, "%s %s %s - %s\n", f.Level, f.Code, f.Path, f.Message)
	}
	verdict := "PASS"
	if !r.OK {
		verdict = "FAIL"
	}
	fmt.Fprintf(w, "CHECK: %s (%s, %s, %s)\n", verdict, plural(r.Failures, "failure"),
		plural(r.Warnings, "warning"), plural(r.Cards, "card"))
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// Check validates the board at root without the server (CONTRACT.md section 4.2, check). It
// works on a broken board and reports everything it can; it writes nothing except the lock
// file in an existing runtime folder.
func Check(root string) *Report {
	r := &Report{OK: true, Findings: []Finding{}}
	s := newStore(root)
	if info, err := os.Stat(s.path("runtime")); err == nil && info.IsDir() {
		if release, ok, err := tryLockFile(s.path("runtime", "board.lock"), 2*time.Second); err == nil && ok {
			defer release()
		}
	}
	boardRel := DirName + "/board.json"
	data, err := os.ReadFile(s.path("board.json"))
	if err != nil {
		r.fail("KANBAN_NO_BOARD", boardRel, "board.json is missing or unreadable; run agent-kanban init")
		return r
	}
	board := checkBoard(r, data, boardRel)
	if board == nil && r.Has("KANBAN_SCHEMA") {
		return r
	}

	laneOf := map[int]Lane{}
	if board != nil {
		for _, lane := range AllLanes {
			for _, id := range board.Lanes.Get(lane) {
				if id < 1 || id > maxID {
					r.fail(codeField, boardRel, "lanes.%s holds %d, not a card id", lane, id)
					continue
				}
				if prev, dup := laneOf[id]; dup {
					r.fail("KANBAN_DUPLICATE_ID", boardRel, "k%d appears in lanes.%s and lanes.%s", id, prev, lane)
					continue
				}
				laneOf[id] = lane
			}
		}
		for _, p := range validateSettings(board.Settings, board.Cats) {
			r.fail(p.code, boardRel, "%s", p.msg)
		}
		if n := len(board.Lanes.Done); n > DoneLimit {
			r.warn("KANBAN_DONE_LIMIT", boardRel, "done holds %d cards; the binary keeps %d and prunes the rest on its next write", n, DoneLimit)
		}
	}

	files := map[int]string{}
	if entries, err := os.ReadDir(s.path("cards")); err == nil {
		for _, e := range entries {
			rel := DirName + "/cards/" + e.Name()
			id, ok := cardFileID(e.Name())
			switch {
			case e.IsDir():
				r.warn("KANBAN_STRAY_FILE", rel, "a folder inside cards/; only NNNN.json card files belong there")
			case !ok && strings.HasPrefix(e.Name(), ".") && strings.Contains(e.Name(), ".tmp-"):
				r.warn("KANBAN_STRAY_FILE", rel, "a temp file left by an interrupted write; delete it")
			case !ok:
				r.warn("KANBAN_STRAY_FILE", rel, "not a card file name (NNNN.json, zero-padded to four digits)")
			default:
				files[id] = e.Name()
			}
		}
	}
	r.Cards = len(files)

	if board != nil {
		for _, lane := range AllLanes {
			for _, id := range board.Lanes.Get(lane) {
				if _, ok := files[id]; !ok && id >= 1 {
					r.fail("KANBAN_MISSING_CARD", boardRel, "lanes.%s lists %d but cards/%s does not exist", lane, id, CardFileName(id))
				}
			}
		}
	}

	ids := make([]int, 0, len(files))
	for id := range files {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	cards := map[int]*Card{}
	for _, id := range ids {
		rel := DirName + "/cards/" + files[id]
		c := checkCard(r, s.cardPath(id), rel, id)
		if c == nil {
			continue
		}
		cards[id] = c
		if board != nil {
			lane, listed := laneOf[id]
			if !listed {
				r.fail("KANBAN_ORPHAN_CARD", rel, "k%d is in no lane of board.json", id)
			} else {
				for _, p := range validateCard(c, lane) {
					r.fail(p.code, rel, "%s", p.msg)
				}
			}
		}
		for _, field := range cardTexts(c) {
			if what, ok := SecretIn(field[1]); ok {
				r.warn("KANBAN_SECRET", rel, "%s looks like %s; no secrets in cards", field[0], what)
			}
		}
	}

	if board != nil {
		highest := 0
		for id := range files {
			highest = max(highest, id)
		}
		for id := range laneOf {
			highest = max(highest, id)
		}
		if board.NextID <= highest {
			r.fail("KANBAN_NEXT_ID", boardRel, "next_id is %d but k%d exists; it must be greater than every card id", board.NextID, highest)
		}
	}

	for _, id := range ids {
		c := cards[id]
		if c == nil {
			continue
		}
		for _, w := range c.WaitsOn {
			_, onBoard := laneOf[w]
			if _, hasFile := files[w]; w != id && !hasFile && !onBoard {
				r.warn("KANBAN_WAITS_ON_MISSING", DirName+"/cards/"+files[id], "k%d waits on k%d, which no longer exists", id, w)
			}
		}
	}
	for _, cycle := range waitCycles(cards) {
		r.fail(codeWaitsOn, DirName+"/cards/"+files[cycle[0]], "%s wait on each other in a cycle", idList(cycle))
	}
	return r
}

// checkBoard parses and validates board.json, returning nil when it cannot be used.
func checkBoard(r *Report, data []byte, rel string) *Board {
	obj, err := parseObject(data)
	if err != nil {
		r.fail("KANBAN_BAD_JSON", rel, "board.json is %v", err)
		return nil
	}
	from, err := migrate(obj, boardMigrations, "board.json")
	if err != nil {
		r.fail("KANBAN_SCHEMA", rel, "%v", err)
		return nil
	}
	var b Board
	if err := strictDecode(obj, &b); err != nil {
		r.fail("KANBAN_BAD_JSON", rel, "board.json: %v", err)
		return nil
	}
	if b.NextID < 1 {
		r.fail(codeField, rel, "next_id must be 1 or higher, got %d", b.NextID)
	}
	if from == schemaVersion {
		if canon, err := encodeCanonical(b); err == nil && !sameText(canon, data) {
			r.warn("KANBAN_NOT_CANONICAL", rel, "valid, but not in the canonical form the binary writes (edited by hand?); the next write rewrites it")
		}
	}
	return &b
}

// checkCard parses one card file, reporting what breaks; nil when it cannot be used.
func checkCard(r *Report, path, rel string, id int) *Card {
	data, err := os.ReadFile(path)
	if err != nil {
		r.fail("KANBAN_BAD_JSON", rel, "cannot read: %v", err)
		return nil
	}
	obj, err := parseObject(data)
	if err != nil {
		r.fail("KANBAN_BAD_JSON", rel, "%v", err)
		return nil
	}
	from, err := migrate(obj, cardMigrations, filepath.Base(rel))
	if err != nil {
		r.fail("KANBAN_SCHEMA", rel, "%v", err)
		return nil
	}
	kind, _ := obj["kind"].(string)
	var c *Card
	switch Kind(kind) {
	case KindTask:
		var f taskFile
		if err := strictDecode(obj, &f); err != nil {
			r.fail("KANBAN_BAD_JSON", rel, "%v", err)
			return nil
		}
		c = cardFromTask(f)
	case KindDecision:
		var f decisionFile
		if err := strictDecode(obj, &f); err != nil {
			r.fail("KANBAN_BAD_JSON", rel, "%v", err)
			return nil
		}
		c = cardFromDecision(f)
	default:
		r.fail("KANBAN_KIND", rel, "kind must be task or decision, got %q", kind)
		return nil
	}
	if c.ID != id {
		r.fail("KANBAN_ID_MISMATCH", rel, "id is %d but the file is named for %d", c.ID, id)
	}
	if from == schemaVersion {
		if canon, err := c.encode(); err == nil && !sameText(canon, data) {
			r.warn("KANBAN_NOT_CANONICAL", rel, "valid, but not in the canonical form the binary writes (edited by hand?); the next write rewrites it")
		}
	}
	return c
}

// waitCycles finds dependency cycles of two or more cards (Tarjan's strongly connected
// components). Each cycle is sorted, and cycles are ordered by their smallest id.
func waitCycles(cards map[int]*Card) [][]int {
	index, low := map[int]int{}, map[int]int{}
	onStack := map[int]bool{}
	var stack []int
	var out [][]int
	next := 0
	var visit func(v int)
	visit = func(v int) {
		index[v], low[v] = next, next
		next++
		stack = append(stack, v)
		onStack[v] = true
		for _, w := range cards[v].WaitsOn {
			if cards[w] == nil || w == v {
				continue
			}
			if _, seen := index[w]; !seen {
				visit(w)
				low[v] = min(low[v], low[w])
			} else if onStack[w] {
				low[v] = min(low[v], index[w])
			}
		}
		if low[v] == index[v] {
			var comp []int
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			if len(comp) > 1 {
				sort.Ints(comp)
				out = append(out, comp)
			}
		}
	}
	ids := make([]int, 0, len(cards))
	for id := range cards {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		if _, seen := index[id]; !seen {
			visit(id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

// sameText compares file bytes ignoring CRLF line endings: git with core.autocrlf checks the
// board out with CRLF on Windows and normalizes it back on commit, so that is not a hand edit.
func sameText(canon, data []byte) bool {
	return bytes.Equal(canon, bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
}
