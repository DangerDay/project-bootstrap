package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

// clock is a settable test clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 10, 2, 14, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) set(hh, mm int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = time.Date(2026, 10, 2, hh, mm, 0, 0, time.UTC)
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

var (
	cliActor   = Actor{By: "cli"}
	uiActor    = Actor{By: "ui"}
	orchActor  = Actor{By: "cli", Session: "S1", Client: "claude", PID: 100}
	otherActor = Actor{By: "cli", Session: "S2", Client: "codex"}
)

var testLaunchers = []LauncherFile{
	{Name: "agent-kanban", Content: []byte("#!/bin/sh\necho launcher\n"), Executable: true},
	{Name: "agent-kanban.cmd", Content: []byte("@echo off\r\necho launcher\r\n")},
}

// newBoard initializes a board in a temp folder with a test clock and a process table where
// only pid 100 is alive.
func newBoard(t *testing.T) (*Store, *clock) {
	t.Helper()
	c := newClock()
	s, _, err := Init(t.TempDir(), InitOptions{Now: c.now, Launchers: testLaunchers})
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	s.alive = func(pid int) bool { return pid == 100 }
	return s, c
}

// must unwraps a (value, error) result; a test fails with the panic and its line on error.
func must[T any](v T, err error) T {
	if err != nil {
		panic(fmt.Sprintf("unexpected error: %v", err))
	}
	return v
}

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want error %s, got success", code)
	}
	if got := CodeOf(err); got != code {
		t.Fatalf("want error %s, got %s: %v", code, got, err)
	}
}

// addReady adds a non-draft task that can be started.
func addReady(t *testing.T, s *Store, title string, waitsOn ...int) int {
	t.Helper()
	v := must(s.Add(cliActor, NewTask{Title: title, Goal: "goal of " + title,
		DoneWhen: []string{"check for " + title}, WaitsOn: waitsOn}))
	return v.Card.ID
}

func addDraft(t *testing.T, s *Store, title string) int {
	t.Helper()
	return must(s.Add(uiActor, NewTask{Title: title, Draft: true})).Card.ID
}

func addDecision(t *testing.T, s *Store) int {
	t.Helper()
	v := must(s.Decide(cliActor, NewDecision{Question: "Pick one?",
		Options: []NewOption{{Label: "Left"}, {Label: "Right", Consequence: "more work"}}, Recommend: "a"}))
	return v.Card.ID
}

func startCard(t *testing.T, s *Store, id int) {
	t.Helper()
	must(s.Start(cliActor, id, AgentRef{Label: "k" + strconv.Itoa(id) + "-work-sonnet", Model: "sonnet"}, "worktree-agent-"+strconv.Itoa(id)))
}

func laneOf(t *testing.T, s *Store, id int) Lane {
	t.Helper()
	sn := must(s.Snapshot())
	lane, _, ok := sn.Board.Lanes.Find(id)
	if !ok {
		return ""
	}
	return lane
}

func readBoardFile(t *testing.T, s *Store) *Board {
	t.Helper()
	data := must(os.ReadFile(s.path("board.json")))
	b, _, err := decodeBoard(data)
	mustOK(t, err)
	return b
}

func events(t *testing.T, s *Store) []Event {
	t.Helper()
	return must(s.ReadEvents(0))
}

func eventTypes(evs []Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Type
	}
	return out
}

func eventData(t *testing.T, e Event) map[string]any {
	t.Helper()
	var m map[string]any
	mustOK(t, json.Unmarshal(e.Data, &m))
	return m
}

// golden compares got with testdata/golden/<name>, ignoring CRLF a checkout may add. With
// KANBAN_UPDATE_GOLDEN=1 it writes got there instead, for a deliberate format change; review the
// diff before keeping it.
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	if os.Getenv("KANBAN_UPDATE_GOLDEN") == "1" {
		mustOK(t, os.WriteFile(filepath.Join("testdata", "golden", name), got, 0o644))
		return
	}
	want := must(os.ReadFile(filepath.Join("testdata", "golden", name)))
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(got, want) {
		t.Fatalf("%s differs from golden\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	mustOK(t, os.MkdirAll(filepath.Dir(path), 0o755))
	mustOK(t, os.WriteFile(path, []byte(content), 0o644))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, os.ErrNotExist)
}
