# Hooks

Hooks do the board's bookkeeping outside the model, so it costs no tokens. They bring the board
up with the session, show the user the page's address, put the board summary in the
orchestrator's context, add what changed on the board to each prompt, start a card when its agent spawns and give that agent the card's
brief, track the agent, and record the `VERIFY:` line that ends its report. Each runs the project
launcher's `hook <event> --client <client>` and always exits 0, so it never blocks a tool call.
`session-start`, `prompt-submit`, `pre-tool-use` (Claude Code), and `subagent-start` (Codex)
print one JSON object; every other event prints nothing. Offer these; install only on a yes.
Without them the board still works from CLI calls and git.

Commit `.agent-kanban/` first. Subagent hooks can run inside an agent's worktree, which only
has the launcher if it is committed; otherwise every subagent hook fails with exit 127.

Hooks write board files while a session runs. A harness that compares `git status` before and
after a run (a verify script, a check that a command changed nothing) must exclude
`.agent-kanban/`, or it fails on the board's own changes.

Which launcher form depends on the client, not only the OS:

- Claude Code runs hook commands in Git Bash on every OS, including Windows. Use the POSIX
  launcher `"$CLAUDE_PROJECT_DIR"/.agent-kanban/agent-kanban` everywhere. The `.cmd` form
  fails there with exit 127. `$CLAUDE_PROJECT_DIR` is always the main project folder, even
  from a worktree.
- Codex on Windows runs hooks through cmd or PowerShell: use `.agent-kanban\agent-kanban.cmd`.
  Codex on macOS or Linux uses `.agent-kanban/agent-kanban`. In a test, Codex subagent hooks
  ran with the main checkout as cwd, so the relative path resolved; recheck on your client.

Events match case-insensitively, so `SubagentStart` and `subagent-start` are the same.

## What each entry does

| Event | Client event | Sync | Does |
|---|---|---|---|
| `session-start` | SessionStart (`startup\|resume\|clear\|compact`) | sync | Takes the lease if free; adds the board summary (`list --summary`) to context. On startup and resume also shows the user the page's address, and starts the server detached and opens the page if no tab is open, without waiting for either |
| `prompt-submit` | UserPromptSubmit | sync | Adds one line of what changed since the orchestrator last looked, or nothing. Shares `watch`'s cursor. Shows the user the page's address when this session has not seen it (after a cold start, or a server that came back on another port) |
| `pre-tool-use` | PreToolUse, matcher `Agent\|Task` (Claude Code only) | sync | For an Agent call whose `name` (or prompt) names a card: starts the Ready card, appends the card's brief (or why the agent must stop) to the call's prompt through `updatedInput`, and records the call so its agent maps to the card. Leaves the permission decision alone. Other calls: nothing |
| `subagent-start` | SubagentStart | sync | Maps the agent to its card and records its worktree branch; starts the Ready card its label names if nothing did. Codex: gives the agent the card's brief (or why it must stop) |
| `subagent-stop` | SubagentStop | sync | Marks the agent stopped; records the `VERIFY: pass\|fail` line of its final message, and logs that message as the card's report with the agent's tokens |
| `post-tool-use` | PostToolUse | sync | Logs each agent tool call to its card's activity; at most every 10 s per agent records what it is doing, its latest message, and its tokens so far, read from the new part of its transcript; retries a late label (and starts its card); heartbeats the lease from the main session; in a Claude Code orchestrator, says once to stop the agent of each card that left In flight (also in session-start and prompt-submit) |
| `session-end`, `stop` | SessionEnd, Stop | sync | Optional: release the lease at exit; heartbeat it each turn |

The address goes to the user as the hook's `systemMessage`, which neither client gives the model
(checked in Claude Code and codex-cli 0.158.0), so it costs no tokens. A second session in the
same project is also told that another session orchestrates. Codex shows the address once in the
transcript; it has no status bar a skill can add to.

