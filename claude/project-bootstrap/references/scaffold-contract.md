# The scaffold contract

The structure the scaffold audit checks. Copy the templates; the audit is picky about
headings and field names on purpose: a structure it can parse is a structure it can prove.

Run it as one command, from the project root:

```
.claude/scaffold-audit/scaffold-audit            # macOS, Linux, Git Bash
.claude\scaffold-audit\scaffold-audit.cmd        # cmd.exe, hooks, CI on Windows
```

Both accept `--root DIR` and `--quiet`. The launchers sense the platform and run the matching
prebuilt static binary from `bin/` beside them, or from the installed skill. Nothing is
interpreted and nothing needs installing on Windows, macOS, or Linux. The source is
`tools/cmd/scaffold-audit/` in the skills repository; this document is the specification.

Last line is `SCAFFOLD: PASS` (exit 0) or `SCAFFOLD: FAIL (n failures in m checks)` (exit 1,
where m counts the check groups that failed), preceded by one `FAIL <CODE> <file>:<line> -
<message>` per failure; audited text is reduced to printable ASCII in those messages, so a
heading cannot inject terminal escapes into a log. A subcommand (`selftest`, `secrets`,
`knowledge`, `worktrees`, or a landing or bootstrap
command from [commands.md](commands.md))
may stand anywhere among the arguments, since the launchers put `--root` before whatever the
caller typed; without one, arguments other than `--root` and `--quiet` are a usage error,
exit 2. `init` copies the skill's `audit/` folder to `.claude/scaffold-audit/`, so it
travels with the repo and runs in CI. `init` and `migrate` write the `.cmd` launcher with CRLF
line endings, whatever the installed copy has, and the folder's `.gitattributes` (which
`migrate` adds where it is missing) keeps the POSIX launcher LF and the `.cmd` CRLF in every
checkout. Committed, the launcher `scaffold-audit`, the
non-Windows binaries in its `bin/`, and the board launcher `.agent-kanban/agent-kanban` must
be executable (index mode 100755, which `scaffold-commit` sets): where the project is a git
repository, `AUDIT_NOT_EXECUTABLE` names one committed as 100644. Untracked files, `.cmd`,
`.exe`, and the notes in `bin/` are not checked. A launcher whose committed binary predates a
landing command falls back to the installed skill; with neither, it exits 2 and names
`migrate`, which refreshes `bin/`.

The audit derives what it can from the filesystem: **every** file in `.claude/agents/` is
audited as a specialist, so a specialist cannot be hidden from it by leaving it out of a list.

The audit is itself a harness: `scaffold-audit selftest` breaks one requirement at a time in
a passing fixture and asserts the failure code (malformed input fails cleanly, never
crashes), and asserts that legitimate content the skill tells agents to write still passes
(`--audit <command>` tests another implementation). Run it after changing the audit or this
contract; investigate a failure against the contract, never add a case that merely agrees
with the audit.

---

## `.claude/scaffold.json`: the manifest

The only things the audit cannot derive. Paths are repo-relative, forward slashes.

```json
{
  "harness_command": "powershell -ExecutionPolicy Bypass -File tools/verify.ps1",
  "harness_entrypoint": "tools/verify.ps1",
  "runbooks": ["docs/runbooks/verify.md", "docs/runbooks/landing.md", "docs/runbooks/security-review.md"],
  "hook": { "event": "PostToolUse", "script": ".claude/hooks/verify-on-edit.ps1" },
  "security": {
    "tier": "full",
    "command": ".claude/scaffold-audit/scaffold-audit secrets && npm audit --audit-level=high",
    "runbook": "docs/runbooks/security-review.md"
  },
  "status_file": "docs/STATUS.md",
  "work_queue": "backlog",
  "knowledge_dir": "docs/agents",
  "landing": { "branch": "main", "squash": false, "worktrees": "new" }
}
```

