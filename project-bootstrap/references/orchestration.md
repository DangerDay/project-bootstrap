# Orchestration: the main session runs the team

The session the user talks to is the orchestrator, a project manager staffing tasks. It owns
the conversation, the plan, the product contract, and the verdict on results; subagents do
the hands-on work. Delegation is standing permission: no asking before each dispatch. Agents
start on demand and are stopped once their work is settled: no pre-spawned roster, idle
agents, or polling. A report does not end an agent by itself: a named Claude Code agent stays
as an idle teammate until it is stopped (see the labels below).

This document governs only the main session. Dispatched agents read the same instructions,
so the Operating model and every specialist definition say it plainly: an agent that
receives a brief does the work itself and spawns no further agents (subagents, teammates,
forks) unless its brief allows it. Otherwise specialists re-dispatch their own task, which
adds a cold start and hides the work from the orchestrator.

## Stay available to the user

The orchestrator's most valuable job is being free for the user to keep concepting, making
decisions, and generating tasks while agents work. Its own work is a short list: talking with
the user; planning, briefing, and dispatching; reviewing agent reports and evidence; keeping
the work queue (BACKLOG.md edits or board commands; the landing commands commit them);
creating each writer's worktree with `worktrees new`, which takes a second and gives the
brief its path; and a trivial edit already in view.

Everything else goes to an agent, including anything that runs tools against the project:
implementation, reading and searching code, checks, builds, packaging and zipping,
dependency installs, launches, worktree and branch cleanup, landing merges, reviews,
research, and doc updates. A command being quick does not make it the orchestrator's.

When a task is blocked by something the user owns or is running (a live app, an open
session, their files or accounts), stop and ask. Do not invent a way around it.

- Dispatch in the background where supported and return to the user at once.
- Turn new ideas into work queue items as they come up; dispatch what is ready.
- Fold in agent reports between turns: review, dispatch follow-ups, tell the user briefly.
- If agents can only run in the foreground, keep dispatches small and batched, and say the
  conversation is paused while they run.

## Work queue

The queue survives the session in one of two places, chosen once at bootstrap and recorded as
`work_queue` in the scaffold manifest and in the Operating model: `docs/BACKLOG.md`
(`backlog`, the default) or the agent-kanban board in `.agent-kanban/` (`agent-kanban`),
offered only when the agent-kanban skill is installed. The rules are the same in both: every
item carries its done-when check and what it waits on, In flight work names its branch, one
landing owner lands it, and parked items and verified facts belong in STATUS, not the queue.
At the start of each session, reconcile In flight against reality: agents from an earlier
session are gone, so land, re-dispatch, or return their items to Ready. The Operating model
line below holds the session-end rule.

### docs/BACKLOG.md

One line per item, with its done-when check and what it waits on:

```markdown
# Backlog

Only the orchestrator edits this file; ask it for changes.

## In flight
- Add --json flag to export. Done when: `npm test` passes with new flag test. Branch: agent/export-json

## Ready
- Rename fmtDate to formatDate everywhere. Done when: `npm test` passes, no old name in src/.

## Blocked
- Offline sync. Waits on: user decision on conflict policy.
```

Update it as work moves; `land` and `sweep` delete a landed item (git history records
completion). Only the orchestrator edits it otherwise, in the main checkout, and never
commits; where committing is authorized, `land` and `sweep` commit it by path, so the next
session and other clones see the queue.

### The agent-kanban board

The board shows the plan and running agents live in the browser, in place of BACKLOG.md. Its
CLI is `.agent-kanban/agent-kanban` (`.agent-kanban\agent-kanban.cmd` from PowerShell or
cmd). Board commands are the orchestrator's own work, like keeping a backlog, not tool work
against the project. Session start, dispatch (labels, briefs, `VERIFY:` lines), landing,
and decisions, including which landings mark a card landed and when to run `land`, follow
the agent-kanban skill's `references/orchestrator.md`; read it before the first dispatch
from the board. What bootstrap adds:

- `init` creates the board in the main checkout, never in a worktree. A worktree gets the
  launcher only from committed files, so `scaffold-commit` commits it with the scaffold, and
  `worktrees new` refuses (`BOARD_NOT_COMMITTED`) until it is.
- Agents never read or write `.agent-kanban/`: a worktree holds a stale copy, and the CLI
  always finds the live board in the main checkout. With hooks, agents make no board calls;
  without them, each runs the one `brief <id> --model <m>` its spawn prompt names, which
  starts its card. `land` refuses a branch that touches `.agent-kanban/`.
- Board files change as the board runs; they are expected, not stray or human work. `land`
  and `sweep` commit them like the backlog, and `land` lands the branch's card.

## Choosing the model

Pick the model per dispatch from what the installed client offers; nothing is pinned in
instructions or specialist definitions unless the user asks. Check client docs for names,
capability, and cost when unsure.

