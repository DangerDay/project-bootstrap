package store

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestInitLayout(t *testing.T) {
	dir := t.TempDir()
	c := newClock()
	s, res, err := Init(dir, InitOptions{Now: c.now, Launchers: testLaunchers})
	mustOK(t, err)
	wantCreated := []string{".agent-kanban/runtime/.gitignore", ".agent-kanban/board.json", ".agent-kanban/.ignore",
		".agent-kanban/agent-kanban", ".agent-kanban/agent-kanban.cmd"}
	if !reflect.DeepEqual(res.Created, wantCreated) || res.Existing || len(res.Updated) != 0 ||
		!reflect.DeepEqual(res.Appended, []string{".gitignore"}) {
		t.Fatalf("init result = %+v", res)
	}
	for _, p := range []string{s.path("cards"), s.path("runtime")} {
		if info, err := os.Stat(p); err != nil || !info.IsDir() {
			t.Fatalf("%s missing", p)
		}
	}
	if got := string(must(os.ReadFile(filepath.Join(dir, ".gitignore")))); got != ".agent-kanban/runtime/\n" {
		t.Fatalf(".gitignore = %q", got)
	}
	if got := string(must(os.ReadFile(s.path("runtime", ".gitignore")))); got != "*\n" {
		t.Fatalf("runtime/.gitignore = %q", got)
	}
	if got := string(must(os.ReadFile(s.path(SearchIgnore)))); got != "*\n" {
		t.Fatalf(".agent-kanban/.ignore = %q", got)
	}
	if runtime.GOOS != "windows" {
		if info := must(os.Stat(s.path("agent-kanban"))); info.Mode().Perm()&0o100 == 0 {
			t.Fatalf("POSIX launcher not executable: %v", info.Mode())
		}
	}
	b := readBoardFile(t, s)
	if b.NextID != 1 || len(b.Cats) != 1 || b.Settings != DefaultSettings() || len(b.Lanes.Ready) != 0 {
		t.Fatalf("new board = %+v", b)
	}
	if ps := validateSettings(b.Settings, b.Cats); len(ps) != 0 {
		t.Fatalf("seeded cat invalid: %v", ps)
	}
	if seedCat(dir) != seedCat(dir) || seedCat("/x/Alpha") != seedCat("/y/alpha") {
		t.Fatalf("seedCat is not deterministic by folder name")
	}
	if r := Check(dir); !r.OK || len(r.Findings) != 0 {
		t.Fatalf("fresh board fails check: %+v", r.Findings)
	}

	// Again: nothing changes except launchers that differ.
	addReady(t, s, "keep me")
	changed := []LauncherFile{testLaunchers[0], {Name: "agent-kanban.cmd", Content: []byte("@echo new\r\n")}}
	_, res, err = Init(dir, InitOptions{Launchers: changed})
	mustOK(t, err)
	if !res.Existing || len(res.Created) != 0 || !reflect.DeepEqual(res.Updated, []string{".agent-kanban/agent-kanban.cmd"}) ||
		len(res.Appended) != 0 {
		t.Fatalf("second init = %+v", res)
	}
	if len(readBoardFile(t, s).Lanes.Ready) != 1 {
		t.Fatalf("second init touched the board")
	}

	// An existing board without the search ignore file gets one; a changed one is kept.
	mustOK(t, os.Remove(s.path(SearchIgnore)))
	_, res, err = Init(dir, InitOptions{Launchers: testLaunchers})
	mustOK(t, err)
	if !res.Existing || !reflect.DeepEqual(res.Created, []string{".agent-kanban/.ignore"}) {
		t.Fatalf("init on a board without .ignore = %+v", res)
	}
	writeFile(t, s.path(SearchIgnore), "cards/\n")
	_, res, err = Init(dir, InitOptions{Launchers: testLaunchers})
	mustOK(t, err)
	if len(res.Created) != 0 || string(must(os.ReadFile(s.path(SearchIgnore)))) != "cards/\n" {
		t.Fatalf("init rewrote a changed .ignore: %+v", res)
	}

	_, _, err = Init(t.TempDir(), InitOptions{Launchers: []LauncherFile{{Name: "../evil"}}})
	wantCode(t, err, CodeBadRequest)
}

