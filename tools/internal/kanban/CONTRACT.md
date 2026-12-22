# agent-kanban contract

Status: v1 contract, written 2026-10-02. Every agent-kanban builder codes against this file.
The design (`docs/agent-kanban-design.md`) says what and why; this file says exactly how. Where
they differ this file wins, and every difference is listed in section 13 with its reason.

Owners:

| Part | Package or path | Owns |
|---|---|---|
| Store | `tools/internal/kanban/store` | Files, schemas, lock, resolution, transitions, events log, live state, lease, `check`, `init` |
| Page | `tools/internal/kanban/web` | The embedded HTML/CSS/JS page and cats |
| Launchers | `tools/internal/kanban/launchers` | Contents of `.agent-kanban/agent-kanban` and `.agent-kanban/agent-kanban.cmd` |
| Server and CLI | `tools/cmd/agent-kanban`, `tools/internal/kanban/{server,cli,hooks,autoland}` | HTTP, SSE, CLI parsing and text output, hook ingestion, git poller and synchronous landing, `watch` |
| Card chat | `tools/internal/kanban/chat` | Card agent runs, `runtime/chat/`, applying `card-patch` |

Only the store reads or writes `.agent-kanban/`. Everything else calls the store package
(section 12), including for the runtime files another part owns (chat transcripts, watch
cursors, hook logs), through its runtime helpers. Nothing else opens those files directly, so
the format and the locking stay in one place.

Conventions used throughout:

- Times are UTC, RFC 3339. Committed files use whole seconds (`2026-10-02T14:05:00Z`);
  runtime files and events use milliseconds (`2026-10-02T14:05:00.123Z`).
- A card id is a positive integer. Text form `k12`. File `cards/0012.json` (`%04d`, so
  `12345.json` past 9999). Ids stay below 1000000000.
- Files are UTF-8 without a BOM with LF line endings.
- An actor is who caused a change: `cli`, `ui`, `hook`, `server`, `card-agent`, `git`, or
  `agent`.
- CLI output is ASCII except for user content (titles, notes) and `statusline`'s `·`
  separators (a status line, not a command's output).

## 1. On-disk layout and schemas

```
<project>/
  .gitignore                  gains the line .agent-kanban/runtime/
  .agent-kanban/
    agent-kanban              POSIX launcher, mode 0755            committed
    agent-kanban.cmd          Windows launcher                     committed
    .ignore                   "*": ripgrep-based searches skip the folder committed
    board.json                index: lanes, next id, settings, cats committed
    cards/0001.json ...       one file per card                    committed
    runtime/                  gitignored, created on demand, disposable
      .gitignore              "*", a second guard if the root entry is missing
      board.lock              file lock taken by every write
      server.lock             held by the running server for its whole life
      server.json             port, pid, token of the running server
      events.jsonl            event log, trimmed
      live.json               per-card live state and the agent-to-card map
      orchestrator.json       orchestrator lease
      watch/<session>.json    watch cursors
      stopnotes/<session>.json stop-note cursors (section 8)
      chat/0012.json          card chat session
      chat/0012.jsonl         card chat transcript
      card-agent.md           card agent prompt, written by the chat runner
      card-agent-system.md    card agent system prompt, written by the chat runner
      card-agent-review.md    review mode prompt (section 10), written by the chat runner
      card-agent-review-system.md  review mode system prompt, written by the chat runner
      card-agent-mcp.json     card agent MCP config, written by the chat runner
      card-agent-digest.json  cached project digest (section 10), written by the chat runner
      activity/0012.jsonl     what a card's agents did and said (section 8), capped at 48 KiB
      costs.json              per-day cost totals
      hook-errors.log         recent hook failures, capped at 64 KiB
      autoland.json           main's tip and In flight branches at the last landing check
      usage.json              plan usage limits the clients last reported (section 5.3)
      shown.json              the page address each session was last shown (section 8)
      hooks-raw.jsonl         raw hook payloads, only while AGENT_KANBAN_HOOK_DEBUG=1
```

`runtime/` may be deleted at any time. That loses live state, chat transcripts and watch
cursors, never committed content. A fresh clone has no `runtime/` and no `cards/` (git keeps no
empty folders); the store creates both on demand.

`.ignore` holds `*`. ripgrep, and the search tools built on it, skip every file under a folder
whose `.ignore` matches them, so an agent's first search for its task finds the code rather than
the card that describes it. git does not read `.ignore`: the cards stay tracked and committed.
Checked on Windows with ripgrep 15.1.0 and Claude Code 2.1.289: `rg --hidden <word>` from the
project root and Claude Code's Grep tool skip a card holding the word and still find it in
`src/`; without the file both find the card. Claude Code's Glob tool does not read `.ignore` and
still lists card files (names only). `init` writes it, the schema 1 to 2 migration adds it, and
an existing one is never rewritten.

The worktree sweep's reader below accepts schema 2, 3, and 4 boards unchanged; its self-test
carries a schema 2 board with `start_here` and `.ignore`, and a schema 3 board with a `review`
lane, which holds landed work and stays outside the minimal subset. Schema 4 adds task card keys
(`options`, `recommendation`, `reply`) that the reader ignores.

The worktree sweep and both audits read a minimal subset without running the binary
(`worktrees.ReadCards` in `tools/internal/worktrees/board.go`, and `worktrees.Leftovers`). Keep
it stable; the audits depend on exactly this:

- `board.json`: `schema` (integer, 1 or more), `lanes.in_flight` (array of positive integer
  ids), and `lanes.waiting_on_me`, which the reader treats as optional but which must be an
  array of positive integer ids when present.
- Each In flight card: `id` (equal to its file's number) and `branch` (string or null; the key
  must be present).
- Each Waiting on me card: `id`, and `branch` when present. It may be absent, because decision
  cards never have one.

A worktree whose branch matches the `branch` of a card in In flight or Waiting on me is held
work; any other agent worktree is a leftover. The store always writes `branch` on task cards, so
it meets this by construction. Never change these keys without changing that reader too.

### 1.1 board.json

```json
{
  "schema": 4,
  "next_id": 16,
  "lanes": {
    "ready": [
      12,
      14
    ],
    "in_flight": [
      9
    ],
    "waiting_on_me": [
      7
    ],
    "review": [
      13
    ],
    "done": [
      11,
      10
    ]
  },
  "settings": {
    "card_agent": {
      "client": "auto",
      "model": "fast"
    },
    "notifications_asked": false,
    "cats": {
      "enabled": true,
      "calm": false,
      "sound": false
    },
    "review": true
  },
  "cats": [
    {
      "name": "Miso",
      "coat": "orange",
      "personality": "sleepy"
    }
  ]
}
```

| Key | Type | Rule |
|---|---|---|
| `schema` | int | Board schema version, currently 4 |
| `next_id` | int | Next id to allocate; always greater than every existing card id |
| `lanes.<lane>` | int array | `ready`, `in_flight`, `waiting_on_me`, `review` (schema 3), `done`, in that order. Order within the lane. Ready and Waiting on me: priority, first is top. In flight: start order. Review and Done: newest first |
| `settings.card_agent.client` | string | `auto`, `claude`, or `codex`. `auto` is the client the orchestrator lease holder uses |
| `settings.card_agent.model` | string | `fast` (the cheap default: sonnet on Claude, gpt-6-luna on Codex; new boards), `orchestrator` (the lease holder's model), or a model name passed to the client. Section 10 resolves them |
| `settings.notifications_asked` | bool | The page asked about desktop notifications (v1.1) |
| `settings.cats` | object | `enabled`, `calm`, `sound`, all bools |
| `settings.review` | bool | Landed tasks go to the top of Review instead of Done (section 3). Schema 3; `true` on new and migrated boards |
| `cats[]` | array, at most 3 | `name` (1 to 24 chars), `coat` (`orange`, `gray`, `tuxedo`, `calico`, `black`), `personality` (`sleepy`, `curious`, `zoomies`) |

Each id appears in exactly one lane, once.

### 1.2 Card files

A task card. Every key is always present, in this order:

```json
{
  "schema": 4,
  "id": 12,
  "kind": "task",
  "title": "Add --json flag to export",
  "badges": [
    "draft"
  ],
  "why": "Users want to pipe export output into jq.",
  "goal": "export supports --json with the same fields as the table output.",
  "done_when": [
    "npm test passes with a new --json test"
  ],
  "constraints": [
    {
      "text": "No new runtime deps",
      "source": "AGENTS.md"
    }
  ],
  "scope": [
    "src/export/"
  ],
  "start_here": [
    "src/export/table.go renderTable(): add the --json branch beside it",
    "src/export/table_test.go: copy the \"renders a table\" test"
  ],
  "waits_on": [],
  "ask": null,
  "options": [],
  "recommendation": null,
  "reply": null,
  "agent": null,
  "branch": null,
  "landed": null,
  "outcome": null,
  "reopened_from": null,
  "cost": {
    "tokens": 0,
    "usd": null
  },
  "created": "2026-10-02T14:00:00Z",
  "updated": "2026-10-02T14:05:00Z"
}
```

| Key | Type | Meaning and rules |
|---|---|---|
| `schema` | int | Card schema version, currently 4 |
| `id` | int | Equals the file name's number |
| `kind` | string | `task` or `decision` |
| `title` | string | One line, 1 to 200 characters. Required in every lane |
| `badges` | string array | Stored badges. Only `draft` is ever stored (section 3.3) |
| `why` | string | One line, may be empty. The chat writes a short one |
| `goal` | string | One line. Required once the card leaves draft |
| `done_when` | string array | At least one item once the card leaves draft |
| `constraints` | array of `{text, source}` | `source` is a path or document name; may be empty |
| `scope` | string array | Paths or areas owned by the task |
| `start_here` | string array | Pointers for the agent who does the work: at most 6 items, each one line of at most 200 characters, path and symbol, never a line number (lines move as earlier cards land), like `src/cli.js parseArgs(): add the --version case here`. The card agent fills it from files it read or the digest (section 10); `brief` prints it. Schema 2 |
| `waits_on` | int array | Ids this card waits on; no self, no cycles |
| `ask` | string or null | What the card waits on the user for. Set while in Waiting on me; kept after, as the question answered, while `reply` is set; else null |
| `options` | array of `{id, label, consequence}` | The choices the ask offers, as a decision's (section below): none, or 2 to 6 with ids `a` to `f` assigned in order by `wait-on-me --option`. Only with an ask. Schema 4 |
| `recommendation` | string or null | One of the option ids, only with options. Schema 4 |
| `reply` | object or null | `{option, note, answered}`: the user's answer on the board (`POST /api/cards/{id}/reply`). `option` an option id or null, `note` a one-line note (may be empty, but not with a null option), `answered` the time. Never in Waiting on me; set when the card leaves it by a reply, kept as history through start, land, and drop, and cleared by the next `wait-on-me`. Schema 4 |
| `agent` | object or null | `{label, model, client, started}` from `start` (`client` is `claude` or `codex`); cleared by `requeue`; kept in Done as the record of who did the work |
| `branch` | string or null | The agent's branch, from `start --branch` or `edit --branch` |
| `landed` | string or null | Landing commit sha (7 to 64 hex chars) once on main |
| `outcome` | string or null | `landed` in Review, `landed` or `dropped` in Done, else null |
| `reopened_from` | int or null | The Done card this one reopens |
| `cost` | object | `{tokens, usd}`: int, and number or null. Codex cards keep `usd` null. Up to the card file's last write; views add what waits in `runtime/costs.json` (section 1.4) |
| `created`, `updated` | string | Whole-second UTC |

A decision card. Every key is always present, in this order:

```json
{
  "schema": 4,
  "id": 7,
  "kind": "decision",
  "title": "Which cache backend?",
  "badges": [],
  "why": "The export job re-reads the same rows on every page.",
  "question": "Which cache backend should export use?",
  "options": [
    {
      "id": "a",
      "label": "In-process LRU",
      "consequence": "No new service; cache is lost on restart."
    },
    {
      "id": "b",
      "label": "Redis",
      "consequence": "Shared and persistent; adds a service to run."
    }
  ],
  "recommendation": "a",
  "answer": null,
  "outcome": null,
  "created": "2026-10-02T14:00:00Z",
  "updated": "2026-10-02T14:00:00Z"
}
```

| Key | Type | Meaning and rules |
|---|---|---|
| `question` | string | One line, required |
| `options` | array of `{id, label, consequence}` | 2 to 6 options. `id` is `a` to `f` assigned in order by `decide`; `label` required, `consequence` may be empty |
| `recommendation` | string or null | One of the option ids |
| `answer` | object or null | `{option, note, answered, recorded_in}`. `option` is an option id, `note` the user's optional one-line comment, `answered` the time, `recorded_in` null until the orchestrator records the decision (section 3), then the path it was recorded in |
| `outcome` | string or null | `answered` or `dropped` once in Done |

Decision cards never carry the task-only keys, and task cards never carry the decision-only keys
(`question`, `answer`). `options` and `recommendation` are both kinds' (a task's since schema 4).

Limits: one-line strings at most 2000 characters (title 200), lists at most 50 items, list
items at most 2000 characters (`start_here`: 6 items of 200).

### 1.3 Serialization rules

The store is the only writer, and it always writes the canonical form:

- Keys in the fixed orders above; nested objects in the orders shown.
- Two-space indent, one array item per line, empty arrays as `[]`, trailing newline.
- No HTML escaping (`<`, `>`, `&` stay literal). Non-ASCII stays UTF-8.
- Strings are one line. The store collapses any whitespace run containing a line break into
  one space, turns tabs into spaces, drops other control characters, and trims both ends.
  Multi-line content goes in a list.
- Lists never hold empty strings; the store drops them after trimming.
- Writes are atomic: a temp file in the same folder (`.<name>.tmp-<random>`), fsync, rename
  over the target, retried for up to 1 second when Windows reports the target busy.
- A write transaction writes card files first, `board.json` last, then appends events. A crash
  in between leaves at worst an orphan card file, which `check` reports.

### 1.4 Runtime files

Runtime files are plain JSON written atomically by the store. Readers must tolerate unknown
keys. A runtime file whose `schema` the binary does not know is discarded and recreated.

`server.json` (mode 0600 on POSIX). Written by `serve` after it listens, removed on clean exit:

```json
{
  "schema": 1,
  "pid": 41230,
  "instance": "16 lowercase hex characters",
  "port": 23211,
  "token": "64 lowercase hex characters",
  "url": "http://127.0.0.1:23211/",
  "started": "2026-10-02T14:00:00.000Z",
  "version": "agent-kanban 1.0.0"
}
```

`instance` is new on every server start (section 5.1).

`live.json`. Live state the page and `list` show; never committed:

```json
{
  "schema": 1,
  "cards": {
    "9": {
      "phase": "verifying",
      "note": "unit tests pass; running e2e",
      "note_at": "2026-10-02T14:10:00.000Z",
      "verify": { "status": "pass", "text": "go test ./... ok", "at": "2026-10-02T14:09:00.000Z" },
      "last_activity": "2026-10-02T14:10:03.000Z",
      "stop": { "then": "requeue", "requested": "2026-10-02T14:11:00.000Z" },
      "suggest_ready": false
    },
    "13": {
      "phase": "",
      "note": "",
      "note_at": "",
      "verify": { "status": "pass", "text": "go test ./... ok", "at": "2026-10-02T13:40:00.000Z" },
      "last_activity": "",
      "stop": null,
      "suggest_ready": false,
      "git": { "branch": "agent/k13", "ahead": 2, "files_changed": 3,
               "base": "9f1c...40 hex", "tip": "4c5a...40 hex" }
    }
  },
  "agents": {
    "claude:a1b2c3d4": {
      "client": "claude",
      "agent_id": "a1b2c3d4",
      "session": "6ab1fa96-...",
      "label": "k9-migrate-db-sonnet",
      "agent_type": "general-purpose",
      "model": "sonnet",
      "card": 9,
      "started": "2026-10-02T14:02:00.000Z",
      "last_seen": "2026-10-02T14:10:03.000Z",
      "stopped": null,
      "last_tool": "Bash",
      "last_target": "go test",
      "tokens": 0,
      "said": "The date guard treats an empty string as epoch. Fixing it in src/date.go.",
      "said_at": "2026-10-02T14:09:58.000Z",
      "run_tokens": 182400,
      "tally": { "path": "C:/Users/.../subagents/agent-a1b2c3d4.jsonl", "off": 412873, "sum": 160120,
                 "last_id": "msg_01AB...", "last_in": 22100, "last_out": 180 }
    }
  },
  "last_verify": { "card": 9, "status": "pass", "text": "go test ./... ok", "at": "2026-10-02T14:09:00.000Z" }
}
```

- `cards` is keyed by the decimal id. An entry is removed when its card leaves In flight or is
  deleted, except `suggest_ready`, which lives while the card is a Ready draft, and a Review
  card's entry: a landing into Review keeps the agent's last `verify`, and `git` records what
  the landing brought into main (section 4.2, synchronous landing). Both last while the card
  sits in Review, through server restarts, and go when it leaves (reviewed, send back). Like
  everything in `runtime/` they are never committed; a fresh clone shows Review cards without
  them.
- `phase` is `working`, `verifying`, `landing`, or empty. `stop.then` is `requeue` or `drop`.
- `orchestrator` (absent until first written): the lease holder's session as its hooks see it
  (section 8): `{state, client, session, last_tool, last_target, last_at, since}`, where
  `state` is `working` or `idle` and `since` is when that state began. Offline is never stored:
  readers derive it from the lease.
- `agents` is keyed `<client>:<agent_id>`; `card` is 0 when the agent could not be mapped.
  `last_tool` and `last_target` are what the agent last did (section 8, post-tool-use; empty
  until then), and `tokens` what its transcript said it used at its last stop (section 8,
  subagent-stop; 0 until then). `said` is the agent's latest message as one plain line of at
  most 240 characters, `said_at` that message's transcript time, and `run_tokens` what its
  transcript says it used so far, all read by the hooks while it runs (section 8, agent words and
  running tokens; empty and 0 until then). `run_tokens` is shown, never added to the card's cost:
  `tokens` at the stop is what counts. `tally` (absent until the first read) is how far the hooks
  have read the transcript; it is bookkeeping, and no view or event carries it.
  A card view lists the agents mapped to it that started no earlier than 10 minutes before its
  `agent.started` (dispatch and `start` race). Stopped agents older than 24 hours are dropped on
  the next write.
- `git` on a Review card's entry also holds `base` and `tip` (full shas, absent for a landing
  recorded before they were kept): main's tip before the merge and the landed tip.
- A broken `live.json`, or one with an unknown `schema`, reads as empty and is rewritten.

`usage.json`. Plan usage limits, `{schema: 1, claude?, codex?, codex_checked?}`: `claude` from
`statusline` (section 4.2), `codex` from the main Codex session's rollout (section 8), each in
the shape `GET /api/activity` shows (section 5.3); `codex_checked` is the hooks' once a minute
throttle. Credentials are never read, and no API is called: both come from what the clients
already write.

`orchestrator.json`. The lease (section 11):

```json
{
  "schema": 1,
  "session": "6ab1fa96-f392-44a3-9930-070682f9534c",
  "client": "claude",
  "pid": 51088,
  "acquired": "2026-10-02T14:00:00.000Z",
  "heartbeat": "2026-10-02T14:12:00.000Z",
  "released": null
}
```

`watch/<session>.json`: `{"schema": 1, "session": "...", "last_seq": 1042}`. The file name is
the session id with every character outside `[A-Za-z0-9_-]` replaced by `_`, or `anonymous`.

`chat/NNNN.json`: `{"schema": 1, "card": 12, "client": "claude", "model": "opus",
"session_id": "...", "created": "...", "updated": "...", "turns": 3, "cost": {"tokens": 0,
"usd": null}, "reported": {"usage": {...}, "usd": 0.031}}`. `session_id` is the client's resumable
session or thread id. `model` names the session's usual model: a turn with a `model` override
(think harder) leaves it alone, so the chat header keeps showing the usual one. `reported`
(optional) is the client's own running report for that session after the last turn (section 10,
cost). `mode` (optional) is `"review"` for a review mode session (section 10), absent for one that
shapes the card; a turn in the other mode starts a new session.

