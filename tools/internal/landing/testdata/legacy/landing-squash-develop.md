# Landing runbook

Only the landing owner writes to main, and one runs at a time. Work lands on `develop`.
In the main checkout, never stash, reset, commit, or restore staged or uncommitted human
changes. On any stop, leave main and the branch as they are, and put the worktree back on its
branch: `git -C <worktree> merge --abort` while a merge is in progress (after a failed
`--squash`, `git -C <worktree> reset --merge`), then `git -C <worktree> switch <branch>`.
Report what you landed, what you stopped on (step, command, output), and every line that
needs a decision.

## Land a verified branch

1. **Inspect.** Check the branch diff against the brief. Refuse a branch that touches
   `.agent-kanban/` (`git diff --name-only develop...<branch> -- .agent-kanban/` must
   print nothing): its board files are a stale copy. Send it back to have them removed.
2. **Check the main checkout.** `git symbolic-ref --short HEAD` must print `develop`.
   Anything else (another branch, a detached HEAD) means the user is working there: stop.
3. **Build the merge** in the worktree. `git -C <worktree> status --porcelain` must print
   nothing (else stop). Run `git -C <worktree> switch --detach develop`. Where pushing
   is authorized, run `git fetch origin`, then
   `git -C <worktree> merge --no-edit origin/develop`. Then run
   `git -C <worktree> merge --no-ff --no-edit -m "Merge <branch>: <task>" <branch>`. Never
   rebase the branch: the sweep proves it landed by its commits being on main. On a
   conflict, stop; do not resolve it.
4. **Test.** Run the integrated harness in the worktree: `sh verify.sh`. A worker's
   earlier pass does not prove the merged state. Pass or fail, delete any `.env` or key file
   you copied in for the run, or the sweep will not remove the worktree. On a failure, stop;
   main has not changed.
5. **Move the branch** to the tested commit: `git -C <worktree> branch -f <branch> HEAD`,
   then `git -C <worktree> switch <branch>`.
6. **Fast-forward main.** In the main checkout, `git merge --ff-only <branch>`. It goes
   through past unrelated human changes, staged or not. If it refuses because a human change
   touches a file the branch changes, stop: landing waits on the user; name the files. If
   main moved (`Not possible to fast-forward`), redo Build the merge through this step once;
   if it moves again, stop. Ignore git's hint to use `--no-ff` or rebase.
7. **Record learning.** Add the `Learned:` lines you were given to the owning knowledge file
   and commit it by path (`git add` it first if new): `git commit -m "<name> knowledge:
   <gist>" -- docs/agents/<name>.md`. That leaves other staged changes staged but commits
   the whole file, so first check `git status --short -- <file>` prints nothing; if a human
   is editing it, skip this step and report the lines.
8. **Commit the board** by path: `git add .agent-kanban/`, then
   `git commit -m "Update board" -- .agent-kanban/` (exit 1 with nothing to commit is fine).
9. **Push** as authorized: `git push origin develop`. If
   origin rejects it for commits main lacks (`fetch first` or `non-fast-forward`), redo
   Build the merge through Fast-forward main once, then push again. On a second rejection
   or any other (a protected branch), stop: main holds the landing unpushed.
10. **Remove the worktree** and its branch:
    `.claude/scaffold-audit/scaffold-audit worktrees --clean --only <worktree path>`. It must not say `ATTENTION`; exit 2
    "not a linked worktree" means a sweep already removed it, so confirm the branch is gone.
    Never remove one by hand. Use `--discard --only` instead only for a worktree your brief
    names for it.

Squash merges: in Build the merge, replace the `--no-ff` merge with
`git -C <worktree> merge --squash <branch>` and `git -C <worktree> commit -m "<task>"`. Main
then fast-forwards to one tested commit, which also lands a board card by itself. The
branch's earlier commits become reflog-only, so Remove the worktree uses `--discard --only`,
which every landing brief in this project names.

## Sweep (session start and before a milestone report)

Run `git fetch --prune`, `.claude/scaffold-audit/scaffold-audit worktrees --clean`, and `.claude/scaffold-audit/scaffold-audit knowledge --quiet`, then
Commit the board for what the last session left. Report each `ASK` line, each `KEEP` agent
worktree that matches no In flight item (on the board, the sweep marks those), and each
`STALE` line; the orchestrator decides them.
