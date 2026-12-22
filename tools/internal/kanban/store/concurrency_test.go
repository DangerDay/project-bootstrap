package store

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"sync"
	"testing"
)

const writerOps = 25

// TestHelperWriter is a writer process for TestConcurrentWriters; it does nothing in a normal run.
func TestHelperWriter(t *testing.T) {
	root := os.Getenv("KANBAN_HELPER_ROOT")
	if root == "" {
		t.Skip("helper process only")
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	writerLoop(t, s, os.Getenv("KANBAN_HELPER_NAME"))
}

func writerLoop(t *testing.T, s *Store, name string) {
	for i := 0; i < writerOps; i++ {
		if _, err := s.Add(Actor{By: "cli"}, NewTask{Title: fmt.Sprintf("%s-%d", name, i), Draft: true}); err != nil {
			t.Errorf("%s add %d: %v", name, i, err)
			return
		}
		if err := s.Note(Actor{By: "cli"}, 1, name+" note "+strconv.Itoa(i), ""); err != nil {
			t.Errorf("%s note %d: %v", name, i, err)
			return
		}
	}
}

// Two processes and two in-process stores write at once. Every write lands, ids are unique,
// sequence numbers have no gaps or repeats, and the board passes check.
func TestConcurrentWriters(t *testing.T) {
	s, _ := newBoard(t)
	first := addReady(t, s, "shared")
	startCard(t, s, first)

	var procs []*exec.Cmd
	for _, name := range []string{"procA", "procB"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperWriter$", "-test.count=1")
		cmd.Env = append(os.Environ(), "KANBAN_HELPER_ROOT="+s.Root(), "KANBAN_HELPER_NAME="+name)
		mustOK(t, cmd.Start())
		procs = append(procs, cmd)
	}
	var wg sync.WaitGroup
	for _, name := range []string{"goA", "goB"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			own, err := Open(s.Root())
			if err != nil {
				t.Error(err)
				return
			}
			writerLoop(t, own, name)
		}(name)
	}
	wg.Wait()
	for _, p := range procs {
		if err := p.Wait(); err != nil {
			t.Fatalf("writer process failed: %v", err)
		}
	}

	const writers = 4
	b := readBoardFile(t, s)
	if len(b.Lanes.Ready) != writers*writerOps {
		t.Fatalf("ready holds %d cards, want %d", len(b.Lanes.Ready), writers*writerOps)
	}
	seen := map[int]bool{}
	for _, id := range b.Lanes.Ready {
		if seen[id] || !exists(s.cardPath(id)) {
			t.Fatalf("id %d duplicated or missing a file", id)
		}
		seen[id] = true
	}
	if b.NextID != writers*writerOps+2 {
		t.Fatalf("next_id = %d", b.NextID)
	}
	titles := map[string]bool{}
	sn := must(s.Snapshot())
	for _, id := range b.Lanes.Ready {
		titles[sn.Cards[id].Title] = true
	}
	if len(titles) != writers*writerOps {
		t.Fatalf("lost writes: %d distinct titles", len(titles))
	}

	evs := events(t, s)
	want := 2 + writers*writerOps*2 // add and start, then an add and a note per op
	seqs := make([]int, len(evs))
	for i, e := range evs {
		seqs[i] = int(e.Seq)
	}
	sort.Ints(seqs)
	for i, q := range seqs {
		if q != i+1 {
			t.Fatalf("sequence numbers have a gap or repeat at %d: %v", i, seqs[max(0, i-3):min(len(seqs), i+3)])
		}
	}
	if len(evs) != want {
		t.Fatalf("%d events, want %d", len(evs), want)
	}
	if r := Check(s.Root()); !r.OK || len(r.Findings) != 0 {
		t.Fatalf("check after concurrent writes: %+v", r.Findings)
	}
}

// A held lock times out with lock_timeout rather than waiting forever.
func TestLockTimeout(t *testing.T) {
	s, _ := newBoard(t)
	release, ok, err := tryLockFile(s.path("runtime", "board.lock"), 0)
	if err != nil || !ok {
		t.Fatalf("could not take the lock: %v", err)
	}
	other := must(Open(s.Root()))
	other.LockTimeout = 50e6
	_, err = other.Add(cliActor, NewTask{Title: "blocked", Draft: true})
	wantCode(t, err, CodeLockTimeout)
	if ExitCode(err) != 8 || HTTPStatus(err) != 503 {
		t.Fatalf("lock_timeout maps to exit 8 and 503")
	}
	release()
	must(other.Add(cliActor, NewTask{Title: "free", Draft: true}))

	// The server lock is exclusive too.
	r1 := must(s.LockServer())
	_, err = other.LockServer()
	if err == nil {
		t.Fatalf("a second server lock succeeded")
	}
	r1()
	r2 := must(other.LockServer())
	r2()
}