`chat/NNNN.jsonl`: one message per line, `{"id": "m7", "at": "...", "to": "card-agent" |
"orchestrator", "role": "user" | "assistant" | "system", "text": "...", "patch": null |
{"applied": ["goal"], "rejected": [{"field": "title", "reason": "..."}]}, "model"?: "...", "cost"?:
{"tokens": 8123, "usd": 0.004}, "send_back"?: "..."}`. Messages to the orchestrator are the chat
on an In flight card. Card agent replies and failures carry `model` (the raw name of the model
that answered, as the client reports it, else the resolved name; absent when the client's default
ran unnamed) and `cost` (that turn's own cost, absent when it reported none). A user line carries
`model` only for a turn sent with an override, exactly as sent: `"orchestrator"` marks a
think-harder ask. A review mode reply carries `send_back` when it suggests one: the note for a
new card, one line (section 10).

`activity/NNNN.jsonl`: what the agents on a card did and said, from the hooks (section 8), one
compact object per line in the order written. The hooks log a message with its transcript time,
which can come before tool lines already written, so readers sort by `at` (a stable sort). Every
kind has `at` and `agent` (the live key):

```json
{"at": "2026-10-02T14:09:41.000Z", "agent": "claude:a1b2c3d4", "kind": "tool", "tool": "Edit", "target": "src/date.go"}
{"at": "2026-10-02T14:09:58.000Z", "agent": "claude:a1b2c3d4", "kind": "said", "text": "The date guard treats an empty string as epoch. Fixing it."}
{"at": "2026-10-02T14:12:03.000Z", "agent": "claude:a1b2c3d4", "kind": "report", "text": "Fixed the guard.\n\n- src/date.go: ...\n\nVERIFY: pass go test ./... ok"}
{"at": "2026-10-02T14:12:03.000Z", "agent": "claude:a1b2c3d4", "kind": "stopped", "tokens": 182511}
```

- `tool`: every tool call of an agent mapped to the card, with `target` as section 8 makes it.
- `said`: each message the agent wrote, one plain line of at most 600 characters.
- `report`: its final message at a stop, lines and markdown kept, at most 4000 characters.
- `stopped`: the stop, with its tokens.
- A message holding a secret (`store.SecretIn`) is never written. Past 48 KiB the file keeps its
  newest half (`AppendRuntime`). It is not removed with its card, as chat transcripts are not;
  `GET /api/cards/{id}/activity` reads it (section 5.3).

`events.jsonl`: section 6. `costs.json`: `{"schema": 1, "days": {"2026-10-02":
{"tokens": 0, "usd": 0}}, "cards": {"12": {"tokens": 95400, "usd": null}}}`. `days` is keyed by
the local date, written by every cost increment. `cards` is each task's cost not yet in its card
file: an increment waits there, and the next write of that card file for another reason (a lane
change, a landing, an edit) adds it to the card's `cost` and drops it here. A cost so never
rewrites a card file by itself, and board files change only when the work does.
Every view, `show`, and `cost.updated` give the whole: the card's `cost` plus what waits. A
deleted or pruned card's waiting cost is dropped.

### 1.5 Schema versions and migration

- `board.json` and every card carry `schema`. The binary knows one current version (4).
- Reading a file with an older schema migrates it in memory through each step N to N+1.
  The first write transaction that sees any older file migrates `board.json` and every card
  file in that one transaction, so a migration is one reviewable diff.
- A file with a newer schema than the binary knows makes every command except `check` fail
  with code `schema` ("written by a newer agent-kanban; update the skill"). Nothing is written,
  so an old binary never drops fields it does not understand.
- Any new committed key bumps the schema, because older binaries reject unknown keys.
- Runtime files carry their own `schema` and are disposable (section 1.4).

Steps so far:

- 1 to 2: task cards gain `start_here: []` after `scope`; decision cards and `board.json` change
  only `schema`. The migrating transaction also writes `.agent-kanban/.ignore` when it is missing.
  Settings are left alone: a 1.0 board keeps `card_agent.model` `orchestrator`.
- 2 to 3: `board.json` gains `lanes.review: []` between `waiting_on_me` and `done`, and
  `settings.review: true` after `cats`, so landed tasks go to Review from then on. Cards in Done
  stay there. Card files change only `schema`.
- 3 to 4: task cards gain `options: []`, `recommendation: null`, and `reply: null` after `ask`,
  so a task waiting on the user can offer choices the page answers with buttons, and keep the
  answer. Decision cards and `board.json` change only `schema`.

### 1.6 Committing board files

The board never commits, pushes, or deletes branches. Whoever lands work (under
project-bootstrap, the landing owner agent, never the orchestrator) commits `.agent-kanban/` by
path, `git commit -- .agent-kanban/`, after each landing and in the session-start sweep, and
only when committing is authorized; otherwise board changes stay uncommitted like any other
edit. A fast-forward merge makes no commit of its own, so the board
change for that landing goes in this separate path-limited commit. `runtime/` is ignored and
never committed. Landing refuses an agent branch that touches `.agent-kanban/`.

## 2. Finding the board, and locking

### 2.1 Main-checkout resolution

Agents work in worktrees holding stale copies of `.agent-kanban/`. Every command resolves the
live board in the main checkout, in this order:

1. `AGENT_KANBAN_ROOT`, if set: the project folder that contains `.agent-kanban/`.
2. Walk up from the start folder (the process cwd, or `--dir`) to the nearest `.git`.
   - `.git` is a folder: that folder is the main checkout's top.
   - `.git` is a file (`gitdir: <G>`): if `<G>/commondir` exists, the common dir is `<G>`
     joined with its contents. If the common dir is named `.git`, the main checkout is its
     parent (a linked worktree). Otherwise run `git -C <start> worktree list --porcelain` and
     take the first `worktree` line. With no `commondir` (a submodule, or `--separate-git-dir`),
     the folder holding the `.git` file is the top.
   - This is what `git rev-parse --git-common-dir` computes, without starting git, so hooks
     stay fast.
3. Map the start folder into the main checkout: the start folder's path relative to its own
   checkout top, joined to the main top. From there walk up through every ancestor looking for
   `.agent-kanban/board.json`. This finds boards in monorepo subfolders.
4. With no `.git` anywhere above, walk up from the start folder for `.agent-kanban/board.json`.
5. Nothing found: error `no_board` ("no board found from <dir>; run agent-kanban init").

`init` uses the same mapping but does not need an existing board: its default target is the
main checkout's top (step 2), or the start folder when there is no git; `--dir` overrides.

### 2.2 Locks

- `runtime/board.lock` serializes every write, and reads that need a consistent snapshot. It
  is an OS advisory lock: `flock(LOCK_EX|LOCK_NB)` on POSIX, `LockFileEx` with
  `LOCKFILE_EXCLUSIVE_LOCK|LOCKFILE_FAIL_IMMEDIATELY` on Windows, polled with backoff
  (2 ms doubling to 50 ms). The OS drops it when a process dies, so a crash never leaves the
  board locked.
- Every writer takes the lock whether or not a server runs: the CLI, the server, and hooks. One
  transaction is: lock, read, change, write, append events, unlock. Holders never do network,
  git, or model calls while holding it.
- Timeouts: 10 s for CLI and server writes, 1 s for hooks. On timeout the error code is
  `lock_timeout`; a hook drops its event and exits 0.
- `runtime/server.lock` is taken non-blocking by `serve` and held for its life, so two `up`
  calls racing can never start two servers. A second `serve` exits 1 naming the running one.

## 3. Lanes, transitions, badges

### 3.1 Transitions

You own priority and content; the workflow owns status. These are the only ways a card moves.
"Lease" means a CLI caller needs the orchestrator lease or no live lease (section 11); the
page and the server are never lease-checked.

| Operation | CLI | HTTP | Allowed from | Result | Lease |
|---|---|---|---|---|---|
| add | `add` | `POST /api/cards` | new | Ready, bottom (`--top`: top) | no |
| decide | `decide` | none | new | Waiting on me, bottom | no |
| mark ready | `ready` | `POST /api/cards/{id}/ready` | Ready task with `draft` | removes `draft`; needs `goal` and `done_when` | no |
| edit | `edit` | `PATCH /api/cards/{id}` | Ready, In flight, Waiting on me | fields change | no |
| reorder | none | `POST /api/cards/{id}/move` | Ready, Waiting on me | new position, same lane | no |
| delete | `delete` | `DELETE /api/cards/{id}` | any | card file removed | if In flight |
| start | `start` | none | Ready task, not draft, not blocked; Waiting on me task | In flight, bottom; sets `agent`, `branch`; clears an unanswered ask (`ask`, `options`, `recommendation`); keeps a `reply` and the question it answered | yes |
| note, phase | `note`, `phase` | none | any (lenient, never fails on lane) | live state | no |
| stop | none | `POST /api/cards/{id}/stop` | In flight | live `stop` request; shows `stopping` | no |
| land | `land --commit` | none | In flight or Waiting on me task | Review, top (Done, top, with `settings.review` off); `landed`, `outcome: landed` | yes |
| record | `land --recorded-in` | none | Done decision with an answer | sets `answer.recorded_in` | no |
| requeue | `requeue` | none | In flight or Waiting on me task | Ready, top; clears `agent`, live state, and an unanswered ask (`ask`, `options`, `recommendation`) | yes if In flight |
| drop | `drop` | none | Ready, In flight, Waiting on me (either kind) | Done, top; `outcome: dropped`; removes `draft` | yes if In flight |
| wait on me | `wait-on-me --reason [--option L [--consequence C]]... [--recommend R]` | none | Ready (not draft) or In flight task; Waiting on me (replaces the question) | Waiting on me, bottom; sets `ask`, `options`, `recommendation`; clears `reply`; keeps `agent` | yes if In flight |
| answer | none | `POST /api/cards/{id}/answer` | Waiting on me decision, unanswered | Done, top; `answer`, `outcome: answered` | no |
| reply | none | `POST /api/cards/{id}/reply` | Waiting on me task | Ready, top; sets `reply`; keeps `ask`, `options`, `recommendation` as the question answered; clears `agent` and live state | no |
| reopen | none | `POST /api/cards/{id}/reopen` | Done task | new draft task at Ready top copying title, why, goal, done_when, constraints, scope, start_here; `reopened_from` | no |
| reviewed | `reviewed <id>` | `POST /api/cards/{id}/reviewed` | Review | Done, top; the card file does not change; its live `verify` and `git` go | no |
| reviewed all | `reviewed --all` | `POST /api/review/reviewed-all` | every card in Review | Done, top, in their Review order | no |
| send back | none | `POST /api/cards/{id}/send-back` | Review | new task at Ready top as reopen makes it, `why` the note (kept when the note is empty), `draft` unless `ready`; the original to Done, top | no |

Anything else fails with code `invalid` and names the card's lane. Leaving In flight clears the
card's `live.json` entry and its stop request.

Review (schema 3) is the user's, and non-blocking: Waiting on me means an agent needs the user;
Review means work is done and the user can look at it, or not. Only landed tasks enter it, and
only while `settings.review` is on; drops and decisions always go straight to Done. The git
poller, synchronous landing, and `land` all land into it. Nothing waits on it: for waits-on,
blocked status, an agent's brief (`Waits on: k3 (done)`, the stop line `is already done`, the
landed-since section), and the summary's counts, a card in Review is landed and done. Review is
never pruned; Done keeps its newest 50.

`start` and `land` also happen without a CLI call. `start` comes from the `subagent-start` hook
(actor `hook`) when a spawn label names a Ready card, and from an agent's own `brief` (actor
`agent`). `land` comes from the git poller (actor `git`, `Store.LandMerged`) when an In flight
card's branch merges into main; it applies only while the card is still In flight on that
branch, so it races a manual `land` safely. None of these actors has a session, so none takes
or checks the lease (sections 4.2, 8 and 11). Deleting a card also removes its id from every
other card's `waits_on`.

Edits: task cards accept `title`, `why`, `goal`, `done_when`, `constraints`, `scope`,
`start_here`, `waits_on`, `branch`, and `ask`, `options`, `recommendation` (setting any of these
three only while in Waiting on me). `reply` is never edited: only `POST /api/cards/{id}/reply` sets
it, and edits to a card that has one keep it. Unanswered decision cards accept `title`, `why`,
`question`, `options`, `recommendation`. Review and Done cards are read-only except `record` and
cost updates; send back is how a card in Review changes. An empty string clears a nullable field
(`ask`, `branch`, `recommendation`).

Dependencies: a `waits_on` id is satisfied when that card is gone (deleted or pruned), in Review,
or in Done with an outcome other than `dropped`. Ids must exist when set, may not be the card itself,
and may not form a cycle.

### 3.2 Stale edits

Edits from the page and from card agents carry the values they were based on:

```json
{ "set": { "goal": "new goal" }, "base": { "goal": "old goal" } }
```

`base` must hold every key in `set`. If any current value differs from its base (compared as
canonical JSON after normalization) the edit is refused with code `stale` and the current card.
Unrelated fields changing in between never conflict. CLI `edit` sends no base: it changes
exactly the fields given, under the lock, and wins.

Every card view also carries `rev`: the first 16 hex characters of the SHA-256 of the card
file's canonical bytes. It changes whenever the committed card changes, so the page can tell
cheaply whether a card changed. Revisions are derived, never stored, so they survive server
restarts, git pulls, and hand edits.

### 3.3 Badges

| Badge | Stored? | Present when |
|---|---|---|
| `draft` | yes | Set on cards created as drafts (page, reopen, `add --draft`); removed by mark ready |
| `blocked` | no, derived | Any `waits_on` id is unsatisfied |
| `verifying` | no, derived | In flight and live `phase` is `verifying` |
| `stopping` | no, derived | In flight with a live stop request |

Views (CLI `--json`, HTTP, events) show the effective list in this order: `draft`, `blocked`,
`verifying`, `stopping`. The orchestrator skips Ready cards that are `draft` or `blocked`;
`start` refuses them. A transaction that changes a dependency's lane emits `card.updated`
(cause `blocked` or `unblocked`) for each card whose effective badges changed.

### 3.4 Card view

Every API response, `--json` output, and event that describes a card uses this view: the card's
stored keys, with `badges` replaced by the effective list, plus:

```json
{
  "lane": "in_flight",
  "index": 0,
  "rev": "3f9a1c2b7d4e5a60",
  "blocked_by": [],
  "live": {
    "phase": "verifying",
    "note": "unit tests pass; running e2e",
    "note_at": "2026-10-02T14:10:00.000Z",
    "verify": { "status": "pass", "text": "go test ./... ok", "at": "2026-10-02T14:09:00.000Z" },
    "last_activity": "2026-10-02T14:10:03.000Z",
    "stale": false,
    "stop": null,
    "suggest_ready": false,
    "agents": [
      { "key": "claude:a1b2c3d4", "label": "k9-migrate-db-sonnet", "agent_type": "general-purpose",
        "model": "sonnet", "started": "2026-10-02T14:02:00.000Z", "stopped": null,
        "last_tool": "Edit", "last_target": "src/db/conn.go", "last_seen": "2026-10-02T14:10:03.000Z", "tokens": 0,
        "said": "Pool size comes from the config now; running the tests.", "said_at": "2026-10-02T14:09:58.000Z",
        "run_tokens": 182400 }
    ]
  }
}
```

`live` is always an object; its fields are empty strings, null, false, or `[]` when unknown. A
Review card's `live` holds only `verify`, the result its agent last reported before landing.
`stale` is true for an In flight card whose latest activity (note, phase, hook event, git change,
or `agent.started`) is more than 10 minutes old.

## 4. CLI

`agent-kanban <command> [args]`, run through the project launcher
`.agent-kanban/agent-kanban` (`.agent-kanban\agent-kanban.cmd` from PowerShell or cmd).
`--help` on the binary and on each command is the reference.

Global flags, accepted by every command:

| Flag | Meaning |
|---|---|
| `--json` | Machine output on stdout: a card view, a board view, or `{"ok": true}`. Errors also go to stdout as `{"error": {"code", "message"}}` |
| `--dir <path>` | Resolve the board from this folder instead of the cwd |
| `--no-server` | Do not auto-start the server. Also `AGENT_KANBAN_NO_SERVER=1` |

Auto-start: every command except `init`, `hook` (other than `session-start`), `statusline`,
`check`, `down`, `serve`, and `--help` makes sure a server is running. It reads `runtime/server.json`, calls
`GET /api/health` with a 300 ms timeout, and on failure spawns `agent-kanban serve --detach`
detached (Windows: `CREATE_NO_WINDOW|CREATE_NEW_PROCESS_GROUP`, trying `CREATE_BREAKAWAY_FROM_JOB`
as well first and falling back without it; POSIX: new session, stdio to the null device), which
starts the server the same way and exits at once. It does not wait for it, except `up`. Every
command then writes through the store directly; the server sees the change through the event log.

The extra hop is what keeps the server alive. Clients kill a stopped or timed-out command with its
whole process tree, found by parent pid: Claude Code stopping the Monitor task that runs `watch
--for 29m`, or a hook or Bash call cut off at its timeout. A server spawned straight from a
command that is still running is in that tree, and died with it: measured on Windows, a server
started by a background `watch` was killed when the task was stopped, and the next command
started another on a new port with a new token, which left the open tab dead.
Through `serve --detach` the server's parent has already exited, so no tree reaches it.

Session identity (for the lease and `watch`), first found wins:

1. `AGENT_KANBAN_SESSION` (client from `AGENT_KANBAN_CLIENT`, pid from `AGENT_KANBAN_PID`).
2. `CLAUDE_CODE_SESSION_ID`, client `claude`, pid from `CLAUDE_PID`. Observed in Claude Code
   2.1.288 shells; subagents share their session's id, which is what the lease wants.
3. `CODEX_THREAD_ID`, client `codex`, pid 0. Observed: it equals the hook payload's
   `session_id`. A Codex subagent's shell has its own thread id, so its CLI calls are a
   different session; that is harmless, since `note` and `phase` never need the lease.
4. None: anonymous. Anonymous callers never hold the lease and are never blocked by it; they
   get a one-line stderr notice when another session holds it.

### 4.1 Exit codes

| Code | Name | When |
|---|---|---|
| 0 | ok | Success; `check` found no failures |
| 1 | error | Unexpected I/O or internal error; `check` found failures |
| 2 | usage | Bad flags or arguments; `bad_request` |
| 3 | not_found | No such card |
| 4 | no_board | No board found (section 2.1) |
| 5 | lease_held | Another live session holds the orchestrator lease |
| 6 | invalid | Transition not allowed, or a field failed validation |
| 7 | stale | Edit base did not match (HTTP only in practice) |
| 8 | lock_timeout | Could not take `board.lock` in time |
| 9 | schema | A file has a newer schema than this binary |

Errors print `agent-kanban: <message>` on stderr, one line, saying what to do next.

### 4.2 Commands

`init [--dir D] [--template bootstrap]`
: Creates the layout of section 1 (board, `cards/`, `runtime/` with its `.gitignore`), both
  launchers (contents from `tools/internal/kanban/launchers`), `.agent-kanban/.ignore` holding a
  single `*` (ripgrep, and Claude's Grep and Codex's `rg` built on it, then skip the card files,
  so an agent's search for its task finds the code; Claude's Glob still lists them, and git
  ignores the file, so cards stay committed), and appends
  `.agent-kanban/runtime/` to `<project>/.gitignore` unless an equivalent line exists
  (`.agent-kanban/runtime`, `/.agent-kanban/runtime/`, or with a trailing `*`); it keeps the
  file's line endings. Seeds one cat chosen by hashing the project folder name. Idempotent: on
  an existing board it touches only launchers that differ, and writes `.ignore` when it is
  missing. Prints one line per path: `created .agent-kanban/board.json`,
  `created .agent-kanban/.ignore`, `updated .agent-kanban/agent-kanban`, `appended .gitignore`,
  then `board ready: <root>`. `--template bootstrap` is v1.1 and exits 2 in v1.
  Commit `.agent-kanban/` after init (`runtime/` stays ignored). Agent worktrees are created from
  committed history, and subagent hooks and briefs run the launcher from the worktree, so an
  uncommitted board leaves every subagent's `.agent-kanban/agent-kanban` missing (exit 127).

`up [--open | --no-open] [--print-url]`
: Starts the server if needed and waits up to 3 s for `/api/health`. Opens the default browser
  at `<url>#token=<token>` unless a tab is connected (section 6.3) or `--no-open`; `--open` always
  opens one. Prints
  `board: http://127.0.0.1:<port>/` (with `--print-url`, the tokenized URL). Exit 1 if the
  server did not come up. `up` ignores `--no-server` and `AGENT_KANBAN_NO_SERVER`.

`down`
: `POST /api/shutdown`, waits up to 3 s. Prints `stopped` or `not running`; exit 0 either way.

`serve [--port N] [--open] [--detach]`
: Runs the server in the foreground (section 5). Without `--port` it takes the project's stable
  port (section 5.1); `--port 0` takes any free port. `--detach` starts that server as a detached
  process and returns at once, printing nothing (what the auto-start runs, section 4).

`list [--lane L] [--all]`
: Compact board. Review and Done show the newest 5 unless `--all`. Lanes print in order, even
  when empty:

