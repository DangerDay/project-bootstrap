# Landing and bootstrap commands

Every write to main, and most bootstrap steps, are commands of one binary. `<audit>` is `.claude/scaffold-audit/scaffold-audit` for Claude Code and
`.codex/scaffold-audit/scaffold-audit` for Codex (`scaffold-audit.cmd` from
cmd.exe); `init` and `migrate` run from the skill's own `audit/scaffold-audit --root <project>`, since
the project has no launcher yet, or an older one. The orchestrator runs `worktrees new`, the landing owner
the commands that write to main, and an agent the rest. A usage error prints every flag.

| Command | Does | Ends |
| --- | --- | --- |
| `worktrees new <task> [--card <id>]` | makes a writer's worktree and branch from main; `--card` records the branch on the card | `WORKTREE`, `ISOLATION`, `IN-PLACE` |
| `check [<branch>]` | runs the harness in a writer's worktree with its own test database, and counts fixes: after the first failure, three more (`STOP CHECK_FAILED`), then `STOP FIX_LIMIT` until `--reset`, which only the user's decision allows. `--tests <path>...` runs it for the test writer and locks those committed files (`STOP TESTS_CHANGED` here and in `land`); `--run "<command>"` runs one command with the same database and counts nothing (`--fresh` starts the database over). One at a time per branch, and never while a `--run` command uses the database (`STOP WORKTREE_BUSY`, here and in `land`); `STOP TESTDB_FAILED` is the user's environment and counts no fix | `CHECK ...: PASS`, `TESTS ...: LOCKED`, `RAN`, `STOP` |
| `land <branch> [--task "<t>"] [--learned "<name>[/<section>]: <text>"]...` | tests the merge in the branch's worktree, fast-forwards main, records the learned lines, queue (dropping the branch's In flight item), and card, pushes main as authorized, removes the worktree; a failing harness is rerun once on main without the branch, a pass cached for that main tree, harness command, and directory (one from another worktree, or from a worktree since removed or recreated at that path, is never reused; `HARNESS_FAILED_ON_MAIN` when that fails too, naming the directory the harness ran in, where the dependencies must be installed); a branch it removes loses its fork record; a branch with no commits of its own (its tip is its recorded fork; with no fork record, main holds its tip, no landing names it, and its reflog never moved) ends `EMPTY` and pushes nothing, while one whose commits since its fork reached main by hand is `LANDED` | `LANDED`, `EMPTY`, `STOP`, `HELD` |
| `land <branch> --discard` or `--cleanup-only` | removes a superseded worktree without merging, or retries a cleanup | `DISCARDED`, `LANDED` |
| `land --in-place --task "<t>" --paths <path>...` | commits a writer's paths in the main checkout (`landing.worktrees` `in-place`) | `LANDED in-place` |
| `sweep [--hook --quiet --exit-zero]` | removes what holds no work, commits the queue (and pushes it, except with `--hook` or `--no-fetch`), and reports what needs a decision; an In flight branch with no commits yet is reported as such, never as landed; a gone branch with no fork record is a decision, never dropped; a run that drops a landed item ends `SWEEP: ATTENTION` with `NOTE INFLIGHT_DROPPED` | `SWEEP: CLEAN`, `SWEEP: ATTENTION` |
| `scaffold-commit [--include <path>]... [--exclude <path>]... [--push]` | commits by path, launchers executable and commit hooks run as `git commit` runs them (the `Agent-Land` trailer put back if a hook drops it): the work queue; content a command recorded writing (`init`, `migrate`, `hooks install`, `knowledge`); and, in the first scaffold-commit only, a new file where `init` or `migrate` found none. A file that differs only in line endings or stat is no change; a mode-only change from 100644 to the 100755 a launcher or binary needs is a repair it commits, with a `STEP mode` line, and one committed 100755 whose working tree lacks the bit (a Windows checkout) is no change. Any other change, a mode-only change included, to a scaffold path, a later edit to those included, is `ASK PREEXISTING_CHANGE` for the project's whole life (`--include <path or folder>` once the user agrees; a change the user asked for, such as adding a specialist, counts), and the sweep reports exactly these as `SCAFFOLD_CHANGED`, counted as changed, not uncommitted, in its `SWEEP: ATTENTION` summary | `COMMITTED`, `NOTHING` |
| `knowledge learn "<entry>"... [--commit]` | adds learned lines outside a landing | `LEARNED` |
| `migrate [--dry-run]` | refreshes the committed audit copy (`ASK BUNDLE_CORRUPT` on a checksum mismatch), then moves an older scaffold onto these commands and notes its tracked leftover files at any depth (`NOTE LEGACY_FILE`); a write that would change nothing git sees, such as line endings alone, is skipped | `MIGRATED`, `NOTHING` |
| `init --committing yes\|no --pushing yes\|no --branch <b>` | copies the audit, writes the manifest with its `landing` object, the landing runbook, a verify runbook with `--harness`, and `.gitignore` lines; never overwrites (`ASK EXISTS`); notes `BOARD_AVAILABLE` | `INITIALIZED` |
| `render operating-model\|landing\|status` | prints a filled template | the text |
| `hooks install --sweep`, `hooks install --check` | merges the session-start sweep, or the check for finishing writers, into `.claude/settings.json` or `.codex/hooks.json`; `scaffold-commit` then commits it | `INSTALLED`, `NOTHING` |
| `probe hygiene --fail-file <path>`, `probe build-dirty`, `probe sandbox` | proves the ignores and tool exclusions; finds a build that rewrites tracked files; on Codex, checks the sandbox lets a worktree write and commit | `PROBE ...: PASS`, `FAIL`, `CLEAN`, `DIRTY`, `WORKTREES OK`, `BLOCKED` |
| `fresh-clone [--working-copy]` | reruns the harness in a fresh clone in `.scratch/`, then deletes it | `FRESH-CLONE: PASS`, `FAIL` |
| `knowledge diff <name>`, `knowledge reviewed <name> [--commit]` | shows the owned paths' changes since the file last changed; writes its `Reviewed:` line | `DIFF`, `REVIEWED` |

