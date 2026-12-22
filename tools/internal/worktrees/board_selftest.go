package worktrees

import "strings"

// BoardCase is one control for the minimal board contract. Both audits' self-tests run every
// case with the manifest declaring the agent-kanban work queue, so the two binaries prove the
// same contract. Files are relative to the project root; Code is the failure the audit must
// report, or "" for a board that must pass.
type BoardCase struct {
	Name  string
	Files map[string]string
	Code  string
}

const caseBoard = `{
  "schema": 1,
  "next_id": 16,
  "lanes": {
    "ready": [12],
    "in_flight": [9, 14],
    "waiting_on_me": [7, 8],
    "done": [11]
  },
  "settings": { "card_agent": { "client": "auto" }, "cats": { "enabled": true } },
  "cats": [ { "name": "Miso", "coat": "orange", "personality": "sleepy" } ]
}
`

const caseWriterCard = `{
  "schema": 1,
  "id": 9,
  "kind": "task",
  "title": "Add --json flag to export",
  "badges": ["verifying"],
  "done_when": ["npm test passes with a new --json test"],
  "branch": "agent/export-json",
  "landed": null,
  "cost": { "tokens": 0, "usd": null }
}
`

const caseReaderCard = `{ "schema": 1, "id": 14, "kind": "task", "title": "Survey the export code", "branch": null }
`

const utf8BOM = "\xef\xbb\xbf"

// A Ready card is outside the contract: it may lack fields an In flight card carries.
const caseReadyCard = `{ "schema": 1, "id": 12, "kind": "task", "title": "Rename the config loader" }
`

// Waiting on me holds a decision, which never carries a branch, and a task parked with its work.
const caseDecisionCard = `{ "schema": 1, "id": 7, "kind": "decision", "question": "Which cache backend?", "answer": null }
`

const caseWaitingCard = `{ "schema": 1, "id": 8, "kind": "task", "ask": "Which name do you prefer?", "branch": "agent/rename-api" }
`

// boardFiles is a bootstrapped board project: its .gitignore holds the agent paths, and the
// board's init added its runtime line.
func boardFiles(overrides map[string]string, drop ...string) map[string]string {
	files := map[string]string{
		BoardFile:                         caseBoard,
		CardFile(9):                       caseWriterCard,
		CardFile(14):                      caseReaderCard,
		CardFile(12):                      caseReadyCard,
		CardFile(11):                      `{ "id": 11, "branch": "agent/old" }`,
		CardFile(7):                       caseDecisionCard,
		CardFile(8):                       caseWaitingCard,
		".gitignore":                      ".claude/worktrees/\n.worktrees/\n.scratch/\n.agent-kanban/runtime/\n",
		BoardDir + "/runtime/server.json": "not part of the contract",
	}
	for _, rel := range drop {
		delete(files, rel)
	}
	for rel, text := range overrides {
		files[rel] = text
	}
	return files
}

func boardWith(old, new string) map[string]string {
	return boardFiles(map[string]string{BoardFile: strings.Replace(caseBoard, old, new, 1)})
}

func writerCardWith(old, new string) map[string]string {
	return boardFiles(map[string]string{CardFile(9): strings.Replace(caseWriterCard, old, new, 1)})
}

func waitingCardWith(old, new string) map[string]string {
	return boardFiles(map[string]string{CardFile(8): strings.Replace(caseWaitingCard, old, new, 1)})
}

