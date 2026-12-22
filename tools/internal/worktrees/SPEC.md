# Worktree sweep specification

The rules `scaffold-audit worktrees` follows for either client (one implementation,
this package), and that `land` and `sweep` reach through it. This file is the contract for the
code and its self-test controls; it is not shipped in any skill bundle. The scaffold
references keep only what a session needs: each `ASK` line and its `NEXT` action. Change this
file first, then the code and a self-test case, never the reverse.

`<launcher>` below is `.claude/scaffold-audit/scaffold-audit` (Claude Code) or
`.codex/scaffold-audit/scaffold-audit` (Codex). Who decides the sweep's lines is in
project-bootstrap's `references/orchestration.md` under The sweep.


What `<launcher> worktrees` removes, keeps, and asks about. The
landing commands run it: `land` on the worktree it landed, `sweep` on the whole project.

Agent-owned worktrees are those under `.claude/worktrees/` or `.worktrees/` in the project;
agent branches start with `worktree-`, `agent/`, or `codex/`. A person's own
`claude --worktree` or Codex worktree session uses those locations and prefixes too, which
is safe: nothing is removed until merged, clean, and idle. `--clean` removes, and a dry run
lists as `REMOVE`, only what it can prove holds no work:

- an agent-owned worktree merged into the landing branch, together with its agent branch,
  when it has no uncommitted or untracked changes (links aside), no commits reachable only
  from its reflog (a landing candidate, a commit carrying an `Agent-Land` trailer, does not
  count), no ignored file that looks irreplaceable (`.env*`, keys, local databases,
  anything named secret or credential), no worktree inside it, and no initialised
  submodules; is not locked and not where the sweep runs; and has been idle past
  `--min-age` (default `2h`), or 24 hours if it never moved from the commit it was created
  at, since an agent may still be reading. Other ignored files (dependencies, build output,
  caches) count as regenerable and go with it;
- a local agent branch already merged;
- a registration whose folder is gone;
- an idle entry in `.scratch/`, when `.scratch/` is a real folder (not a link), gitignored,
  and untracked, and the entry holds no git checkout. Idle means nothing in it was modified
  or placed recently, so a fresh extraction with old file times still reads as in use.

It removes each untracked symlink or junction inside a worktree or scratch copy as a link
before deleting anything, so removal cannot delete through into the main checkout; a Windows
cloud placeholder or other reparse point that is not a link counts as a file. It uses
`git worktree remove` without force, so git's refusal is a second guard, and deletes a
branch only at the exact commit it verified as merged, whatever the main checkout has
checked out. It never pushes, never deletes a remote branch, and never deletes a branch
without an agent prefix. Human changes stay untouched.

`KEEP` lines are recently active or recently locked agent worktrees, or ones under
`$CODEX_HOME/worktrees` (the Codex app deletes those itself and may need them to restore an
archived thread; a `NOTE` line counts them). A kept agent worktree is either a running task
or a leftover, and only the work queue tells which, so `--quiet` still prints it and a
`CLEAN` verdict counts it: one matching no In flight item is a leftover to land or remove
with `--only`. With the backlog, the orchestrator checks each against BACKLOG.md. With the
board (`work_queue` is `agent-kanban`), the sweep does it: it reads the branches of In
flight and Waiting on me cards from the live board in the main checkout, never a worktree's
stale copy. An agent worktree's line ends with `holds the work of card N (In flight)` or
`(Waiting on me)` when a card names its branch; a `KEEP` line no card names ends with
`no In flight or Waiting on me card names its branch`, a leftover unless its task was
dispatched moments ago. A board it cannot read gets a `NOTE` line and no marks; the audit
reports the board. A `NOTE` line also counts branches without an agent prefix, which the
sweep does not review; if agents may have made any, check them against the work queue.

`ASK` lines need a decision:

- Uncommitted changes, unmerged or reflog-only commits, a kept ignored file, a nested
  worktree, or an unmerged agent branch: land it; or, for a task superseded by a landed
  redo, name its branch in a landing brief for `land <branch> --discard`; or ask the user.
  Never discard work silently.
- Initialised submodules: `land` removes a landed worktree whose only blocker they are once
  each submodule's HEAD is on a remote-tracking branch. Otherwise, once their commits are on
  their remotes, name the branch in a landing brief for `land <branch> --discard`, which
  forces the removal git otherwise refuses.
- A locked worktree left idle, a locked worktree outside agent-owned locations, or a folder
  in an agent-owned location that git no longer registers: find out whose it is, then
  unlock and land or remove it, or ask the user.
- A branch without an agent prefix left by a removed worktree: the user's to delete or keep.
- A git checkout (worktree or clone) inside `.scratch/`: land its work, then remove it with
  git; scratch copies are archive exports.
- A worktree the sweep runs from: rerun it from the main checkout.
- A worktree beside the project or outside agent-owned locations: ask the user.
- An agent branch on the remote: tell the user. Deleting it changes a shared remote (SD3),
  and one backing an open pull request (Codex cloud names those `codex/...`) must stay.

Options: `--only PATH` acts on that one worktree and ignores `--min-age`, as `land` does for
its own; anything short of removing it is `ATTENTION`, never `CLEAN`. `--discard`, only with
`--only`, removes that agent-owned worktree and its agent branch whatever they hold. After a
squash or an `EMPTY` landing, `land` removes its worktree with every check above but the
merged one, and deletes the branch at the head it checked. `--main BRANCH` names the landing
branch (default origin's HEAD, else `main`, else `master`); `land` and `sweep` pass the
manifest's `landing.branch`, and a run by hand needs it wherever work lands on another
branch, or a landed worktree reads as unmerged and is an `ASK`. `--quiet` prints only what needs
attention; `--exit-zero` always exits 0, for a session-start hook. The last line is
`WORKTREES: CLEAN (n removed, m kept)` (exit 0) or
`WORKTREES: ATTENTION (a to remove, b need a decision, c failed)` (exit 1); a usage error or
a directory outside git exits 2. Its controls run inside the audit's `selftest`.

Copies beside the project that git never registered, such as old release folders, are not
the sweep's to delete; a `NOTE` line lists folders beside the project named like it
(`<project>-...`, `<project>_...`) on every run, and the bootstrap survey asks the user
about them once.