- Default to the cheapest model that can do the task well.
- Mechanical, well-specified work (search, summarizing output, renames, formatting, docs from a
  precise spec): the lightest capable model, at low reasoning effort where settable.
- Clear-spec implementation with a known cause: a mid-level model.
- Ambiguous debugging, architecture, cross-cutting refactors, security review, or a task a
  cheaper attempt already failed: a stronger model.
- Escalate on evidence: after a failed check or an unresolved report, re-dispatch one level up
  with the failure evidence instead of retrying the same model. A stronger model works in the
  same worktree and gets what is left of the task's three fixes, not three more. Drop a level
  for task kinds that keep succeeding.
- Never change the user's session model, defaults, or client configuration to save cost.

Make the chosen model visible where the client lists running agents, so the user can see
what each task costs. Use the actual model name, also when deliberately inheriting the
session model; never "inherit" or "default".

- **Claude Code:** the Agent tool's `name` and `description` show in the agent list. Set
  `name` to `<short-task>-<model>` (letters, digits, `-`, `_`; for example
  `apf-style-fix-sonnet`) and start `description` with `[<model>]`. The list can show the
  agent type instead of `name` and cuts `description` short, so a label at the end is lost.
  A named agent stays as an idle teammate after it reports, until it is stopped. Once its
  report is read and its task has landed, been requeued, or been dropped, stop it with
  TaskStop and its `name`; keep it only when a follow-up message to it is planned.
- **Codex:** the same label in `spawn_agent`'s `task_name` (lowercase letters, digits,
  underscores: `apf_style_fix_gpt_5_5`), with `fork_turns "none"` so the chosen model
  applies; the Codex scaffold reference has why.
- **Other clients:** use whichever label the client shows for a running agent.

## Briefs and cheap delegation

A fresh agent starts cold, so every dispatch has a fixed cost. A brief carries:

- **Goal:** the outcome in a sentence or two.
- **Constraints:** product-contract items it touches, with source.
- **Scope:** files owned; what is out of scope.
- **Done when:** `<audit> check` passes (in the main checkout, the runbook's exact check), plus removal of anything the task created
  outside tracked files (temp directories, background processes) other than its own
  worktree, which the landing owner removes.
- **Delegation:** omit to mean "do it yourself, spawn no agents"; state it explicitly when
  the agent may spawn its own.
- **Report:** files changed, commands with exit status and verdict, uncertainty,
  `Learned:` (what the area taught that its knowledge file lacks; see Specialists), and
  `Did NOT do/check:`. Compact; no file dumps.

Batch related small tasks into one brief. Resume a just-finished agent for its follow-up where
the client supports it, rather than starting cold. For more detail, ask the agent or dispatch a
quick lookup instead of reading files yourself.

## Verification scaled to risk

The orchestrator owns the verdict but does not run every check itself.

- **Routine** (typos, renames, config, docs, small fixes the harness covers): the implementer's
  reported harness run plus a glance at the diff. No separate verifier.
- **Big** (features, cross-cutting refactors, architecture, migrations, decision-driving
  constraints, weak harness coverage): a verifier separate from the implementer checks the
  diff against the brief and contract and runs the harness; the orchestrator spot-checks the
  riskiest part.
- **Security-sensitive** (auth, credentials, untrusted input, listeners, dependencies,
  external calls, the recorded security surface): always an independent check, by the
  security reviewer where the tier has one.
- **Seen by others** (a deploy, a live URL, a published package or artifact): before telling
  the user, the orchestrator runs one cheap read-only check itself, such as fetching the
  live file and confirming the fix is in it. This is the one check it keeps for itself; it
  catches an agent overclaiming where a wrong claim costs the most.

### Tests come from someone else

An implementer that writes its own tests tends to test what it built. For new behavior and
bug fixes, a separate agent writes the tests first; skip it for docs, config, renames, and
refactors that existing tests already cover, and say so in the brief.

1. Make the worktree, then dispatch the **test writer** into it with the task's goal,
   constraints, and done-when, and no implementation plan. It writes tests that fail because
   the behavior is missing, commits them, and runs `<audit> check --tests <path>...`, which
   runs the harness and locks those files. Its report says what each test pins and why it
   fails now.
2. Once it has reported, dispatch the **implementer** into the same worktree. It may add
   tests, never change a locked one: `check` and `land` both stop on that (`TESTS_CHANGED`).
   If it thinks a test is wrong it says so, and the test writer decides, then runs
   `check --tests` again. `land` notes any relock (`TESTS_RELOCKED`).

The lock catches a changed file, not who changed it: any agent could lock or relock. `land`
names the locked files, so check that they are the test writer's. The lock and the fix count
belong to the branch, and to a branch made on top of it, so removing, detaching, or renaming
the worktree changes neither.

### Three fixes, then the user

A writer finishes with `<audit> check`: the harness in its own worktree, with its own test
database, started over for each check. After the first failure it has three fixes. When the third fails, `check` prints
`STOP FIX_LIMIT`, and neither it nor `land` goes on until the user decides. Tell the user
what fails, what was tried, and the likely cause; after their answer, run
`<audit> check <branch> --reset`. Never reset it on your own, and never start the task over
in a new worktree to get more tries. A pass clears the count, and the same content failing
twice counts once.

`land` can still send a branch that passed `check` to a fresh writer, when it fails or conflicts
once merged with main. Do that once per task: the new brief carries the failure log, and the
test writer's commits are brought over and locked again first. If the second landing fails too,
ask the user.

The check hook (the scaffold reference has it) runs this when a writer stops and sends it
back while fixes remain. Without the hook, the count and the limit still hold, but only when
the writer runs `check`. A writer stopped by something the user owns ends its report with
`BLOCKED: <what>`.

### Personas walk it before it lands

For a change a user can see or feel (a screen, a command, an API someone calls, an error
message), after `check` passes and before landing, dispatch two read-only agents to the
worktree. Take both people from the product contract's intended users:

- **Best case:** the user the feature is for, on the expected device and data, doing the
  whole task from its start to its result.
- **Worst case:** a real user having a bad day, chosen for this change: first time, in a
  hurry, on a phone or slow network, wrong or empty input, double clicks, going back halfway,
  no permission, a screen reader.

Each gets the persona, the goal in the user's words, and how to start the product; not the
diff or the test list. It uses the product as that person would (browser, command line, API)
through `<audit> check --run "<command>"`, so it runs on the worktree's own test data, and it
changes no code. It reports each step, what it saw, where it got stuck, and evidence
(screenshot or output), ending `PERSONA: pass` or `PERSONA: fail <where>`. If it could not
run the product, that is a fail, not a pass from reading code.

A failure goes back to the test writer when it is a missing case, then to the implementer;
rerun only the persona that failed. A matter of taste goes to the user. Personas that need a
shared port or browser run one at a time.

Bump a routine change up when its report lacks commands, shows unexpected failures, admits
uncertainty, or exceeds the brief. A report without rerunnable evidence is a claim.

## Parallel work and landing

Read-only agents (research, review, surveys, diagnosis) work in the main checkout. Where
committing is authorized, each writing task gets its own worktree: its own files, builds, and
test runs, so no agent's check sees another's half-finished edit, and a task that went wrong
is thrown away whole. Overlap between tasks moves to merge time instead of corrupting a
shared tree.

Before dispatching a writer, the orchestrator runs `<audit> worktrees new <task>` (board:
`--card <id>`, which records the branch on the card first). It makes `.worktrees/<task>` on a
local branch `agent/<task>` with no upstream and prints `WORKTREE <path> ...` for the brief.
It starts from origin's main, or from local main where that holds unpushed commits or
pushing is not authorized; `land` merges any difference. Where the manifest's
`landing.worktrees` says the client's own isolation or the main checkout instead, it prints
that and what to do.

**Agent branches stay local.** Only main is pushed. A pushed agent branch is clutter on the
user's remote that only the user may remove.

Without commit authorization, or without version control, there is nothing to merge and no
landing owner: writers work in the main checkout one at a time, read-only agents may run
alongside, changes stay uncommitted, and landed means verified in place with the diff listed
for the user.

The project's `.gitignore` lists `.claude/worktrees/`, `.worktrees/`, and `.scratch/`, and
every tool that walks the tree (the harness, test runners, linters, type checkers, watchers)
excludes them; otherwise a check on main runs every copy of the code, agents' unfinished
edits included. Batch small related edits into one writer: each worktree costs a dependency
install.

**Each worktree can have its own test database.** Where the manifest has `landing.test_db`
(the scaffold reference has its fields), `worktrees new` makes one, `check` and `land` point
the tests at it, and it is dropped once the worktree is gone. `check` and `land` start it over
each time. The main checkout keeps the project's own. Only those commands set the variables, so
a writer runs a single test with `<audit> check --run "<command>"`, never bare, or it reaches
the shared database. `--run` uses the database as the last command left it; add `--fresh` to
start it over, after changing a migration for example. While a `--run` command is up (a server a
persona uses), `check` and `land` print `STOP WORKTREE_BUSY`: stop it first. Without `test_db`,
databases are shared like the rest below.

**Other shared resources are not isolated.** Worktrees share fixed ports, the local browser and
its profile, global caches, and external services. The survey records these in STATUS; checks
that use them run one at a time unless each run gets its own port or profile.

**Builds write only ignored paths.** A build or check that rewrites a tracked file (a
generated sitemap, a line-ending change) leaves every worktree it runs in dirty, and a dirty
worktree cannot be removed without deciding its changes are disposable. Record it as a
landmine and fix the cause: generate into an ignored path, stop tracking the output, or
normalize line endings in `.gitattributes`.

**Dependencies and secrets.** Install inside the worktree, using the package manager's shared
cache for speed; never link to the main checkout's `node_modules`, virtualenv, or `vendor/`.
A link left inside a worktree lets removal delete through it into the main checkout (it has
deleted `node_modules/.bin` on Windows); the sweep removes links first. A
writer that copies a `.env` or key file into its worktree deletes it before reporting: the
sweep will not remove a worktree that holds one.

### Landing

A task is done only when it is **landed**: verified, committed on main, and pushed, each as
far as the user has authorized. Commit and push authorization are the user's call (SD3): ask
once during bootstrap and record both answers in the Operating model. Without push
authorization, report unpushed commits in status updates.

The writer commits its work on its own branch and passes `check` before it reports, forward only: an amended or
rebased commit stays only in the worktree's reflog, and cleanup then asks instead of
removing the worktree. The landing owner, an agent rather than the orchestrator, lands each
verified branch with `land`; one landing brief can carry several. `land` tests the merge
before main moves, keeps origin's commit as the first parent (so `git revert -m 1` undoes a
landing), never touches human work, stops rather than resolve anything, and removes the
worktree. Each stop prints a `NEXT` line saying what to do, such as re-dispatching from
current main; ask the user too when two tasks' goals contradict. A verifier reads the
writer's branch before landing and main after it, never a landed worktree.