All of them are sync. An async SessionStart hook's context arrives only at a later turn, not
the first, so `session-start` runs sync and never waits: it reads files, and the server it starts
opens the page itself once it listens. It takes under 100 ms in practice. In Claude Code the
brief goes in at `pre-tool-use`, which sees the Agent call before the agent exists, so
`subagent-start` neither waits nor injects there; several agents spawned in one message each get
their own card. Without the `pre-tool-use` entry, `subagent-start` injects instead, reading the
label from the Agent call in the session transcript and waiting up to 0.8 s when it cannot tell
which call spawned the agent. A hook that misses its 3 s
deadline prints nothing, so the configs below give the sync entries a 10 s timeout: enough, and
a hung hook never holds a session or a spawn longer. If an older config
runs `session-start` with `"async": true`, drop that, and widen its matcher to
`startup|resume|clear|compact`. (`hook session-summary` is `session-start` without bringing the
board up, for a config that keeps that in its own entry; the single entry is simpler.)

## Claude Code

Add to the project's `.claude/settings.json` (shared) or `.claude/settings.local.json`
(personal). Merge into any existing `hooks` object; do not overwrite it.

```json
{
  "hooks": {
    "SessionStart": [
      { "matcher": "startup|resume|clear|compact",
        "hooks": [ { "type": "command", "timeout": 10,
                     "command": "\"$CLAUDE_PROJECT_DIR\"/.agent-kanban/agent-kanban hook session-start --client claude" } ] }
    ],
    "UserPromptSubmit": [
      { "hooks": [ { "type": "command", "timeout": 10,
                     "command": "\"$CLAUDE_PROJECT_DIR\"/.agent-kanban/agent-kanban hook prompt-submit --client claude" } ] }
    ],
    "PreToolUse": [
      { "matcher": "Agent|Task",
        "hooks": [ { "type": "command", "timeout": 10,
                     "command": "\"$CLAUDE_PROJECT_DIR\"/.agent-kanban/agent-kanban hook pre-tool-use --client claude" } ] }
    ],
    "SubagentStart": [
      { "hooks": [ { "type": "command", "timeout": 10,
                     "command": "\"$CLAUDE_PROJECT_DIR\"/.agent-kanban/agent-kanban hook subagent-start --client claude" } ] }
    ],
    "SubagentStop": [
      { "hooks": [ { "type": "command", "timeout": 10,
                     "command": "\"$CLAUDE_PROJECT_DIR\"/.agent-kanban/agent-kanban hook subagent-stop --client claude" } ] }
    ],
    "PostToolUse": [
      { "hooks": [ { "type": "command", "timeout": 10,
                     "command": "\"$CLAUDE_PROJECT_DIR\"/.agent-kanban/agent-kanban hook post-tool-use --client claude" } ] }
    ]
  }
}
```

Optional: `SessionEnd` running `hook session-end --client claude` releases the orchestrator
lease at exit, and `Stop` running `hook stop --client claude` heartbeats it.

## Codex

The same events and commands with `--client codex` and the Codex launcher form above, in
`.codex/hooks.json`, which takes the same shape as Claude's settings (or a `[hooks]` table in
`config.toml`, not tested here). This is the Windows form, as run end to end with codex-cli
0.158.0; on macOS or Linux use `.agent-kanban/agent-kanban` in each command:

```json
{
  "hooks": {
    "SessionStart": [
      { "matcher": "startup|resume|clear|compact",
        "hooks": [ { "type": "command", "timeout": 10,
                     "command": ".agent-kanban\\agent-kanban.cmd hook session-start --client codex" } ] }
    ],
    "UserPromptSubmit": [
      { "hooks": [ { "type": "command", "timeout": 10,
                     "command": ".agent-kanban\\agent-kanban.cmd hook prompt-submit --client codex" } ] }
    ],
    "SubagentStart": [
      { "hooks": [ { "type": "command", "timeout": 10,
                     "command": ".agent-kanban\\agent-kanban.cmd hook subagent-start --client codex" } ] }
    ],
    "SubagentStop": [
      { "hooks": [ { "type": "command", "timeout": 10,
                     "command": ".agent-kanban\\agent-kanban.cmd hook subagent-stop --client codex" } ] }
    ],
    "PostToolUse": [
      { "hooks": [ { "type": "command", "timeout": 10,
                     "command": ".agent-kanban\\agent-kanban.cmd hook post-tool-use --client codex" } ] }
    ]
  }
}
```

