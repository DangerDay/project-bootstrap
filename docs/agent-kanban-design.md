# agent-kanban design

Status: v1 built 2026-10-02; token-saving round 2026-10-05 (section 15). Decisions marked
**(user)** came from the user's design interview.
Where the build differs from this document, `tools/internal/kanban/CONTRACT.md` is the source
of truth (its section 13 lists the deviations). Measured token results are in section 15.

## 1. What it is

A tiny local kanban board that replaces `docs/BACKLOG.md` for projects that opt in. It shows
the plan and what agents are doing right now, live, in the browser. Instructions, STATUS,
runbooks, and the rest of project-bootstrap stay as they are.

Goals:

- See agents working live, plan and prioritize, and see what waits on the user. **(user)**
- Lower the tokens spent on planning and organizing. The board, cards, lanes, file layout,
  and rules ship prebuilt; the model only supplies content. **(user)**
- Work in Claude Code and Codex. **(user)**
- Be self-sufficient: usable on its own and offered by project-bootstrap. **(user)**

Non-goals:

- Sharing or syncing with other people. One user, one machine at a time. **(user)**
- Browsing history. A Done log of the last 50 tasks is enough. **(user)**
- Running work while no Claude Code or Codex session is open. Ready cards wait. **(user)**
- Holding intent or evidence. Settled decisions still go in the startup instructions and
  facts in STATUS; a card only links to them.

## 2. Packaging

- A new top-level skill folder, `agent-kanban/`, listed in both `claude/skills.json` and
  `codex/skills.json`. One bundle serves both clients; no variant unless runtime conventions
  force one. **(user: own skill, used by bootstrap)**
- Go source under `tools/` like the other tooling; built for the same six platforms into
  `agent-kanban/bin/`, published as release assets. Estimated 6 to 8 MB per
  binary (HTTP server plus embedded page; no SQLite).
- project-bootstrap keeps working without it. When the skill is installed, bootstrap offers
  the board; BACKLOG.md stays the default. The answer is recorded either way and not
  re-offered. **(user: offer, never force)**
- Bootstrap does not copy or bundle the board's binaries. It only references the skill when
  present, so installing bootstrap alone never leaves a broken reference.

### Per-project footprint

`agent-kanban init` is deterministic and makes no model calls. It creates:

```
.agent-kanban/
  agent-kanban          POSIX launcher (committed)
  agent-kanban.cmd      Windows launcher (committed)
  board.json            lanes, order, settings, cats (committed)
  cards/0001.json ...   one file per card (committed)
  runtime/              live state, gitignored
```

and appends `.agent-kanban/runtime/` to `.gitignore`.

The launcher is a few KB. **(user)** It looks for the binary in this order and runs the one
for the current platform:

1. `AGENT_KANBAN_BIN` if set.
2. Project skill roots: `.claude/skills/agent-kanban/`, `.agents/skills/agent-kanban/`.
3. Personal skill roots: `~/.claude/skills/agent-kanban/`, `~/.agents/skills/agent-kanban/`,
   `$CODEX_HOME/skills/agent-kanban/` (default `~/.codex/skills/`).

If none is found it prints which roots it checked and how to install the skill, and exits
non-zero. The cards stay plain JSON anyone can read. Updating the skill updates every project;
the `schema` field lets a newer binary migrate older files.

## 3. Data model

### Committed vs runtime

| Committed (`.agent-kanban/`) | Runtime (`.agent-kanban/runtime/`, gitignored) |
|---|---|
| `board.json`: lane order, next id, settings, cat roster | `server.json`: port, pid, access token |
| `cards/*.json`: card content and status | `events.jsonl`: live event log, trimmed |
| Done cards, last 50 | activity feed, heartbeats, agent-to-card map |
| per-card cost totals | card chat session ids and transcripts |

Committing live state would keep main permanently dirty and conflict on every landing, so
anything that changes every few seconds stays in runtime. **(user: storage committed)**

### board.json

```json
{
  "schema": 1,
  "next_id": 16,
  "lanes": {
    "ready": [12, 14, 15],
    "in_flight": [9],
    "waiting_on_me": [7],
    "done": [11, 10, 8]
  },
  "settings": {
    "card_agent": { "client": "auto", "model": "orchestrator" },
    "notifications_asked": false,
    "cats": { "enabled": true, "calm": false, "sound": false }
  },
  "cats": [
    { "name": "Miso", "coat": "orange", "personality": "sleepy" }
  ]
}
```

Lanes and order live in the index, not in cards, so a reorder or move changes one line in one
file instead of rewriting every card below it.

