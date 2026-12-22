# Landing runbook

Only the landing owner writes to main, and one runs at a time. Work lands on `main`.
In the main checkout, never stash, reset, commit, or restore staged or uncommitted human
changes. Before landing a branch, save its tip: `git rev-parse <branch>`. A git error no step
names is a stop. On any stop, leave main as it is and restore the worktree:
`git -C <worktree> merge --abort` while a merge is in progress (after a failed `--squash`,
`git -C <worktree> reset --merge`), then `git -C <worktree> switch -C <branch> <saved tip>`.
Report what you landed, what you stopped on (step, command, output), and every line that
needs a decision.

## Land a verified branch

1. **Check the main checkout.** `git symbolic-ref --short HEAD` there must print
   `main`. Anything else means the user is working there: stop.
2. **Check main against origin** (skip without push authorization). In the main checkout,
   run `git fetch origin`, then `git log --oneline origin/main..main`. Any
   commit it prints goes out with this landing, so each must be a queue commit: subject
   `Update backlog` or `Update board`, and `git diff --name-only
   origin/main...main` lists only `docs/BACKLOG.md` or `.agent-kanban/`
   paths. Else stop and name the commits; landing waits on the user.
3. **Inspect.** Check the branch diff against the brief. Refuse a branch that touches
   `.agent-kanban/` (`git diff --name-only origin/main...<branch> -- .agent-kanban/`,
   without push authorization `main...<branch>`, must print nothing): its board
   files are a stale copy. Send it back to have them removed.
4. **Check the worktree.** `git -C <worktree> status --porcelain` must print nothing (else stop).
5. **Start from main:** `git -C <worktree> switch --detach origin/main`, or without
   push authorization `git -C <worktree> switch --detach main`.
6. **Merge the branch:**
   `git -C <worktree> merge --no-ff --no-edit -m "Merge <branch>: <task>" <branch>`; if
   step 2 printed queue commits, then `git -C <worktree> merge --no-edit main`. On a conflict, stop; do not resolve it (one in
   the queue means two clones edited it: landing waits on the user). Never rebase the branch.
7. **Test.** Run the integrated harness in the worktree: `sh verify.sh`. Pass or fail,
   then delete any `.env` or key file you copied in, or the sweep will not remove the
   worktree. On a failure, stop; main has not changed.
8. **Move the branch** to the tested commit: `git -C <worktree> switch -C <branch>`.
9. **Fast-forward main.** In the main checkout, `git merge --ff-only <branch>`. It goes
   through past unrelated human changes, staged or not. On `would be overwritten by merge`
   naming only queue paths, run step 11, then Rebuild; naming other files, stop and name
   them: landing waits on the user. On
   `Not possible to fast-forward`, main moved: Rebuild. Ignore git's hint to use `--no-ff`
   or rebase.
10. **Record learning.** The commit below takes the whole file, so first check
    `git status --short -- docs/agents/<name>.md` prints nothing; if a human is editing it,
    skip this step and report the lines. Otherwise add the `Learned:` lines you were given to
    that owning knowledge file and commit it by path (`git add` it first if new):
    `git commit -m "<name> knowledge: <gist>" -- docs/agents/<name>.md`.
11. **Commit the work queue** by path; exit 1 with nothing to commit is fine. Backlog: if
    `git diff --cached --name-only -- docs/BACKLOG.md` prints anything, a human staged it:
    skip it and report it uncommitted; else `git commit -m "Update backlog" -- docs/BACKLOG.md`.

12. **Push** as authorized: `git push origin main`. If
    origin rejects it for commits main lacks (`fetch first` or `non-fast-forward`): Rebuild,
    then push again. On any other rejection (a protected branch), stop: main holds the
    landing unpushed.
13. **Remove the worktree** and its branch:
    `.claude/scaffold-audit/scaffold-audit worktrees --clean --main main --only <worktree>`. It must not say
    `ATTENTION`; exit 2 "not a linked worktree" means a sweep already removed it, so confirm
    the branch is gone. Never remove one by hand. Use `--discard --only` instead only for a
    worktree your brief names for it.

**Rebuild** at most once per landing; if a second one is needed, stop. Redo steps 2 to 9,
then carry on from step 10, or after a rejected push from step 12. After a rejected push,
local main already holds this landing: step 2 then lists only this landing's commits, its
knowledge and queue commits included (anything else: stop), and step 6 merges
`main` in place of `<branch>`. A stop then leaves the landing on local main
unpushed: report that to the user, who decides; do not re-dispatch the task.

## Sweep (session start and before a milestone report)

Run `git fetch --prune`, `.claude/scaffold-audit/scaffold-audit worktrees --clean --main main`, and
`.claude/scaffold-audit/scaffold-audit knowledge --quiet`, then Commit the work queue for what the last session left.
Report each `ASK` line, each `KEEP` agent worktree that matches no In flight item (on the
board, the sweep marks those), and each `STALE` line; the orchestrator decides them.
