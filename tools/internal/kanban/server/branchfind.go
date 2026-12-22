package server

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/autoland"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// Branch discovery (contract section 4.2, git poller). Without hooks nothing tells the board which
// branch a Claude worktree agent works on (Claude names it worktree-agent-<id>), so merging it
// never lands the card. For an In flight task with no branch, the poller looks at
// the repository's worktrees, among branches no card names:
//   - one whose name has k<id> (k12 in agent/k12-csv, not in k120) is that card's, whatever its age;
//   - else the card's one worktree-agent-* branch created since it started, when no other such
//     card started before that branch either.
// Two candidates either way is a guess, and it records nothing.

// kName finds the card ids a branch name carries: k<digits> between non-alphanumerics.
var kName = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])k([0-9]+)(?:[^0-9]|$)`)

// branchSlack lets a branch created in the second its card started, or just before by a clock
// that rounds, still count as after.
const branchSlack = 2 * time.Second

// findBranches records the worktree branch of each In flight task that has none, when git leaves
// exactly one answer (above). It runs only while such a card exists, and looks again only when
// the refs, the worktrees, or those cards changed.
func (s *server) findBranches(sn *store.Snapshot, root string) {
	type bare struct {
		id      int
		started time.Time
	}
	var cards []bare
	held := map[string]bool{}
	for _, lane := range store.AllLanes {
		for _, id := range sn.Board.Lanes.Get(lane) {
			c := sn.Cards[id]
			switch {
			case c == nil:
			case c.Branch != nil:
				held[*c.Branch] = true
			case lane == store.InFlight && c.Kind == store.KindTask && c.Agent != nil:
				started, _ := time.Parse(time.RFC3339, c.Agent.Started)
				cards = append(cards, bare{id, started})
			}
		}
	}
	if len(cards) == 0 {
		return
	}
	key := autoland.RefsStamp(root)
	for _, c := range cards {
		key += fmt.Sprintf("\x00%d", c.id)
	}
	s.trackMu.Lock()
	same := key == s.findKey
	s.findKey = key
	s.trackMu.Unlock()
	if same {
		return
	}

	main, _ := autoland.MainTip(root)
	rootInfo, _ := os.Stat(root)
	named := map[int][]string{} // card id: unheld worktree branches naming it
	var fresh []string          // unheld worktree-agent-* branches naming no card
	created := map[string]time.Time{}
	for b, wt := range branchWorktrees(root) {
		if held[b] || b == main || !okBranch(b) {
			continue
		}
		if info, err := os.Stat(wt); err == nil && rootInfo != nil && os.SameFile(info, rootInfo) {
			continue // the main checkout's own branch is the user's
		}
		ids := kName.FindAllStringSubmatch(b, -1)
		for _, m := range ids {
			n, _ := strconv.Atoi(m[1])
			named[n] = append(named[n], b)
		}
		if len(ids) == 0 && strings.HasPrefix(b, "worktree-agent-") {
			fresh = append(fresh, b)
			at := autoland.BranchCreated(root, b)
			if at.IsZero() {
				// No reflog: the worktree's .git file was written when it was made.
				if info, err := os.Stat(filepath.Join(wt, ".git")); err == nil {
					at = info.ModTime()
				}
			}
			created[b] = at
		}
	}
	claims := map[string]int{} // branch: how many cards it could be
	since := map[int][]string{}
	for _, c := range cards {
		if len(named[c.id]) > 0 || c.started.IsZero() {
			continue
		}
		for _, b := range fresh {
			if at := created[b]; !at.IsZero() && !at.Before(c.started.Add(-branchSlack)) {
				since[c.id] = append(since[c.id], b)
				claims[b]++
			}
		}
	}
	for _, c := range cards {
		var b, why string
		switch {
		case len(named[c.id]) == 1:
			b = named[c.id][0]
			why = fmt.Sprintf("its name has k%d", c.id)
		case len(named[c.id]) == 0 && len(since[c.id]) == 1 && claims[since[c.id][0]] == 1:
			b = since[c.id][0]
			why = "its worktree is the only one made since the card started"
		default:
			continue
		}
		old := ""
		if _, err := s.st.Edit(actor("git"), c.id, store.Patch{Branch: &b}, &store.Patch{Branch: &old}, "edit"); err != nil {
			s.log.Debug("record branch", "card", c.id, "err", err)
			continue
		}
		if err := s.st.Note(actor("git"), c.id, fmt.Sprintf("branch %s recorded from git (no hook reported it): %s", b, why), ""); err != nil {
			s.log.Debug("record branch note", "card", c.id, "err", err)
		}
	}
}