### Card

Cards are simple JSON. **(user)**

```json
{
  "schema": 1,
  "id": 12,
  "kind": "task",
  "title": "Add --json flag to export",
  "badges": ["draft"],
  "why": "Users want to pipe export output into jq.",
  "goal": "export supports --json with the same fields as the table output.",
  "done_when": ["npm test passes with a new --json test"],
  "constraints": [{ "text": "No new runtime deps", "source": "AGENTS.md" }],
  "scope": ["src/export/"],
  "waits_on": [],
  "branch": null,
  "landed": null,
  "cost": { "tokens": 0, "usd": null },
  "created": "2026-10-02T14:00:00Z",
  "updated": "2026-10-02T14:05:00Z"
}
```

A decision card (`"kind": "decision"`) adds `question`, `options` (each with `id`, `label`,
`consequence`), `recommendation`, and `answer`. It lives in Waiting on me until answered.

Rules:

- The binary is the only writer. Fixed key order, 2-space indent, trailing newline, so the
  same card always serializes the same way and diffs show only real changes.
- Lists are arrays, one item per line in the diff. No long strings with escaped newlines.
- Ids are sequential per project; files are zero-padded (`0012.json`).
- Lanes: `ready`, `in_flight`, `waiting_on_me`, `done`. **(user: four lanes)** Later the user
  added `review` between `waiting_on_me` and `done`: landed work they can check, or not, that
  blocks nothing (schema 3, CONTRACT.md deviation 20).
- Badges: `draft`, `blocked`, `verifying`, `stopping`. The orchestrator skips Ready cards
  that are `draft` or `blocked`.
- When Done exceeds 50, the oldest card files are deleted; git history keeps them. **(user)**
- `landed` holds the landing commit sha once the work is on main.

### Who writes, and worktrees

- When the server runs, every write goes through it (CLI calls hit it over localhost). When
  it isn't running, the CLI writes directly under a file lock.
- Edits carry the revision they were based on (tracked in runtime). A stale edit is refused
  and the UI shows the newer card, so the user and agents never silently overwrite each other.
- Agent worktrees hold stale copies of `.agent-kanban/`. Agents never read or write those
  files; the CLI finds the main checkout through `git rev-parse --git-common-dir` (or walks
  up to `.agent-kanban/` when there is no git) and always uses the live board.
- Landing refuses an agent branch that touches `.agent-kanban/`, so stale board files never
  merge back over current ones.
- The board never commits. Board changes ride along with each landing commit, plus a
  sweep-up commit in the next session-start sweep, when committing is authorized. Otherwise
  they stay uncommitted like any other edit. The survey and sweep treat `.agent-kanban/` changes as
  expected, not stray work.

## 4. CLI

The CLI is the client-neutral interface: anything with a shell can use it. Reads print
compact plain text by default (cheaper for models than raw JSON); `--json` is for scripts and
the UI. `--help` is the reference, so the project instructions only need two lines.

| Command | Who uses it | What it does |
|---|---|---|
| `init [--template bootstrap]` | bootstrap, user | Create `.agent-kanban/`; template seeds starter cards (v1.1) |
| `up` / `down` / `serve` | hook, orchestrator | Start the server if needed and open the browser if no tab is connected; stop it; run in foreground |
| `list [--lane L]`, `show <id>` | everyone | Compact board summary; one card |
| `add`, `edit <id>`, `ready <id>`, `delete <id>` | orchestrator | Create and change cards directly |
| `decide --question ... --option ... --recommend ...` | orchestrator | Post a decision card to Waiting on me |
| `brief <id>` | orchestrator | Render the card as a full brief: Goal, Constraints with sources, Scope, Done when, Report ending `Did NOT do/check:` |
| `start <id> --agent <name> --model <m> --branch <b>` | orchestrator | Move to In flight and register the agent |
| `note <id> "<text>"`, `phase <id> <working\|verifying\|landing>` | working agent | One-line progress; doubles as a heartbeat |
| `land <id> --commit <sha>`, `requeue <id>`, `drop <id>` | orchestrator | Finish, put back, or abandon |
| `wait-on-me <id> --reason "<text>"` | orchestrator | Move a card to Waiting on me |
| `watch` | orchestrator | Print one line per change the orchestrator must act on (section 6) |
| `hook <event>` | client hooks | Read the hook payload on stdin, record it, print nothing |
| `check` | audit, user | Validate index vs files, required fields, schema |

Every command starts the server if it isn't running, so the first board command of any
session brings the board up even without a hook.

## 5. Live tracking

