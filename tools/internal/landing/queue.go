package landing

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

// Results of a queue commit.
const (
	queueNone      = "none"      // nothing to commit
	queueCommitted = "committed" // committed by path
	queueStaged    = "staged"    // a human staged the backlog; left alone
	queueFailed    = "failed"
)

// commitQueue is L9b: commit the work queue's files by path, leaving every other staged
// change staged. The backlog is skipped when a human staged it; board files are never a
// human's, so they are added first.
func (l *lander) commitQueue() (string, string) {
	if l.cfg.queue == worktrees.QueueBoard {
		dir := worktrees.BoardDir + "/"
		entries, err := l.r.status(l.r.main, true, dir)
		if err != nil {
			return queueFailed, err.Error()
		}
		if len(entries) == 0 {
			return queueNone, ""
		}
		return l.commitPaths(legacyBoard, trailer(kindQueue), dir)
	}
	entries, err := l.r.status(l.r.main, true, worktrees.BacklogFile)
	if err != nil {
		return queueFailed, err.Error()
	}
	if len(entries) == 0 {
		return queueNone, ""
	}
	for _, e := range entries {
		if e.staged() {
			l.o.note("QUEUE_STAGED", "%s is staged in the main checkout, so it stays uncommitted", worktrees.BacklogFile)
			l.o.next(actTellUser, "the queue stays uncommitted because a human staged it")
			return queueStaged, ""
		}
	}
	return l.commitPaths(legacyBacklog, trailer(kindQueue), worktrees.BacklogFile)
}

// commitPaths commits only paths, with subject and trailer, running the project's hooks.
// Nothing to commit (the paths hold what HEAD has) is queueNone.
func (l *lander) commitPaths(subject, trailerLine string, paths ...string) (string, string) {
	commit, _, err := l.commitByPath(paths, l.p.AuditDir, message(subject, "", trailerLine), trailerLine)
	if err != nil {
		return queueFailed, "git commit failed (" + err.Error() + ")"
	}
	if commit == "" {
		return queueNone, "nothing to commit: the paths hold what HEAD has"
	}
	l.o.step("commit", "%s (%s)", subject, strings.Join(paths, " "))
	return queueCommitted, ""
}

// landCard is L9c: a board card In flight on this branch is landed with the main commit.
// The board's own land is idempotent, so it is called whatever kind the landing was.
func (l *lander) landCard(sha string) {
	if l.cfg.queue != worktrees.QueueBoard {
		return
	}
	cards, err := worktrees.ReadCards(l.r.main)
	if err != nil {
		return
	}
	for _, c := range cards {
		if c.Branch != l.opt.branch || c.Lane != worktrees.LaneInFlight {
			continue
		}
		args := []string{"land", strconv.Itoa(c.ID), "--commit", sha}
		output, exit := runBoard(l.ctx, l.p, l.r.main, args)
		if exit != 0 {
			l.o.note("BOARD_LAND_FAILED", "card %d: %s %s exited %d: %s", c.ID, boardLauncher, strings.Join(args, " "), exit, lastLine(output))
			l.o.next(actDecide, "run %s %s yourself", boardLauncher, strings.Join(args, " "))
			continue
		}
		l.o.step("board", "card %d landed at %s", c.ID, short(sha))
	}
}

// boardLauncher is the board's POSIX launcher, relative to the project root.
const boardLauncher = worktrees.BoardDir + "/agent-kanban"

// runBoard runs the project's board launcher through git's sh on every OS, so the .cmd
// launcher's exit codes never matter. A test hook replaces it.
func runBoard(ctx context.Context, p Project, root string, args []string) (string, int) {
	if p.hooks.board != nil {
		return p.hooks.board(root, args)
	}
	sh, err := findSh(ctx)
	if err != nil {
		return err.Error(), -1
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	launcher := filepath.ToSlash(filepath.Join(root, filepath.FromSlash(boardLauncher)))
	cmd := exec.CommandContext(ctx, sh, append([]string{launcher}, append(args, "--no-server")...)...)
	cmd.Dir = root
	output, err := cmd.CombinedOutput()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return string(output), ee.ExitCode()
		}
		return string(output) + err.Error(), -1
	}
	return string(output), 0
}

func lastLine(s string) string {
	lines := nonEmpty(strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n"))
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[len(lines)-1])
}