// BoardCases lists the board contract controls: legitimate boards that must pass, and every way
// the contract can break, each of which must be reported and never crash the audit.
func BoardCases() []BoardCase {
	return []BoardCase{
		{"board with In flight and Waiting on me cards and fields beyond the contract", boardFiles(nil), ""},
		{"board without a waiting_on_me lane", boardWith(`"waiting_on_me": [7, 8],`, ``), ""},
		{"Waiting on me task card holds a branch, decision card has none", map[string]string{
			BoardFile:   `{"schema": 1, "lanes": {"in_flight": [], "waiting_on_me": [8, 7]}}`,
			CardFile(7): caseDecisionCard, CardFile(8): caseWaitingCard}, ""},
		{"Waiting on me card with a null branch", waitingCardWith(`"agent/rename-api"`, `null`), ""},
		{"board with nothing in flight and no cards folder", map[string]string{
			BoardFile: `{"schema": 1, "next_id": 1, "lanes": {"ready": [], "in_flight": [], "waiting_on_me": [], "done": []}}`}, ""},
		{"In flight card id past 9999", map[string]string{
			BoardFile:       `{"schema": 1, "lanes": {"in_flight": [12345]}}`,
			CardFile(12345): `{"id": 12345, "branch": "agent/big"}`}, ""},
		{"newer board schema that keeps the contract", boardWith(`"schema": 1`, `"schema": 2`), ""},
		{"schema 2 board with start_here pointers and a search ignore file", boardFiles(map[string]string{
			BoardFile: strings.Replace(caseBoard, `"schema": 1`, `"schema": 2`, 1),
			CardFile(9): strings.Replace(strings.Replace(caseWriterCard, `"schema": 1`, `"schema": 2`, 1), `"branch":`, `"start_here": ["src/export.js:12 exportRows(): add the json case"],
  "branch":`, 1),
			CardFile(14):          `{ "schema": 2, "id": 14, "kind": "task", "start_here": [], "branch": null }`,
			BoardDir + "/.ignore": "*\n"}), ""},
		{"schema 3 board with a review lane of landed cards", boardFiles(map[string]string{
			BoardFile: strings.Replace(strings.Replace(caseBoard, `"schema": 1`, `"schema": 3`, 1),
				`"done": [11]`, `"review": [15],
    "done": [11]`, 1),
			CardFile(15): `{ "schema": 3, "id": 15, "kind": "task", "outcome": "landed", "landed": "a1b2c3d", "branch": "agent/reviewed" }`}), ""},
		{"review lane outside the contract: not an array, its card missing", boardWith(`"done": [11]`, `"review": {"15": true},
    "done": [11]`), ""},
		{"board files with a UTF-8 byte-order mark", boardFiles(map[string]string{
			BoardFile: utf8BOM + caseBoard, CardFile(9): utf8BOM + caseWriterCard}), ""},
		{"In flight card branch written as a full ref", writerCardWith(`"agent/export-json"`, `"refs/heads/agent/export-json"`), ""},
		{"In flight id listed twice", boardWith(`"in_flight": [9, 14]`, `"in_flight": [9, 14, 9]`), ""},

		{"no board at all", map[string]string{}, CodeQueueMissing},
		{"cards without a board index", boardFiles(nil, BoardFile), CodeQueueMissing},

		{"board index is not JSON", boardFiles(map[string]string{BoardFile: "{ schema: 1 }"}), CodeQueueInvalid},
		{"board index is empty", boardFiles(map[string]string{BoardFile: ""}), CodeQueueInvalid},
		{"board index is an array", boardFiles(map[string]string{BoardFile: "[]"}), CodeQueueInvalid},
		{"board index has data after the object", boardFiles(map[string]string{BoardFile: caseBoard + "{}"}), CodeQueueInvalid},
		{"board index is a folder", boardFiles(map[string]string{BoardFile + "/x": "x"}, BoardFile), CodeQueueInvalid},
		{"board without a schema", boardWith(`"schema": 1,`, ``), CodeQueueInvalid},
		{"board schema is a string", boardWith(`"schema": 1`, `"schema": "1"`), CodeQueueInvalid},
		{"board schema is zero", boardWith(`"schema": 1`, `"schema": 0`), CodeQueueInvalid},
		{"board without lanes", map[string]string{BoardFile: `{"schema": 1}`}, CodeQueueInvalid},
		{"lanes without in_flight", boardWith(`"in_flight": [9, 14],`, ``), CodeQueueInvalid},
		{"lanes.in_flight is an object", boardWith(`"in_flight": [9, 14]`, `"in_flight": {"9": true}`), CodeQueueInvalid},
		{"lanes.in_flight holds a string id", boardWith(`"in_flight": [9, 14]`, `"in_flight": ["9", 14]`), CodeQueueInvalid},
		{"lanes.in_flight holds a fractional id", boardWith(`"in_flight": [9, 14]`, `"in_flight": [9.5, 14]`), CodeQueueInvalid},
		{"lanes.in_flight holds a negative id", boardWith(`"in_flight": [9, 14]`, `"in_flight": [-9, 14]`), CodeQueueInvalid},
		{"In flight card has no file", boardFiles(nil, CardFile(14)), CodeQueueInvalid},
		{"In flight card file not zero-padded", boardFiles(map[string]string{BoardDir + "/cards/14.json": caseReaderCard}, CardFile(14)), CodeQueueInvalid},
		{"In flight card is not JSON", boardFiles(map[string]string{CardFile(9): "branch: agent/x"}), CodeQueueInvalid},
		{"In flight card is an array", boardFiles(map[string]string{CardFile(9): "[]"}), CodeQueueInvalid},
		{"In flight card id differs from its file", writerCardWith(`"id": 9`, `"id": 10`), CodeQueueInvalid},
		{"In flight card without an id", writerCardWith(`"id": 9,`, ``), CodeQueueInvalid},
		{"In flight card without a branch field", writerCardWith(`"branch": "agent/export-json",`, ``), CodeQueueInvalid},
		{"In flight card branch is a number", writerCardWith(`"agent/export-json"`, `42`), CodeQueueInvalid},
		{"In flight card branch is a list", writerCardWith(`"agent/export-json"`, `["agent/export-json"]`), CodeQueueInvalid},
		{"lanes.waiting_on_me is an object", boardWith(`"waiting_on_me": [7, 8]`, `"waiting_on_me": {"7": true}`), CodeQueueInvalid},
		{"lanes.waiting_on_me is null", boardWith(`"waiting_on_me": [7, 8]`, `"waiting_on_me": null`), CodeQueueInvalid},
		{"lanes.waiting_on_me holds a string id", boardWith(`"waiting_on_me": [7, 8]`, `"waiting_on_me": [7, "8"]`), CodeQueueInvalid},
		{"lanes.waiting_on_me holds a zero id", boardWith(`"waiting_on_me": [7, 8]`, `"waiting_on_me": [0, 8]`), CodeQueueInvalid},
		{"Waiting on me card has no file", boardFiles(nil, CardFile(8)), CodeQueueInvalid},
		{"Waiting on me card id differs from its file", waitingCardWith(`"id": 8`, `"id": 80`), CodeQueueInvalid},
		{"Waiting on me card branch is a number", waitingCardWith(`"agent/rename-api"`, `8`), CodeQueueInvalid},
		{"Waiting on me card is not JSON", boardFiles(map[string]string{CardFile(7): "question: which"}), CodeQueueInvalid},
	}
}
