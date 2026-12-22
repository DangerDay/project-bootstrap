# Codex scaffold contract

This variant uses native Codex files. Format references, checked 2026-09-15:
[project instructions](https://learn.chatgpt.com/docs/agent-configuration/agents-md),
[custom agents](https://learn.chatgpt.com/docs/agent-configuration/subagents), and
[skills](https://learn.chatgpt.com/docs/build-skills). Check current documentation if
the installed client's schema differs. No model is hard-coded: the orchestrator chooses the
model per spawn (see [orchestration.md](orchestration.md)). Do not change the user's own
session model or `[agents]` defaults in their `config.toml`.

## Orchestration in Codex

Write the `## Operating model` section from [operating-templates.md](operating-templates.md) into the
effective root instructions. Codex spawns subagents when asked; that section is the standing
request. In the CLI, explicit spawn settings override `[agents]` defaults, then the parent's
settings; a custom agent file is applied afterward, so its `model` and
`model_reasoning_effort` take precedence (documentation rechecked 2026-09-25). Leave both
unset in new `.codex/agents/*.toml` unless the user asks to pin one. Preserve existing
intentional pins; a dispatch override does not remove them.

Use the live spawn tool's schema; configuration keys are not necessarily tool arguments.
For an app exposing `collaboration.spawn_agent`, the arguments are `model` and
`reasoning_effort`. In codex-cli 0.158.0, `spawn_agent`'s `task_name` takes orchestration.md's
label; the client also assigns a nickname, and which one its agent list shows is unverified,
so check once and record what the user sees. The full-history fork (`fork_turns="all"`, also
the default) inherits the parent model and effort, rejects overrides, and copies the
orchestrator's context into the agent. Choose `fork_turns="none"` or an explicit limited turn
count when overriding, and supply the needed context in the brief. If the tool cannot select
a native specialist, include its role contract in the brief and record that native discovery
remains unverified. Record the actual model when the client exposes it; a requested setting
alone does not prove routing.

Confirm the installed client has subagents enabled and note its concurrency limit before
planning parallel work. Check whether the main thread can keep talking with the user while
subagents run. If it cannot, follow the foreground guidance in orchestration.md and record
that limit.

Delegation is instruction-only: this skill ships no Codex hook that enforces it.

## Worktrees in Codex

Checked 2026-09-30 against codex-cli 0.158.0 and the
[git worktrees documentation](https://learn.chatgpt.com/docs/environments/git-worktrees):

- **CLI subagents share the parent's checkout.** `spawn_agent` has no isolation option, and
  the subagent documentation mentions no worktrees (not verified in source). So the
  orchestrator makes each writer's worktree with `worktrees new` and gives its path in the
  brief; the writer works and commits only there and never pushes. The writer's commits
  write to `.git`, and whether the `workspace-write` sandbox allows that is unverified.
  Check once during bootstrap with `<audit> probe sandbox` and record the result.
- **No worktrees.** Where it prints `PROBE sandbox: BLOCKED`, set the manifest's
  `landing.worktrees` to `in-place` (not yet observed in a live run). `worktrees new` then
  prints `IN-PLACE`, writers take turns in the main checkout and leave their changes
  uncommitted, and the landing runbook's land line becomes
  `<audit> land --in-place --task "<task>" --paths <path>...`, which commits only those
  paths. The landing owner still needs `.git` writes, so it runs with an approval the user
  grants, or the project uses the no-commit Operating model.
- **App worktree threads belong to the app.** The Codex desktop app's worktree mode keeps
  detached checkouts under `$CODEX_HOME/worktrees/<id>/<repo>`. The app deletes them itself:
  it keeps the 15 most recent by default (adjustable, or off, in Settings > Worktrees) and
  deletes one when its thread is archived, after saving a snapshot the thread can restore.
  The sweep keeps them ([commands.md](commands.md), The worktree sweep). Land a thread's work before archiving it; to clear
  the rest, archive finished threads or lower the limit.
- **Cloud pull-request branches.** Codex cloud tasks push `codex/...` branches to back their
  pull requests; The worktree sweep says how the sweep treats them.

commands.md's The worktree sweep summarizes what the sweep does; the
Codex audit binary carries the same command and self-test controls as the Claude one.

## Hooks in Codex

Checked 2026-10-02 against the [hooks documentation](https://learn.chatgpt.com/docs/hooks)
and the rust-v0.160.0 release (2026-10-01). Codex hooks are stable and on by default
(`[features] hooks = false` turns them off). Events include `SessionStart`, `SessionEnd`,
`SubagentStart`, `SubagentStop`, `PreToolUse`, `PostToolUse`, and `Stop`. Hooks live in
`hooks.json` or `[hooks]` tables in `config.toml`, under `~/.codex/` for the user or the
project's `.codex/`. Project hooks load only once the project's `.codex/` layer is trusted,
and Codex asks the user to review and trust each hook definition, recorded against its hash.
A `SessionStart` hook's plain stdout reaches the session as developer context when it exits 0.

This skill installs no Codex hook by default. Bootstrap offers the session-start sweep as
one, as it does for Claude Code; on a yes, `<audit> hooks install --sweep` merges this entry
into the project's `.codex/hooks.json`, keeping any hooks already there, and the user trusts
it:

```json
{ "hooks": { "SessionStart": [ { "matcher": "startup", "hooks": [ { "type": "command",
  "command": "\"$(git rev-parse --show-toplevel)/.codex/scaffold-audit/scaffold-audit\" sweep --hook --quiet --exit-zero" } ] } ] } }
```

The entry is the same in every project: `sweep` reads the commit authorization and landing
branch itself. Where committing is authorized it removes what holds no work and commits the
work queue by path with an `Agent-Land: queue` trailer, unattended; the offer says so.
Without it, it only reports, as it does while a `land` holds the lock. `--hook` keeps it
from fetching or pushing, `--quiet` prints only what needs attention, and `--exit-zero`
matters because its output reaches the session only on exit 0. How the hook runner
resolves that command on Windows is unverified; check the installed client's documentation
and name the `.cmd` launcher if needed. Observe the hook fire in a fresh session (its
`SWEEP:` line appears in context) before calling cleanup automatic; until then, record the
session-start sweep as instruction-only.

### Optional check for finishing writers

`<audit> hooks install --check` merges a `SubagentStop` entry into `.codex/hooks.json`, with a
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

Codex documents that a `SubagentStop` hook can ask the subagent to continue (checked 2026-12-22
against the [hooks documentation](https://learn.chatgpt.com/docs/hooks)), but not who receives
the reason, and its transcript format is not a stable interface. The user must trust the hook.
Record it as unverified until you observe one writer with a failing check being sent back.

## Manifest

`init` copies this skill's `audit/` folder to `.codex/scaffold-audit/` so it travels with
the repo and runs in CI: its launchers audit the project they sit in when they live there,
whatever the working directory, unless `--root` is given. `init` and `migrate` write the `.cmd`
launcher with CRLF line endings, whatever the installed copy has, and the folder's
`.gitattributes` (which `migrate` adds where it is missing) keeps the POSIX launcher LF and
the `.cmd` CRLF in every checkout. Committed, the launcher, the
non-Windows binaries in its `bin/`, and the board launcher must be executable (index mode
100755, which `scaffold-commit` sets; `AUDIT_NOT_EXECUTABLE` otherwise). A launcher whose
committed binary predates a landing command falls back to the installed skill; with
neither, it exits 2 and names `migrate`, which refreshes `bin/`. `init` also writes the
skeleton of `.codex/scaffold.json`, which bootstrap completes. All file paths are
relative to the project root:

```json
{
  "harness_command": "python tools/verify.py",
  "harness_entrypoint": "tools/verify.py",
  "runbooks": ["docs/runbooks/verify.md", "docs/runbooks/landing.md"],
  "status_file": "docs/STATUS.md",
  "security": { "tier": "none" },
  "work_queue": "backlog",
  "knowledge_dir": "docs/agents",
  "landing": { "branch": "main", "squash": false, "worktrees": "new" }
}
```

Replace the example harness with the project's real command and entrypoint. `harness_command`,
`harness_entrypoint`, and a non-empty `runbooks` list are required; where the Operating model
answers `Committing: authorized`, that list names the landing runbook, as the example does
(`LANDING_RUNBOOK_MISSING` otherwise). `status_file` defaults to `docs/STATUS.md`. Every path
is relative to the project and may not escape it.
`work_queue` is `backlog` (`docs/BACKLOG.md`) or `agent-kanban` (the board in
`.agent-kanban/`), per the Work queue section of [orchestration.md](orchestration.md).
Absent means backlog and is not checked, so scaffolds older than the field keep passing.
Once declared, the queue must exist, and a board must keep the minimal contract the audit
and the sweep read, which the board's builders keep stable across schema versions:
`.agent-kanban/board.json` holds `schema`, an integer 1 or higher; `lanes.in_flight`, an
array of card ids (positive integers); and optionally `lanes.waiting_on_me`, the same. Each id
in those lanes has `.agent-kanban/cards/NNNN.json`, the id zero-padded to four digits
(`0012.json`; `12345.json` past 9999), with `id` equal to the file's id and `branch`, a
branch name or null for work with no branch; an In flight card always has `branch`, and a
Waiting on me card may omit it, as a decision card does. The audit reads those files itself,
ignores other fields, and never runs the board's binary. `init` prints `BOARD_AVAILABLE yes`,
and bootstrap offers the board, only when the agent-kanban skill is installed: its
`SKILL.md` is under `.agents/skills/agent-kanban/` in the project,
`~/.agents/skills/agent-kanban/`, or
`$CODEX_HOME/skills/agent-kanban/` (default `~/.codex/skills/`). `knowledge_dir` is the
folder of the specialists' knowledge files (see Native specialist example); absent means
none, unchecked, so older scaffolds keep passing. The audit does not execute the harness
command, verify permissions, or inspect hook configuration. Files may carry a UTF-8
byte-order mark or be UTF-16 with one; both are read as text.

`landing` is what the commands in [commands.md](commands.md) read. Required where the Operating model answers
`Committing: authorized` (`LANDING_CONFIG_MISSING`), checked wherever present
(`LANDING_CONFIG_INVALID`):

- `branch` (required): the local branch work lands on; the remote is always `origin`.
- `squash`: `true` where the project requires squash merges; default `false`.
- `worktrees`: `new` (default, `worktrees new` makes them) or `in-place`, the No worktrees
  fallback (Worktrees in Codex). `isolation` is Claude Code's and invalid here.
- `shell`: `sh` (Git for Windows' own on Windows) or `cmd`, which is valid only where the
  audit or `land` runs on Windows; default `cmd` on Windows, `sh` elsewhere.
- `harness_timeout`: a duration such as `90m`; default `60m`, after which the harness and
  every process it started are killed.
- `test_db`: gives each worktree its own test database; leave it out where tests use none.
  `env` maps the variables the tests read to values. `{id}` becomes a name unique to the
  worktree and this clone (lowercase letters, digits, `_`; under 40 characters), and `{dir}` a folder
  outside the worktree for a file database. At least one value needs one of them. `create`
  and `drop` are optional commands, both or neither, run in `shell` with those variables, and
  each must contain `{id}`. That catches a forgotten name, not a command that also touches
  something shared, or a variable that points at a shared database, so the user confirms both
  commands and `env` when they are set. Make `drop` succeed
  when the database is not there. The harness builds the schema. Put no password here: the
  manifest is committed, so read credentials from the environment. With `{id}` and no `drop`,
  the tests must delete their own database.

```json
"test_db": {
  "env": { "PGDATABASE": "app_{id}" },
  "create": "createdb app_{id}",
  "drop": "dropdb --if-exists app_{id}"
}
```

  For SQLite, `"test_db": { "env": { "DATABASE_URL": "file:{dir}/test.db" } }` is enough.

At the project root, Codex uses a nonempty `AGENTS.override.md` before `AGENTS.md`.
The audit follows that precedence for the harness, safety defaults, Run and ship, Operating
model, and security posture.
An empty override falls back to `AGENTS.md`; an unreadable or out-of-project override fails.
A complete override is valid without a base file. Preserve useful base instructions when
repairing an override, because removing the override later makes the base active again.
The audit does not resolve global instructions, nested overrides, configured fallback names,
or client context limits. Confirm effective instructions in the actual work directories
through client inspection or a fresh session; record what loaded and any unverified scope.

For an installed CLI that exposes it, `codex debug prompt-input --help` describes a local
prompt-inspection command. Run it from the relevant work directories and check the assembled
instructions for the effective entrypoint and its verification/authorization rules. This is
read-only inspection, not a delegated agent run. Do not print the entire assembled prompt or
user configuration; record only relevant source paths and whether the expected rules loaded.
If the command is absent, use another supported inspection interface or disclose the gap.

Commands must occur with complete token boundaries: `verify.py.backup` does not
satisfy `verify.py`. Inline code, fenced runbook commands, and sentence punctuation
are accepted. Commands hidden in HTML comments do not count in instructions or
verification/security runbooks; comment markers inside code remain literal text.

`security.tier` is required (`none`, `light`, or `full`). Record the same tier under
`## Security posture` in the effective root instructions, with a reason on the Tier line
for `none` (20 characters or more besides `<...>`) and no template fill-in
left. For `light` and `full`, declare `security.command` and `security.runbook`, include
the exact command in that runbook, and record `### Security surface` as Fact blocks inside
Current verified state. Tier `full` requires a native security reviewer. Review workflow:
[security-review.md](security-review.md).

## Status structure

[verified-context.md](verified-context.md) holds the one STATUS template, the Safety
defaults and Security posture templates for the effective root instructions, and exactly
what the shared document checks require. Both clients run the same implementation of them.

## Native specialist example

Write `.codex/agents/domain-expert.toml`, adapting the domain and verification details:

```toml
name = "domain-expert"
description = "Investigate the project's domain-specific implementation and verify its invariants."
developer_instructions = """
Before any work, read your knowledge file, docs/agents/domain-expert.md: your area's map,
invariants, landmines, and check. Where it and the code disagree, trust the code and say so.
Own the domain identified in the assignment and keep changes within that scope.
Use current source, project tests, and authoritative domain documentation as evidence.
Mark uncertain claims and verify them before relying on them.
Do the assigned work yourself. Do not spawn agents unless the assignment explicitly allows
it; the Operating model's delegation rules apply only to the main session.
Run the relevant project checks from docs/runbooks/verify.md.
Report files changed, commands with exit status and verdict, uncertainty, and blockers.
Learned: what this task taught about your area that the knowledge file lacks or gets wrong,
one line each with its evidence; or "nothing new".
Did NOT do/check: explicitly identify skipped checks and assumptions.
"""
```

The audit parses every `.toml` in `.codex/agents/`, requires `name`, `description`, and
`developer_instructions`, rejects duplicate names, and checks the omission field.
The omission rule must appear in the instructions, not only in an HTML comment or fenced
example. Keep the no-re-delegation line in every specialist: it reads the same root
instructions as the orchestrator. The audit does not check that line, since its wording
legitimately varies; the no-re-delegation scenario in [evaluation.md](evaluation.md) covers it.
Tier `full` identifies its reviewer by a native `name` containing `security`
(case-insensitive); the filename may differ. This checks identity and reporting structure,
not whether the reviewer performed a security review. Zero specialists are allowed otherwise.

With `knowledge_dir` declared, each specialist's `developer_instructions` name its file,
`<knowledge_dir>/<name>.md`, and carry `Learned:`, as above, so it reads the file on every
dispatch with no hook. The format, checks, and knowledge report are in
[verified-context.md](verified-context.md) under Specialist knowledge files.

## Running it and reading the result

```
.codex/scaffold-audit/scaffold-audit --root .      # macOS, Linux, Git Bash
.codex\scaffold-audit\scaffold-audit.cmd --root .  # cmd.exe
.codex/scaffold-audit/scaffold-audit selftest     # isolated contract controls
.codex/scaffold-audit/scaffold-audit secrets      # redacted secret scan
.codex/scaffold-audit/scaffold-audit worktrees    # stray worktrees, agent branches, scratch copies
.codex/scaffold-audit/scaffold-audit knowledge    # how current each specialist's knowledge file is
.codex/scaffold-audit/scaffold-audit sweep        # session sweep; see commands.md
```

One `FAIL <CODE>: <detail>` line per failure, then `SCAFFOLD: PASS` (exit 0) or
`SCAFFOLD: FAIL (n failures)` (exit 1); a usage error exits 2. The audit accepts `--root DIR`
and `--quiet`, as the Claude Code audit does. A subcommand may stand anywhere among the
arguments, since the launchers put `--root` before it.

The shared document checks run in two halves, each gated only on its own file. Safety
defaults, Run and ship, and the Operating model run whenever the effective root instructions
read cleanly (no `PATH_INVALID`, `FILE_MISSING`, or `FILE_EMPTY` for them). The shared STATUS
checks run whenever the status file passes this audit's own path, `STATUS_SECTION`,
`STATUS_MISPLACED`, `STATUS_EMPTY`, and `STATUS_FACT` checks, which they would otherwise repeat. Failures elsewhere,
such as `AGENT_OMISSIONS` or `SECURITY_SPECIALIST_MISSING`, block neither. A blocked half
prints `SKIP <checks>: blocked by an earlier failure (<reason>)` before the verdict, and
`MANIFEST_INVALID` prints `SKIP every other check`. A SKIP line is not a failure and does not
change the verdict.

| Code | Meaning |
| --- | --- |
| `MANIFEST_INVALID` / `MANIFEST_FIELD` | `.codex/scaffold.json` is not a JSON object, or a required field is missing or malformed |
| `PATH_INVALID` | a manifest path is not a string, is absolute, or escapes the project |
| `FILE_MISSING` / `FILE_EMPTY` | a declared file is unreadable (or not valid text) or blank |
| `INSTRUCTIONS_NO_HARNESS` / `RUNBOOK_NO_HARNESS` | `harness_command` does not appear in the effective root instructions, or in any runbook |
| `RUNBOOK_PLACEHOLDER` | a line of a manifest runbook still holds a template fill-in: `<audit>`, `<main branch>` (`--main <main branch>` included), or an older template's `<harness command>`, `<... / not authorized: skip>`, or `<pushing answer>` (HTML comments do not count; command variables such as `<branch>`, `<task>`, `<name>`, `<section>`, `<line>`, and `<worktree>` stay valid) |
| `AUDIT_NOT_EXECUTABLE` | in a git repository, the committed `.codex/scaffold-audit/scaffold-audit`, a linux or darwin binary in its `bin/`, or the board launcher `.agent-kanban/agent-kanban` has index mode 100644 (absent or untracked files, `.cmd`, `.exe`, and the notes in `bin/` are not checked); the landing owner's `scaffold-commit` fixes it |
| `LANDING_RUNBOOK_MISSING` | the Operating model answers `Committing: authorized` (qualified or not) but no manifest runbook has the file name `landing.md` (any case); one listed but absent or blank is `FILE_MISSING` or `FILE_EMPTY`, `not authorized` needs none, and a runbooks list holding no path is already `MANIFEST_FIELD` or `PATH_INVALID` |
| `LANDING_RUNBOOK_INCOMPLETE` / `LANDING_RUNBOOK_LEGACY` | with `Committing: authorized`, a listed landing runbook (HTML comments ignored, code counted) lacks a `land` or a `sweep` command, each on one line and run through an audit launcher (a word ending in `scaffold-audit` or `scaffold-audit.cmd`, either slash style, or `<audit>`, followed by `land` or `sweep`; an undefined `<audit>` is also `RUNBOOK_PLACEHOLDER`; where `landing.worktrees` is `in-place`, the `land` line carries `--in-place`), or still holds an older template's git steps: a `git merge --ff-only` command or a `worktrees` command with `--only`. `migrate` rewrites a legacy runbook (Landing and bootstrap commands). The push answer is not checked in the runbook: `land` reads `Pushing:` itself |
| `LANDING_CONFIG_MISSING` / `LANDING_CONFIG_INVALID` | with `Committing: authorized`, the manifest has no `landing` object; or a present one is not an object or has a bad `branch`, `squash`, `worktrees` (`isolation` included), `shell`, `harness_timeout`, or `test_db` (see Manifest) |
| `STATUS_SECTION` / `STATUS_MISPLACED` / `STATUS_EMPTY` | a required STATUS heading is absent, outside Current verified state, or has no body |
| `STATUS_FACT` | no Fact block, or one lacking a claim, backticked evidence command, or result |
| `AGENT_TOML` / `AGENT_FIELD` / `AGENT_DUPLICATE` / `AGENT_OMISSIONS` | a specialist file is invalid TOML, lacks a required field, repeats a name, or lacks `Did NOT do/check:` |
| `SECURITY_POSTURE_MISSING` / `SECURITY_TIER_MISMATCH` / `SECURITY_NO_REASON` | security posture is missing or its Tier line names no tier (one still reading `Tier: <tier>` included), disagrees with the manifest, tier none lacks a reason of at least 20 characters besides any `<...>`, or the Tier line keeps the template's `<reason>`, `<human>`, `<date>`, the trigger's `<tier>`, or `<event>` |
| `SECURITY_SURFACE_MISSING` / `SECURITY_SURFACE_EMPTY` | light/full lacks surface facts inside current state |
| `SECURITY_RUNBOOK_NO_COMMAND` / `SECURITY_SPECIALIST_MISSING` | the review command is absent, or full lacks a security reviewer |
| `WORK_QUEUE_MISSING` / `WORK_QUEUE_INVALID` | the declared work queue's file (`docs/BACKLOG.md` or `.agent-kanban/board.json`) is absent, or the board breaks the minimal contract the sweep reads (a bad `work_queue` value is `MANIFEST_FIELD`) |
| `INSTRUCTIONS_OPERATING_MODEL_MISSING` / `INSTRUCTIONS_OPERATING_MODEL_AUTHORIZATION` / `INSTRUCTIONS_OPERATING_MODEL_WORK_QUEUE` | the effective root instructions have no `## Operating model` outside fences and comments, a `Committing:` or `Pushing:` answer in it is missing or does not start with `authorized` or `not authorized` (case and emphasis ignored, a qualifier may follow, an answer wrapped onto indented continuation lines reads as one line; the template placeholder fails), or its Work queue line is missing or does not name the manifest's queue (`docs/BACKLOG.md` for `backlog` or no `work_queue`, `agent-kanban` for the board) |
| `INSTRUCTIONS_OPERATING_MODEL_PLACEHOLDER` | a line of the Operating model still holds a template fill-in: `<audit>`, `<main branch>`, the Session-start hook answer (any line holding its opening `<installed` or `<not installed` or its closing `instruction-only>`, however it is wrapped), `<area>`, `Specialists: <name>`, or an older template's `<harness command>`, `<... / not authorized: skip>`, or `<pushing answer>`, emphasis ignored. The template's own variables (`<short_task>_<model>`, `<task>`, `docs/agents/<name>.md`) and any other `<...>` stay valid |
| `GITIGNORE_AGENT_PATHS` | `.worktrees/` or `.scratch/` is not ignored. Where the project root holds `.git` and git runs, `git check-ignore --no-index` decides, so `.git/info/exclude`, a global excludes file, and any pattern count. Otherwise the root `.gitignore` is read as text: a line counts with or without a leading `/` or `**/` and a trailing `/`, `/*`, or `/**`, in exact case; `#` lines are skipped, a later `!` line un-ignores, and other wildcards are not expanded. `.claude/worktrees/` is not required here, since Codex app worktrees live under `$CODEX_HOME` |
| `KNOWLEDGE_MISSING` / `KNOWLEDGE_NOT_WIRED` | the declared knowledge folder is absent, a specialist has no knowledge file, or its instructions do not name the file or ask for `Learned:` |
| `KNOWLEDGE_OWNS` / `KNOWLEDGE_SECTION` / `KNOWLEDGE_EMPTY` / `KNOWLEDGE_TOO_LONG` | a knowledge file has no valid `Owns:` line, lacks a required section, has an empty Map or a Verify without a command, or is over 150 lines or 12,000 bytes |

Shared document failure codes are listed in [verified-context.md](verified-context.md).
TOML parsing does not establish that
the installed client supports every optional configuration key or has loaded the agent.
Do not copy this skill's audit into a Claude-only scaffold; retain its original audit. The
audit source is `tools/cmd/scaffold-audit/` in the skills repository, built into `audit/bin/`.

## Landing and bootstrap commands

The commands, migrating an older scaffold, the worktree sweep, and scratch copies work the same
for both clients: [commands.md](commands.md).
