# Optional Claude Code hooks

Read this only when verification hooks are requested. Use the installed client's current
[hook documentation](https://code.claude.com/docs/en/hooks-guide) and inspect existing
`.claude/settings.json` before editing it. Preserve unrelated settings and existing hooks.

## Choose and bound the trigger

- `PostToolUse` can scope runs to relevant edits with a matcher. It reports after a tool call;
  it does not prevent the edit that already happened.
- `Stop` runs when a response ends, not only when a coding task is complete. A blocking Stop
  hook must honor `stop_hook_active` to avoid recursive blocking.

Skip work when no covered inputs changed. If caching a verdict, key it to all relevant
inputs, including lockfiles and configuration. Keep slow checks in the runbook or CI when
running them on every edit would be disruptive. State what the hook actually covers.

## Prove registration and behavior

Declare the requested hook's event and script in `.claude/scaffold.json`; the structural
audit checks its script and registration. The project harness remains a separate check.

Observe a real covered edit triggering verification, a failing control being reported,
and an unchanged-input case doing no unnecessary work. Running the hook script manually
does not establish that the client discovered the registration.

If a trigger does not fire, inspect current reload behavior and configuration before
changing the script. Request a restart only if the installed client needs one. Persist
current facts and the unverified integration first. Historical observations from a
different client build are not a mandatory restart procedure.

Without a requested hook, omit `hook` from the manifest. Require the harness before
completion in instructions and use existing CI; report what remains unenforced.

## Optional session-start sweep

The sweep in [orchestration.md](orchestration.md) catches anything a landing left, so
bootstrap offers this hook by default (the one hook it proposes unasked); without it the
session-start sweep is instruction-only. On a yes,
`.claude/scaffold-audit/scaffold-audit hooks install --sweep` merges this `SessionStart`
entry into `.claude/settings.json`, keeping every other setting:

```json
{ "hooks": { "SessionStart": [ { "matcher": "startup", "hooks": [ { "type": "command",
  "command": "\"$CLAUDE_PROJECT_DIR\"/.claude/scaffold-audit/scaffold-audit sweep --hook --quiet --exit-zero" } ] } ] } }
```

The entry is the same in every project: `sweep` reads the commit authorization and landing
branch itself. Where committing is authorized it removes what holds no work and commits the
work queue by path with an `Agent-Land: queue` trailer, unattended; the offer says so.
Without it, it only reports, as it does while a `land` holds the lock. `--hook` keeps it
from fetching or pushing, `--quiet` prints only what needs attention, and `--exit-zero`
matters because the session receives a SessionStart hook's output only on exit 0. The
`startup` matcher keeps it off resume, clear, and compact. Check the installed client's hook
documentation for how it runs commands on Windows, where the `.cmd` launcher may be the one
to name. Do not declare it as the manifest's `hook`, which is the verification hook. Observe
it fire in a fresh session (its `SWEEP:` line appears in the session's context) before
describing cleanup as automatic; until then, record it as instruction-only.

## Optional check for finishing writers

`<audit> hooks install --check` merges a `SubagentStop` entry into `.claude/settings.json`, with a
timeout that covers `harness_timeout`. Offer it; never install it unasked. When a subagent
stops, it reads that agent's transcript for the agent worktrees it edited (with an edit tool) or
committed in, waits for a check already running there, and runs `check` in each whose content no
check has seen. A failure goes back to the agent with the
end of the log while fixes remain. After the third failed fix the agent is told once to stop
and report `FIX_LIMIT:`, and the user decides.

It leaves alone the main session, read-only agents, the test writer's locked failing tests, and
a report with a line starting `BLOCKED:` or `PERSONA:`. Stopping again without changing anything
uses up a fix, so it cannot loop. If it cannot run (no audit binary, no database, a server left
up on that database, an unreadable transcript) it lets the agent stop and says why on stderr;
`land` still tests the merge.

Claude Code documents that a blocking `SubagentStop` hook's reason goes to the subagent, which
then continues (checked 2026-12-22 against the [hooks reference](https://code.claude.com/docs/en/hooks)).
Observed that day with Claude Code 2.1.356 on Windows: a writer that committed a failing change was
sent back, fixed it, and stopped once `check` passed. Do not declare it as the manifest's `hook`.
In each project, observe one writer being sent back, and one read-only agent stopping
undisturbed, before calling it automatic.

## Delegation is not enforced

The orchestrator delegating its hands-on work is instruction-only today; no hook enforces
it. A hook that tries to (for example, blocking builds in the main session but not in
subagents) depends on telling the two apart from the hook input. Treat it as an
experiment: observe a real trigger in the main session and in a subagent, confirm each
gets the intended result, and only then rely on it or describe it as enforcement.