func TestInitGitignore(t *testing.T) {
	cases := []struct{ name, before, after string }{
		{"no trailing newline", "node_modules/", "node_modules/\n.agent-kanban/runtime/\n"},
		{"crlf kept", "dist/\r\n", "dist/\r\n.agent-kanban/runtime/\r\n"},
		{"already there", "x\n/.agent-kanban/runtime\n", "x\n/.agent-kanban/runtime\n"},
		{"glob form counts", ".agent-kanban/runtime/*\r\n", ".agent-kanban/runtime/*\r\n"},
		{"similar line does not count", "# .agent-kanban/runtime/\n", "# .agent-kanban/runtime/\n.agent-kanban/runtime/\n"},
	}
	for _, tc := range cases {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, ".gitignore"), tc.before)
		_, _, err := Init(dir, InitOptions{})
		mustOK(t, err)
		if got := string(must(os.ReadFile(filepath.Join(dir, ".gitignore")))); got != tc.after {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.after)
		}
	}
}

// A fresh clone has no runtime/ folder: the store recreates it with its own .gitignore.
func TestFreshCloneRecreatesRuntime(t *testing.T) {
	s, _ := newBoard(t)
	addReady(t, s, "a")
	mustOK(t, os.RemoveAll(s.path("runtime")))
	mustOK(t, os.RemoveAll(s.path("cards")))
	mustOK(t, os.WriteFile(s.path("board.json"), must(encodeCanonical(&Board{Schema: 1, NextID: 2,
		Settings: DefaultSettings(), Cats: []Cat{}, Lanes: Lanes{Ready: []int{}, InFlight: []int{}, WaitingOnMe: []int{}, Done: []int{}}})), 0o644))
	addReady(t, s, "b")
	if got := string(must(os.ReadFile(s.path("runtime", ".gitignore")))); got != "*\n" {
		t.Fatalf("runtime/.gitignore = %q", got)
	}
}

// Older schemas migrate in memory on reads and on disk, all at once, on the first write; newer
// schemas are refused everywhere except check.
func TestSchemaMigration(t *testing.T) {
	s, _ := newBoard(t)
	a := addReady(t, s, "a")
	addReady(t, s, "b")
	before := string(must(os.ReadFile(s.cardPath(a))))

	cur := schemaVersion
	defer func() { schemaVersion = cur; delete(boardMigrations, cur); delete(cardMigrations, cur) }()
	schemaVersion = cur + 1
	boardMigrations[cur] = func(m map[string]any) error { return nil }
	cardMigrations[cur] = func(m map[string]any) error {
		m["why"] = "migrated"
		return nil
	}
	want := fmt.Sprintf(`"schema": %d,`, cur+1)

	v := must(s.Get(a))
	if v.Card.Why != "migrated" {
		t.Fatalf("read did not migrate in memory: %q", v.Card.Why)
	}
	if got := string(must(os.ReadFile(s.cardPath(a)))); got != before {
		t.Fatalf("a read rewrote the file")
	}
	addReady(t, s, "c")
	for _, p := range []string{s.path("board.json"), s.cardPath(1), s.cardPath(2), s.cardPath(3)} {
		if !strings.Contains(string(must(os.ReadFile(p))), want) {
			t.Fatalf("%s not migrated on the first write", p)
		}
	}
	if r := Check(s.Root()); !r.OK {
		t.Fatalf("check after migration: %+v", r.Findings)
	}

	schemaVersion = cur
	_, err := s.Get(a)
	wantCode(t, err, CodeSchema)
	if ExitCode(err) != 9 || !strings.Contains(err.Error(), "update the agent-kanban skill") {
		t.Fatalf("newer schema: exit %d, %v", ExitCode(err), err)
	}
	_, err = s.Add(cliActor, NewTask{Title: "x", Draft: true})
	wantCode(t, err, CodeSchema)
	if r := Check(s.Root()); r.OK || !r.Has("KANBAN_SCHEMA") {
		t.Fatalf("check should flag the newer schema: %+v", r.Findings)
	}
	_, _, err = Init(s.Root(), InitOptions{})
	wantCode(t, err, CodeSchema)
}

