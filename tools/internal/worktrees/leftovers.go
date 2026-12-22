package worktrees

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Leftover is something agent-made in a board project that no In flight or Waiting on me card
// holds: an agent worktree, a stale worktree registration, an unregistered folder in an
// agent-owned location, or a local agent branch no worktree has checked out.
type Leftover struct {
	Kind   string    // "worktree", "registration", "folder", or "branch"
	Name   string    // path relative to the main checkout with forward slashes, or the branch name
	Branch string    // a worktree's branch; "" when detached, and for registrations and folders
	Active time.Time // a worktree's last git activity; zero when unknown or not a worktree
}

// Leftovers lists, read-only, what the sweep would mark as a leftover or act on in a board
// project, for a header warning. root is any folder in the main checkout or one of its
// worktrees; the board is read from the main checkout whatever the scaffold manifest says.
//
// It uses the sweep's rules for what is agent-made (worktrees under .claude/worktrees/ or
// .worktrees/, branches starting worktree-, agent/, or codex/) and for what a card holds (a
// branch an In flight or Waiting on me card names), but skips the checks that decide how a
// leftover could be removed, so it runs two git commands and reads a few small files. It never
// removes, prompts, or prints. A worktree just dispatched may show until its card names its
// branch; Active lets the caller allow for that.
//
// It returns ErrNoBoard when the project has no board, and an error for an unreadable board,
// git missing from PATH, or a folder outside a git repository.
func Leftovers(root string) ([]Leftover, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, errors.New("git not found on PATH")
	}
	list, err := listWorktrees(root)
	if err != nil {
		return nil, err
	}
	mainRoot := list[0].path
	cards, err := ReadCards(mainRoot)
	if err != nil {
		return nil, err
	}
	held := cardsByBranch(cards)
	isHeld := func(branch string) bool {
		_, ok := held[branch]
		return branch != "" && ok
	}
	var owned []string
	for _, d := range ownedDirs {
		owned = append(owned, filepath.Join(mainRoot, filepath.FromSlash(d)))
	}
	isOwned := func(p string) bool {
		for _, d := range owned {
			if within(p, d) {
				return true
			}
		}
		return false
	}

	var out []Leftover
	checkedOut := map[string]bool{list[0].branch: true}
	registered := map[string]bool{}
	for _, wt := range list {
		registered[samePathKey(wt.path)] = true
	}
	for _, wt := range list[1:] {
		if wt.branch != "" && !wt.prunable {
			checkedOut[wt.branch] = true
		}
		name := display(wt.path, mainRoot)
		switch {
		case wt.bare:
		case wt.prunable:
			out = append(out, Leftover{Kind: "registration", Name: name})
		case !isOwned(wt.path) || isHeld(wt.branch):
		default:
			out = append(out, Leftover{Kind: "worktree", Name: name, Branch: wt.branch, Active: lastActive(wt.path)})
		}
	}
	for _, d := range owned {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if p := filepath.Join(d, e.Name()); !registered[samePathKey(p)] {
				out = append(out, Leftover{Kind: "folder", Name: display(p, mainRoot)})
			}
		}
	}
	refs, err := git(mainRoot, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	for _, b := range nonEmptyLines(refs) {
		b = strings.TrimSpace(b)
		if !checkedOut[b] && isAgentBranch(b) && !isHeld(b) {
			out = append(out, Leftover{Kind: "branch", Name: b})
		}
	}
	return out, nil
}
