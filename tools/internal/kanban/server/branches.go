package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/autoland"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

// The Status panel's branch graph (CONTRACT.md section 5.3, GET /api/activity branches): local
// branches other than main, with their card, state, worktree, and distance from main. All local
// git, no model call. The git poller refreshes it on its tick, and only when a cheap look at the
// ref and worktree files (autoland.RefsStamp) or the cards' branches changed; requests read the
// cache.

// branchesShown caps the list.
const branchesShown = 12

// branchView is one branch of the graph.
type branchView struct {
	Name         string `json:"name"`
	Card         int    `json:"card"`
	State        string `json:"state"`
	Worktree     string `json:"worktree"`
	Ahead        int    `json:"ahead"`
	Behind       int    `json:"behind"`
	LastCommitAt string `json:"last_commit_at"`
}

// branchState is the cached graph and what it was computed from.
type branchState struct {
	list       []branchView
	key        string    // "" when the last refresh was cut short: the next tick retries
	graceUntil time.Time // a leftover worktree inside the dispatch grace: recompute after it
	filled     bool      // a refresh has completed and been announced
}

// stateRank orders the list: In flight work first, then leftovers, merged branches, the rest.
var stateRank = map[string]int{"in_flight": 0, "leftover": 1, "merged": 2, "other": 3}

// pollBranches refreshes the branch graph when the repository's refs or worktrees, or the cards'
// branches, changed since the last refresh, and emits branches.updated when the list changed.
func (s *server) pollBranches() {
	root := s.st.Root()
	stamp := autoland.RefsStamp(root)
	if stamp == "" {
		return
	}
	sn, err := s.st.Snapshot()
	if err != nil {
		return
	}
	var cards strings.Builder
	for _, lane := range store.AllLanes {
		for _, id := range sn.Board.Lanes.Get(lane) {
			if c := sn.Cards[id]; c != nil && c.Branch != nil {
				cards.WriteString(string(lane) + ":" + strconv.Itoa(id) + ":" + *c.Branch + "\n")
			}
		}
	}
	key := stamp + "\x00" + cards.String()
	s.trackMu.Lock()
	same := s.branches.key != "" && key == s.branches.key && (s.branches.graceUntil.IsZero() || s.now().Before(s.branches.graceUntil))
	s.trackMu.Unlock()
	if same {
		return
	}
	list, graceUntil, complete, ok := s.computeBranches(root, sn)
	if !ok {
		return
	}
	if !complete {
		key = ""
	}
	s.trackMu.Lock()
	changed := !s.branches.filled || branchesJSON(list) != branchesJSON(s.branches.list)
	s.branches = branchState{list: list, key: key, graceUntil: graceUntil, filled: true}
	s.trackMu.Unlock()
	if changed {
		if _, err := s.st.Emit(actor("server"), "branches.updated", 0, map[string]any{"branches": list}); err != nil {
			s.log.Debug("branches.updated", "err", err)
		}
	}
}

func branchesJSON(list []branchView) string {
	b, _ := json.Marshal(list)
	return string(b)
}

// branchList is the cached graph for GET /api/activity: no git per request.
func (s *server) branchList() []branchView {
	s.trackMu.Lock()
	defer s.trackMu.Unlock()
	return append([]branchView{}, s.branches.list...)
}

