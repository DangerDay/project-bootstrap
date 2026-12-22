## Operating model

- This section governs only the main session the user talks to. An agent given a brief does
  the work itself and spawns no agents unless the brief allows it.
- The main session is the orchestrator and stays free for the user. Its own work: talking
  with the user, planning, briefing and dispatching, reviewing reports, keeping the work
  queue, creating each writer's worktree (`<audit> worktrees new`), and a trivial edit already
  in view. Everything that runs tools against the project
  goes to an agent; it checks a result others will see (a deploy, a live URL) once itself,
  read-only, before reporting it.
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
  or security-sensitive changes get an independent verifier.
- Done means landed: verified, committed on main, and pushed as authorized.
  Committing: <authorized / not authorized>. Pushing: <authorized / not authorized>.
- Writers each get a worktree: before dispatching one, run `<audit> worktrees new <task>`
  (board: `--card <id>`) and give the agent the path its `WORKTREE` line prints (Claude Code
  where the manifest says `"worktrees": "isolation"`: spawn with `isolation: "worktree"`
  instead). Writers work and commit only there, forward only, and delete any `.env` or key
  file they copied in. Read-only agents use the main checkout. Agent branches are never
  pushed. Checks using the shared resources in STATUS run one at a time.
- One landing owner agent, on the lightest model, does every write to main through
  docs/runbooks/landing.md (`<audit> land`, `<audit> sweep`, `<audit> scaffold-commit`) and
  reports their output whole; pass it the `Learned:` lines that hold up. Act on each `STOP`,
  `HELD`, and `ASK` by the `NEXT` line under it; ask the user where it says to or when two
  tasks' goals contradict. At session start (unless the hook ran `sweep`) and before a
  milestone report, dispatch it for `sweep` and decide each line.
  Session-start hook: <installed and observed / not installed: instruction-only>.
- Specialists: <name> (<area>); <name> (<area>). Dispatch work in an area to its specialist;
  each reads docs/agents/<name>.md first. Pass the `Learned:` lines that hold up, with the
  section each belongs in, to the landing owner. Have each `STALE` file the sweep reports
  refreshed by a cheap agent. Add a specialist, with its file, for recurring work in a
  distinct area; leave its model unset.