Three sources, most trustworthy first:

1. **Derived from git.** While cards are In flight the server polls git: worktree exists,
   commits made, files changed, branch merged into main, leftover worktrees and branches.
   Nobody has to report these.
2. **Hooks, silent.** Hook commands run outside the model and print nothing, so they cost
   zero tokens. Session-start hook output would be injected into context, so it must stay
   silent too.
   - Claude Code: `SubagentStart`, `SubagentStop`, and `PostToolUse`. Tool hooks inside a
     subagent carry `agent_id` and `agent_type`; a missing `agent_id` means the main session.
   - Codex: hooks are stable and on by default, with `SessionStart`, `SubagentStart`,
     `SubagentStop`, and `PostToolUse`. Project hooks may need a one-time trust.
3. **CLI calls.** The orchestrator calls `start`, `land`, and friends; working agents call
   `note` and `phase`. Every call is a heartbeat.

Mapping an agent to its card: the card id goes in the agent's label at dispatch, which the
Operating model already requires to carry the model name.

- Claude Code: `name` `k12-<short-task>-<model>`. Hook payloads have `agent_id` but not the
  name; the board reads the name from the transcript's sibling `agent-<id>.meta.json`.
- Codex: `task_name` `k12_<short_task>_<model>`.
- If the mapping can't be made, the card still shows git-derived activity and notes.

In flight card face: model, elapsed time, phase, and the latest note. **(user)** An advanced
dropdown shows the activity feed (tool calls from hooks, files changed from git, notes),
capped and runtime-only. **(user, v1.1)** A card with no note, hook event, or git change for
10 minutes gets a stale flag, so a dead agent never looks busy.

### Cost (v1.1)

Shown only where it is free to collect. **(user)**

- Claude subagents: sum `usage` from the subagent transcript, deduplicated by message id.
  Per-step output tokens are undercounted, so totals show as approximate.
- Claude card chats: the headless result's `total_cost_usd` and `modelUsage`.
- Codex: tokens from `codex exec --json` and the rollout's cumulative `token_count`. No
  dollar figure; Codex cards show tokens only.

Per-card totals are committed on the card; the header shows today and project totals.

## 6. Orchestrator integration

### Operating model text

The template gains one item when the board is chosen:

```markdown
- Work queue: agent-kanban (`.agent-kanban/agent-kanban`). Reconcile with `list` at
  session start. Dispatch the top Ready card that isn't draft or blocked, using
  `brief <id>`; put the card id in the agent label; call `start`, then `land`, `requeue`, or
  `drop`. Agents report with `note` and `phase` and never touch `.agent-kanban/` files.
  Board commands are the orchestrator's own work. Post questions for the user with `decide`.
```

and the backlog item reads "Work queue: docs/BACKLOG.md" when it isn't. The rules
themselves (done-when, waits-on, one landing owner) are the same in both modes.

### Starting the board

The board starts with the session and opens the default browser only if no board tab is
already connected. **(user)** The page holds a live connection, so the server knows.

- Claude Code: a `SessionStart` hook with matcher `startup|resume`, `async: true`, running
  `agent-kanban up` silently.
- Codex: a `SessionStart` hook running the same command.
- Without hooks: the orchestrator's first `list` starts it.
- The hook is offered, not forced, like the worktree sweep hook, and observed firing before
  it is called automatic.
- The server exits after 30 idle minutes with no tab connected and no CLI calls.

### One orchestrator

The first session to attach holds the orchestrator lease and heartbeats it. A second session
on the same project gets a notice and can read and add cards but not dispatch. The header
shows whether an orchestrator is connected.

### Waking the orchestrator

The orchestrator only acts when it gets a turn. Board changes that need it must create one.

- Claude Code: the orchestrator runs `agent-kanban watch` under the Monitor tool, which feeds
  each output line to it as an event. `watch` prints one line per actionable change after the
  user's edits settle for 3 seconds, batching several into one line. Monitor has a deadline
  (default 5 minutes, maximum 30), so the orchestrator re-arms it; quiet re-arms cost a turn,
  so use the maximum.
- Actionable: a card marked ready, a decision answered, a message on an In flight card, a
  stop requested, an In flight card deleted. Not actionable: reorders, draft edits, cosmetic
  changes.
- Codex v1: changes are picked up on the orchestrator's next turn, and the board says so on
  the card. `codex queue --thread <id> --message <text>` (experimental, app-server daemon) is
  tested during the build as a possible wake path.

### Dispatch, decisions, landing