`--dry-run` writes nothing. Without commit authorization nothing writes to main (`sweep`
only reports). `land`, `sweep`, and `scaffold-commit` share the lock `.git/agent-land.lock`
and mark each commit with an `Agent-Land:` trailer, which is how a later run tells its own
unpushed commits from anyone else's. `land` runs the harness with `AGENT_LAND=1` and logs it
under `.git/agent-land/logs/`. Git 2.38 or newer.

Every output line starts with one keyword:

```
STEP <name> <detail>        progress; ignore it
NOTE <CODE> <detail>        a fact to relay; not a stop
ASK <CODE> <detail>         needs a decision
NEXT <ACTION>: <sentence>   what to do: after each ASK, directly above a STOP or HELD
<result>                    always the last line
```

Indented lines belong to the line after them. The sentence says what to do, so nobody keeps
a table of codes. `STOP` leaves main unchanged. `HELD` means landed on local main but not
pushed: never re-dispatch it, and rerun `land` once the user acts. `ACTION` is:

| Action | Meaning |
| --- | --- |
| `REDISPATCH` | send the task to a fresh writer from current main, with this output |
| `RESUME_WRITER` | the same writer fixes its branch or worktree; then land again |
| `ASK_USER` / `TELL_USER` | ask the user what the sentence names / report it, nothing to decide |
| `RETRY` | rerun the same command later |
| `REPAIR` | run a project-bootstrap targeted repair (manifest, Operating model, runbook) |
| `DECIDE` | the orchestrator's own call between the options the sentence names |

## Migrating an older scaffold

A scaffold older than these commands fails `LANDING_RUNBOOK_LEGACY` and
`LANDING_CONFIG_MISSING`; its old runbook keeps working meanwhile. In a targeted repair the
landing owner runs the installed skill's `audit/scaffold-audit --root <project> migrate
--dry-run`, then the same without `--dry-run`; the project's own `<audit>` cannot refresh
itself and says `AUDIT_NOT_REFRESHED`. It refreshes the committed
audit copy, infers the `landing` object, rewrites the runbook, replaces Operating model items
that still match an older template, and swaps the hook's entries for the `sweep` one. The
orchestrator decides each `ASK` it prints. Then `scaffold-commit`, `SCAFFOLD: PASS`, one
small real landing, and a clean `sweep` verify it. With both clients, run it from each client's skill: each migrates only its own manifest and hook. The shared runbook keeps `<audit>`
and defines it under its title (``With `<audit>` = `.claude/scaffold-audit/scaffold-audit`
(Claude Code) or `.codex/scaffold-audit/scaffold-audit` (Codex):``); each instruction file
fills `<audit>` in its own Operating model.

## The worktree sweep

`<audit> worktrees` reports, and `--clean` removes, what holds
no work: an agent worktree (under `.claude/worktrees/` or `.worktrees/`, on a `worktree-`,
`agent/`, or `codex/` branch) that is merged, clean, and idle, with its branch; a merged
agent branch; a stale registration; an idle `.scratch/` entry. It never pushes, deletes a
remote branch or one without an agent prefix, or touches human changes. It keeps
`$CODEX_HOME/worktrees`, which the Codex app deletes. `land` runs it on
its own worktree, `sweep` on the project; the full rules are the skills repository's
`tools/internal/worktrees/SPEC.md`.

`KEEP` is a worktree in use or recently active; one no In flight item names is a leftover.
`NOTE` lines count unprefixed branches and look-alike folders beside the project, which the
bootstrap survey asks about once. Under `sweep`, each line carries its `NEXT`:

| Line | NEXT |
| --- | --- |
| `REMOVE` in a run that may not commit | the next sweep that may commit removes it |
| `ASK` unmerged commits or branch | `DECIDE`: land, re-dispatch, or `land <branch> --discard` if superseded |
| `ASK` uncommitted changes | `DECIDE`: resume its writer, land it, or ask the user |
| `ASK` kept ignored file (`.env*`, key, local database) | `DECIDE`: its writer deletes it, or ask the user |
| `ASK` reflog-only commits | `DECIDE`: `land <branch> --cleanup-only --discard` if the report covered them, else ask |
| `ASK` initialised submodules | `DECIDE`: `land <branch> --cleanup-only` once their commits are pushed |
| any other `ASK` | `ASK_USER`; never delete a remote branch yourself (SD3) |

## Scratch copies

A copy that holds no work, such as a release built from a clean export so uncommitted work
cannot ship, is not a worktree. One script creates and deletes it, not a runbook step: it goes
in `.scratch/` at the project root (gitignored, never beside the project), is made with
`git archive` or an export rather than `git worktree add` (there is nothing to land from it
and no registration to go stale), and is deleted in a `finally` or `trap` block, so a failed
gate or deploy still cleans up. The sweep removes one left idle (The worktree sweep).

