# Operating model and landing runbook templates

The commands print these filled in: `<audit> render operating-model`, and `init` or
`<audit> render landing` for the runbook. Read this file only to adapt a line by hand or to
maintain the templates; the rules behind them are in [orchestration.md](orchestration.md).

## The Operating model section

Write this into the effective root instructions, adapted to the project. It loads every
session, so keep it short. Where a line gives Claude Code and Codex variants, keep only the
current client's. No model names pinned; the label rule names the model per dispatch.
`<audit> render operating-model` prints it with `<audit>`, the answers, and the variants
below filled in:

```markdown
## Operating model

- This section governs only the main session the user talks to. An agent given a brief does
  the work itself and spawns no agents unless the brief allows it.
- The main session is the orchestrator and stays free for the user. Its own work: talking
  with the user, planning, briefing and dispatching, reviewing reports, keeping the work
  queue (new ideas included), making writers' worktrees, and a trivial edit already in
  view. Everything else that runs tools against the project goes to an agent; it checks a
  result others will see (a deploy, a live URL) once itself, read-only, before reporting it.
- Stop and ask when a task is blocked by something the user owns or is running; never invent
  a way around it. Spawn a subagent for each known task without asking, in the background,
  independent tasks in parallel; no idle agents.
- Work queue: docs/BACKLOG.md. Each item has its done-when check and what it waits on;
  reconcile In flight at session start. At session end, add an item only for half-done work
  or a pending decision; otherwise STATUS and Ready are the handoff.
- Model per task: the cheapest that does it well, stronger for ambiguous or risky work, one
  level up with the failure evidence after a failed check. Label each agent with its actual
  model, even when inherited (Claude Code: `name` `<short-task>-<model>`, `description`
  starting `[<model>]`; Codex: `task_name` `<short_task>_<model>` with `fork_turns "none"`).
- Briefs carry the goal, contract constraints touched (with source), scope, done-when check,
  and a report with `Learned:` ending in `Did NOT do/check:`; batch small related tasks.
- Verification scales with risk: routine changes rest on the implementer's harness run; big
  or security-sensitive changes get an independent verifier. New behavior and bug fixes start
  with a separate test writer, who commits failing tests and locks them with
  `<audit> check --tests <path>...`; the implementer may not edit them. Before a user-visible
  change lands, a best-case and a worst-case persona agent use it in the worktree, through
  `<audit> check --run "<command>"`, and end with `PERSONA: pass` or `PERSONA: fail`. After
  three failed fixes (`FIX_LIMIT`), stop and ask the user.
- Done means landed: verified, committed on main, and pushed as authorized.
  Committing: <authorized / not authorized>. Pushing: <authorized / not authorized>.
- Writers each get a worktree: before dispatching one, run `<audit> worktrees new <task>`
  (board: `--card <id>`) and brief it with the `WORKTREE` path, or follow its `NEXT`. Writers
  commit only there, forward only, never push, delete any `.env` or key file they copied in,
  and finish with `<audit> check` passing. Read-only agents use the main checkout. Checks
  using the shared resources in STATUS run one at a time.
- One landing owner agent, on the lightest model, does every write to main through
  docs/runbooks/landing.md; one brief may carry several branches, landed in order. Act on
  each `NEXT` line it reports as its action word says (`REDISPATCH`, `RESUME_WRITER`,
  `ASK_USER`, `TELL_USER`, `RETRY`, `REPAIR`, `DECIDE`). On `HELD`, never re-dispatch; rerun
  `land` after the user acts. Ask the user too when two tasks' goals contradict. Landing
  waits while the main checkout is on another branch. At session start (unless the hook ran
  `sweep`) and before a milestone or final report, dispatch it for the sweep.
  Session-start hook: <installed and observed / not installed: instruction-only>.
- Specialists: <name> (<area>); <name> (<area>). Dispatch work in an area to its specialist;
  each reads docs/agents/<name>.md first. Pass the `Learned:` lines that hold up, each with
  its section, to the landing owner. Have each `STALE` file the sweep reports refreshed by a
  cheap agent. Add a specialist, with its file, for recurring work in a
  distinct area; leave its model unset.
```

Keep the Writers and landing owner items only where committing is authorized. Without commit
authorization, replace both with this one, and drop the Specialists item's `Learned:`
sentence, which it covers:

```markdown
- Writers work in the main checkout one at a time, read-only agents alongside; they leave
  changes uncommitted and report the diff. No agent commits or removes a worktree. A cheap
  agent records the `Learned:` lines that hold up with `<audit> knowledge learn`. At session
  start (with git), a cheap agent runs `<audit> sweep`, read-only here, and reports what
  needs a decision. Checks using the shared resources in STATUS run one at a time.
  Session-start hook: <installed and observed / not installed: instruction-only>.
```

With the agent-kanban board, replace the Work queue item with this line, the same one the
agent-kanban skill gives:

```markdown
- Work queue: agent-kanban (`.agent-kanban/agent-kanban`). Its summary is in context at session
  start: run no `list` (no hooks: `list --summary`); reconcile In flight. Spawn Ready cards top
  first with the label and one-line prompt it shows; never read or paste a brief. Landing a
  branch lands its card; otherwise `requeue <id>` or `drop <id>`. Agents never touch
  `.agent-kanban/`. Board commands are the orchestrator's own work. Every choice the user makes
  goes on the board with options: `decide`, or `wait-on-me <id> --reason Q --option A --option B`
  for a card blocked on it (a bare `--reason` only when no set of options fits).
```

## The landing runbook

At bootstrap, `init` writes this runbook as `docs/runbooks/landing.md` with `<audit>` filled
in, lists it in the manifest's `runbooks`, and records the manifest's `landing` object (the
scaffold reference has its fields). With `landing.worktrees` `in-place`, the land line is
`<audit> land --in-place --task "<task>" --paths <path>...` instead:

```markdown
# Landing runbook

Only the landing owner runs these, from the main checkout. They read the branch, squash,
harness, and push settings from the manifest and the Operating model, and refuse to run
two at once. Run no other git command to fix anything.

## Land a verified branch

For each branch in your brief:

    <audit> land <branch> --task "<task>" --learned "<name>/<section>: <line>"

Pass one `--learned` per line you were given. For a worktree your brief names as superseded,
run `<audit> land <branch> --discard` instead. The last line is the result: `LANDED`,
`EMPTY`, or `DISCARDED` is done; `STOP` or `HELD` ends your run. Report every `NOTE`, `ASK`,
`NEXT`, `STOP`, and `HELD` line and the result; do not act on them yourself.

## Sweep (session start, and before a milestone or final report)

    <audit> sweep

Report its output whole; the orchestrator decides each line.
```