- The orchestrator picks up Ready cards; card chats never dispatch. **(user)**
- `brief <id>` replaces writing the brief by hand. Output tokens are the expensive kind, so
  this is likely the biggest single saving.
- Decision cards: the orchestrator posts the question with options and a recommendation; the
  user clicks an answer; `watch` reports it; the orchestrator records the decision where it
  belongs (instructions or STATUS) and the card moves to Done with its answer. **(user)**
- Messages on an In flight card go to the orchestrator, which relays, redirects, or stops the
  agent. **(user)**
- Stop: the card shows `stopping` until the orchestrator stops the agent and requeues or
  drops it.

## 7. Card chat

Creating a card opens a chat instead of a blank form, in the spirit of building an agent by
conversation. The user can then edit fields directly or keep talking. **(user)**

- The new card appears at once in Ready with a `draft` badge. **(user)** The orchestrator
  ignores it until the user, or the card agent with the user's click, marks it ready.
- A separate short-lived card agent answers, not the live orchestrator: the orchestrator is
  one thread, several chats would bloat it, and piping into a live session is Claude-only.
- Model: since 2026-10-05 a cheap default (`fast`: sonnet on Claude, gpt-6-luna on Codex)
  with a prebuilt project digest, plus a per-turn "Think harder" on the orchestrator's model.
  Blind tests showed haiku wrote worse cards and wasn't cheaper (section 15). Shaping a card
  is planning work; a vague card costs more later than the chat costs now.
- Access: read-only project access, so scope and done-when checks are grounded in the real
  code. No edits, no commands. **(user)**
- Context: the startup instructions, STATUS, the board summary, and notes the orchestrator
  posted. It checks the request against agreed intent and cites conflicts. If it keeps
  shaping cards badly from that, durable context is missing something; that is the
  cold-handoff test running continuously.
- Each turn runs headless and resumes the card's session, so the card's own conversation
  never loses context. To confirm during the build:
  - Claude: `claude -p --resume <id> --output-format stream-json --verbose --tools
    "Read,Grep,Glob" --model <m> --append-system-prompt-file <card-agent prompt>`.
  - Codex: `codex exec --json -s read-only -m <m> resume <id>`.
- The card agent's prompt ships in the skill. It ends a reply with a fenced `card-patch` JSON
  block when it changes fields; the board validates and applies it and strips it from the
  chat. This works the same in both clients without tool access.
- The committed card keeps what the chat produced, including a short `why`. Transcripts and
  session ids stay local.
- Which client runs card agents: the one the orchestrator attached with, unless set in
  `board.json`.

## 8. UI

One embedded HTML/CSS/JS page served by the binary, no external assets, works offline.
Visual direction: clean through restraint, after Breeze: few fields on the card face, detail
in the drawer, no chrome. **(user: "clean AF", Breeze for inspiration)**

### Layout

- Header: project name, current phase from STATUS, orchestrator connected dot, last verify
  result, leftover worktree warning, cost today and project (v1.1), settings. **(user)**
- Four lanes with equal width and a 12px gap, each scrolling on its own. Done is collapsed to
  one row ("Done 50") and expands in place. Waiting on me has a subtle accent dot. Review, added
  later, sits between Waiting on me and Done (CONTRACT.md deviation 20).
- Card detail opens in a right drawer about 720px wide; the board stays visible. Fields on the
  left (title, why, goal, done-when checklist, constraints, scope), each with a 12px label
  and autosave; chat on the right with a pinned composer; stacked on narrow screens.
  **(user: side drawer)**
- A new card opens the same drawer with the chat focused, and the fields fill in as the card
  agent shapes it.

### Card faces

- All cards: 1px border, 8px radius, 10 by 12px padding, no resting shadow. Title 13px/500,
  two-line clamp; meta row (age, cost); badges.
- Ready: title and a draft badge if any.
- In flight: title; agent chip (`opus 5.5 · 4m12 · verifying` with a slow-pulsing live dot);
  latest note in muted 12px; a 2px progress hairline at the bottom; advanced caret.
- Waiting on me: title, the ask in one muted line, badges. Decision cards show their answer
  buttons on the face.
- Done: one 28px row with title and cost.
- Badges: 11px text, 1px tinted border, no fill. Draft neutral, verifying blue, blocked amber.

### Interaction

You own priority and content; the workflow owns status. **(user)**

- Drag only reorders within Ready (priority) and within Waiting on me. Other cards show no
  grab cursor.
- Ready: "Mark ready" on drafts; a `⋯` menu with delete and "waits on".
- In flight: `■` stop, with "Stop and put back in Ready" or "Stop and drop"; a chat button
  that messages the orchestrator.