`status_file` is optional and defaults to `docs/STATUS.md`; when given it must be a
repo-relative path inside the project. `security.tier` is required and is `none`, `light`
or `full`; for `light` and `full`, `security.command` and `security.runbook` are required
too, so an initial bootstrap needs a concrete security decision.
`hook` is optional: omit it when hooks were not requested, and the check list then shows
`hook SKIP (not requested)`. When present it must be
a valid object and its script and registration are audited. `runbooks` holds only
non-empty path strings, and a declared `hook.event` is a Claude Code hook event in exact case
(`PostToolUse` or `Stop` for verification; a case typo would register a hook that never
fires while every other check agreed). A manifest that drifts fails loudly: declared paths
must exist.

`work_queue` records where the project queues work, per the Work queue section of
[orchestration.md](orchestration.md): `backlog` (`docs/BACKLOG.md`) or `agent-kanban` (the
board in `.agent-kanban/`). Absent means backlog and is not checked, so scaffolds older than
the field keep passing; bootstrap writes it. Once declared, the queue must exist, and a board
must keep the minimal contract the audit and the sweep read, which the board's builders keep
stable across schema versions: `.agent-kanban/board.json` holds `schema`, an integer 1 or
higher; `lanes.in_flight`, an array of card ids (positive integers); and optionally
`lanes.waiting_on_me`, the same. Each id in those lanes has `.agent-kanban/cards/NNNN.json`,
the id zero-padded to four digits (`0012.json`; `12345.json` past 9999), with `id` equal to
the file's id and `branch`, a branch name or null for work with no branch; an In flight card
always has `branch`, and a Waiting on me card may omit it, as a decision card does. The
audit reads those files itself, ignores other fields, and never runs the board's binary.
`init` prints `BOARD_AVAILABLE yes` only when the agent-kanban skill is installed: its
`SKILL.md` is under `.claude/skills/agent-kanban/` in the project or
`~/.claude/skills/agent-kanban/`. Bootstrap offers the board only then.

`knowledge_dir` is the folder holding each specialist's knowledge file; see Specialist
knowledge below. Absent means no knowledge files and is not checked.

`landing` is what the commands in [commands.md](commands.md) read. Required where the Operating model answers
`Committing: authorized` (`LANDING_CONFIG_MISSING`), checked wherever present
(`LANDING_CONFIG_INVALID`):

- `branch` (required): the local branch work lands on; the remote is always `origin`.
- `squash`: `true` where the project requires squash merges; default `false`.
- `worktrees`: `new` (default, `worktrees new` makes them); `isolation` (writers spawn with
  `isolation: "worktree"`, valid only where `Pushing:` is authorized and `branch` is the one
  `refs/remotes/origin/HEAD` names: `LANDING_ISOLATION_INVALID`); or `in-place` (writers take
  turns in the main checkout and land with `land --in-place`).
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

---

## `CLAUDE.md` and `docs/STATUS.md`: shared document checks

Both clients run one implementation of these checks, so their templates and rules live in
one place: [verified-context.md](verified-context.md) holds the Safety defaults, Security
posture, Run and ship, and STATUS templates and exactly what the audit checks in each. Here
the instruction failures start with `CLAUDE_` (`INSTRUCTIONS_` in Codex); see Failure codes
below. The Security section below covers the posture checks.

The audit reads `CLAUDE.md` the way Claude Code loads it, with `@path` imports expanded, so
a `CLAUDE.md` that is `@AGENTS.md` plus Claude-only notes needs no copied sections. Every
instruction check (Safety defaults, Run and ship, Operating model, Security posture, and the
harness command) looks in `CLAUDE.md` and each file it imports, and a failure names the file
and line that holds the content. The import rules follow Claude Code's memory documentation:

- An import is `@` at the start of a line or after whitespace, up to the next unescaped
  space (`\ ` escapes one). A quoted path is not an import. The audit takes the token
  literally, so `@AGENTS.md.` names a file ending in a period; write the import as its own
  token.
- Imports inside inline code, fenced or indented code blocks, and HTML comments are not
  followed.
- A relative path resolves from the importing file. Imports recurse at most four hops from
  `CLAUDE.md`; each file is read once, so a cycle ends.
- Only targets inside the project root are followed. A `~/` home import, an absolute path
  elsewhere, a `..` path that leaves the root, or a link whose real target is outside is
  personal context, not part of the scaffold, and is skipped.