Codex reads the same `hookSpecificOutput` object as Claude (seen in codex-cli 0.158.0):
SessionStart and UserPromptSubmit context reaches the orchestrator, SubagentStart context reaches
only the subagent, and the subagent's label is already in its rollout when SubagentStart fires.
Codex hooks run with the main checkout as cwd even when an agent works in a worktree it made
itself, so the hooks cannot record that branch: the orchestrator records it with
`edit <id> --branch <b>` (as the work queue rules already ask), or the board cannot land the card
when it merges. Without these hooks a Codex orchestrator runs `list --summary` at session start
and `watch --once` at the start of each turn.

When scripting Codex, run `codex exec` with stdin from the null device (`</dev/null`); it
otherwise waits for more input and hangs.

Codex project hooks may need a one-time trust before they run. `SessionEnd` and `Stop` also fire
in Codex. To see what a payload looks like, set `AGENT_KANBAN_HOOK_DEBUG=1` and read
`.agent-kanban/runtime/hooks-raw.jsonl`.

## Observe a hook firing before calling it automatic

1. Start a fresh session in the project (hooks load at startup).
2. The board summary (`This is the current board; ...` then `Board: N ready ...`) should be in
   the session's context. To check the board itself, run `.agent-kanban/agent-kanban list`: the
   header shows `server: up` and `orchestrator: this session` once the `SessionStart` hooks have
   run.
3. Dispatch one agent with its card's label and no `start` call. The card should move to In
   flight and show the agent chip and activity, and the agent should start work without running
   `brief`, because its brief is already in its context. If not, the subagent hooks are not
   firing, or the label has no `k<id>-` prefix.
4. When the agent ends with its `VERIFY:` line, the card shows the result.
5. If nothing fires, check `.agent-kanban/runtime/hook-errors.log`, and run with
   `AGENT_KANBAN_HOOK_DEBUG=1` to capture raw payloads.

Tell the user what you saw. Call the hooks automatic only after you saw them fire.

## Remove

Delete the entries from the settings file (or `hooks.json` and the `[hooks]` table for Codex)
and start a new session. The board keeps working through CLI calls. `AGENT_KANBAN_HOOKS=off`
disables hook recording without editing config.

## Board address and plan usage in the status line (Claude) (opt-in)

One statusLine setting keeps the board's address in Claude Code's status bar, as a row like
`kanban http://127.0.0.1:24817 · 2 in flight · 1 waiting` (`kanban down` while the server is not
running), and gives the page's Status panel your plan's usage limits (the 5-hour and weekly
windows). A second session in the same project adds `· another session orchestrates`. Only the
user adds the setting: offer it; never edit anyone's settings file yourself. Nothing reads
credentials or calls an API: `agent-kanban statusline` only keeps the `rate_limits` Claude Code
already passes it (present for Pro and Max plans after the first reply). Codex has no status line
a command can fill (its `/statusline` takes built-in items only); its hooks read its limits from
the session's own log and show the address at session start.

The command runs in every project, so use the launcher in the installed skill, which finds no
board elsewhere and then adds nothing. In `~/.claude/settings.json`:

Without a status line of your own, the board's row is the status line, with the 5-hour window
(`kanban http://127.0.0.1:24817 · 2 in flight · 1 waiting · 5h 23%`):

```json
{
  "statusLine": {
    "type": "command",
    "command": "~/.claude/skills/agent-kanban/agent-kanban statusline"
  }
}
```

With one already, wrap it with `--then`. The board passes your command the same input, passes its
output and exit status through, and adds its row below. For a `statusLine` of
`"command": "bun ~/.claude/statusline.ts"`:

```json
{
  "statusLine": {
    "type": "command",
    "command": "~/.claude/skills/agent-kanban/agent-kanban statusline --then 'bun ~/.claude/statusline.ts'"
  }
}
```

Use the skill's real path if it is installed elsewhere. The board's part is bounded to about 300 ms
and is skipped with no board or on any error, so it cannot break the status line. To remove it,
put the `statusLine` back as it was.