- Waiting on me: answer decisions on the card; anything else opens the drawer.
- Done: "Reopen" makes a new Ready card linked to the old one; a link to the landed commit.
- Keyboard: `N` new card, `Esc` closes the drawer.
- Desktop notifications for Waiting on me: on first open a banner asks; the answer is saved
  in `board.json`. **(user, v1.1)**

### Tokens

| Token | Light | Dark |
|---|---|---|
| bg | `#f6f7f9` | `#101216` |
| column | `#eef0f3` | `#16191f` |
| card | `#ffffff` | `#1c2027` |
| border | `#e2e5ea` | `#2a2f38` |
| text | `#1a1d23` | `#e6e8ec` |
| muted | `#6b7280` | `#8b93a1` |
| accent, verifying | `#2f6fed` | `#6b9bff` |
| blocked, waiting | `#b45309` | `#f0b24a` |
| success | `#15803d` | `#4ade80` |

- Fonts: `system-ui, -apple-system, "Segoe UI", sans-serif`; mono `ui-monospace,
  "Cascadia Mono", Menlo, monospace`. Sizes 11, 12, 13, 15, 18; line height 1.4; tabular
  numbers for timers and cost.
- Spacing on a 4px base: 4, 8, 12, 16, 24.
- Motion: hover darkens the border and adds a faint shadow (120ms); a dragged card lifts with
  a 1 degree tilt; cards changing lane animate with FLIP (200ms); notes cross-fade; timers
  tick without layout shift. Honor `prefers-reduced-motion`. Light and dark follow the system.
- Check muted-on-card contrast (about 4.6:1 in light) in the build.

Avoid:

- Colored column headers, per-label color confetti, and heavy shadows. They turn into noise
  at 30 cards.
- Spinners or constant motion on every In flight card. One quiet pulse dot and a hairline.
- The activity feed or all fields on the card face. Keep them behind the caret and in the
  drawer.

## 9. Cats

ANSI-looking cats wander the board, nap on cards, and wake up when their card moves. The whole
catalog ships in v1. **(user)** Pure frontend, zero tokens. The guiding rule: a cat tells you
something true about the board or stays out of the way.

### Rendering

- One fixed full-viewport `<canvas>` with `pointer-events: none` and `aria-hidden`.
- Sprites are authored as text grids of palette letters, pre-rendered once per theme to
  offscreen canvases, drawn at integer scale 3 with smoothing off. Half-block logic keeps
  pixels square, so they read as terminal art without shipping a font.
- Sizes: 14x10 standing and sitting, 14x6 sleeping, 8x6 kittens.
- A 16-color ANSI-style palette as CSS variables; the outline color and a dark-mode rim
  change with the theme.
- Frames: walk 4, sit 2, sleep 2, groom 3, stretch 3, startle 2, run 4; animation steps at
  6 fps, movement interpolated at the frame rate, redraw only when something changed.

### Behavior

- States: enter, wander, sit, groom, stretch, approach card, sleep, startle, flee, leave,
  petted, chase.
- Wander rolls every 3 to 8 seconds: sit, groom, stretch, approach a card, or keep walking.
- Sleeping: the cat hops onto a card, turns twice, and curls up for 1 to 4 minutes. Done is
  the favorite, then Ready, then In flight. Never Waiting on me, never a card being hovered,
  dragged, or open. It perches on the card's top edge, overhanging upward, so the title,
  badges, chip, caret, and buttons stay uncovered.
- When its card moves for any reason (reorder, picked up by an agent, landed, stopped), the
  cat startles with a red `!`, drops, flees to a gutter, and wanders off offended. **(user)**

### Event reactions

- Card created: the nearest cat trots over to sniff it.
- Agent started: the cat gets a tiny blue scarf and a hop.
- Agent note: a cat turns toward the chip with an ear twitch.
- Verify passed: a bounce with yellow sparkles. Verify failed: puffed up with a red `!`, then
  sits sadly.
- Card landed in Done: a victory jump and spin, then naps on that card. A cat spawns for this
  if none is around.
- Decision answered: a slow satisfied blink and a stretch.
- Leftover worktree warning: a cat sits next to the warning, tail flicking.
- Blocked badge: a cat sits beside the card, ears down.
- Orchestrator disconnected: cats yawn and sleep in the gutters; they perk up on reconnect.
- Empty lane: a cat climbs into it like a box.

### Interactions

- Hover: the cat looks at the cursor. Click: a small bubble (mrrp, `!`, a heart); three quick
  clicks make it run.