- A missing target, or one that is a folder, is skipped without a failure, as the client
  skips it (`@name` mentions are common prose). The sections it should have carried then
  fail as missing.
- A section may appear in more than one loaded file. Each copy is checked, so a stale
  duplicate fails even when another copy is correct. A section is checked within one file:
  a heading in `CLAUDE.md` whose body sits in an import is an empty section.

The Operating model section ([operating-templates.md](operating-templates.md), The Operating model
section) gets five structural checks, shared by both clients, and nothing more:

- A level-2 `## Operating model` heading exists outside code fences and HTML comments; a
  suffix such as `(main session only)` is fine.
- Inside it, every `Committing:` and `Pushing:` answer, and at least one of each, starts with
  `authorized` or `not authorized` (any case, `authorised` too, emphasis marks ignored, a
  qualifier may follow: `authorized (local only)`). Both may share a line, as in the
  template, or sit on two; bold labels count. The labels are matched in the template's case,
  so prose such as "before committing:" is not an answer. The template's
  `<authorized / not authorized>`, the same words without brackets, and an empty value fail.
- Where a `Committing:` answer is `authorized` (qualified or not), the manifest's `runbooks`
  lists a landing runbook, a path whose file name is `landing.md` in any case
  (`LANDING_RUNBOOK_MISSING` names the answer's line; one listed but absent or blank is
  `FILE_MISSING` or `FILE_EMPTY`). Outside HTML comments, code included, it holds a `land`
  and a `sweep` command, each on one line and run through `<audit>` or a word ending in
  `scaffold-audit` or `scaffold-audit.cmd` (either slash), the `land` one with `--in-place`
  where `landing.worktrees` is `in-place`. Lacking one is `LANDING_RUNBOOK_INCOMPLETE`; an
  undefined `<audit>` is also `RUNBOOK_PLACEHOLDER`. An older template's git steps, a
  `git merge --ff-only` command or a `worktrees` command with `--only`, are
  `LANDING_RUNBOOK_LEGACY`. The push answer is not checked there: `land` reads `Pushing:`.
- Every Work queue line in it (`Work queue:` and the rest of its list item) names the queue
  the manifest's `work_queue` declares, absent meaning backlog: `docs/BACKLOG.md` (either
  slash) for `backlog`, `agent-kanban` for the board. A section with no Work queue line fails;
  an invalid `work_queue` is already `MANIFEST_FIELD` and skips this comparison.
- No line in it still holds one of the template's fill-ins: `<audit>`, `<main branch>`, the
  Session-start hook answer (`<installed and observed / not installed: instruction-only>`,
  which fails on any line holding its opening `<installed` or `<not installed` or its closing
  `instruction-only>`, however it is wrapped), `<area>`, or `Specialists: <name>` (emphasis
  ignored), or an older template's `<harness command>`, its push step's
  `<... / not authorized: skip>`, or `<pushing answer>`. Only these fail. The template's own
  variables (`<short-task>-<model>`, `[<model>]`, `<task>`, `<id>`, `<sha>`,
  `docs/agents/<name>.md`) and any other `<...>` stay valid, and a project with no
  specialists may write its Specialists line as it likes or leave it out.

Whether the answers are the user's, and the rest of the section, stay instruction-only.

---

## `.gitignore`: agent paths

The project root `.gitignore` ignores `.claude/worktrees/`, `.worktrees/`, and `.scratch/`
(the Codex audit requires only the last two). This is not full gitignore semantics: a line
counts when it is the path itself, with or without a leading `/` or `**/` and a trailing `/`,
`/*`, or `/**`, in exact case (`.worktrees`, `/.worktrees`, `.worktrees/`, `**/.worktrees/`).
Blank and `#` lines are skipped, a later `!` line for the same path un-ignores it, and
wildcards are not expanded, so write the path out even when a broader pattern already covers
it. A missing `.gitignore` fails.

---

## `.claude/agents/*.md`: native identity and reporting