// A board written by agent-kanban 1.0 (schema 1) reads as schema 2 with empty start_here, and
// the first write migrates every file in one transaction and adds the search ignore file.
func TestMigrateSchema1(t *testing.T) {
	s, _ := newBoard(t)
	mustOK(t, os.Remove(s.path(SearchIgnore)))
	writeFile(t, s.path("board.json"), v1Board)
	writeFile(t, s.cardPath(1), v1Task)
	writeFile(t, s.cardPath(2), v1Decision)

	v := must(s.Get(1))
	if v.Card.StartHere == nil || len(v.Card.StartHere) != 0 || v.Card.Schema != Schema {
		t.Fatalf("v1 task read as %+v", v.Card)
	}
	if string(must(os.ReadFile(s.cardPath(1)))) != v1Task || exists(s.path(SearchIgnore)) {
		t.Fatalf("a read wrote files")
	}
	if r := Check(s.Root()); !r.OK {
		t.Fatalf("check on a v1 board: %+v", r.Findings)
	}

	id := addDraft(t, s, "after the upgrade")
	want := fmt.Sprintf("\"schema\": %d,", Schema)
	task := string(must(os.ReadFile(s.cardPath(1))))
	if !strings.Contains(task, want) ||
		!strings.Contains(task, "\"scope\": [\n    \"src/export/\"\n  ],\n  \"start_here\": [],\n  \"waits_on\": []") {
		t.Fatalf("v1 task not migrated:\n%s", task)
	}
	dec := string(must(os.ReadFile(s.cardPath(2))))
	if !strings.Contains(dec, want) || strings.Contains(dec, "start_here") {
		t.Fatalf("v1 decision not migrated as a decision:\n%s", dec)
	}
	board := string(must(os.ReadFile(s.path("board.json"))))
	if !strings.Contains(board, want) || !strings.Contains(board, "\"model\": \"orchestrator\"") ||
		!strings.Contains(board, "\"review\": [],\n    \"done\": []") || !strings.Contains(board, "\"review\": true\n") {
		t.Fatalf("board not migrated, or its settings changed:\n%s", board)
	}
	if got := string(must(os.ReadFile(s.path(SearchIgnore)))); got != "*\n" {
		t.Fatalf("migration did not add .ignore: %q", got)
	}
	if r := Check(s.Root()); !r.OK || len(r.Findings) != 0 {
		t.Fatalf("check after the migration: %+v", r.Findings)
	}
	if v := must(s.Get(id)); v.Card.Schema != Schema {
		t.Fatalf("new card schema %d", v.Card.Schema)
	}
}

const v1Board = `{
  "schema": 1,
  "next_id": 3,
  "lanes": {
    "ready": [
      1
    ],
    "in_flight": [],
    "waiting_on_me": [
      2
    ],
    "done": []
  },
  "settings": {
    "card_agent": {
      "client": "auto",
      "model": "orchestrator"
    },
    "notifications_asked": false,
    "cats": {
      "enabled": true,
      "calm": false,
      "sound": false
    }
  },
  "cats": []
}
`

const v1Task = `{
  "schema": 1,
  "id": 1,
  "kind": "task",
  "title": "Add --json flag to export",
  "badges": [
    "draft"
  ],
  "why": "",
  "goal": "",
  "done_when": [],
  "constraints": [],
  "scope": [
    "src/export/"
  ],
  "waits_on": [],
  "ask": null,
  "agent": null,
  "branch": null,
  "landed": null,
  "outcome": null,
  "reopened_from": null,
  "cost": {
    "tokens": 0,
    "usd": null
  },
  "created": "2026-10-02T14:00:00Z",
  "updated": "2026-10-02T14:00:00Z"
}
`

const v1Decision = `{
  "schema": 1,
  "id": 2,
  "kind": "decision",
  "title": "Which cache backend?",
  "badges": [],
  "why": "",
  "question": "Which cache backend should export use?",
  "options": [
    {
      "id": "a",
      "label": "In-process LRU",
      "consequence": ""
    },
    {
      "id": "b",
      "label": "Redis",
      "consequence": ""
    }
  ],
  "recommendation": null,
  "answer": null,
  "outcome": null,
  "created": "2026-10-02T14:00:00Z",
  "updated": "2026-10-02T14:00:00Z"
}
`