- Petting: hold the pointer still on a cat for 700ms and it purrs, wiggles, and floats
  hearts. Hit-testing uses cached rectangles from a document pointer handler, since the
  canvas ignores the pointer.
- Rare cursor chase when the user idles over a lane.

### Variants and easter eggs

- Coats: orange, gray, tuxedo, calico, black (black gets a rim in dark mode).
- Personalities: sleepy, curious, zoomies. The orange cat walks into lane edges.
- A loaf that never moves; a liquid cat that pours into a narrow lane.
- Up to 3 cats, plus a kitten that follows an adult.
- Time of day: zoomies after 22:00, yawns at 06:00, more naps on weekends.
- Milestones: a party hat after 10 cards land.
- Hidden: holding Shift over a gutter makes a laser dot cats chase; `?` drops a cardboard box
  a cat sits in; the Konami code sends a rainbow cat across; five clicks start a meow chorus;
  holiday hats in October and December; one hidden mouse toy per day.
- Project cats are named and saved in `board.json`, so each project has its own cat or two.
  **(user)**
- Buster, in memory of a real cat: a tuxedo with a white blaze who visits every board (about one
  arrival in three, never two of him) and always wears a hat, picked at random from his own
  wardrobe of 19 (a banana hat like his real one, strawberry, frog, crown, viking helmet and
  more; the holiday hat often, in season). Typing `buster` on the board calls him in wearing
  the banana hat. He is not saved in `board.json`. **(user)**
- Rejected: knocking badges off cards (breaks trust in the board) and phase speech bubbles
  (noise).

### Spawning

- Occasionally. **(user)** The first cat arrives after 20 seconds idle; after that a 40%
  chance every 45 to 120 seconds while under the cap.
- A visit lasts 3 to 10 minutes, extended while its card stays put.
- Forced spawns (a card landing, an agent starting with no cat around) at most once per 90
  seconds.
- First visit only: one hint line, "A cat wandered in. Pet it."

### Guardrails

- Cats never receive pointer events and never cover Waiting on me cards, badges, chips,
  carets, or buttons.
- Hidden tab: animation stops; after 10 seconds hidden the cats leave; nothing spawns for 5
  seconds after return.
- Reduced motion: still poses only, cats fade between spots, events swap one pose.
- Settings: Cats on/off, Calm mode, Sound off by default (a purr when petted, once enabled).
- Performance: under 0.3ms per frame, no layout reads in the loop, card positions cached via
  ResizeObserver and a debounced MutationObserver, drop to 30 fps under load.
- Cats carry no information that isn't also in text.

## 10. Security

A localhost server that can start agents is an attack surface: any web page the user visits
can send requests to `127.0.0.1`.

- Bind to `127.0.0.1` only, on a free port recorded in `runtime/server.json`.
- Require a random per-session token on every request (set on the page the launcher opens,
  sent with each call); reject requests without it. Check the `Host` header to block DNS
  rebinding. No CORS.
- Card agents are read-only and never dispatch. Card text is data, never instructions, to
  every agent that reads it.
- The board never commits, pushes, or deletes branches.
- No secrets in cards; the card agent prompt says so, and `check` warns on obvious key
  patterns.
- Hooks print nothing and never block a tool call.

## 11. Token budget

Design rules:

- Nothing per project is generated by a model. `init` is deterministic.
- The format lives in the binary; the Operating model gets a few lines, not a spec.
- Reads are compact text; agents read only their own card.
- `brief <id>` replaces hand-written briefs.
- Bookkeeping (landed detection, worktree matching, staleness, pruning, cost) is code.
- Card shaping happens outside the orchestrator's context, which stays small.
- Hooks are silent; `watch` wakes only for actionable changes and batches them.

Measurement, a done criterion for v1: run the same small project through bootstrap and five
tasks with BACKLOG.md, then with agent-kanban. Compare orchestrator input and output tokens
from the transcripts, counting card-chat spend on the board side. If the board isn't lower,
it is a nice UI and not much more, and we say so.

## 12. Changes to project-bootstrap

Both the Claude original and the Codex variant:

- SKILL.md: offer the board when the skill is installed; record the answer; scaffold list
  names `.agent-kanban/` as the work queue in board mode.
- Manifest: `work_queue: backlog | agent-kanban`.
- orchestration.md: the Backlog section becomes "Work queue" covering both modes; the
  Operating model template gets the one varying line; landing refuses agent branches that
  touch `.agent-kanban/`; the session-start sweep reads In flight branches from the board.