Use Markdown with YAML frontmatter containing `name` and `description`, then a body with
ownership, verification, and the reporting contract. Omit `model` and `effort` so the
orchestrator chooses per dispatch: the Agent tool's per-invocation `model` overrides the
frontmatter, which overrides `CLAUDE_CODE_SUBAGENT_MODEL`, which falls back to the main
session's model. Claude Code's default posture is to spawn subagents only when asked, so the
`## Operating model` section in `CLAUDE.md` must state delegation as a standing instruction
(see [orchestration.md](orchestration.md)). Run dispatched agents in the background so the
main session stays free for the user; confirm the installed client does this before relying
on it. Read-only agents spawn without isolation. For a writer, `isolation: "worktree"` (the
manifest's `landing.worktrees`) makes a `worktree-agent-<id>` branch from origin's default
branch under `.claude/worktrees/`, deletes it when the agent changed nothing, and sets the
agent's working directory there, the strongest guard against editing the main checkout.
Check
[current Claude subagent documentation](https://code.claude.com/docs/en/sub-agents)
when writing a native definition; structural audit success does not prove discovery.

Specialists read the same root instructions as the orchestrator, delegation rule included,
so every definition carries the no-re-delegation line and the `Did NOT do/check:` field, as
in the example under Specialist knowledge. The audit checks only the second; the
no-re-delegation scenario in [evaluation.md](evaluation.md) covers the first.

Checked: every `.md` file (any case) directly in `.claude/agents/` has a closed YAML
frontmatter mapping with nonempty string `name` and `description` fields. Duplicate YAML
keys and duplicate native names fail; a name may not contain the reserved `:` separator.
Quoted and multiline descriptions and optional client settings are accepted. Its visible
Markdown body must contain `Did NOT do/check`; text only in frontmatter, comments, or fenced
examples does not count. Other file extensions there are notes, not specialists. The field
matters because an agent reports what it did and stays silent about what it skipped.

These checks catch malformed definitions; they cannot prove the client discovered one, or
how it ranks against managed, user, or plugin agents. Before relying on a specialist, check
the client's loaded definitions and the effective instructions (`.claude/CLAUDE.md`, home
imports, nested files) where work happens.

Zero specialists is valid when no distinct domain needs one. Tier `full` still requires
a security reviewer. Do not generate an unused role just to satisfy the audit.

---

## Specialist knowledge

Each specialist's knowledge file is `<knowledge_dir>/<native name>.md`. Its format, checks,
and knowledge report are shared by both clients and specified in
[verified-context.md](verified-context.md) under Specialist knowledge files; the policy is in
[orchestration.md](orchestration.md) under Specialists.

For Claude Code, the manifest's `knowledge_dir` sits in `.claude/scaffold.json`, and the
wiring goes in the definition's Markdown body, which is the agent's system prompt, so it reads
its file on every dispatch with no hook:

```markdown
---
name: recorder
description: Owns the recording service and audio capture. Use for work under app/recording.
---

Before any work, read your knowledge file, `docs/agents/recorder.md`: your area's map,
invariants, landmines, and check. Where it and the code disagree, trust the code and say so.

Do the work in your brief yourself. Do not spawn subagents, teammates, or forks unless the
brief explicitly allows it; the Operating model's delegation rules apply only to the main
session.

## Reporting contract

- **Learned:** what this task taught about your area that the knowledge file lacks or gets
  wrong (a landmine, an invariant, a moved file), one line each with its evidence; or
  "nothing new".
- **Did NOT do/check:** the part you skipped, could not verify, or assumed. Required, and
  "nothing" is an answer you have to defend.
```

Text only in frontmatter, comments, or fenced examples does not wire it. The report:
`.claude/scaffold-audit/scaffold-audit knowledge`; `sweep` includes it.

---

## The hook (only when requested)

Wiring (event choice, no-op path, re-entry, caching) is in [hooks.md](hooks.md). The audit
checks only that it is real:

- the manifest's `hook.script` exists and is not empty;
- `.claude/settings.json` parses, and registers a command for `hook.event` that references
  that script path as a whole token (`hook.ps1.bak` does not count), slashes either way;
- a `PostToolUse` registration has a non-empty `matcher` (no matcher means it runs after every
  tool call, which is how hooks get deleted);
- the hook script mentions the harness entrypoint by filename, **or** carries
  `harness_command` as a whole command, so firing it verifies something. The second form is
  for harnesses behind a package script (`npm run verify`, `make verify`), where the
  entrypoint is a manifest the hook never names. Comment lines and `<# #>` blocks are
  stripped first, the match ignores case, whitespace and PowerShell backtick continuations,
  and `npm run verify:quick` does not satisfy `npm run verify`;
- a `Stop` hook script contains `stop_hook_active` as a whole word in executable code, not
  in a comment: the re-entry guard. The entrypoint-filename match is whole-token too
  (`reverify.pyc` does not satisfy `verify.py`).

It cannot tell you a requested hook has ever fired. Verify it with an
observed run; one that does not fire is usually a session that started before the registration
existed, not a broken script.

---

## Security

The decision is executable. Checked, by tier:

- **Every tier:** `## Security posture` exists in CLAUDE.md at level 2 with a `Tier:` line
  naming `none`, `light` or `full` (bold or plain; fenced or commented text does not count),
  and it agrees with `security.tier` in the manifest. For `none`, the Tier line carries at
  least 20 characters of reason after the tier word, not counting `<...>` tokens: opting out
  is a decision with a why. A Tier line still reading the template's `Tier: <tier>` names
  no tier and fails as `SECURITY_POSTURE_MISSING`, with a message saying so. At any tier, a
  Tier line that names one but still holds the template's `<reason>`, `<human>`, `<date>`,
  the trigger's `Raises to <tier>`, or `<event>` fails as `SECURITY_NO_REASON`.
- **`light` and `full`:** `### Security surface` exists inside Current verified state and
  holds at least one Fact block, each shaped like a Verified fact; `security.runbook` exists,
  is not empty, and contains `security.command` as a whole command.
- **`full`:** a specialist whose native `name` contains `security` (case-insensitive) exists in `.claude/agents/`
  (and, like every specialist, carries `Did NOT do/check`).

The reviewer's filename may differ from its native name. This checks identity and reporting
structure; runtime discovery and actual review work still need separate evidence.

It cannot tell whether the command scans the right things, whether the tier is right for
the surface, or whether the threat model is current. What the review does and how the tier
is chosen: [security-review.md](security-review.md).

### The built-in secrets scan

The same binary carries the floor of every review, so `security.command` always has
something to run with nothing installed:

```
.claude/scaffold-audit/scaffold-audit secrets [--root DIR] [--quiet]
git log -p --all | .claude/scaffold-audit/scaffold-audit secrets --stdin
```

It scans text files (binary files, files over 4 MB, and dependency, build and VCS
directories are skipped and counted, as are agents' linked worktrees inside the project and
`.scratch/`, which hold copies and unlanded edits; submodules are still scanned) for these,
redacting every match:

| Code | Finding |
| --- | --- |
| `SECRET_PRIVATE_KEY` | a `-----BEGIN ... PRIVATE KEY-----` header |
| `SECRET_VENDOR_TOKEN` | AWS access key ids, GitHub, Slack, Stripe, Google, `sk-` style, Azure storage keys |
| `SECRET_JWT` | a JSON web token |
| `SECRET_CREDENTIAL_IN_URL` | a URL carrying `user:<literal>@host` |
| `SECRET_ASSIGNMENT` | `password`, `token`, `api_key`, `secret` and kin assigned a 12+ character literal that is not a placeholder |
| `SECRET_ENV_FILE_TRACKED` | a `.env` or `.env.<name>` that git tracks (templates such as `.env.example` are fine); skipped, and said so, without git |

Last line is `SECRETS: PASS` (exit 0) or `SECRETS: FAIL (n findings in m files)` (exit 1).
A line carrying `scaffold-audit:allow-secret` (or `pragma: allowlist secret`, or
`gitleaks:allow`) is a documented exception. The scan has its own negative and positive
controls inside `scaffold-audit selftest`, with every planted token assembled at run time so
the repository itself scans clean.

---

## Landing and bootstrap commands

The commands, migrating an older scaffold, the worktree sweep, and scratch copies work the same
for both clients: [commands.md](commands.md).

## Harness and runbooks

Checked: `harness_entrypoint` and every path in `runbooks` exist and are non-empty, and at
least one runbook contains `harness_command` as a whole command (whitespace- and
case-insensitive, both slash styles, not merely as the prefix of a longer command). A harness
command that lives only in an agent's memory fails the fresh-clone requirement.
No runbook line may still hold one of the template fill-ins listed under the Operating model
checks (`<audit>`; `<main branch>` wherever it stands, `--main <main branch>` included; and
an older template's `<harness command>`, `<... / not authorized: skip>`, and
`<pushing answer>`), in code or prose; HTML comments do not count. Command variables such
as `<branch>`, `<task>`, `<name>`, `<section>`, `<line>`, and `<worktree>` stay valid.
Where committing is authorized, one runbook is the landing runbook (see the five Operating
model checks).
Commands hidden in HTML comments do not count in instructions or verification/security
runbooks. Inline and fenced code commands remain valid; comment markers inside code are literal.

---

## Failure codes

| Code | Meaning |
| --- | --- |
| `MANIFEST_MISSING` / `MANIFEST_INVALID` / `MANIFEST_FIELD` | no manifest, unparseable, or a required field missing |
| `CLAUDE_MISSING` / `CLAUDE_SAFETY_SECTION` / `CLAUDE_SAFETY_DEFAULT` | CLAUDE.md absent, no Safety defaults section, or an SD missing or textless |
| `CLAUDE_RUN_AND_SHIP_MISSING` / `CLAUDE_RUN_AND_SHIP_EMPTY` | CLAUDE.md has no Run and ship section, or it is empty |
| `CLAUDE_RUN_AND_SHIP_PLACEHOLDER` | a Run and ship line is still exactly one of the template's lines (spacing and emphasis ignored) while others were filled |
| `CLAUDE_OPERATING_MODEL_MISSING` / `CLAUDE_OPERATING_MODEL_AUTHORIZATION` / `CLAUDE_OPERATING_MODEL_WORK_QUEUE` | CLAUDE.md has no Operating model section, a `Committing:` or `Pushing:` answer is missing or not `authorized` / `not authorized` (an answer wrapped onto indented continuation lines reads as one line), or its Work queue line is missing or does not name the manifest's queue |
| `CLAUDE_OPERATING_MODEL_PLACEHOLDER` | a line of the Operating model still holds a template fill-in (listed in the five Operating model checks above) |
| `GITIGNORE_AGENT_PATHS` | `.claude/worktrees/`, `.worktrees/`, or `.scratch/` is not ignored. Where the project root holds `.git` and git runs, `git check-ignore --no-index` decides, so `.git/info/exclude`, a global excludes file, and any pattern count; otherwise the root `.gitignore` must list each path as the `.gitignore` section describes |
| `STATUS_MISSING` | STATUS.md absent |
| `STATUS_CURRENT_STATE_HEADING` / `STATUS_CURRENT_STATE_MUTABLE` | no Current verified state, or not marked mutable |
| `STATUS_SESSION_LOG` | chronological/session-log content outside the corrections log |
| `STATUS_BASELINE_MISSING` / `STATUS_BASELINE_MISPLACED` / `STATUS_BASELINE_EMPTY` | Phase 0 baseline absent, outside current state, or empty |
| `STATUS_BLIND_SPOTS_MISSING` / `STATUS_BLIND_SPOTS_MISPLACED` / `STATUS_BLIND_SPOTS_EMPTY` | Blind spots absent, outside current state, or empty |
| `STATUS_CORRECTIONS_MISSING` / `STATUS_CORRECTIONS_APPEND_ONLY` / `STATUS_CORRECTION_ENTRY_SHAPE` | no corrections log, not marked append-only, or a malformed entry |
| `STATUS_FACTS_MISSING` / `STATUS_FACTS_MISPLACED` / `STATUS_FACTS_EMPTY` / `STATUS_FACTS_PROSE` | Verified facts absent, misplaced, empty, or carrying prose claims |
| `STATUS_FACT_SHAPE` / `STATUS_FACT_EVIDENCE_NOT_COMMAND` | a fact missing a field or holding only a `<...>` placeholder in one, or evidence that is copied output or a placeholder rather than a check |
| `STATUS_TEMPLATE_PLACEHOLDER` | a STATUS line outside comments and fences is still exactly one of the template's `<...>` lines (such as `Verified: <a commit or date, when useful>`), in a subsection not already reported empty and not a fact's `Fact:`, `Evidence:`, or `Result:` line, which the fact checks report |
| `HOOK_SCRIPT_MISSING` / `HOOK_SCRIPT_EMPTY` / `HOOK_NOT_CONFIGURED` / `HOOK_SETTINGS_INVALID` / `HOOK_NOT_REGISTERED` / `HOOK_NO_MATCHER` / `HOOK_NO_HARNESS` / `HOOK_NO_REENTRY_GUARD` | the hook is absent, unwired, unscoped, verifies nothing, or can re-enter |
| `SPECIALIST_NO_OMISSIONS` | a specialist lacks the omissions field |
| `SPECIALIST_FRONTMATTER` / `SPECIALIST_FIELD` / `SPECIALIST_DUPLICATE` | a specialist has invalid YAML frontmatter, missing/invalid native identity fields, or a duplicate native name |
| `INSTRUCTIONS_NO_HARNESS` | CLAUDE.md lacks the complete harness command |
| `FILE_MISSING` / `FILE_EMPTY` / `RUNBOOK_NO_HARNESS` | a required scaffold file is absent or empty, or no runbook carries the harness command |
| `RUNBOOK_PLACEHOLDER` | a line of a manifest runbook still holds a template fill-in (listed under Harness and runbooks) |
| `AUDIT_NOT_EXECUTABLE` | in a git repository, the committed `.claude/scaffold-audit/scaffold-audit`, a linux or darwin binary in its `bin/`, or the board launcher `.agent-kanban/agent-kanban` has index mode 100644; the landing owner's `scaffold-commit` fixes it |
| `LANDING_RUNBOOK_MISSING` | the Operating model answers `Committing: authorized` but no manifest runbook is named `landing.md` (not reported when the runbooks list holds no path, already `MANIFEST_FIELD`) |
| `LANDING_RUNBOOK_INCOMPLETE` / `LANDING_RUNBOOK_LEGACY` | with `Committing: authorized`, a listed landing runbook lacks its `land` or `sweep` line, or still holds an older template's git steps (see the Operating model checks) |
| `LANDING_CONFIG_MISSING` / `LANDING_CONFIG_INVALID` / `LANDING_ISOLATION_INVALID` | with `Committing: authorized`, no `landing` object; a bad `landing` field; or `isolation` where it is not valid (see the manifest) |
| `SECURITY_POSTURE_MISSING` / `SECURITY_TIER_MISMATCH` / `SECURITY_NO_REASON` | CLAUDE.md lacks a Security posture with a Tier line naming a tier, it disagrees with the manifest, or the Tier line lacks a reason or keeps a template fill-in (see Security) |
| `SECURITY_SURFACE_MISSING` / `SECURITY_SURFACE_EMPTY` | tier light or full without a Security surface inside current state, or one with no Fact blocks |
| `SECURITY_RUNBOOK_NO_COMMAND` / `SECURITY_SPECIALIST_MISSING` | the security runbook does not carry the security command, or tier full has no security specialist |
| `WORK_QUEUE_MISSING` / `WORK_QUEUE_INVALID` | the declared work queue's file (`docs/BACKLOG.md` or `.agent-kanban/board.json`) is absent, or the board breaks the minimal contract the sweep reads (a bad `work_queue` value is `MANIFEST_FIELD`) |
| `KNOWLEDGE_MISSING` / `KNOWLEDGE_NOT_WIRED` | the declared knowledge folder is absent, a specialist has no knowledge file, or its definition does not name the file or ask for `Learned:` |
| `KNOWLEDGE_OWNS` / `KNOWLEDGE_SECTION` / `KNOWLEDGE_EMPTY` / `KNOWLEDGE_TOO_LONG` | a knowledge file has no valid `Owns:` line, lacks a required section, has an empty Map or a Verify without a command, or is over 150 lines or 12,000 bytes |