// computeBranches builds the graph: worktree list, the branches with tips and dates, the ones
// merged into main, the leftovers (worktrees.Leftovers, the sweep's own rules), then one rev-list
// per shown branch for ahead and behind. A branch git cannot count within the bound is left out,
// and complete is false when the bound cut anything short. ok is false when git cannot list the
// branches at all.
func (s *server) computeBranches(root string, sn *store.Snapshot) (list []branchView, graceUntil time.Time, complete, ok bool) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, time.Time{}, false, false
	}
	main, mainSha := autoland.MainTip(root)
	if main == "" {
		return nil, time.Time{}, false, false
	}
	// Leftovers runs its own git, outside the bound, so it does not eat into it.
	leftover := map[string]bool{}
	if los, err := worktrees.Leftovers(root); err == nil || errors.Is(err, worktrees.ErrNoBoard) {
		now := s.now()
		for _, l := range los {
			switch {
			case l.Kind == "branch":
				leftover[l.Name] = true
			case l.Kind == "worktree" && l.Branch != "":
				if !l.Active.IsZero() && now.Sub(l.Active) < s.iv.grace {
					// Just dispatched, perhaps: its card may not name the branch yet.
					if until := l.Active.Add(s.iv.grace); graceUntil.IsZero() || until.Before(graceUntil) {
						graceUntil = until
					}
					continue
				}
				leftover[l.Branch] = true
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.iv.branches)
	defer cancel()

	worktreeOf := map[string]string{}
	if out, err := s.gitCtx(ctx, root, "worktree", "list", "--porcelain"); err == nil {
		var path string
		for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
			k, v, _ := strings.Cut(line, " ")
			switch k {
			case "worktree":
				path = filepath.Clean(filepath.FromSlash(v))
			case "branch":
				if rel, err := filepath.Rel(root, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
					worktreeOf[strings.TrimPrefix(v, "refs/heads/")] = filepath.ToSlash(rel)
				}
			}
		}
	}
	out, err := s.gitCtx(ctx, root, "for-each-ref", "--format=%(refname:short)%00%(objectname)%00%(committerdate:iso-strict)", "refs/heads/")
	if err != nil {
		return nil, time.Time{}, false, false
	}
	type ref struct{ name, sha, date string }
	var refs []ref
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		f := strings.Split(line, "\x00")
		if len(f) == 3 && f[0] != "" && f[0] != main {
			refs = append(refs, ref{f[0], f[1], f[2]})
		}
	}
	merged := map[string]bool{}
	if out, err := s.gitCtx(ctx, root, "for-each-ref", "--merged="+mainSha, "--format=%(refname:short)", "refs/heads/"); err == nil {
		for _, b := range strings.Fields(out) {
			merged[b] = true
		}
	}
	cardOf, flying := map[string]int{}, map[string]bool{}
	for _, lane := range store.AllLanes {
		for _, id := range sn.Board.Lanes.Get(lane) {
			c := sn.Cards[id]
			if c == nil || c.Branch == nil {
				continue
			}
			if _, seen := cardOf[*c.Branch]; !seen || lane == store.InFlight {
				cardOf[*c.Branch] = id
			}
			if lane == store.InFlight {
				flying[*c.Branch] = true
			}
		}
	}
	for _, r := range refs {
		v := branchView{Name: r.name, Card: cardOf[r.name], Worktree: worktreeOf[r.name], LastCommitAt: isoTime(r.date)}
		// A fully merged agent branch is also one the sweep would clean; merged says more about it.
		switch {
		case flying[r.name]:
			v.State = "in_flight"
		case merged[r.name] && (autoland.OwnCommits(root, r.name) || r.sha != mainSha):
			v.State = "merged"
		case leftover[r.name]:
			v.State = "leftover"
		default:
			v.State = "other"
		}
		list = append(list, v)
	}
	sort.SliceStable(list, func(i, j int) bool {
		if a, b := stateRank[list[i].State], stateRank[list[j].State]; a != b {
			return a < b
		}
		if list[i].LastCommitAt != list[j].LastCommitAt {
			return list[i].LastCommitAt > list[j].LastCommitAt
		}
		return list[i].Name < list[j].Name
	})
	if len(list) > branchesShown {
		list = list[:branchesShown]
	}
	shown := list[:0]
	for _, v := range list {
		out, err := s.gitCtx(ctx, root, "rev-list", "--left-right", "--count", "refs/heads/"+main+"...refs/heads/"+v.Name)
		f := strings.Fields(out)
		if err != nil || len(f) != 2 {
			continue // past the bound, or git cannot tell: left out rather than wait
		}
		v.Behind, _ = strconv.Atoi(f[0])
		v.Ahead, _ = strconv.Atoi(f[1])
		shown = append(shown, v)
	}
	if shown == nil {
		shown = []branchView{}
	}
	return shown, graceUntil, ctx.Err() == nil, true
}

// isoTime is git's iso-strict date as UTC RFC 3339, or "" when it does not parse.
func isoTime(s string) string {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// gitCtx runs a read-only git command in dir within ctx, as runGit does, and counts it.
func (s *server) gitCtx(ctx context.Context, dir string, args ...string) (string, error) {
	s.branchCalls.Add(1)
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}