```
board: myproject | orchestrator: this session | server: up
ready (4)
  k12 Add --json flag to export [draft]
  k14 Fix flaky login test [blocked by k12]
  k15 Rename config loader
  k16 Desktop notifications [answered: a (Allow) note: "only on this machine"]
in_flight (1)
  k9 Migrate DB layer | sonnet | 12m | verifying | stale | stop: requeue | "unit tests pass"
waiting_on_me (2)
  k7 Which cache backend? [decision] rec: a (In-process LRU)
  k8 Confirm API rename | ask: which name do you prefer | options: a) /v2/exports, b) /v2/export-jobs | rec: a (/v2/exports)
review (1)
  k13 Add --csv flag to export | landed 4e5f6a7
done (11, newest 5)
  k11 Update README | landed a1b2c3d
  k10 Cache backend | answered b (Redis) | not recorded
```

  `orchestrator:` is `this session`, `other session (<client>, <age>)`, or `none`. In flight
  lines show model, elapsed since `agent.started`, phase, `stale` when stale, the stop request,
  and the latest note (quoted, cut to 80 characters). Waiting tasks with options list them and
  the recommendation; a Ready task the user answered on the board shows `[answered: ...]`, its
  reply as `show` prints it. Done decisions without `recorded_in`
  show `not recorded`. `--json` prints the board view (section 5.3).

`list --summary [--client claude|codex]`
: The orchestrator's summary, the same text the `session-start` hook injects (section 8), for
  clients without hooks. It reads only files (no network, no waiting for the server) and stays
  small, ideally under 1 KiB:

```
This is the current board; no `list` needed. Merging a card's branch into main lands it; no `land` needed.
Board: 4 ready (2 to dispatch, 1 draft, 1 blocked), 1 in flight, 2 waiting on me, 1 done.
Dispatch top first with the Agent tool: name = the label with <model> filled in (lowercase, - for other chars), description "[<model>] <task>", prompt "You work card k<id>. Your brief is in context; if missing, run `.agent-kanban/agent-kanban brief <id> --model <model>` (Bash tool)."
  k1 Add --json flag to export: k1-add-json-flag-<model>
  k3 Rename config loader: k3-rename-config-loader-<model>
Blocked until what they wait on merges:
  k4 Blocked one (after k3): k4-blocked-one-<model>
In flight: k5 Migrate DB layer (k5-migrate-db-layer-sonnet, 12m, verifying, stop: requeue, verify pass)
Waiting on me: k6 Which cache backend? [decision]; k7 Confirm API rename (ask: which name do you prefer)
Answered, not recorded: k8 Cache backend: b (Redis)
Record each where it belongs, then `land <id> --recorded-in <path>`.
```

  - The first line is always the same. It says plainly that no `list` is needed and that merging
    lands a card: measured orchestrators with the summary in context still ran `list --summary`
    (7 of 8), and all ran `land` after a plain merge, racing the auto-land below.
  - The counts line follows; Ready breaks down into dispatchable, `draft`, and `blocked`, each
    part left out at 0. An empty board prints only these two lines. The done count includes
    Review, followed by ` (N in review)` when Review holds any (`3 done (2 in review)`): landed
    work the user may look at, nothing for the orchestrator to do, so only a count.
  - When another live session holds the lease, a line between them says so: `Another session
    (<client>) is the orchestrator: read and add cards here, but do not dispatch.`
  - With dispatchable or blocked cards, one line gives the spawn template (the section 9.1 prompt
    with `<id>` for the id; Codex: `spawn_agent`, `task_name`, `fork_turns "none"`, `model`,
    `message`, and the Windows `.cmd` launcher), then the top 5 dispatchable in lane order as
    `  k<id> <title>: <label>`, the label with the `<model>` placeholder (section 9.1), and
    `  and N more (run list)` past 5.
  - Blocked Ready cards (not drafts) follow under `Blocked until what they wait on is merged:`,
    the top 3 in lane order as `  k<id> <title> (after k3, k4): <label>`, where the ids are the
    unmet waits-on, and `  and N more (run list)` past 3. So once the orchestrator merges a card
    that unblocks one, it already has the label and needs no `list`. Spawning it right after the
    merge is safe: the hooks land a merged card it waits on first (section 8, auto-start). Each
    blocked card costs one line (about 50 bytes for a short title), at most 4 lines with the
    header.
  - A task waiting on the user with options shows `(ask: <question>; N options)`. A Ready task
    the user answered on the board (section 5.3, reply) is listed under `Answered on the board:` as
    `k25 answered: <label>`, `k25 answered: "<note>"`, or `k25 answered: <label>, note "<note>"`,
    until it is started; its brief carries the answer, so it is dispatched as usual.
  - `In flight:`, `Waiting on me:`, `Answered on the board:`, and `Answered, not recorded:` lines
    appear only when they have items, at most 5 each (`; and N more (run list)`). In flight items
    show the agent label, elapsed time, phase, `stale`, `stop: <then>`, and `verify <status>` when
    known. Titles and asks are cut to 60 characters.
  - The client defaults as for `brief`. It also starts the session's watch cursor (section 7) at
    the snapshot it shows when the session has none. `--json` prints `{"summary": "<text>"}`;
    `--lane`, `--all` and a `--client` without `--summary` are usage errors.

`show <id>`
: One card:

```
k12 Add --json flag to export
lane: ready | kind: task | badges: draft | rev: 3f9a1c2b7d4e5a60
why: Users want to pipe export output into jq.
goal: export supports --json with the same fields as the table output.
done when:
  - npm test passes with a new --json test
constraints:
  - No new runtime deps (AGENTS.md)
scope:
  - src/export/
waits on: none
branch: none | landed: none | cost: 0 tokens
created: 2026-10-02T14:00:00Z | updated: 2026-10-02T14:05:00Z
```

  A `start here:` list follows `scope:` when the card has `start_here`. In flight cards add
  `agent:`, `phase:`, `note:`, `verify:` lines and up to five unread orchestrator messages: user
  messages to the orchestrator (`chat.message` events in the log) since the card's latest note. Decisions print `question:`, one `  a) label: consequence` line per
  option, `recommendation:`, `answer:`. A task with an ask prints `ask:`, and with options the
  same option lines and `recommendation:` under it; a task with a reply prints `reply: a (Allow)
  note: "<note>"` (or the note alone).

`add --title T [--why W] [--goal G] [--done-when X]... [--constraint C [--source S]]... [--scope P]... [--start-here S]... [--waits-on N]... [--draft] [--top]`
: Creates a task in Ready. `--source` flags belong to the run of `--constraint` flags before
  them (other flags between do not matter) and pair with it in order: `--constraint A
  --constraint B --source SA --source SB` gives A SA and B SB. Fewer sources than constraints go
  to the last ones, so a source right after its constraint is always its own; more is a usage
  error. Without `--draft` the card must have a goal and at least one done-when.
  `--start-here` fills `start_here`, within the store's limits (6 items, 200 characters each).
  Prints `k15 added to ready` (`(draft)` appended for drafts).

  Terse cards: every brief and summary carries the card, so long fields cost tokens on every
  read. `add`, and `edit` for the fields it changes, warn on stderr when a field (an item, for
  lists) is over 160 characters or `done_when` has more than 4 items, and save anyway: `agent-kanban:
  k12 saved, but it is long (why 240 chars, done_when 6 items). Every brief carries it: keep
  fields under 160 characters and done_when to 4 items.`

`edit <id> [--title] [--why] [--goal] [--done-when X]... [--constraint C [--source S]]... [--scope P]... [--start-here S]... [--waits-on N]... [--ask A] [--branch B] [--clear FIELD]...`
: Changes only the fields given. A repeated list flag replaces that whole list. `--clear`
  empties a list or nulls a nullable field. Prints `k12 updated: goal, scope`. `--ask` changes
  only a card waiting on you; elsewhere it fails with `invalid`, naming `wait-on-me <id> --reason
  "<what you need>"`, which moves the card there with its ask. `--option`, `--consequence`, and
  `--recommend` set a waiting task's options as they set an open decision's; on a task elsewhere
  they fail with `invalid` the same way.

`ready <id>`: prints `k12 ready`. `delete <id>`: prints `k12 deleted`.

`decide --question Q --option LABEL [--consequence C] --option LABEL ... [--recommend ID|NUMBER|LABEL] [--title T] [--why W]`
: Posts a decision to Waiting on me. Options get ids `a`, `b`, ... in order. `--recommend` takes
  an id, an option's number counting from 1 (`2` is `b`), or a label; a label that is itself a
  number wins over the count. `--consequence` attaches to the option before it. Title defaults to the question. Prints `k16 waiting on you`.

`brief <id> [--dispatch] [--model M] [--client claude|codex]`
: Prints the agent's brief, or with `--dispatch` the orchestrator's spawn line (section 9).
  `--dispatch` and `--json` are read-only. The agent form also starts a Ready task that is not
  blocked, its fallback start (section 9.2).

`start <id> --agent <label> --model <m> [--branch <b>] [--client claude|codex]`
: Moves to In flight and registers the agent. Client defaults to the session identity's
  client, else `claude`. Prints `k12 started: k12-add-json-flag-sonnet (sonnet)`. The
  `pre-tool-use` and `subagent-start` hooks do this when an agent spawns with the card's label
  (section 8), so it is for troubleshooting only: an orchestrator never needs it, because the hooks or the agent
  form of `brief` (section 9) start every card. On a card already In flight under the same
  `--agent` label it changes nothing and prints the same line, exit 0; under another label it
  still fails with `invalid`.

`note <id> "<text>" [--verify pass|fail]`
: One-line progress; counts as activity. With `--verify` it is a verify result (event
  `verify.result`) and becomes the header's last verify. Prints nothing on success, so agents
  spend no tokens reading it. Agents no longer need it: the `subagent-stop` hook records the
  `VERIFY:` line that ends their final report the same way (section 8).

`phase <id> working|verifying|landing`: prints nothing on success.

`land <id> --commit <sha>` (task) or `land <id> --recorded-in <path>` (answered decision)
: Prints `k12 landed a1b2c3d` or `k7 recorded in docs/STATUS.md`. The card goes to Review
  (Done with `settings.review` off). On a task already in Review or Done
  with outcome `landed` (the git poller got there first, below) it prints `k12 already landed
  <sha>`, keeps the recorded commit, and exits 0.

  On an In flight task the poller would land anyway (its branch passes every auto-land check
  below, read from git at once), `land` does what the poller would: it lands the card with the
  branch tip, whatever `--commit` names (which must still be a sha), as `LandMerged` under the
  caller's actor and lease, and prints one line, `k12 landed a1b2c3d, the tip of its merged
  branch agent/k12 (merging lands a card; no land needed)`. So a `land` that races the poller
  records the same commit whichever wins. It judges as synchronous landing does (below,
  `autoland.Tip`); when that cannot tell, or the branch touches `.agent-kanban/`, `land` records
  the commit given, as before. Its git calls share a 2 s bound.

  Auto-land. The server's git poller lands an In flight task by itself, as `land --commit`
  would, with actor `git` (no session), once its branch is fully merged into the main branch
  (origin's HEAD branch, else `main`, else `master`):
  - The branch tip is an ancestor of main's tip (`rev-list --count <main>..<tip>` is 0), the
    branch is not main itself, and the branch has work of its own: the poller saw it ahead of
    main, or its reflog has commit, amend, or cherry-pick entries. A branch only
    fast-forwarded to main is not a landing.
  - The recorded commit is the branch tip. It is on main by definition and the same whenever the
    poller notices. For a merge-commit landing the tip is the agent's last commit, not the merge;
    a manual `land --commit <merge>` before the poller gets there records the tip too (above).
  - It applies the landing rule (section 1.6): when the branch's own work touches
    `.agent-kanban/` (`git diff --name-only <main>...<tip> -- .agent-kanban/` against main as the
    last poll that saw the branch ahead knew it, else the reflog's own commits), it does not
    land, and notes once on the card: `branch <b> is merged into <main> but touches
    .agent-kanban/; not landed automatically. Check the board files on <main>, then land by
    hand`. When git cannot tell what the branch changed, it leaves the card alone.
  - A branch merged and then deleted before the next poll (the landing sweep removes it) still
    lands, from the tip the last poll saw while it was ahead, when that tip is on main.
  - The store's `LandMerged` rechecks under the board lock that the card is still an In flight
    task on that branch; a manual land, requeue, or new dispatch that got there first wins and
    the poller changes nothing. Each tip is decided once.
  - Not detected: squash and rebase merges (the tip never reaches main) and cards with no
    `branch`. `land` stays the fallback for those.

  Synchronous landing (`tools/internal/kanban/autoland`). The poller ticks every 10 s, and
  orchestrators spawn the next card right after a merge: measured, 4 of 12 handoffs spawned
  before the landing, so the dependent's brief missed what landed, and once a read showed the
  merged card still In flight and blocking. So the moments that matter land merged work first,
  with the poller's rules and result (`LandMerged`, actor `git`, no session, the branch tip):
  - `autoland.Check` runs before every board read that could show it: `list` (and `--json`),
    `list --summary` and the `session-start` summary, the spawn hooks (`pre-tool-use`,
    `subagent-start`, and a post-tool-use auto-start; section 8), and the agent form of `brief`.
    `brief --dispatch` and `brief --json` stay read-only.
  - `autoland.AfterTool` runs on every main-session `post-tool-use` (Claude and Codex): the
    session may have merged, or follows an agent that did. It reads only main's tip and runs
    `Check` when main moved since the last check.
  - The gate costs file reads, no git: the repository is found from the board's folder up (a
    `.git` folder, or a `.git` file and its `commondir`); refs come from their loose files, else
    `packed-refs`, following symbolic refs; main is picked as the poller does (`refs/remotes/
    origin/HEAD`'s branch, else `main`, else `master`). `runtime/autoland.json`
    (`{"schema": 1, "main": "<branch> <sha>", "cards": "<id>:<branch>,..."}`) holds main and the
    In flight tasks with a branch at the last completed check; when both match, `Check` stops.
  - Otherwise one `git for-each-ref --merged=<main sha>` over those branches finds the merged
    ones. For each (not main itself), own work comes from its reflog file in the common git
    folder (commit, amend, and cherry-pick entries, at most 100 newest; a branch with none is
    not a landing), and one `git log --no-walk --name-only <commits> -- .agent-kanban/` applies
    the landing rule (touched: left for the poller, which notes it). Then `LandMerged`.
  - A branch deleted in the same command as its merge (`git merge agent/k3 && git branch -d
    agent/k3`) is gone before any hook runs: measured, 0 of 7 such merges landed synchronously,
    against 11 of 11 merges alone, and the last card then landed by poller after the session's
    final commit. For an In flight card whose branch no longer exists, the tip comes from main's
    own reflog (`logs/refs/heads/<main>` in the common git folder): the newest entry whose
    message is `merge <branch>: ...`, written at or after the card's `agent.started` (an older
    one is an earlier use of the name). A `Fast-forward` entry's new commit is the tip; for a
    merge commit, its second parent (`git rev-parse <commit>^2`). The branch's reflog went with
    it, so own work is judged from the entry: a fast-forward moved main and a merge commit exists
    only for a branch with commits main lacked, so both count as work of its own. The landing
    rule runs on what the merge brought in, `git log --name-only <old main>..<tip> --
    .agent-kanban/`, and the tip must still be on main (`merge-base --is-ancestor`). No such
    entry (a pull, a rebase, a squash, a conflicted merge committed by hand, a branch deleted
    unmerged): nothing lands, and `land` stays the way. `land` itself (`autoland.Tip`) recovers
    the same tip.
  - All its git calls share 1 s. A check cut short is not recorded, so the next one retries.
    It prints nothing and never fails its caller; a reftable repository (no ref files) is left
    to the poller.

  Git summary of a landing into Review (`autoland.Record`, `RecordCommit`). Review cards can sit
  for days and across restarts, and the page shows what each landing brought, so every landing
  path records it once, right after the landing: synchronous landing, `land` (both its merged-
  branch and its given-commit paths), and the poller. The summary is the commits main lacked
  (`ahead`, `git rev-list --count <base>..<tip>`) and the files they changed (`files_changed`,
  `git diff --name-only <base>...<tip>`), with the card's `branch`; `base` is main's tip before
  the merge:
  - main's reflog entry for the branch's merge (`merge <branch>: ...`, since the card started:
    its old commit), else
  - the poller's memory of main while it last saw the branch ahead, else
  - the merge commit on main's first-parent line that brought the tip in (its first parent), else
  - for `land` with a given commit (a squash, a rebase's last commit, a card with no merged
    branch), that commit against its first parent.
  It shares the landing path's git bound (1 s for synchronous landing and the poller, `land`'s
  2 s), and when git cannot tell in time nothing is recorded: the landing never waits on or fails
  for it. `store.RecordLanding` keeps it on the card's `live.json` entry (section 1.4) and emits
  `git.activity` (merged true); `GET /api/board` serves it as `server.git[id]` (section 5.3). It
  is never committed. It also keeps `base` and `tip` as full shas (`git rev-parse`; a revision
  git cannot resolve is kept empty), which `GET /api/cards/{id}/changes` reads (section 5.3).

  Branch graph (`GET /api/activity` `branches`, section 5.3). The poller refreshes it on its
  tick, after its own pass, and never per request:
  - The gate costs file reads, no git: a fingerprint (`autoland.RefsStamp`) of `packed-refs`,
    `HEAD`, every loose ref under `refs/heads/`, and each linked worktree's `HEAD` and `gitdir`
    in the common git folder (path, size, modified time), plus each card's lane, id, and
    `branch`. When neither changed, the tick runs no git and emits nothing. A worktree held back
    by the leftover grace forces one more refresh when its grace ends.
  - A refresh first runs `worktrees.Leftovers` (its own `worktree list` and `for-each-ref`,
    outside the bound below). Then `git worktree list --porcelain`, `git for-each-ref
    refs/heads/` (name, tip, committer date), `git for-each-ref --merged=<main sha>
    refs/heads/`, and one `git rev-list --left-right --count <main>...<branch>` per shown branch
    (at most 12), all sharing 1 s. A branch git cannot count in time is left out of the list
    rather than waited for, and a refresh the bound cut short is served but not recorded, so the
    next tick refreshes again. So 5 to 17 git processes per refresh; measured on Windows, 10
    (5 branches) in about 170 ms, 17 (at the cap) in 270 to 640 ms, and an unchanged tick under
    1 ms with no git.
  - `branches.updated` (section 6.2) is emitted when the list differs from the last one, and
    on the first refresh.

  Branch discovery. Without hooks nothing tells the board the branch of a Claude worktree agent
  (Claude names it `worktree-agent-<id>`), so merging it never landed the card.
  While an In flight task has no `branch`, the poller looks at the repository's worktrees on its
  tick, among branches no card names, other than main and the main checkout's own:
  - A branch whose name has `k<id>` (between non-alphanumerics: `agent/k12-csv`, not `k120`) is
    that card's, whatever its age. A name always wins over timing.
  - Else, for a card with no such branch, the `worktree-agent-*` branches created since its
    agent started (2 s of slack; created is the first entry of the branch's reflog, else the
    worktree's `.git` file time). The card gets one only when it is its only candidate and no
    other such card has it as a candidate.
  - Two candidates either way is a guess: nothing is recorded, and `edit <id> --branch` stays the
    way.
  It records the branch with a stale-checked edit (base: no branch, actor `git`), as branch
  auto-fill does (section 8), and notes it on the card: `branch <b> recorded from git (no hook
  reported it): its name has k12` or `...: its worktree is the only one made since the card
  started`. The next tick then watches the branch as usual, so merging it lands the card. It
  runs one `git worktree list` only when the refs, the worktrees (the branch graph's file
  fingerprint), or the set of such cards changed.

`requeue <id>`, `drop <id>`: print `k12 back in ready` and `k12 dropped`.

`reviewed <id>` or `reviewed --all`
: Moves a card, or every card, from Review to the top of Done (section 3.1). Prints `k12
  reviewed`, or `reviewed k13, k12` and `nothing in review`; `--json` prints the card view, or
  `{"reviewed": [ids]}` for `--all`. An id with `--all` is a usage error. No lease: it is the
  page's Reviewed button, and the orchestrator never needs it.

`wait-on-me <id> --reason "<text>" [--option LABEL [--consequence C]]... [--recommend ID|NUMBER|LABEL]`
: Moves a task to Waiting on me with its question; prints `k12 waiting on you`. The option flags
  follow `decide`'s rules: none, or 2 to 6 options with ids `a`, `b`, ... in order, a
  `--consequence` belonging to the `--option` before it, and `--recommend` naming one of them by id,
  number, or label (it needs options). With options the page shows one button per option, and it
  always offers a one-line reply; the user's answer is `POST /api/cards/{id}/reply` (section
  5.3). Run on a card already waiting, it replaces the question, options, and recommendation
  (`card.updated`, cause `edit`). Any choice the user must make goes on the board this way, or as a
  `decide` card when no task is blocked on it.

`watch [--once] [--for DURATION]`: section 7.

`hook <event> [--client claude|codex]`: section 8.

`statusline [--then <command>]`
: For Claude Code's `statusLine` setting (opt-in, `references/hooks.md`), which runs it with the
  session's JSON on stdin. It keeps the board's address in view: neither client lets a skill add
  to its status bar otherwise (Codex's takes built-in items only). Its arguments after the command are read as they come, like `hook`'s:
  everything after `--then` (or `--then=`) is the user's command, joined with spaces, never
  parsed as flags.
  - It reads stdin to its end (at most 4 MiB, 2 s; a terminal reads as empty), finds the board
    from the first of the JSON's `workspace.project_dir` (where the session's hooks find it),
    `workspace.current_dir`, and `cwd` that has one (its own folder only when the JSON names
    none), and keeps the
    JSON's `rate_limits` (`five_hour` and `seven_day`, each optional, each `{used_percentage,
    resets_at}` in epoch seconds; only Pro and Max plans after the first reply) as
    `usage.json`'s `claude`: `used_percent`, `resets_at` as ISO time, and `at`. A change of the
    windows, or a minute since the last write, writes it; a change emits `usage.updated`.
  - The board's line: `kanban http://127.0.0.1:24817 · 2 in flight · 1 waiting`. The address
    is `server.json`'s while its pid runs, else `down`; the server is never asked, so a status
    line never keeps an idle server up. The page needs no token in that address: a new tab gets
    one from `GET /api/session` (section 5.1). When another live session holds the lease (its
    `session` is not the JSON's `session_id`), ` · another session orchestrates` follows.
  - With `--then`, it runs the command through the platform shell (`/bin/sh -c`; on Windows
    `sh` or `bash` from PATH, as Claude Code runs status lines in Git Bash, else `cmd /C`) with
    the same stdin bytes, passes its stdout and stderr through as they come, then prints the
    board's line as a row of its own (a newline first when the command's output had no final
    one), and exits with the command's exit code (127 when it cannot start). Without `--then`, it
    prints the board's line with ` · 5h 23%` after the counts, the 5-hour part from this JSON's
    limits or the kept ones and left out when there are none, and exits 0.
  - It never breaks the status line. The board's part (finding the board, the write, the line)
    is bounded to 300 ms, with a 150 ms lock timeout, and with no board, a JSON that does not
    parse, or any error it is skipped: with `--then` only the user's command's output is
    printed, without it nothing is. It never starts the server.