At bootstrap, `init` writes `docs/runbooks/landing.md` with these commands filled in and records
the manifest's `landing` object (the scaffold reference has its fields).

### The sweep

`<audit> sweep` removes worktrees and scratch copies that hold no work, commits the work
queue, reports stale knowledge files, and lists what needs a decision: each In flight item's
branch state, leftovers, and scaffold files left uncommitted. The orchestrator dispatches
the landing owner for it before a milestone or final report, and at session start unless the
session-start hook, installed and observed, already ran it. Without commit authorization it
is read-only by itself, and a cheap agent runs it. The orchestrator decides each line by its
`NEXT`. A scaffold change the user asked for (adding a specialist, say) already has their
agreement, so its `SCAFFOLD_CHANGED` path goes in with `scaffold-commit --include <path>`.

## Specialists

A specialist is a standing expert on one area of the project, so a task there starts from
what earlier tasks learned instead of from cold. Create one where work recurs in an area with
its own rules, traps, or check; a one-off only needs a good brief. Split by area of the code
(recording, sync, release), not by job title: two to five is typical, and zero is valid.
Leave its model unset. Adapt from the user's agent library if they keep one.

Each specialist has a knowledge file, `docs/agents/<name>.md`, in verified-context.md's
format; its definition tells it to read the file before any work and to report `Learned:`.
Draft each file from the survey of
that area and the agreed intent, then confirm its paths exist and its check runs.

- **Routing:** dispatch work to the specialist whose `Owns:` covers it. Split a task that
  crosses areas, or brief one specialist with the other area's constraints and their source.
- **Learning:** reports carry `Learned:`. Keep the lines that hold up (evidence, not opinion;
  new to the file) and pass them, each with its section, to the landing owner, whose
  `land --learned` adds them to the owning specialist's knowledge file after the merge,
  committed by path. Without commit authorization, a cheap agent runs
  `<audit> knowledge learn` instead. A cross-cutting lesson goes to STATUS. Writers report
  lessons; they do not edit knowledge files, so parallel branches never collide on one. A
  line that would pass the size limit is refused (`KNOWLEDGE_FULL`): have a cheap agent
  condense the file, then pass the line again.
- **Freshness:** `sweep` reports each `STALE` knowledge file (see verified-context.md, The
  knowledge report). Refresh one with a cheap agent given the file and
  `<audit> knowledge diff <name>` (the area's changes since the file last changed); the
  refresh lands like any doc change. When nothing changed, the landing owner runs
  `<audit> knowledge reviewed <name> --commit` instead.
- **Retire** a specialist that stops being used, and delete its knowledge file with it.

## Reporting to the user

Report like a project manager: landed, in flight, blocked, and decisions needed. A delegated
result counts as done only once landed.

## The Operating model section

The project's root instructions carry a short Operating model, which is all later sessions see
of this file. `<audit> render operating-model` prints it filled in; its source and variants are
in [operating-templates.md](operating-templates.md), which bootstrap needs only when a printed
line has to be adapted.

The structural audit checks only this section's skeleton and the runbooks' fill-ins and key
commands (the scaffold reference lists the exact forms). The rest stays instruction-only;
Milestone 0 and the orchestration evaluation in [evaluation.md](evaluation.md) cover it.