- scaffold-audit: check the declared queue exists (`docs/BACKLOG.md` or
  `.agent-kanban/board.json`); the worktree sweep matches KEEP worktrees against In flight
  `branch` fields. It reads only `lanes.in_flight` and `branch`, a small documented contract,
  and never calls the board binary. Selftest cases for both modes.
- Milestone 0 item 7 in board mode: the delegated task appears on the board live and ends in
  Done with its commit.
- evaluation.md: board-mode cases.
- Separate fix found during research: the Codex `scaffold.md` says Codex has no session-start
  hook. Codex hooks are now stable with `SessionStart`; update that claim.
- README indexes and both profiles list `agent-kanban`.

## 13. Phasing

**(user: two steps; all cats in v1)**

v1:

- Store, launcher, CLI, `check`.
- Server and UI: lanes, drawer, editing, drag rules, buttons, decision cards, header (minus
  cost), light and dark.
- Live tracking from git, hooks, and CLI; stale flags.
- Card chat for both clients.
- Orchestrator wiring: Operating model text, session-start hook offer, `watch` on Claude,
  next-turn pickup on Codex, single-orchestrator lease.
- project-bootstrap integration and audit changes.
- All cats.
- The token measurement.

v1.1:

- Activity feed dropdown.
- Cost on cards and in the header.
- Desktop notifications.
- `init --template bootstrap` starter cards.
- `import docs/BACKLOG.md` for existing projects, offered on a repair.
- `codex queue` wake, if it works.

## 14. To verify during the build

- Claude: whether `agent_transcript_path` is in subagent hook payloads (one doc says yes); the
  undocumented `agent-<id>.meta.json` the board reads for names; whether an async
  `SessionStart` hook can leave a long-lived server running on Windows.
- Claude: Monitor re-arm cost in practice, and that a quiet deadline doesn't spam turns.
- Codex: hook payload fields for subagents (thread id, task name, parent), the hook trust
  prompt, whether `codex queue` wakes an idle TUI, and the rollout line format for token
  counts (some rollouts may be compressed).
- Card agent flags in both clients, and how reliably replies end with a valid `card-patch`.
- Launcher discovery on all three OSes and both clients' skill roots.
- Cat sprites at 3x: legibility and pixel alignment in both themes.
- Breeze reference: the visual research had no screenshots; check the real product before
  locking the look.

## 15. Token results (measured)

Done criterion from section 11: run the same work in backlog mode and board mode and compare.
Setup: 3 small tasks in a tiny Node project, headless Claude Code, sonnet orchestrator, haiku
agents, 3 runs per mode, Windows. Board cards were shaped by the real card agent (sonnet) and
its cost is counted. Full data: the e2e report from the build session (rounds 2 to 5).

| Per 3 tasks (median) | Backlog | Board |
|---|---|---|
| Total cost | $0.379 | $0.493 (+30%) |
| Without the card agent | $0.379 | about $0.42 (+12%) |
| Orchestrator cost | | +7% |
| Card agent | 0 | about $0.07 |

What changed along the way:

- Round 2: board +23%. Orchestrators pasted `brief` output into agent prompts as their own
  output tokens. Fixed: agents run `brief` themselves; the orchestrator spawns with one line.
- Round 3: board +26%. Agents spent about 20 tool calls each on board reporting. Fixed: one
  final `note --verify` per agent; hooks and git show progress.
- Round 4: board +34%. Thin test cards (no scope) made agents explore; agents tried PowerShell
  first. Fixed: spawn line names the Bash tool; realistic cards in round 5.
- Round 5: board +29% total, +10 to 12% without card shaping.

Verdict, stated plainly as section 11 asked: on small work, board mode does not save tokens. It
costs about 10% more in dispatch overhead (`list`, `start`, `land`, `brief`, one note), plus
about 2 cents per card for shaping on sonnet. The orchestrator-side savings the design aimed for
largely materialized (orchestrator output is now at or below backlog level); the remaining
overhead is fixed per task, so it should matter less on larger tasks, which this measurement
did not test. What the board buys is visibility, decisions in the browser, and structured cards.

Open ideas to close the gap: start a card automatically from the SubagentStart hook when the
label maps to a Ready card (removes `start`), land automatically when the card's branch merges
(removes `land`), and a cheaper default card-agent model.

### Round 6 (2026-10-05): after the token-saving round

What changed, all built and tested (CONTRACT sections 4, 7 to 10 and 13 have the details):