`check`
: Validates the board without the server. One line per finding, then a summary:

```
FAIL KANBAN_MISSING_CARD .agent-kanban/board.json - lanes.ready lists 14 but cards/0014.json does not exist
WARN KANBAN_SECRET .agent-kanban/cards/0012.json - goal looks like a GitHub token (ghp_...xy)
CHECK: FAIL (1 failure, 1 warning, 14 cards)
```

  Exit 0 with only warnings (`CHECK: PASS (0 failures, 1 warning, 14 cards)`), 1 with any
  failure. Codes:

| Code | Level | Finding |
|---|---|---|
| `KANBAN_NO_BOARD` | FAIL | `board.json` missing or not a file |
| `KANBAN_BAD_JSON` | FAIL | A file is not valid JSON, has unknown or missing keys, or wrong types |
| `KANBAN_SCHEMA` | FAIL | `schema` missing, below 1, or newer than this binary |
| `KANBAN_NOT_CANONICAL` | WARN | Valid, but not byte-identical to the canonical form (hand edit). CRLF-only differences do not count: git with `core.autocrlf` checks files out that way |
| `KANBAN_DUPLICATE_ID` | FAIL | An id appears twice in the lanes |
| `KANBAN_MISSING_CARD` | FAIL | A lane lists an id with no card file |
| `KANBAN_ORPHAN_CARD` | FAIL | A card file is in no lane |
| `KANBAN_ID_MISMATCH` | FAIL | A card's `id` differs from its file name |
| `KANBAN_NEXT_ID` | FAIL | `next_id` is not greater than every card id |
| `KANBAN_KIND` | FAIL | Unknown `kind` |
| `KANBAN_KIND_LANE` | FAIL | A decision in Ready, In flight, or Review |
| `KANBAN_REQUIRED` | FAIL | A field required by the card's lane and kind is empty (table below) |
| `KANBAN_FIELD` | FAIL | A value breaks a rule: multi-line string, over a limit, bad enum, bad sha, bad option id |
| `KANBAN_BADGE` | FAIL | A stored badge other than `draft`, or `draft` outside Ready |
| `KANBAN_WAITS_ON` | FAIL | A card waits on itself or on a cycle |
| `KANBAN_WAITS_ON_MISSING` | WARN | A card waits on an id that no longer exists |
| `KANBAN_DONE_LIMIT` | WARN | Done holds more than 50 cards |
| `KANBAN_SETTINGS` | FAIL | A setting or cat outside its allowed values |
| `KANBAN_STRAY_FILE` | WARN | A file in `cards/` that is not `NNNN.json` (including leftover temp files) |
| `KANBAN_SECRET` | WARN | Card text matches an obvious key pattern |

  Required fields: every card needs `title`. Non-draft tasks in Ready, every task in In flight,
  and landed tasks need `goal` and at least one `done_when`. In flight tasks need `agent`.
  Waiting on me tasks need `ask`. Landed tasks need `landed`. Decisions need `question` and at
  least two options; Done decisions with outcome `answered` need `answer`. Review and Done cards
  need `outcome` (in Review, `landed`), and cards outside them must have none.

## 5. HTTP API

### 5.1 Server and security

- Binds `127.0.0.1` only, then writes `server.json`. The port is `--port N` exactly (`--port 0`:
  any free port). Otherwise it is the project's own: an FNV-1a hash of the board's key into
  20000 to 29999 (the key is the root as the file system compares it: symlinks resolved, and
  case folded on Windows and macOS), or the next of 8 in that range when it is busy, else any
  free port. A restarted server so comes back where its open tabs are, and they recover there
  (`GET /api/session`, below) instead of being stranded on a dead port.