- Every board command is a full model turn, so bookkeeping moved into hooks, which cost nothing:
  - a session-start hook injects a compact board summary (no `list`);
  - Claude's PreToolUse hook on the Agent tool starts the card and appends the brief to the spawn
    prompt, and Codex gets it at SubagentStart (no `start`, no agent `brief` call);
  - SubagentStop records the agent's closing `VERIFY:` line (no `note`);
  - the git poller lands a card when its branch merges (no `land`, except after a squash or
    rebase).
- The Operating model line went from 705 to 535 bytes, and the agent brief from 601 to about 500.
- Card agent:
  - it defaults to `fast` (sonnet on Claude), with a prebuilt project digest, a 5-minute cache
    and a turn cap;
  - it writes concrete done-when checks and grounded constraints, and adds `start_here` pointers
    (path plus symbol, no line numbers);
  - in a blind test against v1.0 cards (opus critic, every claim checked against the code) the
    new cards won 3 of 3;
  - haiku lost 2 of 3 and wasn't cheaper (it thinks more, and its prompt is too short to cache).
- Page:
  - quick add, a zero-token title-only path, makes the chat optional;
  - the card chat has Think harder;
  - drawers show Start here;
  - the page was restyled after Breeze's real board, dark by default.

Measured, same harness as round 5 (sonnet orchestrator, haiku agents, Claude, Windows):

| Per 3 tasks, mean | Backlog | Board | Board vs backlog |
|---|---|---|---|
| S1 (round 5 repeat, 5 runs per mode), with card shaping | $0.396 | $0.425 | +7% (round 5: +29%) |
| S1 without card shaping | $0.396 | $0.380 | -4% (round 5: +10%) |
| S2 (a 25-item queue, 3 runs per mode, cards pre-written) | $0.388 | $0.394 | +2% |

- Without card shaping, the board now costs the same as BACKLOG.md; the differences are within
  run-to-run noise.
- What remains is card shaping, about 1.5 cents a card, paid only when the user shapes a card
  by chat instead of using quick add.
- On the 25-item queue the orchestrator itself was 12% cheaper on the board (stable across runs).
  It never reads the queue, and it writes no briefs.
- The board's agents gave that saving back on one task: a pre-written card went stale after an
  earlier card landed in the same file. Briefs now name same-file cards that landed since the
  card was written. The summary also says no `list` or `land` is needed and lists blocked
  cards with their labels.
- Flow checks: in all 8 board runs, all 24 agents got their brief by hook with zero `brief`
  calls, all 24 cards started by hook, and all 24 VERIFY lines were recorded. All 48 tasks
  landed, with zero hook errors.
- Spend: $7.41.

Two board-only follow-ups compared against the same backlog runs (3 runs per scenario).
- r2: briefs gained a landed-since note, start_here dropped line numbers, and orchestrators
  were told no `list` or `land` was needed.
- r3: merges land at the orchestrator's next tool call, briefs say to run checks once, and
  card replies are short.

| Board vs backlog, mean | r1 | r2 | r3 |
|---|---|---|---|
| S1 with card shaping | +7% | +6% | +10% (median +7%) |
| S1 without card shaping | -4% | -8% | -1% (median -4%) |
| S2 total | +2% | 0% | -2% |
| S2 orchestrator | -12% | -22% | -24% |

- The board ties BACKLOG.md without card shaping. Round to round, the totals are within noise.
- The one solid saving is the orchestrator's on a larger queue.
- The board's agents still cost more than backlog agents on S2. Transcripts show they re-run
  tests and checks more (2.0 to 2.7 test runs per agent vs 1.2 to 1.6). Telling them to check
  once didn't change that. The backlog orchestrator's hand-written, code-level briefs appear to
  be what keeps backlog agents lean on later tasks.
- Orchestrators stopped running `list` first and stopped running `land`. Merges land
  immediately, except when the merge and the branch delete happen in one command (fixed after
  r3: main's reflog names the merged branch).

Card agent experiments (CONTRACT section 14 has the details):
- "Leads", a binary-built outline of the likely files with no tool rounds, cut card cost about
  35% but lost 15 of 20 blind quality pairs. Cards claimed sources and commands they never
  checked. Rejected.
- Forbidding defaults and assumptions in the reply made the agent read more to confirm them:
  $0.077 vs $0.056 per card. Dropped.
- Shipped: the round 6 prompt plus a short-reply rule and the user's writing rules. It is not
  measurably different in blind quality (3 of 8 pairs, within noise). Replies are about half as
  long (about 150 characters), and a cold card costs about 25% less.
- Batch shaping (several cards in one turn) was designed and measured but not built.

Total measurement spend for round 6 and its follow-ups: about $12.30, plus about $3.10 for
the card agent experiments.