- Board id: 16 hex characters of an FNV-1a 64 hash of the board's key, in `/api/session` and
  the board view (section 5.3). Two projects can meet on one port (their hashes collide, or one
  took the other's while it was down). A tab keeps the id of the board it showed in
  `sessionStorage` (`agent-kanban-board`, with the project's name, so F5 keeps it; a tab opened
  from `up`'s `#token=` address starts without one) and never adopts a session whose `board`
  differs: it keeps its old token and shows the `elsewhere` gate ("Another project's board is
  at this address now", naming the project it showed), asks again every 5 s, and reconnects
  once its own board answers there.
- Token: 32 random bytes from `crypto/rand`, hex encoded, new on every server start.
- Instance: 8 random bytes, hex encoded, new on every server start, in `server.json`,
  `/api/health`, `server.hello`, and `/api/session`. A pid can be reused; a changed instance
  always means a restart.
- The page gets the token in the URL fragment: `up` opens `http://127.0.0.1:<port>/#token=<t>`.
  Fragments never reach the server or a Referer. The page moves it to `sessionStorage`
  (`agent-kanban-token`) and calls `history.replaceState` to remove it from the address bar.
- Every `/api/` request carries header `X-Agent-Kanban-Token: <token>`, compared in constant
  time. Only `GET /api/events` may carry it as `?token=` instead, because `EventSource` cannot
  set headers. Missing or wrong: 401 `unauthorized`. The page then asks `GET /api/session` for
  the current token and carries on, as it does when the instance or pid changes; it shows its
  restart gate only when that fails.
- `GET /api/session` is the one `/api/` route without a token: it returns `{"token", "pid",
  "instance", "board", "project"}` to the page the server served, so a tab survives a restart without the user. It
  answers only a request from that page: `Sec-Fetch-Site: same-origin` when the header is present
  (any other value is refused), else an `Origin`, else a `Referer`, naming `http://127.0.0.1:<port>`
  or `http://localhost:<port>`; anything else is 403 `forbidden`. The Host check below applies
  first. Why that is safe enough: a browser sets `Sec-Fetch-Site`, `Origin`, and `Referer` itself
  and a page cannot forge them, so another site gets 403; with no CORS headers it could not read
  the response anyway; and the Host check stops DNS rebinding, the way a foreign page could
  otherwise pose as same-origin. Only a program outside the browser can forge the headers, and
  one running as the same user can read `server.json` already. One case is weaker: on a machine
  shared with other OS users, their programs can reach `127.0.0.1` and ask for the token, which
  `server.json`'s 0600 mode used to keep from them on POSIX. The board is a single-user tool.
- `GET /` and `GET /assets/*` serve the embedded page without a token; it holds no data.
- Host check on every request: `Host` must be `127.0.0.1:<port>` or `localhost:<port>`, else
  403 `forbidden` (blocks DNS rebinding).
- Requests other than GET and HEAD: if `Origin` is present it must be `http://127.0.0.1:<port>`
  or `http://localhost:<port>`, else 403. Bodies must be `Content-Type: application/json`
  (415 otherwise) and at most 1 MiB (413).
- No CORS: no `Access-Control-*` headers ever; `OPTIONS` gets 405.
- Every response: `Cache-Control: no-store`, `X-Content-Type-Options: nosniff`,
  `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`. The page adds
  `Content-Security-Policy: default-src 'self'; script-src 'self' 'unsafe-inline';
  style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self';
  frame-ancestors 'none'`.
- Idle exit: after 30 minutes with no tab connected (section 6.3) and no API request (a CLI health
  check counts), the server removes `server.json` and exits 0.
- The server never commits, pushes, or deletes branches. Its git poller only reads.

### 5.2 Errors

Every error is `{"error": {"code": "...", "message": "...", "card": <view or omitted>}}`.

| Code | HTTP | When |
|---|---|---|
| `bad_request` | 400 | Malformed JSON, unknown key, missing `base`, bad SSE resume value |
| `bad_request` | 405, 413, 415 | Wrong method (including `OPTIONS`), body over 1 MiB, body not `application/json` |
| `unauthorized` | 401 | Token missing or wrong |
| `forbidden` | 403 | Bad Host or Origin |
| `not_found` | 404 | No such card or route |
| `stale` | 409 | Edit base did not match; `card` is the current view |
| `busy` | 409 | A card agent turn is already running for this card |
| `lease_held` | 409 | Not used by page routes; reserved |
| `invalid` | 422 | Transition not allowed or validation failed |
| `lock_timeout` | 503 | `board.lock` busy too long; retry |
| `schema` | 500 | Board written by a newer binary |
| `internal` | 500 | Anything else |

### 5.3 Endpoints

All bodies and responses are JSON. `{id}` is the numeric id.

| Method and path | Body | Success |
|---|---|---|
| `GET /api/health?stream=<id>` | | 200 `{"ok": true, "pid", "instance", "port", "version", "tabs"}`. `stream` is optional: a page's answer to that stream's `server.ping` (section 6.3) |
| `GET /api/session` | | 200 `{"token", "pid", "instance", "board", "project"}`, no token needed, the page's own requests only (section 5.1); else 403 |
| `GET /api/board` | | 200 board view |
| `GET /api/cards/{id}` | | 200 card view |
| `POST /api/cards` | `{"title"?, "why"?, "goal"?, "done_when"?, "constraints"?, "scope"?, "start_here"?, "waits_on"?, "draft": true, "position": "bottom" \| "top", "chat"?: "first message"}` | 201 card view. Title defaults to `New card`. With `chat`, the card agent's first turn starts |
| `PATCH /api/cards/{id}` | `{"set": {...}, "base": {...}}` (section 3.2) | 200 card view |
| `POST /api/cards/{id}/ready` | `{}` | 200 card view |
| `DELETE /api/cards/{id}` | | 204 |
| `POST /api/cards/{id}/move` | `{"before": <id> \| null}` (null: end of lane) | 200 `{"lane", "order": [ids]}` |
| `POST /api/cards/{id}/stop` | `{"then": "requeue" \| "drop"}` | 200 card view |
| `POST /api/cards/{id}/reopen` | `{}` | 201 view of the new card |
| `POST /api/cards/{id}/reviewed` | `{}` | 200 card view (now in Done). A card not in Review: 422 `invalid` |
| `POST /api/cards/{id}/send-back` | `{"note"?: "...", "ready"?: false}` | 201 view of the new card (in Ready). A card not in Review: 422 `invalid` |
| `POST /api/review/reviewed-all` | `{}` | 200 `{"reviewed": [ids]}`, in their Review order; `[]` when Review is empty |
| `POST /api/cards/{id}/answer` | `{"option": "a", "note"?: "..."}` | 200 card view |
| `POST /api/cards/{id}/reply` | `{"option"?: "a", "note"?: "..."}` | 200 card view (now at the top of Ready, with `reply`). Answers a task waiting on the user: at least one of `option` and `note` (null counts as absent); `option` must be one of the card's options; `note` is one line. Missing both, a line break in `note`, or an unknown option: 400 `bad_request`. A card that is not a task in Waiting on me (a decision, which takes `answer`): 422 `invalid` |
| `GET /api/cards/{id}/chat` | | 200 `{"session": {"client", "model"} \| null, "state": "idle" \| "running" \| "error", "messages": [...]}` |
| `POST /api/cards/{id}/chat` | `{"text": "...", "model"?: "fast" \| "orchestrator" \| "<model name>"}` | 202 `{"id": "m8"}`. In flight cards: a message to the orchestrator. Review cards: a review mode card agent turn (section 10). Other lanes: a card agent turn. `model` replaces `settings.card_agent.model` for this turn only and resolves the same way (section 10); the page's "Think harder" button sends `"orchestrator"`. A bad model name: 400. Ignored on In flight cards. The user line records the override, the reply line the model that answered (section 1.4) |
| `GET /api/cards/{id}/activity?limit=200` | | 200 `{"items": [...]}`: the card's activity log (section 1.4), the newest `limit` entries, oldest first by `at`. `limit` is 1 to 500, default 200; anything else: 400. No log: `{"items": []}` |
| `GET /api/cards/{id}/changes` | | 200 `{"base", "tip", "files": [{"path", "status", "old_path"?, "added", "deleted", "binary"}], "truncated"}`: what a landed card brought in (below). No landed commit: 409 `not_landed`. git missing or failing: 503 `git` |
| `GET /api/cards/{id}/changes/file?path=<path>&view=diff\|file` | | 200 `{"path", "view", "text", "truncated", "binary"}`: one changed file's diff, or its content at the tip (below). A path the landing did not change: 404. `view` other than `diff` (the default) or `file`: 400 |
| `PATCH /api/settings` | `{"settings"?: {...}, "cats"?: [...]}` (whole objects; `settings.review` may be left out, which keeps the board's value) | 200 `{"settings", "cats"}` |
| `GET /api/activity?limit=40` | | 200 `{"recent", "today", "orchestrator", "minutes", "usage", "branches"}`, the Status panel's data (below). `limit` is 1 to 200, default 40; anything else: 400 |
| `GET /api/events` | | SSE stream (section 6) |
| `POST /api/shutdown` | `{}` | 202; the server exits after responding |

Reorder (`move`) is relative, so concurrent changes never make it stale: the card is placed
before `before`, which must be in the same lane, or at the end.

What landed (`changes`, `changes/file`), so a Review card can be reviewed in the page. Read-only
git in the project root, each request bounded at 15 s, no model call:

- The range: `tip` is the Review summary's `tip` (section 4.2) when it has one, else the card's
  `landed` commit; `base` is the summary's `base`, else `tip~<ahead>` when the summary counts
  commits, else `tip^`, else the empty tree (a root commit). Both are returned as full shas. A
  Done card has no summary (it went with Review), so it takes the fallbacks.
- `files`: `git diff -M --name-status` and `--numstat` of `base...tip` (the tip's own changes
  since it forked, which is what landed even when main moved meanwhile; an empty-tree base takes
  `base tip`), in git's order, with `--no-color --no-ext-diff --no-textconv` so no user config
  changes the output. `status` is `A`, `M`, `D`, or `R` (`old_path` only for `R`; a copy is `A`,
  any other code `M`). `added` and `deleted` are line counts, 0 with `binary` true for a binary
  file. Files under a `.agent-kanban/` folder are left out: the board's own bookkeeping is not
  the work. At most 300, then `truncated`.
- `changes/file`: `path` must be one of `files` (no other path in the repository can be read).
  `view=diff` is that file's `git diff -M` of the same range (with `old_path` for a rename);
  `view=file` its content at the tip (`git cat-file blob <tip>:<path>`; a deleted file: 404). Text
  is cut at 512 KiB (`truncated`); a binary file (numstat, or a NUL in its first 8000 bytes) has
  `text` empty and `binary` true. Invalid UTF-8 is replaced.

Activity (`GET /api/activity`), for the page's Now panel; no model call makes any of it:

```json
{
  "recent": [
    {"at": "2026-10-02T14:20:00.000Z", "kind": "landed", "card": 12, "title": "Add --json flag to export", "text": "k12 landed 4c5afd5"},
    {"at": "2026-10-02T14:18:00.000Z", "kind": "agent_stopped", "card": 12, "title": "Add --json flag to export", "text": "k12 k12-add-json-flag-sonnet stopped, 95.4k tokens"},
    {"at": "2026-10-02T14:17:00.000Z", "kind": "verify", "card": 12, "title": "Add --json flag to export", "text": "verify pass: go test ./... ok"}
  ],
  "today": {"landed": 3, "reviewed": 1, "in_review": 2, "verify_pass": 4, "verify_fail": 1, "tokens": 412800, "usd": 0.0841},
  "orchestrator": {"state": "working", "client": "claude", "last_tool": "Agent", "last_target": "k13-add-csv-sonnet",
                   "last_at": "2026-10-02T14:20:30.000Z", "since": "2026-10-02T14:19:02.000Z"},
  "minutes": [{"t": "2026-10-02T13:21:00Z", "agents": 0, "orchestrator": 0}, ..., {"t": "2026-10-02T14:20:00Z", "agents": 7, "orchestrator": 2}],
  "usage": {
    "claude": {"five_hour": {"used_percent": 23.5, "resets_at": "2026-10-02T17:00:00Z"},
               "seven_day": {"used_percent": 41, "resets_at": "2026-10-06T09:00:00Z"}, "at": "2026-10-02T14:20:31.120Z"},
    "codex": {"windows": [{"label": "Weekly", "used_percent": 5, "window_minutes": 10080, "resets_at": "2026-10-09T21:10:25Z"}],
              "plan_type": "plus", "at": "2026-10-02T14:19:40.000Z"}
  },
  "branches": [
    {"name": "agent/k13-add-csv", "card": 13, "state": "in_flight", "worktree": ".worktrees/k13", "ahead": 2, "behind": 3, "last_commit_at": "2026-10-02T14:19:55Z"},
    {"name": "agent/old-spike", "card": 0, "state": "leftover", "worktree": "", "ahead": 1, "behind": 9, "last_commit_at": "2026-09-30T10:02:11Z"},
    {"name": "agent/k12-add-json-flag", "card": 12, "state": "merged", "worktree": "", "ahead": 0, "behind": 1, "last_commit_at": "2026-10-02T14:16:40Z"},
    {"name": "feature/docs", "card": 0, "state": "other", "worktree": "", "ahead": 4, "behind": 20, "last_commit_at": "2026-09-28T08:40:00Z"}
  ]
}
```

- `recent`: the newest feed items in the event log, newest first, at most `limit`. Each kind
  and its `text` (one line, at most 120 characters; `title` is the card's, from the event's
  view, or empty): `started` (`card.moved` cause `start`: `k12 started: <agent label>`),
  `landed` (cause `land`: `k12 landed <short sha>`), `reviewed` (`k12 reviewed`), `sendback`
  (the new card's `card.created` cause `sendback`: `k12 sent back as k15`), `verify`
  (`verify.result`: `verify pass: <text>`), `answered` (`k7 answered: <option label>`),
  `decision` (`card.created` cause `decide`: `k7 decision: <title>`), `dropped`, `requeued`,
  and `agent_stopped` (`k12 <label> stopped, 95.4k tokens`; `card` 0 for an unmapped agent).
  Nothing else is an item. SSE frames carry the same item as `data.activity` (section 6.3).
- `today`, since local midnight on the server: `landed`, `reviewed`, `verify_pass`, and
  `verify_fail` count those events; `in_review` is the Review lane now; `tokens` is the day's
  total in `runtime/costs.json` (card agent turns and agents' transcripts); `usd` is its dollars,
  which only card agent turns report, or null when there are none.
- `orchestrator`: the lease holder's session (section 8): `state` `working` or `idle` with the
  `since` it began, `last_tool` and `last_target` (the last tool call; a spawn's target is its
  label), `last_at` (its last recorded hook). Without a live lease, `offline`, `since` its last
  recorded activity (empty when none). A lease holder whose session recorded nothing yet is
  `idle` since it took the lease.
- `minutes`: the last 60 one-minute buckets, oldest first, `t` the minute's start (UTC), counting
  `agent.activity` and `orchestrator.activity` events in it. Both are throttled (10 s per agent,
  10 s for the orchestrator while working), so a count shows presence more than volume.
- `usage`: `runtime/usage.json` (section 1.4) without its bookkeeping. A client with no data,
  and a window with no data, are left out (`{}` with none). `claude` windows are
  `{used_percent, resets_at}`; `codex` windows are `{label, used_percent, window_minutes,
  resets_at}`, labelled from their length: 300 minutes `5h`, 10080 `Weekly`, else `<n>m`. Every
  `resets_at` is an ISO time. `usage.updated` (section 6.2) announces a change.
- `branches`: the repository's local branches other than main, for the Status panel's graph, at
  most 12. `card` is the card whose `branch` it is (an In flight card first, else any lane), 0
  for none. `worktree` is the linked worktree that has it checked out, relative to the
  repository root with `/`, else `""` (the main checkout and worktrees outside the repository
  count as none). `ahead` and `behind` are the commits it has that main lacks and the reverse
  (`git rev-list --left-right --count <main>...<branch>`). `last_commit_at` is its tip's
  committer date, ISO in UTC. `state` is the first that applies:
  - `in_flight`: an In flight card's branch.
  - `merged`: fully merged into main and not deleted yet, with work of its own as auto-land
    judges it (section 4.2: its reflog has commits, or its tip is not main's tip). A branch
    that only sits at main's tip is not merged.
  - `leftover`: one the worktree sweep would clean, by `worktrees.Leftovers` (section 1, the
    held-work rule): a stray agent branch, or a leftover worktree's branch. A worktree active
    in the last 10 minutes is not one yet (its card may not name it so far), as for the header's
    `leftovers`.
  - `other`: anything else, such as the user's own branches, an empty branch, or a Waiting on
    me card's.
  Sorted by state (`in_flight`, `leftover`, `merged`, `other`), then newest `last_commit_at`
  first, then name, and cut to 12. The git poller computes it (section 4.2, branch graph) and a
  request reads its cache: no request runs git. `[]` outside a git repository, without git,
  or before the first refresh. `branches.updated` (section 6.2) announces a change.
- It reads at most the event log's last 4 MiB (the size the store trims the log at), never an
  unbounded log, so after a trim the day's counts cover what the log still holds.

Board view (`GET /api/board`, `list --json`):

```json
{
  "schema": 3,
  "seq": 1042,
  "project": "myproject",
  "root": "C:/code/myproject",
  "board": "9f2c41d07ab35e18",
  "lanes": { "ready": [<card view>], "in_flight": [], "waiting_on_me": [], "review": [], "done": [] },
  "settings": { ...as in board.json },
  "cats": [ ...as in board.json ],
  "orchestrator": { "connected": true, "session": "...", "client": "claude", "since": "...", "heartbeat": "..." },
  "last_verify": { "card": 9, "status": "pass", "text": "...", "at": "..." },
  "unmapped_agents": 0,
  "server": {
    "tabs": 1, "status_phase": "Milestone 1", "leftovers": 2,
    "leftover_paths": [".claude/worktrees/agent-a1b2", ".claude/worktrees/agent-c3d4"],
    "commit_url": "https://github.com/owner/repo/commit/{sha}",
    "git": { "9": { "branch": "worktree-agent-a1b2", "ahead": 3, "files_changed": 5, "merged": false } },
    "orchestrator_seen": 1040,
    "cost": null
  }
}
```

`seq` is the last event sequence at snapshot time, read before the files, so the page subscribes
with `Last-Event-ID: <seq>` and never misses a change. `server` is filled by the server and is
null from `list --json`:

- `status_phase`: the first `Phase:` line or first heading of `docs/STATUS.md` or `STATUS.md`.
- `leftovers`: the exact leftover worktree count; `leftover_paths`: the first 20 of their paths.
- `commit_url`: optional; a template with `{sha}` for linking landed commits, built from the
  `origin` remote. Credentials in an https remote never reach the page.
- `git`: keyed by card id, the git poller's latest `branch`, `ahead`, `files_changed`, `merged`
  for In flight cards; for a Review card, what its landing brought into main, from its
  `live.json` entry (`merged` true), so it survives restarts. No entry when the landing recorded
  none (git slow or unable to tell).
- `orchestrator_seen`: the seq the live lease holder's watch cursor has reached, 0 when unknown
  or when no lease is live.
- `cost`: v1.1.

## 6. Events

### 6.1 The log

Every change is one line in `runtime/events.jsonl`, appended by the store inside the write
transaction that made it:

```json
{"seq":1042,"at":"2026-10-02T14:05:00.123Z","type":"card.moved","card":12,"by":"cli","session":"6ab1fa96-...","data":{...}}
```

- `seq` increases by one per event, allocated under the lock from the last line of the file.
- `card` is omitted when the event is not about one card. `session` is omitted when unknown.
- A line stays under 32 KiB; if it would not, `data.view` is dropped and `data.truncated` set.
- When the file passes 4 MiB the store rewrites it keeping the newest 2000 lines (atomic
  rename). Readers notice the shrink and reread, skipping events at or below the last `seq`
  they handled. If the newest `seq` in the file is below theirs, the log was reset: deliver
  everything and tell pages to `server.resync`.
- The server tails this file (poll every 250 ms) and forwards each line to SSE clients. That is
  how changes made by the CLI and hooks reach the page.

Events that change what a card shows carry `data.view`, the card view after the change. Events
that change a lane's membership or order carry `data.lanes`, the full id order of each lane they
touched. The page upserts `view` and applies `lanes`; it never computes transitions itself.

### 6.2 Event types

| Type | Written by | `data` |
|---|---|---|
| `card.created` | store | `view`, `lanes`, `cause`: `add`, `decide`, `reopen`, `sendback` (the new card; its view holds `reopened_from`) |
| `card.updated` | store | `view`, `fields` (changed keys), `cause`: `edit` (also a dependency removed by a delete or prune), `ready`, `patch`, `suggest` (live `suggest_ready` changed), `recorded`, `blocked`, `unblocked` |
| `card.moved` | store | `view`, `lanes`, `from`, `to`, `cause`: `start`, `land` (to `review`, or `done` with `settings.review` off), `requeue`, `drop`, `wait-on-me`, `answer`, `reply` (waiting on me to ready), `reorder`, `reviewed` (review to done; one event per card for reviewed-all), `sendback` (the original, review to done, before the new card's `card.created`); `commit` for land; `answer` for answer; `reply` for reply, `{option, label, note}` (`option` null and `label` empty for a note alone); `agent` `{label, client}` on every move out of `in_flight` whose card had one (section 8, stop notes) |
| `card.deleted` | store | `lanes`, `from`, `title`, `cause`: `delete` or `prune` |
| `agent.started` | hook | `view`, `agent` (live agent entry, without its `tally`) |
| `agent.stopped` | hook | `view`, `agent` (without its `tally`; with `tokens` when its transcript was read) |
| `agent.activity` | hook | `agent` key, `tool`, `target` (section 8, post-tool-use), `last_activity`, `said`, `said_at`, `run_tokens` (the agent's live values after the write, always present); at most one per agent per 10 s |
| `agent.note` | store | `view`, `text` |
| `agent.phase` | store | `view`, `phase` |
| `agent.stale` | server | `view`, `stale` (bool), `last_activity`; sent when the flag flips |
| `verify.result` | store | `view`, `status` (`pass` or `fail`), `text` |
| `stop.requested` | store | `view`, `then` |
| `git.activity` | server, store | `view`, `branch`, `ahead`, `files_changed`, `merged`. The store's `RecordLanding` sends one (merged true) when a landing into Review records its summary |
| `worktree.leftovers` | server | `count` (exact), `paths` (first 20) |
| `orchestrator.connected` | store | `session`, `client` |
| `orchestrator.disconnected` | store, server | `session`, `reason`: `released`, `stale`, `replaced` |
| `chat.message` | chat, server | `message` (a transcript line, text cut to 4000 characters) |
| `orchestrator.activity` | hook | `state`, `client`, `tool`, `target`, `since`, `at`: the orchestrator's session state (section 8), no card |
| `usage.updated` | store | `usage`, as `GET /api/activity` shows it; when a client's reported plan usage changes |
| `branches.updated` | server | `branches`, as `GET /api/activity` shows it; when the git poller's refresh changed the list (section 4.2, branch graph), no card |
| `cost.updated` | store | `view`, `tokens`, `usd` (this increment; null for none or zero) |
| `settings.updated` | store | `settings`, `cats` |

The task's named moments map onto these: a card landing is `card.moved` with cause `land`; a
decision answered is `card.moved` with cause `answer`, and a waiting task answered on the board is
`card.moved` with cause `reply`; a dispatch is `card.moved` with cause
`start`, and the hook's `agent.started` follows when the client reports the agent.

### 6.3 SSE

`GET /api/events?stream=<id>` streams `text/event-stream`. `stream` is optional: the page's name
for this EventSource, 8 to 64 of `A-Z`, `a-z`, `0-9`, `_`, `-`, new for every EventSource it
opens (anything else is 400). Resume point: the larger of header
`Last-Event-ID` and query `after=<seq>` when either is given, else the current end. A value that
is not a non-negative integer is 400 `bad_request`. If events after the resume point were
trimmed from the log, the stream starts with `server.resync`. Each logged event is sent as:

```
id: 1042
event: card.moved
data: <the whole event line>

```

An event that is an item of the page's activity feed (section 5.3, `GET /api/activity`) carries
it in its frame as `data.activity`, `{at, kind, card, title, text}`, the same as that endpoint
gives, so the page appends to its feed as events arrive. Nested, it never meets `data.text`
(`verify.result`) or `data.note`. Other events carry no `activity`, and the logged line never
does: only the stream adds it.

Ephemeral events are sent without `id:` and never logged:

| Type | `data` |
|---|---|
| `chat.delta` | `{"card", "id" (message id), "text" (the next chunk)}` |
| `chat.state` | `{"card", "state": "running" \| "idle" \| "error", "error"?}` |
| `server.resync` | `{}`: refetch `GET /api/board` |
| `server.hello` | `{"seq", "pid", "instance", "stream"?}` on connect; `stream` echoes the stream's name |
| `server.ping` | `{"stream"}` every 15 s on a named stream, instead of the comment ping |
| `orchestrator.seen` | `{"session", "seq"}` when the live lease holder's watch cursor moves |

Tabs are live streams, not open connections: a leaked EventSource in a page that moved on keeps
its connection open but is nobody's board, and `up` used to see it as a tab and open nothing.
An unnamed stream gets a comment line `: ping` every 15 s and counts while its
connection is open. A named stream gets `server.ping` instead, which the page answers on its
current stream with `GET /api/health?stream=<id>`. It counts while its last answer, or its
opening, is within 37.5 s (two and a half pings); at the next ping after that the server ends
it and remembers its name for 10 minutes, answering the browser's own reconnects with that name
with 204, which stops an EventSource for good. A write that fails ends any stream. The count is
`tabs` in `/api/health` and the board view, and the idle exit's: `up` opens a browser only when
it is 0.

## 7. watch

`watch` is how a Claude orchestrator is woken: it runs under the Monitor tool, which turns each
output line into a turn. It tails `events.jsonl` directly, so it works across server restarts.

- On start it takes or heartbeats the lease (section 11); if another live session holds it,
  it prints `agent-kanban: another session (<client>) is the orchestrator` on stderr and exits 5.
  It heartbeats every 60 s while running. It prints nothing at start.
- Its cursor is `runtime/watch/<session>.json`. Without one it starts at the current end, so the
  first watch of a session reports nothing old. Each flush advances the cursor, so re-arming
  after a Monitor deadline loses nothing.
- The cursor is shared with the `prompt-submit` hook (section 8), which reports the same items
  once per user prompt, and `session-start` and `list --summary` start it at the snapshot they
  show when the session has none. A cursor only moves forward: a writer that finds it past its
  own position keeps the larger value. A batch waiting to settle drops the items whose event seq
  is at or below a cursor some other reader moved past what this watcher saved, so nothing is
  reported twice.
- Events caused by the watcher's own session are never actionable.

Actionable events:

| Event | Condition | Item |
|---|---|---|
| `card.updated` | cause `ready` | `ready k12 "<title>"` |
| `card.created` | in Ready without `draft` (so also a card sent back with `ready`) | `ready k12 "<title>"` |
| `card.moved` | cause `answer` | `answered k7 "<option label>"`, plus ` note: "<note>"` when given |
| `card.moved` | cause `reply` | `answered k25 "<option label>"`, plus ` note: "<note>"` when given; `answered k25 note: "<note>"` for a note alone |
| `chat.message` | `to` `orchestrator`, role `user` | `message k9: "<text cut to 200 chars>"` |
| `stop.requested` | | `stop k9 then requeue` (or `then drop`) |
| `card.deleted` | from In flight, cause `delete` | `deleted k9 while in flight: stop its agent` |

Not actionable: reorders, draft edits, notes, phases, hook activity, cost, cosmetic changes, and
what the hooks and the git poller do on their own: an auto-start (`card.moved` cause `start`), an
auto-land (`card.moved` cause `land`, actor `git`), the cards a landing unblocks (`card.updated`
cause `unblocked`), a recorded VERIFY line (`verify.result`), and the poller's note on a refused
landing (`agent.note`). Review is the user's: `reviewed` and the original's `sendback` move are
not actionable, and a card sent back as a draft waits for the user like any draft.

Settle and batch: an actionable event starts a 3 s timer. Any event with `by: "ui"` restarts
it, because the user is still editing. When it fires, `watch` prints one line holding every
pending item and advances the cursor. A batch never waits more than 30 s after its first item.
Items for the same card and kind keep only the newest. Titles are cut to 60 characters.

```
agent-kanban: ready k12 "Add --json flag to export"; answered k7 "In-process LRU"; stop k9 then requeue
```

A line stays under 800 characters; extra items become `; and 3 more (run list)`.

`watch --once` (the Codex next-turn path, and a catch-up for anyone) prints the pending items
since the cursor as one line, or nothing, without settling, advances the cursor, and exits 0.
`--for 29m` exits 0 quietly after that long; without it `watch` runs until killed.

## 8. Hook ingestion

`agent-kanban hook <event> [--client claude|codex]` is what client hook configs run.

Hook command forms (observed end to end):

- Claude Code runs hook commands in Git Bash on Windows as well as POSIX shells, and a
  subagent's hooks run with the agent's worktree as cwd. Claude hooks therefore use the POSIX
  launcher through the project dir: `"$CLAUDE_PROJECT_DIR"/.agent-kanban/agent-kanban hook
  <event> --client claude`, on every OS. The `.cmd` form fails there (exit 127).
- Codex runs hooks through cmd or PowerShell on Windows, so its Windows form is
  `.agent-kanban\agent-kanban.cmd hook <event> --client codex`; POSIX uses the POSIX launcher.
- Both need `.agent-kanban/` committed (section 4.2, init).

- It reads the payload JSON from stdin (at most 1 MiB, 2 s deadline; a terminal stdin is
  treated as empty), records what it can, and exits 0 every time, even on bad input or a
  missing board. It prints nothing on stderr, and nothing on stdout except the one injection
  object of `session-start`, `prompt-submit`, and `subagent-start` (below). Failures append one line to
  `runtime/hook-errors.log` (capped at 64 KiB) when the board can be found.
- It never blocks a tool call: lock timeout 1 s, overall deadline 3 s. Output is printed only
  when the event finished within the deadline, so a late hook never adds context.
- If `AGENT_KANBAN_ROLE=card-agent` or `AGENT_KANBAN_HOOKS=off` is set it exits at once. The
  card chat runner sets the former on every card agent it starts, so headless card agents never
  take the lease or show up as activity.
- The board is resolved from the payload's `cwd` when present, else the process cwd.
- `<event>` is matched case-insensitively with `-` and `_` ignored, so `SubagentStart`,
  `subagent-start`, and `subagent_start` are the same. The client is `--client`, else
  `claude` when `CLAUDECODE` or `CLAUDE_PROJECT_DIR` is set, else `codex` when any `CODEX_`
  variable is set, else `unknown`.
- With `AGENT_KANBAN_HOOK_DEBUG=1` the raw payload is appended to `runtime/hooks-raw.jsonl`
  (capped at 1 MiB). Use it to verify Codex payload shapes.

| Event | Claude | Codex | Action |
|---|---|---|---|
| `session-start` | SessionStart (sync; matcher `startup\|resume\|clear\|compact`) | SessionStart | Take the lease if free or stale (held elsewhere is fine). For source `clear`, take it over from a live holder of the same client (`TakeOverLease`, store/takeover.go): /clear gives the conversation a new session id while the old one's lease is live; not when both pids are known and differ; start the session's watch cursor if it has none; inject the `list --summary` text (section 4.2), followed by any stop notes (below). Then, for source `startup`, `resume`, or none, what `up` does without waiting: when `runtime/server.lock` is free, spawn `serve --detach --open` (section 4, auto-start; the new server opens the page once it listens); when a server holds it, ask its health (300 ms at most) and open the page if no tab is connected. A compaction or a clear only gets the summary. Both also show the address notice (below) |
| `session-summary` | SessionStart | SessionStart | `session-start` without bringing the board up, for a config that keeps that in a separate entry. The one sync `session-start` entry is the recommended config |
| `prompt-submit` | UserPromptSubmit | UserPromptSubmit | Main session only. Show the address notice (below). Take or heartbeat the lease as `watch` does; when another live session holds it, nothing more. Inject the actionable watch items since the session's cursor as one line (section 7, `watch --once`), advancing the cursor; nothing when there are none. Stop notes (below) follow on their own lines. Record the orchestrator `working`, a new turn with no tool yet (below). Also accepted as `user-prompt-submit` |
| `session-end` | SessionEnd | SessionEnd (observed, `reason: "other"`) | Release the lease if this session holds it |
| `pre-tool-use` | PreToolUse, matcher `Agent\|Task` (sync) | (not used) | Claude only. For an Agent call that names a card: auto-start it, record the call in `runtime/spawns/`, and print `updatedInput`, the call's input with the brief appended to its prompt (below). Other calls, other tools, a subagent's own calls, and Codex: nothing |
| `subagent-start` | SubagentStart | SubagentStart | Auto-start the card the label names (below); Codex, and Claude without a pre-tool-use record this session: inject the card's brief into the subagent (below); map the agent to a card, upsert `live.agents`, emit `agent.started` |
| `subagent-stop` | SubagentStop | SubagentStop | Set `stopped`, emit `agent.stopped`; record the VERIFY line of `last_assistant_message` (below); read the agent's tokens from its transcript and add them to its card (below); read its new messages and log them, its report, and the stop to the card's activity log (below, agent words and running tokens) |
| `post-tool-use` | PostToolUse | PostToolUse | Subagent: log the tool call to its card's activity log on every call of a mapped agent (one append, no lock); update `last_activity`, `last_tool`, and `last_target`, read what the agent said and its tokens so far, and emit `agent.activity`, all at most once per agent per 10 s (check `live.json` without the lock first; below). An agent that is still unmapped, or mapped without a label (a timing-rule guess, or a Claude agent whose meta file came after SubagentStart), bypasses that throttle and retries on every tool call for its first 2 minutes: it auto-starts its card when the label arrives, records the label at once, and moves to the card the label names when that differs from the guess; after that it is throttled like any other. An agent with no `live.json` entry yet (no SubagentStart seen) gets one, mapped and auto-started as for subagent-start, and an `agent.started` event. Main session: land merged work when main moved (`autoland.AfterTool`, section 4.2); record the orchestrator `working` with its tool and target (below); Codex: read plan usage (below); heartbeat the lease at most once per 60 s; and inject any stop notes (below) as PostToolUse additionalContext |
| `stop` | Stop | Stop | Main session turn ended: heartbeat the lease; record the orchestrator `idle`; Codex: read plan usage (below) |
| anything else | | | Ignored |

Injection. `session-start` (and `session-summary`), `prompt-submit`, `subagent-start`, and a
main-session `post-tool-use` with stop notes print
one JSON object and a newline when they have text, nothing otherwise (`pre-tool-use` prints its
own shape, below):

```json
{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"This is the current board; no `list` needed. ...\nBoard: 2 ready (2 to dispatch), ..."}}
```

Stop notes. A named Claude Code agent stays as an idle teammate after it reports, until it is
stopped, so an orchestrator that forgets piles up idle agents. Every `card.moved` out of In flight
carries `agent: {label, client}`, the card's agent as it was before the move (`requeue` clears it
from the card). For each such event of a `claude` agent, landed by any path, requeued, dropped, or
moved to Waiting on me, the lease holder's next main-session `session-start`, `prompt-submit`, or
`post-tool-use` gets one line: `k84 landed: stop its agent k84-landing-sonnet if it's idle
(TaskStop with that name).` (`requeued`, `dropped`, `is waiting on you`). Each note is given
once: a per-session cursor, `runtime/stopnotes/<session>.json` (`{"schema": 1, "last_seq": N}`),
moves past the events it read; a session with none starts at the current end. Claude Code
sessions only (Codex has no such tool to name), never a subagent's events or a session without
the lease.

Address notice. Neither client lets a skill add to its status bar (Claude Code only through the
user's own `statusLine`, section 4.2; Codex's takes built-in items only), so `session-start` and
`prompt-submit` show the page's address to the user as `systemMessage`, in the same object as
any `hookSpecificOutput`, or alone. Observed (Claude Code 2.1.289, codex-cli 0.158.0): neither
client adds `systemMessage` to the model's context, so it costs no tokens; Codex shows it once
in the transcript. The address is `statusline`'s (`server.json`'s while its pid runs; nothing
while the server is down, as on a cold start, which opens the page itself). Main sessions only,
never a subagent's events:

- `agent-kanban board: http://127.0.0.1:24817` at every `startup` and `resume` (and none);
- otherwise only when the session has not been shown this address: the first prompt after a
  cold start, or `agent-kanban board moved to <address>` once a server came back on another
  port (`clear` and `compact` count as otherwise);
- with ` (another session orchestrates; this one can read and add cards)` after it when another
  live session holds the lease.

`runtime/shown.json`, `{schema: 1, sessions: {<session>: {url, at}}}`, keeps the last address
each session was shown; sessions not seen for 7 days are dropped, and past 100 the oldest.

`hookEventName` is the payload's `hook_event_name`, else `SessionStart`, `UserPromptSubmit`, or
`SubagentStart`. HTML characters are not escaped. Observed (Claude Code 2.1.289, codex-cli
0.158.0): both clients add this object's `additionalContext` to the model's context for all
three events. SessionStart and UserPromptSubmit reach the main session; SubagentStart reaches
only the subagent. Claude ignores plain stdout from SubagentStart, so only the JSON form works
there. An async SessionStart hook's output arrives only at a later turn, not the first, so
`session-start` runs sync and waits for nothing.

Auto-start. When an agent's label maps to a card by rule 1 below (`k<id>-` or `k<id>_`), the hook
starts that card as `start <id> --agent <label> --model <model> --client <client>` would, with
actor `hook` and the payload's session, so the orchestrator never runs `start`:

- Only a Ready task that is neither `draft` nor `blocked`. The branch is the agent's worktree
  branch when its `cwd` is in a linked worktree (as branch auto-fill reads it), else none.
- Merged work lands first. The git poller looks every 10 s, and orchestrators spawn the next
  card right after a merge, often the one that waited on it (the summary lists blocked cards
  with their labels, section 4.2). So before its auto-start the hook runs `autoland.Check`
  (section 4.2, synchronous landing), which lands every In flight card whose branch is merged
  as the poller would, and takes a fresh snapshot when anything landed: the auto-start sees the
  card unblocked, and its brief names what landed (section 9.2). Work not merged yet is left
  alone, and an agent whose card still waits on it gets the stop line. `pre-tool-use`,
  `subagent-start`, and a post-tool-use auto-start all do this, and so does the agent form of
  `brief` (section 9) before its fallback start.
- The model is the client's (the Claude meta file's `model`, Codex's payload `model`); when that
  is empty, `inherit`, or `default`, the `[<model>]` that starts Claude's `description`; else
  `unknown`. The client is the hook's (`codex`, else `claude`).
- A card already In flight under the same label: nothing happens. Under another label: nothing
  happens, and one line goes to `hook-errors.log`: `k12 is in flight as <label>; left it there
  for <other label>`.
- Another live session holds the lease: not started, with one log line `k12 not started for
  <label>: another session is the orchestrator`. Drafts, blocked cards, decisions, and other
  lanes are never started; their agents still map to them.
- It runs before the mapping, so the card's `card.moved` (cause `start`) comes before the hook's
  `agent.started`. A `start` by hand racing it for the same label succeeds (section 4.2).
- Codex 0.158.0 sets SubagentStart's `transcript_path` to the child's rollout, already written,
  so its label is there at SubagentStart. Codex hooks run with the main checkout as `cwd` even
  when a Codex agent works in a worktree it made itself, so no branch is recorded for it; the
  orchestrator records it with `edit <id> --branch`. When a label arrives later anyway, the first
  post-tool-use that maps the agent starts the card (it gets no brief then; the spawn prompt's
  fallback covers it).

VERIFY line. On `subagent-stop` with a mapped card, the hook reads `last_assistant_message`
(Claude and Codex both send it) and takes the last line matching `VERIFY: pass|fail <text>`,
case-insensitive, tolerating Markdown around it (list markers, `>`, bold, backticks) and
`passed`/`failed`. A line whose text starts with `|` or is `<check: result>` is the instruction
quoted back and is skipped; an empty text becomes `(no details)`. It is recorded exactly as `note
<id> --verify <status> "<text>"` (same normalization, `verify.result` event), unless the card's
live verify already holds the same status and text, as when the agent also ran `note --verify`.

Agent tokens. On `subagent-stop` the hook also reads, best effort and before taking the lock, how
many tokens the agent used, and records it on its live agent entry (`tokens`, also in the
`agent.stopped` event) and, for a mapped card, as `AddCost(card, tokens, nil)`: tokens only, so
the card's `usd` stays as it is (the hook knows no model prices). A stop seen again for the same
agent (a resumed agent) adds only what the transcript grew by. With no readable transcript nothing
is recorded.
- Claude: `agent_transcript_path`, the subagent's own transcript, at most 32 MiB. Every assistant
  line's `message.usage` counts `input_tokens + output_tokens + cache_creation_input_tokens +
  cache_read_input_tokens`, as the card agent's cost does (section 10), once per `message.id`:
  Claude writes a line per content block, each with the message's input counts and its output so
  far (observed in Claude Code 2.1.289 transcripts), so the largest output is kept.
- Codex: the child's rollout (`agent_transcript_path`, `transcript_path`, or `rollout-*-<agent_id>.jsonl`
  beside them, whose `session_meta` id is the agent's), its last `event_msg` of type `token_count`
  with `info`: `info.total_token_usage.total_tokens`, which is cumulative (observed in codex-cli
  0.158 rollouts). It reads the file's last MiB first, else the whole file within 32 MiB.

Orchestrator activity. The lease holder's main-session hooks keep `live.json`'s `orchestrator`
for the Status panel: `prompt-submit` records `working` with no tool (a new turn), `post-tool-use`
`working` with `last_tool` and `last_target` (the rules below; an `Agent` or `Task` call's target
is its spawn label, `name`, and Codex's `collaborationspawn_agent` its `task_name`), and `stop`
`idle`. Another session's hooks record nothing. It writes on a change of state or session, a
turn's first tool call at once, and otherwise while working at most every 10 s, checking
`live.json` without the lock first; each write emits `orchestrator.activity`. Offline is derived
from the lease by readers (section 5.3). Measured with the built binary on Windows:
`prompt-submit` about 66 ms, a throttled `post-tool-use` about 49 ms, `stop` about 50 ms; most of
it is process start.

Codex plan usage. On the main Codex session's `post-tool-use` and `stop`, at most once a minute
(`usage.json`'s `codex_checked`), the hook reads the last 512 KiB of `transcript_path` (that
session's rollout) for the newest `rate_limits`, which codex-cli 0.158 writes on `token_count`
events (`{limit_id, primary: {used_percent, window_minutes, resets_at}, secondary, plan_type, ...}`,
observed; `secondary` null on the plans seen). It reads field by field, every field optional
and numbers also as strings, `resets_in_seconds` counted from the event's `timestamp` when
there is no `resets_at`, and keeps `primary` and `secondary` as windows with `plan_type`. A change
emits `usage.updated`. No credentials, no API: only the session's own log.

Current action. On a subagent's `post-tool-use` that writes (at most every 10 s per agent; it was
30 s), the hook records `last_tool`, the payload's `tool_name`, and `last_target`, a short line for
what the tool works on, on the live agent entry and in `agent.activity` (`tool`, `target`):
- File tools (`Read`, `Edit`, `MultiEdit`, `Write`, `NotebookEdit`, `LS`, and Codex `apply_patch`'s
  first `*** Update|Add|Delete File:` line): the path relative to the git root it lies in (the
  agent's worktree, a Codex worktree inside the project, or the project), with `/`. A relative
  path stays as given unless it climbs out with `..`.
- Shell tools (`Bash`, `PowerShell`, and Codex's shell names): the command's first word and its
  first non-flag argument (`npm test`, `git commit`), never the rest. It skips leading `NAME=value`
  words and a leading `cd`, `Set-Location`, `export`, or `source` command chained with `&&`, `;`,
  or `|`; reads into `bash -lc "..."` and the like; keeps only the name of a first word given as a
  path; and makes an absolute argument relative as for files, or skips it (`git -C <repo> status`
  is `git status`).
- `Grep` and `Glob`: the pattern. `WebFetch`: the URL's host. Any other tool: empty.
- Then: one line, empty when `SecretIn` finds a secret in it, at most 80 characters. An absolute
  path outside the project (and outside the agent's worktree) is never recorded.
Measured on Windows with the built binary: a throttled call takes about 48 ms and one that writes
about 60 ms, the same as before these fields (most of it is process start); a `subagent-stop`
reading a 4.7 MB transcript takes about 88 ms.

Agent words and running tokens. The page shows what an agent is doing and saying with no model
call and no prompt text: the hooks read the transcript the client already writes, and print
nothing new to the model.
- The transcript: Claude's `agent_transcript_path`, else
  `<transcript_path without .jsonl>/subagents/agent-<agent_id>.jsonl` (the folder the meta file
  is in); Codex's child rollout, found as for its tokens (above). Its path is kept in the
  agent's `tally` (section 1.4).
- Each read starts at `tally.off` and reads at most 4 MiB of complete lines (a last line without
  its newline waits for the next read), so a long run's transcript is never read again from the
  top while the agent works (real ones reach 36 MB). A file shorter than the offset was replaced
  and is read from the top. A full window with no newline is one huge line (a big tool result):
  it is skipped. A cheap substring test picks the lines worth decoding.
- Claude: each `assistant` line's usage counts as at the stop (below): a message once, with its
  largest output. The message still being written is kept apart (`last_id`, `last_in`,
  `last_out`) until the next id folds it into `sum`, so a read split anywhere gives the stop's
  total. Each `text` content block is a message (thinking blocks are not: in practice they are
  mostly blank). Codex: an `event_msg` `token_count` with `info` sets the cumulative total, and a
  `response_item` assistant `message`'s `output_text` parts are one message.
- A message becomes `said`: fenced code dropped, heading lines dropped (a message of headings
  alone keeps them), markdown marks (quotes, list markers, `**`, `__`, backticks, link targets)
  stripped, each line but the last ended with a full stop when it has no closing punctuation (so
  list items read as sentences), whitespace collapsed (`OneLine`), cut at a word to 240
  characters with an ellipsis; a message where `SecretIn` finds a secret is skipped whole.
  `said_at` is its transcript time.
- `post-tool-use`: every tool call of an agent `PeekLive` maps to a card appends a `tool` line to
  that card's activity log (section 1.4), throttled or not. Its write (at most every 10 s) reads
  the transcript before taking the lock and, under it, applies the read only when the agent's
  `tally` is still where the read began (else another hook won the race and this read is
  dropped) and the agent is mapped; an unmapped agent's lines stay unread until it maps, so its
  card's log gets them. It sets `said`, `said_at`, `run_tokens` and `tally`, puts the first three
  in `agent.activity`, and logs a `said` line per new message.
- `subagent-stop`: the same read first, catching the messages since the last write. The report
  is `last_assistant_message`, else the newest message read: logged as a `report` line (lines
  and markdown kept, control characters dropped, at most 4000 characters, skipped with a secret),
  and its one-line form becomes `said`. A `said` line for that same message is not logged twice.
  Then a `stopped` line with the larger of `tokens` and `run_tokens`. Cost, VERIFY recording, and
  mapping are as before.
Measured on Windows (Ryzen 7 9800X3D): one full 4 MiB read of dense transcript lines takes about
18 ms (`BenchmarkScanWindow`), and a write's usual read is the few KB written in the last 10 s; a
throttled call with its activity line took about 30 ms with the built binary against 41 ms for
the previous release on the same board (process start dominates both).

Brief injection. The agent gets `Your task card from the agent-kanban board:` and a newline, then
the text of section 9.2 for the card its label names: the brief, or the stop line for a card it
must not work on. It is plain task data, said openly, because Codex agents decline to act on what
reads as hidden instructions.

- Claude Code: `pre-tool-use` puts it in the spawn itself. Its payload has the Agent call's
  `tool_input` and `tool_use_id`; the label is `tool_input.name`, else, for a prompt that is the
  board's spawn line (`^You work card k<id>\b`), the label 9.1 gives that card with the model from
  `tool_input.model`, else the `[<model>]` of `description`, else `unknown`. When that names a
  card (rules below) the hook auto-starts it, writes `runtime/spawns/<tool_use_id>.json`
  (`{schema, session, tool_use_id, card, label, model, at}`, kept a day), and prints
  `{"hookSpecificOutput":{"hookEventName":"PreToolUse","updatedInput":<the call's input>}}` with
  the prompt followed by a blank line and the brief, every other field as given. It never sets
  `permissionDecision`, so the user's permission rules apply as before. It needs no wait, and
  several spawns in one message each get their own card. A subagent's own Agent calls
  (`agent_id` present) are left alone.
- Claude's `subagent-start` then neither waits nor injects when the session has a pre-tool-use
  record from the last hour, so the brief never arrives twice. The agent maps to its card through
  the record once its meta file names the call (`toolUseId`), on its first PostToolUse at the
  latest. Without such a record (no pre-tool-use entry) it injects as for Codex.
- Codex: `subagent-start` injects it as `additionalContext`, after the auto-start. Codex fires
  PreToolUse for `collaborationspawn_agent`, but its `message` is encrypted and `updatedInput` is
  ignored.

- The card is the one a `k<id>-` or `k<id>_` label names (a card that is gone gets the stop line),
  else the In flight card whose `agent.label` equals the label (rule 2). Rule 3 never picks a
  card here: a guess must not hand an agent a task.
- A card In flight under another label that a running agent works (one mapped to it whose own
  label names it; a timing-rule guess does not count) belongs to that agent, so this one,
  perhaps a helper the orchestrator gave the card's id, gets nothing. With no such agent (a start
  by hand under a mistyped label, say) this agent is the card's and gets the brief.
- At `subagent-start`, Claude's label comes from the meta file or the spawning Agent call
  (below); Codex's from the child rollout. Without a label nothing is injected, and the spawn
  prompt's fallback (`brief <id>`, which also starts the card) applies.

Payload fields, read tolerantly (first present wins; any may be missing):

| Normalized | Claude | Codex (observed fields first; the rest tolerated) |
|---|---|---|
| session | `AGENT_KANBAN_SESSION` when set, else `session_id` | `AGENT_KANBAN_SESSION` when set, else `session_id` (the parent's, also on subagent events), `thread_id`, `conversation_id` |
| agent id | `agent_id` (absent means the main session) | `agent_id` (the child thread; absent means the main session), `subagent_id`, `child_thread_id` |
| label | `name` in the meta file below | the child rollout's `session_meta.agent_path`, last path segment (below); then `task_name`, `agent_name`, `name` |
| agent type | `agent_type` | `agent_type`, `role` |
| model | `model` in the meta file | `model` |
| tool | `tool_name` | `tool_name`, `tool` |
| cwd | `cwd` | `cwd` |

Claude meta file: `agent_transcript_path` with `.jsonl` replaced by `.meta.json` when present;
else `<transcript_path without .jsonl>/subagents/agent-<agent_id>.meta.json`. It is undocumented
(observed fields `name`, `description`, `model`, `agentType`, `toolUseId`); read it best-effort.
Claude Code 2.1.288 wrote it 24 to 360 ms after SubagentStart fired. 2.1.289 writes it, and the
first line of the agent's own transcript, only after the SubagentStart hooks return (seen in the
smoke runs: 0.83 s after a hook that waited 0.8 s, 2.03 s after one that waited 2 s). So the
subagent-start hook reads the label from the spawning call:

- Claude writes the orchestrator's Agent tool call to the parent transcript (`transcript_path`)
  before SubagentStart fires. The hook reads its last 512 KiB and takes the Agent (or Task) call
  whose result names this agent (a background launch's result says `agentId: <id>`), else the
  only call of this agent's type (`subagent_type`, default `general-purpose`) that no other
  subagent claims, by its launch result or its meta file's `toolUseId`. More than one candidate
  (parallel foreground spawns) is never guessed.
- The call's `name` is the label. A model can leave the name out (a haiku orchestrator did, in
  three of four smoke runs): then the card is the one the call's `prompt` names when it is the
  board's spawn line (`^You work card k<id>\b`), and the label is the one 9.1 gives that card,
  with the model from the call's `model`, else the `[<model>]` of its `description`, else
  `unknown`. The same fallback reads the agent's own prompt from the first line of its
  transcript, for clients that write it in time.
- The hook re-reads all of this until it finds a label (the parent transcript at most every
  50 ms) for up to 800 ms, stopping early once a meta file without a name and the agent's
  prompt are both there. With a pre-tool-use record for the session in the last hour it reads
  once and does not wait: the record maps the agent once the meta file names its call
  (`toolUseId`), which also covers unnamed spawns. An unmapped or unlabelled agent's PostToolUse
  events retry without the 10 s throttle for its first 2 minutes; by then the meta file is there.

Codex label: Codex hook payloads carry no `task_name`, nickname, or label (observed:
SubagentStart has the parent `session_id`, `turn_id`, `cwd`, `model`, `agent_id`, `agent_type:
"default"`; a subagent's PostToolUse has `agent_id` and `transcript_path`, which is the child's
rollout; SubagentStop adds `agent_transcript_path` and `last_assistant_message`). The spawn
`task_name` appears in the first line of the child's rollout file as `session_meta.agent_path`
(for example `"/root/k4_add_a_shout_flag_gpt_6_luna"`); its last path segment is the label. Read
it best-effort from `agent_transcript_path`, or from `transcript_path` on a subagent event; when
neither is the child's rollout (SubagentStart carries only the parent's), fall back to the glob
`rollout-*-<agent_id>.jsonl` in the folder of those paths, beside the parent's rollout. The
`session_meta` must be for that `agent_id`; its `agent_nickname` is the last resort. The rollout
may not exist yet at SubagentStart, so the same 800 ms wait and 2-minute retry apply.

Mapping an agent to a card, first match wins:

1. The label matches `^k([0-9]+)[-_]` (case-insensitive) and that card exists. Labels are
   `k<id>-<short-task>-<model>` in Claude (`name`) and `k<id>_<short_task>_<model>` in Codex
   (`task_name`).
2. The label equals the `agent.label` of an In flight card.
3. Exactly one In flight card of the same client was started within the last 120 s and has no
   mapped agent.
4. Otherwise `card` is 0: the agent is listed as unmapped and the card still shows git activity
   and notes.

Branch auto-fill: Claude's isolation worktrees name their own branches (`worktree-agent-<id>`),
so `start` often cannot know the branch. When a `subagent-start` payload, or that agent's first
`post-tool-use`, maps to a task card outside Done, and its `cwd` is inside a git worktree other
than the main checkout, the hook records that worktree's branch on the card when the card has
no `branch`, or when its recorded branch does not exist in git (no loose ref, no `packed-refs`
line, and `git show-ref --verify` disagrees; when it cannot tell, it keeps the recorded one).
Read the worktree's branch from its `.git` file and `HEAD` (`ref: refs/heads/<branch>`). Write
it with a stale-checked edit whose base is the old value, so a branch someone set meanwhile is
never overwritten: `Edit(hookActor, id, Patch{Branch: &b}, &Patch{Branch: &old}, "edit")`,
ignoring `stale` and `invalid`. Replacing a missing branch also adds a note to the card: `branch
<old> does not exist in git; recorded the agent's worktree branch <new>`. A detached HEAD or a
cwd in the main checkout records nothing. Without hooks, the git poller finds the branch instead
(section 4.2, branch discovery).

## 9. brief

`brief` has two readers. The orchestrator never reads or pastes the brief: it spawns the agent
with the card's label and a one-line prompt, from the session summary (`list --summary`,
section 4.2) or `brief <id> --dispatch --model <m>`, and the hooks start the card (section 8).
The agent gets its own instructions, addressed to it, in its context, or runs `brief <id>` when
they are missing. Both fail with `invalid` for a decision or a draft.

Fallback start. The agent form starts its card when it is still a Ready task that is not
blocked: an agent runs its brief when the hooks gave it none, which is also when they could not
start the card (no hooks, or a spawn without the label they map by; an orchestrator can leave
Claude's Agent `name` out). It is `start` with actor `agent` and no session (so no lease: the
dispatch already happened), the model from `--model` (the spawn prompt carries it, because
without hooks nothing else tells the board which model runs the card; empty or the literal
`<model>` give `unknown`), the label `k<id>-<slug>-<model>` (Codex: `k<id>_<slug>_<model>`), the
session's client, and no branch. The hooks' mapping rule 3 then attaches
the agent on its next tool call, and branch auto-fill records its worktree branch. A card in
any other lane, In flight included, is left alone. It is silent; the brief prints either way.
Before it, merged work lands as at a hook's auto-start (section 8).
The orchestrator never runs the agent form (it would start the card); it uses `--dispatch`.

### 9.1 brief --dispatch (the orchestrator)

One line, the spawn:

```
Spawn: Agent tool, name "k12-add-json-flag-sonnet", description starting "[sonnet]", prompt "You work card k12. Your brief is in context; if missing, run `.agent-kanban/agent-kanban brief 12 --model sonnet` (Bash tool)."
```

Codex (`--client codex`):

```
Spawn: spawn_agent, task_name "k12_add_json_flag_gpt_5_5", fork_turns "none", model gpt-5.5, message "You work card k12. Your brief is in context; if missing, run `.agent-kanban/agent-kanban brief 12 --model gpt-5.5`."
```

- The prompt says which card the agent works, that its brief is in its context, and the
  fallback command, with the model so the fallback start records it (section 9.2). Claude's
  names the Bash tool, because a PowerShell call cannot run the POSIX launcher; Codex's names
  none. Every byte is the orchestrator's output on every spawn (126 bytes for Claude with
  sonnet, 115 for Codex with gpt-5.5, for k12).
- Codex forks the parent's whole history unless `fork_turns` says otherwise: `spawn_agent`'s
  `fork_turns` defaults to `all` (codex-cli 0.158.0), and a full-history fork inherits the parent's
  model and refuses a `model` override. `"none"` gives the agent only its prompt and the injected
  brief, so the model applies and the orchestrator's context is not copied.

- The label is how the card id reaches the hooks (section 8), so the orchestrator copies it
  exactly: Claude's Agent tool `name` (with `description` starting `[<model>]`), Codex's spawn
  `task_name`.
  - Claude (the default, or `--client claude`): `k<id>-<slug>-<model>`. Codex: `k<id>_<slug>_<model>`.
  - The slug is the title lowercased, runs of other characters turned into one separator, the
    first four words, at most 24 characters, with a trailing connector word (`to`, `the`, `and`,
    and similar) dropped. The model part is lowercased with other characters turned into the
    separator (`gpt-5.5` gives `gpt_5_5` for Codex).
  - Without `--model` the model is the literal placeholder `<model>` in the label and the spawn
    line, which the orchestrator replaces with the model it actually dispatches, never "inherit"
    or "default". The hooks record that model on the card (section 8, auto-start).
- No start command is printed: the `subagent-start` hook starts the card when the agent spawns.
  `--json` keeps `start`, the troubleshooting command: it adds `--branch
  <branch>` when the card already names one and `--client codex` for Codex, passes the model as
  given, and double-quotes values a shell would split. Bare `start` is a usage error.
- The launcher is `.agent-kanban/agent-kanban`, except Codex on Windows, which runs commands in
  PowerShell: `.agent-kanban\agent-kanban.cmd`, in the prompt and the start command.
- Client defaults to the session identity's client (section 4), else `claude`.

### 9.2 brief (the agent)

Compact, because it reaches the agent's context on every dispatch (560 bytes for this card,
601 in v1.0; a landed-since section, below, adds about 150):

```
Card k12: Add --json flag to export
Goal: export supports --json with the same fields as the table output.
Why: Users want to pipe export output into jq.
Constraints:
- No new runtime deps (AGENTS.md)
Scope: src/export/
Done when:
- npm test passes with a new --json test
Report: files changed; commands run, exit status, verdict; uncertainty; `Did NOT do/check: ...`.
End it with one line: `VERIFY: pass|fail <check: result>`. Run the Done when checks once, after your last edit. Work alone; commit on your branch before reporting; never edit .agent-kanban/.
```

- A card the user answered on the board (`reply`, section 1.2) gets two lines right after the
  first: `Asked: <ask>` and `User answered: <option label>; <note>` (either part alone when the
  other is absent). The reply stays on the card after `start`, so a later brief repeats it.
- `Why:`, `Constraints:` and `Scope:` are omitted when empty. A constraint with an empty source
  prints without the parenthesis. Scope items are joined with `, `.
- The closing line asks for the Done when checks once, after the last edit: measured board
  agents cost 21% more than backlog agents on the same tasks because they implemented correctly
  and then re-ran their tests and checks many times (one about 9 times).
- `Start here:` follows Scope when the card has `start_here` (schema 2, section 1.2), then one
  `- <item>` line per item.
- Waits-on ids print as a `Waits on: k3, k4 (done)` line after that when present (`(gone)` for
  a card no longer on the board; unmet ones bare).
- Landed since. Cards are written before the work ahead of them lands; when that work changed
  the same files, the brief's pointers go stale and nothing says to keep the new behavior
  working (measured: an agent spent 40% more on a card whose file a just-landed card had
  changed). So when other tasks landed since this card was written in the files it names, a
  section follows (the example card with one, 714 bytes):

```
Landed since this card was written (same files; keep their behavior working, line numbers above may have moved):
- k11 Add --csv flag to export (a1b2c3d)
```

  - At most 3 cards, newest first (Done order), one `- k<id> <title cut to 60> (<short sha>)`
    line each. No section when there are none.
  - Landed since: Done tasks with outcome `landed` whose `updated` (their landing time) is at or
    after the card's `updated`. A started card (`agent` set: In flight, or waiting after a start)
    had its `updated` moved by the start, so for it the window is from `created` to
    `agent.started` instead: the code its agent began from. The hooks build the brief from the
    snapshot before their auto-start, so a spawned agent gets the Ready card's window.
  - Same files: a match between the card's paths and the landed card's, where one path equals the
    other or lies inside it, by whole `/` segments and ignoring case. The card's paths are its
    `scope` items (the leading path of an item that starts with one, else the whole item) and the
    path each `start_here` item leads with (`src/cli.js:42 parseArgs()` gives `src/cli.js`).
    The landed card's are its `scope` and the files its landing commit changed against its first
    parent, `git diff --name-only --relative <sha>^ <sha>` from the board's folder (for a merge
    commit, the whole merged branch; for a recorded branch tip, its last commit). Git runs only
    for landed cards whose scope does not already match, at most 5 calls within 1 s together;
    without git or a repository the scopes alone decide. A card that names no paths gets no
    section and runs no git. Paths are normalized: `\` to `/`, no leading `./` or `/`, no
    trailing `/`; a glob is cut back to the folder before it, and a glob with no folder, `.`, or
    the root names nothing.
- `--model` does not change the agent's brief, and it names no launcher, so it is the same for
  every client and OS. With hooks, agents make no board calls: hooks and git show progress,
  and the `subagent-stop` hook records the closing `VERIFY:` line (section 8). Without hooks,
  the agent runs this one `brief <id> --model <m>` call, which starts its card.
- `--json` prints `{"label", "client", "start", "prompt", "spawn", "brief"}` for either mode,
  where `spawn` is the 9.1 line without `Spawn: ` and `brief` is the agent's text.

What a spawned agent gets in its context for card `<id>` (`hooks.Options.Brief`, section 8) is
this brief when the card can be worked, else one stop line, `Card k<id> <why>. Do not start
work: stop and report that to the orchestrator.`, where `<why>` is `is not on the board`,
`cannot be read (run agent-kanban check)`, `is a decision for the user, not a task`, `is a draft
the user is still shaping`, `is already done`, or `is blocked by k3, k4` (not for a card already
In flight; a merged blocker has already been landed by then, section 8).

## 10. Card agent runs and card-patch

Running a card agent (`tools/internal/kanban/chat`, called by the server):

- The server resolves `settings.card_agent`, or a turn's `model` override (section 5.3), to
  concrete values before calling the runner. `client: "auto"` becomes the lease holder's client
  (else `claude`). `model: "fast"` is the cheap default, `chat.FastModel(client)`: `sonnet` on
  Claude, with no thinking cap, and `gpt-6-luna` on Codex, which codex-cli 0.158's model list
  (`CODEX_HOME/models_cache.json`) describes as its fast and affordable model; when that cache is
  readable and no longer lists it, the client's default runs instead (empty model). The name is
  `fast` for history; measured on card shaping (round 6), sonnet with the digest beat haiku on
  both cost and a blind card review: haiku thinks more, writes more output, and its prompt is
  too short to cache across cards (below). `model: "orchestrator"` becomes the lease
  holder's model when the lease holder runs the same client, else empty (the client's default).
  Any other value passes through as a model name. The runner never receives `auto`, `fast`, or
  `orchestrator`.
- On `chat.ErrSessionLost` (the client no longer has the saved session) the server retries the
  turn once with an empty session id, which starts a fresh session, and saves the new id.
- Card agents are read-only (design section 7): they never get write access, and never
  dispatch.
- Every card agent process gets `AGENT_KANBAN_ROLE=card-agent` (section 8).
- Claude runs as `claude -p --output-format stream-json --verbose --include-partial-messages
  --tools Read,Grep,Glob --strict-mcp-config --mcp-config <empty> --disable-slash-commands
  --setting-sources user --system-prompt-file runtime/card-agent-system.md --max-turns 6
  [--model M] [--resume ID]`, with two environment variables, each only when the user has not
  set it:
  - `CLAUDE_CODE_PROMPT_CACHE_TTL=5m`. The five-minute cache is what an API key gets anyway; on a
    subscription Claude Code would write a one-hour cache, billed at twice the input rate, though
    a card chat's calls come seconds or minutes apart.
  - `CLAUDE_CODE_DISABLE_CLAUDE_MDS=1`. The user's own `~/.claude/CLAUDE.md` is deliberately not
    loaded. `--setting-sources user` keeps the user's settings (login helpers, env) and loads no
    project settings, so no project hooks and no project CLAUDE.md, but it would still load that
    file: stray instructions meant for working sessions (one told agents to go read a folder of
    agent files outside the project), about 250 tokens written to the cache on every card. The
    digest carries the project's instructions, and `card-agent.md` carries the user's writing
    rules that matter in cards: plain, casual wording and never an em dash, in replies and every
    card field.
- The turn cap: `--max-turns 6` (`chat.DefaultMaxTurns`) caps a turn's model calls. A turn that
  hits it ends in claude's `error_max_turns` with no reply, so the runner resumes the session
  once with `--tools ""` and `--max-turns 1` and the message "You reached this turn's limit on
  tool calls, and tools are now off. Reply now ...". Checked with a real Claude (haiku) turn
  capped at 1: the extra call returned a reply and a valid card-patch. The transcript holds that reply; the
  narration before the cap still streamed to the page. The extra call misses the prompt cache
  (the tool list changed), so it is the expensive path; the prompt's own limit (at most two
  file reads) keeps turns well under the cap. A wrap-up that fails too is the turn's error.
- Codex runs as `codex exec --json -s read-only --skip-git-repo-check -C <root> -c
  project_doc_max_bytes=0 --ignore-user-config [-m M] -` (resume: `codex exec resume <id> --json
  -c sandbox_mode="read-only" ...`). `project_doc_max_bytes=0` stops Codex adding AGENTS.md on its
  own; the digest carries it. Codex has no turn cap flag; its limit is the prompt's.
- After a turn the server calls `AddCost(id, Result.Tokens, Result.USD)`; `USD` is nil for Codex.
  The store treats a zero `USD` as none, so a card's `usd` stays null until a real dollar figure
  arrives, and an increment with no tokens and no dollars (a failed turn) is a no-op.
- Cost of a resumed turn: claude 2.1 (`modelUsage`, `total_cost_usd`) and codex 0.158
  (`turn.completed` usage) report the whole session so far, not the turn. The server keeps the
  last report in `chat/NNNN.json` (`reported`) and passes it as `Request.Prior`; the turn's cost
  is the new report minus that. A report smaller than the prior one in any field counts as the
  turn's own (the client started over). Agent-kanban 1.0 added the running totals, so a card
  with several chat turns was overcharged; first turns were right.
- The runner's prompt files live in `runtime/` (section 1).

The project digest (`chat.ProjectDigest`, `chat/digest.go`) is what a card agent knows before it
reads anything. The binary builds it from the repository with no model call:

- Files: `git ls-files` (a bounded folder walk when the project is not a git checkout), without
  `.agent-kanban/`. Every top-level entry shows. Folders open cheapest first while the list fits
  about 5.5 KB; the rest show as one `dir/ (N files)` line. `vendor`, `node_modules`, `testdata`,
  `fixtures`, `third_party`, `dist`, `build`, `out`, `target`, `coverage`, `__snapshots__` and
  `.yarn` never open.
- Commands: one line per manifest at the root or one folder down (at most 6): `package.json`
  scripts with the package manager its lock file names, `go.mod` (`go test ./...`, `go vet ./...`,
  `go build ./...`), Makefile targets, `pyproject.toml` tools (pytest, ruff, mypy, tox, nox; `uv
  run` or `poetry run` when their lock is tracked), `Cargo.toml`. Read, never run.
- Instructions: the start of the root AGENTS.md, then the lines of CLAUDE.md that AGENTS.md does
  not hold, 3000 bytes together.
- STATUS: from `docs/STATUS.md` or `STATUS.md`, the first heading naming a phase through the
  next heading of its level, else a `Phase:` paragraph, else the top; 1500 bytes.
- The whole digest stays under 12 KB. It is deterministic: the same repository state gives the
  same bytes.
- Cache: `runtime/card-agent-digest.json` (`{"schema": 1, "key", "text"}`), keyed by HEAD plus
  the size and modification time of AGENTS.md, CLAUDE.md, the STATUS files and the root
  manifests. A new commit or an edit to one of those rebuilds it; other uncommitted changes show
  after the next commit.
- Placement: Claude's system prompt is the preamble, `card-agent.md`, then the digest; Codex's
  first message is the prompt, the digest, a note on file access, then the board and card. Both
  put it before anything card-specific, so back-to-back turns on any card send a byte-identical
  prefix. With sonnet (cache minimum 1024 tokens) cards 2 and 3 of the meas5 run read about 4500
  prefix tokens from cache. Haiku caches nothing under 4096 tokens: on that tiny project its
  shared prefix (tool definitions, system prompt, digest) was about 4000 tokens, so each card paid
  for it in full (a padded control past 4096: 6122 cached tokens, $0.0094 instead of $0.0149).
- The card agent prompt tells it to answer from the digest first, read at most two files per
  turn, each named in the digest, use Glob or Grep only to find where a name from the request
  lives, and never read `.agent-kanban/`. Replies are deliberately short, by the user's choice:
  one short sentence of at most about 20 words, plus a question only when one is truly needed,
  no lists, no second paragraph, no restating the card; it takes a sensible default and says so
  in a few words; the card-patch carries the content. A question from the user gets a direct
  answer about the work in at most three short sentences. The chat is always about the work
  the card describes: "this", "it" and "what is this" mean the task and the code it touches,
  and the agent never explains what a card, field, lane or board is (users asked about the work
  and got an explanation of cards). Writing rules from the
  user: plain, casual wording and never an em dash, in replies and every card field. Card rules
  it states, from a blind review of the first haiku cards: `done_when` holds 2 to 4 checks, each
  an exact command with its exact output or exit code, naming the new test, plus a check that
  existing behavior still works when the task changes existing code, and whether compared
  stdout ends with a newline; `constraints` only quote rules written in the instruction text or
  a file it read, with that file as `source` (`request` for a rule the user stated), nothing
  inferred; `start_here` gives path and symbol, never a line number, and flags a method call on
  an input that may be undefined. Line numbers go stale when an earlier card lands in the same
  file first, which is the usual order: cards are shaped before the work ahead of them lands
  (section 9.2, landed since).

A card agent ends a reply with at most one fenced block when it changes fields:

````
```card-patch
{"goal": "export supports --json", "done_when": ["npm test passes with a new --json test"], "ready": true}
```
````

- The runner strips every `card-patch` block from the text shown in the chat and applies only
  the last one.
- The block must be one JSON object. Allowed keys: `title`, `why`, `goal`, `done_when`,
  `constraints` (array of `{text, source}`), `scope`, `start_here`, `waits_on`, and `ready`
  (bool). The prompt asks for `start_here` only from files the agent read or from the digest,
  with no line numbers. The store does not enforce that: a human's `--start-here` may hold one.
- Each key is validated on its own, with the normalization and limits of section 1. Valid keys
  apply; invalid or unknown keys are rejected with a reason. A value matching a secret pattern
  is rejected ("no secrets in cards").
- The patch applies as a stale-checked edit (section 3.2) whose base is the card as it was when
  the turn started. A key the user changed meanwhile is rejected as `changed while the agent
  was replying`.
- `ready: true` never marks the card ready. It sets live `suggest_ready`, and the page shows a
  "Mark ready" button; the user's click does the transition.
- Patches apply only to task cards in Ready. In other lanes the whole patch is rejected.
- The result goes into the transcript line's `patch` (`applied` keys and `rejected` reasons) and
  a `card.updated` event with cause `patch`. The page shows rejections as a muted system line.
- An unparsable block is rejected whole and reported the same way.

The store does all of this except finding and stripping the block: the runner parses the block
into `map[string]json.RawMessage` and calls `ApplyPatch(actor, id, patch, base)`, where `base` is
the card (`View.Card`) captured when the turn started. Keys are processed in card order, then
`ready`, then unknown keys. Each key is decoded (wrong type or null: rejected), compared with
`base` (`ReasonChanged`), screened with `SecretIn`, normalized, and validated against the card
with the keys accepted so far; `waits_on` must name existing cards and form no cycle. Accepted
keys apply in one transaction with one `card.updated` (cause `patch`, `fields` the keys whose
values changed); `ready: true` sets `suggest_ready` (event cause `suggest`). `PatchResult` holds
`applied` and `rejected` in the transcript's shape. The whole patch fails (`invalid`) only for a
card that is not a task in Ready.

Review mode. A message on a Review card runs the card agent in review mode, so the user can ask
about work that landed before marking it reviewed or sending it back. It is the same runner,
client, model resolution, tools, turn cap, and cost accounting, with these differences:

- Its own prompt, `chat/card-agent-review.md` (embedded; written to `runtime/card-agent-review.md`,
  and for Claude `runtime/card-agent-review-system.md` with the preamble and digest; for Codex at
  the head of the first message as usual). It helps review what an agent already landed: answers
  about the work in at most four short sentences (a short list only when asked to sum up), checks
  it against the card's `goal` and `done_when`, reads at most three changed files per turn and
  only from the list, never edits, runs, dispatches, or changes the card, and writes plainly with
  no em dashes. The wrap-up message after a turn hits the cap asks for the send-back block instead
  of the card-patch.
- Its first message adds, after the card block (lane `review`), what landed: a `<landed>` block
  with the commit, branch, base, and tip, the VERIFY result, and the changed files with status
  and `+added -deleted` (at most 50 named, then `and N more`), from the same range as `changes`
  (section 5.3); then the agent's report, the newest `report` line of the card's activity log
  (section 1.4), in an `<agent_report>` block. What git cannot tell within 15 s is left out; the
  turn still runs.
- A session belongs to one mode (`chat/NNNN.json` `mode`): the first review turn starts a new
  session even when the card had a shaping chat, and later review turns resume it.
- When the user wants changes, the reply ends with one block:

  ````
  ```send-back
  Add a pricing stance to docs/research/differentiation-plan.md.
  ```
  ````

  The runner strips every `send-back` block (and hides it while streaming, as card-patch), and the
  last one's lines, trimmed and joined with spaces, at most 2000 characters, become the reply
  line's `send_back` (none when it holds a secret). The page offers it as the note of Send back
  (section 5.3, `send-back`); the user decides. A card-patch block in a review reply is stripped
  and never applied.
- Done cards stay without a card agent in the page.

## 11. Orchestrator lease, staleness, pruning

Lease (`runtime/orchestrator.json`):

- The lease is live when `released` is null and either the holder's `pid` is known (above 0)
  and that process is alive and the heartbeat is under 12 hours old, or the `pid` is unknown and
  the heartbeat is under 30 minutes old. A dead pid makes it stale at once.
- Taken by: `hook session-start`, `watch`, and any CLI operation marked "Lease" in section 3.1,
  when the caller has a session identity and the lease is free, released, or stale. Taking it
  from a stale holder emits `orchestrator.disconnected` (reason `replaced`) and then
  `orchestrator.connected`.
- Heartbeat: every CLI call by the holder, `watch` every 60 s, and the holder's hook events.
  Released by `hook session-end` from the holder (`orchestrator.disconnected`, `released`).
- A lease operation by another identified session while the lease is live fails with
  `lease_held` (exit 5): "another session (<client>, since <time>) is the orchestrator; you can
  read and add cards here". Reads, `add`, `edit`, `decide`, `ready`, `note`, `phase` never need it.
- The server checks every 30 s and emits `orchestrator.disconnected` (reason `stale`) when a
  live lease goes stale. The page header shows the connected dot from the board view's
  `orchestrator.connected`.

Agent staleness: an In flight card with no note, phase, verify, hook event, or git change for 10
minutes is stale (section 3.4). The server recomputes every 30 s and emits `agent.stale` when it
flips. Staleness is never committed.

Done pruning: Done is newest first. Every transaction that leaves more than 50 cards in Done
removes the oldest ids from the end of the lane until 50 remain, deletes their card files, their
`live.json` entries, and their `runtime/chat/` files, removes them from every `waits_on`, and
emits `card.deleted` with cause `prune` for each. Git history keeps them.

## 12. Store package API

Import `github.com/DangerDay/agent-skills/tools/internal/kanban/store`. Standard library only.
Every method is safe across goroutines and processes: each takes `runtime/board.lock` for one
transaction, re-reads what it needs from disk, and appends its events before unlocking. There
is no in-memory cache to invalidate. Mutations return `*View` (the card view of section 3.4).
`go doc ./internal/kanban/store` is the full reference; this is the shape to plan against.

```go
const Schema = 3; const DoneLimit = 50; const DirName = ".agent-kanban" // DoneLimit prunes Done only
const SearchIgnore = ".ignore"                              // .agent-kanban/.ignore, "*" (section 1)
const MaxStartHere = 6; const MaxStartHereLen = 200         // start_here limits (section 1.2)
const ModelFast = "fast"; const ModelOrchestrator = "orchestrator" // model settings the server resolves
type Lane string  // Ready, InFlight, WaitingOnMe, Review, Done; AllLanes in board order
func Landed(l Lane) bool                                   // Review or Done: finished work, for waits-on and agents
type Actor struct { By, Session, Client string; PID int } // By: cli, ui, hook, server, card-agent, git, agent
func ActorFromEnv(by string) Actor                         // section 4 session identity

// Finding and creating boards
func Resolve(start string) (root string, err error)        // section 2.1; honours AGENT_KANBAN_ROOT
func InitTarget(start string) (string, error)              // init's default folder
func Init(root string, opts InitOptions) (*Store, *InitResult, error) // InitOptions{Launchers []LauncherFile, Now}
func Open(root string) (*Store, error)                     // no_board when board.json is missing
// Store fields: Now func() time.Time (clock), LockTimeout time.Duration (default 10 s; hooks set 1 s)

// Reads
func (s *Store) Snapshot() (*Snapshot, error)              // Board, Cards, Unreadable, Live, Lease, Seq
func (sn *Snapshot) View(id int) (*View, bool)
func (sn *Snapshot) BoardView() *BoardView                 // GET /api/board and list --json; Server left nil
func (s *Store) Get(id int) (*View, error)

// Card writes (section 3.1)
func (s *Store) Add(a Actor, in NewTask) (*View, error)   // NewTask{Title, Why, Goal, DoneWhen, Constraints, Scope, StartHere, WaitsOn, Draft, Top}
func (s *Store) Decide(a Actor, in NewDecision) (*View, error)
func (s *Store) Edit(a Actor, id int, set Patch, base *Patch, cause string) (*View, error) // base nil: no stale check; cause "edit" or "patch"
func (s *Store) MarkReady(a Actor, id int) (*View, error)
func (s *Store) Delete(a Actor, id int) error
func (s *Store) Reorder(a Actor, id, before int) ([]int, error) // before 0: end of lane; returns the lane order
func (s *Store) Start(a Actor, id int, agent AgentRef, branch string) (*View, error)
func (s *Store) Land(a Actor, id int, commit string) (*View, error)
func (s *Store) LandMerged(a Actor, id int, branch, commit string) (*View, error) // git poller: lands only while id is In flight on branch; else nil view, no error
func (s *Store) Record(a Actor, id int, path string) (*View, error) // land --recorded-in
func (s *Store) Requeue(a Actor, id int) (*View, error)
func (s *Store) Drop(a Actor, id int) (*View, error)
func (s *Store) WaitOnMe(a Actor, id int, reason string) (*View, error)
func (s *Store) WaitOnMeWith(a Actor, id int, in NewAsk) (*View, error) // with options
func (s *Store) Reply(a Actor, id int, option, note string) (*View, error)
func (s *Store) Answer(a Actor, id int, option, note string) (*View, error)
func (s *Store) Reopen(a Actor, id int) (*View, error)
func (s *Store) Reviewed(a Actor, id int) (*View, error)  // Review to the top of Done
func (s *Store) ReviewedAll(a Actor) ([]int, error)        // every Review card to Done; their ids, [] when none
func (s *Store) SendBack(a Actor, id int, note string, ready bool) (*View, error) // the new Ready card; the original to Done
func (s *Store) RecordLanding(a Actor, id int, g GitSummary) error // GitSummary{Branch, Ahead, FilesChanged, Base, Tip} on a Review card's live entry; emits git.activity; no-op outside Review
func (s *Store) AppendActivity(id int, entries ...ActivityEntry) error // card id's activity log (section 1.4), O_APPEND without the lock, capped at 48 KiB
func (s *Store) ReadActivity(id int) ([]ActivityEntry, error) // the log sorted by at (stable); [] when missing
func ActivityFile(id int) string // "activity/NNNN.jsonl", under runtime/
func (s *Store) RequestStop(a Actor, id int, then string) (*View, error)
func (s *Store) AddCost(a Actor, id int, tokens int64, usd *float64) (*View, error) // zero usd = none; empty increment = no-op; decisions: day totals only
func (s *Store) UpdateSettings(a Actor, settings *Settings, cats *[]Cat) error // nil leaves one alone
func (s *Store) ApplyPatch(a Actor, id int, patch map[string]json.RawMessage, base *Card) (*PatchResult, error) // section 10
// PatchResult{Applied []string; Rejected []Rejection{Field, Reason}; View *View}; ReasonChanged is the stale-key reason

// Live state
func (s *Store) Note(a Actor, id int, text, verify string) error // verify "", "pass", "fail"
func (s *Store) Phase(a Actor, id int, phase string) error
func (s *Store) Touch(a Actor, id int, at time.Time) error // activity without an event (git poller)
func (s *Store) SuggestReady(a Actor, id int, on bool) error
func (s *Store) UpdateLive(a Actor, fn func(l *Live, emit EmitFunc) error) error // hook ingestion
func (s *Store) PeekLive() *Live                           // lock-free read for hook throttling
// LiveAgent: Client, AgentID, Session, Label, AgentType, Model, Card, Started, LastSeen, Stopped,
// LastTool, LastTarget, Tokens, Said, SaidAt, RunTokens, Tally (section 1.4); AgentView (a card view's
// live.agents) adds last_tool, last_target, last_seen, tokens, said, said_at, run_tokens, never the tally

// Events (section 6)
func (s *Store) Emit(a Actor, typ string, card int, data map[string]any) (Event, error) // view attached for the types in 6.2 that carry one
func (s *Store) NewTailer(after int64) *Tailer             // (*Tailer).Poll() (events []Event, resync bool, err error)
func (s *Store) ReadEvents(after int64) ([]Event, error)
func (s *Store) TailEvents(maxBytes int64) ([]Event, error) // the newest events within the log's last maxBytes, oldest first (GET /api/activity)
func (s *Store) LastSeq() (int64, error)

// Lease (section 11)
func (s *Store) Lease() (LeaseStatus, error)               // LeaseStatus.HeldBy(session)
func (s *Store) AcquireLease(a Actor) (LeaseStatus, error) // take if free or stale, heartbeat if held, else lease_held
func (s *Store) Heartbeat(a Actor) error                   // holder only, at most every 30 s; call on every CLI command
func (s *Store) ReleaseLease(a Actor) error                // hook session-end
func (s *Store) ExpireLease(a Actor) (bool, error)         // the server's 30 s check; emits disconnected (stale) once

// Runtime files and the server lock
func (s *Store) LockServer() (release func(), err error)   // serve holds it for its life
func (s *Store) RuntimePath(name string) (string, error)   // name stays inside runtime/
func (s *Store) ReadRuntime(name string, v any) error
func (s *Store) WriteRuntime(name string, v any) error     // atomic, mode 0600 (server.json, chat/NNNN.json, watch/*.json)
func (s *Store) AppendRuntime(name string, line []byte, maxBytes int64) error // transcripts and logs, capped
func (s *Store) RemoveRuntime(name string) error

// Check and helpers
func Check(root string) *Report                            // Report{OK, Failures, Warnings, Cards, Findings}; Render(w)
func OneLine(s string) string                              // the store's string normalization
func SecretIn(text string) (what string, ok bool)          // card-patch secret rejection
func MarshalIndent(v any) ([]byte, error)                  // --json output, key order kept
func MarshalCompact(v any) ([]byte, error)                 // HTTP bodies and SSE data
func CardFileName(id int) string
type Error struct { Code, Message string; Card *View }      // Card set on stale
func CodeOf(err error) string; func ExitCode(err error) int; func HTTPStatus(err error) int
```

`Patch` has pointer fields (`*string`, `*[]string`, `*[]Constraint`, `*[]int`, `*[]Option`)
with the card's JSON key names, so decoding a request's `set` or `base` with unknown keys
disallowed leaves absent keys nil. `Patch.StartHere` (`start_here`) is a task field like `scope`:
stale-checked, normalized to one-line items with empty ones dropped, at most `MaxStartHere` items
of `MaxStartHereLen` characters. `Card.StartHere` is always non-nil on a task card. `Reopen`
copies it, and so does `SendBack`, which reopens through the same code. `Land` and `LandMerged`
land into Review while `Settings.Review` (`review`) is on. `Init` writes `.agent-kanban/.ignore` when missing, on new and existing boards, and
lists it in `InitResult.Created`.

## 13. Deviations from the design

1. Writes go through the store under the file lock, not through the server. The design routes
   CLI writes through the running server. Here the CLI, the server, and hooks all write with the
   same store code under `board.lock`, and the server learns of changes by tailing
   `events.jsonl`. Reason: one write path instead of two, nothing lost while the server
   restarts, no HTTP client in every command, and hooks never wait on a server. The server
   still auto-starts with every command.
2. Revisions are content hashes plus per-field bases, not numbers tracked in runtime. Reason:
   they survive server restarts, git pulls, and hand edits with no runtime bookkeeping, and an
   edit only conflicts when the same field changed.
3. Only `draft` is stored as a badge. `blocked` derives from `waits_on`, `verifying` from the
   live phase, `stopping` from the live stop request. Reason: transient state stays out of
   committed files (the design's own rule for runtime data), and derived badges cannot drift.
4. Added card keys: `ask` (the Waiting on me line the page shows), `agent` (model and label for
   the card face), `outcome` (Done shows landed, dropped, or answered), `reopened_from` (the
   design's reopen link). Decision cards carry only decision keys, and `answer` is an object
   with `recorded_in`. Reason: the design's UI needs them and has no place for them.
5. `drop` moves the card to Done with outcome `dropped`. The design does not say where dropped
   cards go; Done keeps the record that the work was tried.
6. Answering a decision moves it to Done at once; the orchestrator then records it in the
   instructions or STATUS and runs `land <id> --recorded-in <path>`. `list` shows answered
   decisions as `not recorded` until then. Reason: the user's click should clear Waiting on me,
   and the obligation to record stays visible without a lane of its own (Review, deviation 20,
   holds only landed tasks).
7. Verify results come from `note --verify pass|fail`, and from the `VERIFY: pass|fail` line an
   agent's final report ends with, which the `subagent-stop` hook records the same way. The
   design's header shows a last verify result and cats react to it, but no command reported one.
   The line costs the agent no board call (deviation 13).
8. `watch --once` and per-session watch cursors. Reason: Codex picks changes up on its next turn
   and needs a cheap way to ask; cursors stop Monitor re-arms from losing events.
9. Client hooks run `agent-kanban hook session-start` rather than `up`; it takes the lease and
   then does what `up` does. Reason: one hook command form, and the payload's session id is
   available there. `up` is unchanged for people and scripts.
10. The main checkout is found by reading `.git` and `commondir` directly, falling back to
    `git worktree list` only for unusual layouts. Same result as `git rev-parse
    --git-common-dir` without starting git in every hook.
11. `runtime/.gitignore` containing `*` is written in addition to the `.gitignore` line, so
    runtime files stay untracked even if someone removes that line.
12. Strings are normalized to one line instead of rejected, so pasted or wrapped text never
    fails an edit; lists hold multi-line content.
13. Per-task bookkeeping moved out of model turns. The design's flow is orchestrator `list`,
    `start`, and `land` calls and agent `note` and `phase` calls; each is a full model turn over
    the caller's context, and design section 15 measured board mode at 10 to 12% more than a
    plain backlog without card shaping. Now the `session-start` hook puts the board summary
    in the orchestrator's context, the `subagent-start` hook starts the card the spawn label
    names and puts its brief in the agent's context, the `subagent-stop` hook records the agent's closing `VERIFY:` line, the git poller
    lands a card when its branch merges, and `brief --dispatch` is one spawn line. `start`,
    `land`, `note`, and `list` stay as manual fallbacks (sections 4.2 and 8).
14. Four hook events print: `session-start`, `prompt-submit`, and `subagent-start` emit one
    `hookSpecificOutput` object that adds context, and Claude's `pre-tool-use` one that rewrites
    the Agent call's prompt (`updatedInput`, no permission decision). The design keeps hooks silent because
    session-start output is injected into context; here that injection is the point, and every
    other event stays silent. They read files only, and print nothing when late or empty.
    `session-start` is now sync and never waits for the server (design section 6 had it async).
15. Two more actors: `git`, the git poller landing a card (section 4.2, land), and `agent`, an
    agent's own `brief` starting its card (section 9.2). Neither has a session, so they never
    take the lease and are never the watcher's own session.
16. New boards' card agent model is `fast`, the cheap default (sonnet on Claude, gpt-6-luna on
    Codex), not the orchestrator's.
    The design picked the orchestrator's model because shaping is planning work; measured
    (design section 15), the card agent was the biggest per-task cost difference against a plain
    backlog. Shaping now starts from a binary-built project digest instead of the agent reading
    the instructions and STATUS itself, and a turn can ask for the orchestrator's model when it
    needs more (the page's "Think harder"). Boards from 1.0 keep their setting. Codex's
    gpt-6-luna is untested live: only Claude card shaping was measured.
17. Card agents load no project settings and no automatic CLAUDE.md or AGENTS.md
    (`--setting-sources user`, `project_doc_max_bytes=0`); the design's "startup instructions"
    reach them through the digest (section 10), capped, the same bytes for both clients.
18. Task cards carry `start_here` (schema 2): pointers from the card agent's own reading for the
    agent who does the work, so that exploration is not paid for twice.
19. Claude Code's /clear starts a new session id in the same client while the old session's lease
    is still live, which would leave the cleared conversation unable to dispatch. `session-start`
    with source `clear` takes the lease over from a holder of the same client (section 8), unless
    both pids are known and differ. Another session of the same client with an unknown pid can
    lose the lease this way; that is the rarer case.
20. A fifth lane, Review, between Waiting on me and Done (schema 3; sections 1.1 and 3.1). The
    design has four lanes and lands work straight into Done. The user asked for a place to see
    finished work without being asked anything: "waiting on me tells me the agent is asking me
    something and needs my attention. review is it's done and i can check it out if i need
    to." So Review blocks nothing (waits-on, briefs, and the orchestrator treat it as done),
    is never pruned, and empties only by the user's Reviewed, Reviewed all, or Send back.
    `settings.review` off restores the design's behavior.
21. Waiting on me tasks answer on the board (schema 4; sections 1.2, 3.1, 5.3). The design has
    the user answer only decision cards with buttons; a task parked with `wait-on-me --reason
    "Your decision: ...?"` showed only text, so the user could not answer it on the board. Now
    `wait-on-me` takes `decide`'s `--option` flags, the page shows the options as buttons and
    always offers a one-line reply, and `POST /api/cards/{id}/reply` puts the card back at the top
    of Ready with the reply, which the orchestrator hears as it hears an answer (`watch`:
    `answered`) and the next agent reads first in its brief.

## 14. Open questions and settled points

Settled:

- Page events: the page uses `EventSource` with `?token=` for `GET /api/events`; every other
  request uses the `X-Agent-Kanban-Token` header (section 5.1).
- Leftover worktrees: `tools/internal/worktrees` exports a read-only
  `Leftovers(root string) ([]worktrees.Leftover, error)`, with `Leftover{Kind, Name, Branch
  string; Active time.Time}` and `ErrNoBoard`. The server's header warning, its
  `worktree.leftovers` event, and the branch graph's `leftover` state call it; it applies the held-work rule of section 1.
- Replies to In flight chat: the orchestrator answers a message with `note <id>`, which the
  drawer shows inline in the card's chat. No new command.

Open:

1. Codex: `CODEX_THREAD_ID`, the payload fields, SessionEnd, and the label's place in the
   rollout are now observed (sections 4 and 8). Still unchecked: the hook trust prompt, and
   whether the rollout's `session_meta` line format is stable across Codex versions.
2. Store: `check`'s secret patterns duplicate a few high-signal rules from
   `tools/internal/secretscan`, which exports no scanning function. Exporting one there would
   remove the copy. `store.SecretIn` and `store.OneLine` are exported so the chat runner can drop
   its private copies now.
3. Launchers and hook configs: pass `--client claude` or `--client codex` explicitly rather than
   relying on environment detection.
4. Line endings: with `core.autocrlf` on, git checks `.agent-kanban/` files and the store's golden
   test files out with CRLF. `check` and the golden tests tolerate that, but a `.gitattributes`
   entry (`.agent-kanban/** text eol=lf` in projects, and
   `/tools/internal/kanban/store/testdata/** text eol=lf` here) would stop the conversion.
5. Leads (built, measured and rejected in round 7; do not retry blind): the binary ranked the
   tracked files against the request (BM25 plus a bonus for path matches) and put an outline of
   the best five (declarations and the lines holding the request's rarest words) in the first
   message. With a one-round tool rule, range reads, a 5000-token Read cap and no Glob, a card
   cost about 35% less on four requests against this repository ($0.034 against $0.052 with the
   prefix cached, 2 model calls instead of about 4). An opus critic checking every claim against
   the code preferred the round 6 cards in 15 of 20 blind pairs. The leads cards verified less:
   constraints credited to the request or AGENTS.md when neither said it, a subcommand and a
   struct field that do not exist, a README example that does not exist, constraints dropped,
   `start_here` items turned into open decisions. The code was removed. A retry needs the same
   blind check against the code, not only a cost run.
6. Batch shaping (designed, not built): one chat message lists several tasks and one card agent
   turn returns a card for each. Measured once in round 7 as a raw `claude -p` turn with the
   leads prompt of item 5, per-task leads and a note asking for the extra cards in a `cards`
   array: $0.016 a card against $0.034 for that prompt's single turns, in one model call that
   read no files, with shorter cards. Given item 5, expect the same quality loss from skipping
   reads; quality is unjudged. Building it needs a `cards` key in card-patch (objects with the
   other keys, each creating a draft task in Ready and patched like the first card, the created
   ids in the transcript line's `patch`), a prompt rule or a server note for when to use it, and
   a rule for the turn's cost, which lands on the first card.
7. Short replies (round 7): the prompt lets the reply name a default in a few words. Forbidding
   assumptions and defaults in the reply (put them in `why` instead) made replies shorter (156
   characters on average against 252) but made the agent read more to confirm what it could no
   longer voice: two of four cards used all 6 turns and took the wrap-up call, $0.077 a card
   against $0.056 (one run each, four requests). The same happened in two earlier runs, so the
   wording was dropped.
8. Re-verification by board agents: the brief's closing line asks for the Done when checks once,
   after the last edit (section 9.2), because board agents cost 21% more than backlog agents on
   the same tasks by re-running tests and checks. The final measurement saw no clear cut: board
   agents still ran the tests 2.0 to 2.7 times per task, backlog agents 1.2 to 1.6. The line
   stays (it is short and costs nothing to follow); the cause is not found. Untried: moving it
   next to the `Done when:` list, or saying why repeats waste.
