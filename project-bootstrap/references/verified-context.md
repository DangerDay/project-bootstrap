# Verified context contract

Both clients apply these document checks. Put durable instructions in the native entrypoint
(`CLAUDE.md` or the effective Codex root instructions) and current observations in
`docs/STATUS.md` (or `status_file`); the native scaffold reference has the discovery and path
rules.
These checks establish structure, not truth; run the actual evidence commands separately.

## Durable instructions

Include the harness command and keep settled scope, exclusions, and authorization here.
Keep the product's purpose, intended users/operating conditions, and decision-driving
constraints discoverable in the effective startup instructions. Preserve the reason, source,
and date of settled requirements when condensing context; store observations and changing
measurements in STATUS. Connect requirements to representative checks and explicit gaps.
These are semantic workflow obligations: the structural audit below cannot establish their
completeness or judge whether a proposed change satisfies them. Use the workflow evaluations
in evaluation.md to check that a fresh handoff applies the retained intent.
This is the one template for the safety defaults; both clients use it:

```markdown
## Safety defaults (do not remove)

- SD1 (human work): Do not revert, reset, or discard human work, and do not touch
  unrelated dirty changes.
- SD2 (secrets): Do not read or echo secrets into context, logs, or commits.
- SD3 (irreversible actions): No destructive, paid, or externally visible actions
  (deploys, sends, purchases, force-pushes) without the user's approval.
```

Approval already given counts; the rules do not require asking again. Reword the text
freely but keep the heading and the IDs; a decision changing a default belongs in that
rule's text, not in deleting the ID. The audit checks the heading, and that SD1, SD2, and
SD3 each sit on their own bullet (one naming several IDs counts for none) with at least 20
characters of rule text after the ID on that line. Bullets inside code fences or HTML
comments are examples, not rules in effect.

Also include `## Security posture` with the tier line specified in
[security-review.md](security-review.md), for example:

```markdown
## Security posture

- **Tier:** full - internet-facing web app handling customer email and Stripe tokens; decided by <human>, <date>.
- **Exposure:** public internet; anonymous and authenticated users.
- **Data:** customer email and names; payment tokens only, no card data stored.
- **Non-negotiables:** no secrets in the repository; every external input validated at
  the boundary; dependencies pinned and audited before merge.
```

For tier `none` the section is the Tier line alone, with its reason.

Every project also records how it is run and shipped. Use the project's real facts,
discovered or asked for; never invent a process. Link a runbook when the detail is long.
Replace each `<...>` line with the fact it asks for; a section still made of only those lines
is empty to the audit:

```markdown
## Run and ship

- <Day to day: how the user runs it, as a command, URL, or app>
- <Builds and releases: the command or process, and the named specialist that owns it>
- <Outputs: where artifacts go>
- <Recipients: internal only, a client, open source, an app store, or sold; their terms>
- <Never ship: secrets, user data, personal files, and anything project-specific>
```

The recipients answer drives the rest. Work that leaves the organization gets a license check
of its dependencies and bundled assets (fonts, models, images, video, audio, stock media,
copied code) with the project's own tooling or a listed manual step, the attribution files
those licenses need, and a never-ship list covering what the recipient may not receive. A
client contract that limits tools, services, or content is one case of the recipient's
terms: record it here, not as a separate rule.

"Not applicable" with a reason is valid, for example a library with no releases. Where builds
or releases exist, name the owning specialist; it is required, because later sessions
dispatch that work to the agent named here. The audit requires a level-2 `Run and ship`
heading (`Run & ship` also matches) in the effective instructions with visible content; a
heading only in a comment or fenced example, or a body of only placeholder tokens (`<...>`,
TODO, TBD, a bare N/A or "Not applicable" with no reason), fails. So does each line left
exactly as one of the template's five lines (spacing and emphasis ignored) beside lines that
were filled: answer every item, or replace it with "Not applicable" and why. A line that keeps
a variable of its own, such as `--out <dir>`, is no longer the template's line. It does not
check that an owner is named, and it cannot tell whether the process described is the real
one.

## STATUS template

This is the one STATUS template; both clients use it. Everything about *now* lives in the
mutable section; the only history the file keeps is a belief that turned out to be wrong.
Replace every `<...>` with what it asks for; the audit reads one left in a required section
or a fact field as empty. Later checks are compared against the Phase 0 baseline.

```markdown
# Project status

## Current verified state (mutable: rewrite in place, never append)

<Current phase, and what "done" means for it.>

### Phase 0 baseline

<The exact pre-change check, its exit status, observed verdict, and known failures.>

### Verified facts

- Fact: <a specific observed property>
  Evidence: `<the actual rerunnable command>`
  Result: <the relevant observed verdict>
  Verified: <a commit or date, when useful>

### Landmines (do not undo)

### Parked

### Blind spots (what the harness cannot see)

<What verification cannot detect, and any human-only checks.>

## Corrections log (append-only)

<!-- Append an entry only when a belief proves wrong: Believed, Actually, Found by (the
check that exposed it, in backticks), and Date. -->
```

For `light` and `full`, add `### Security surface` inside Current verified state with
Fact/Evidence/Result blocks from the survey: each listener, route, credential path,
external call, or data store, the search that finds it, and where it is.

The audit requires:

- Current verified state at level 2 marked `mutable` (and not non-mutable); Corrections log
  at level 2 marked `append-only` and not the opposite. Descriptive heading suffixes are
  allowed.
- Nonempty Phase 0 baseline and Blind spots inside Current verified state. Dates may
  qualify the baseline heading. Blind spots "None" is a claim to defend.
- Verified facts inside Current verified state, containing at least one complete fact.
  Each fact has a claim, a nonempty backticked evidence command, and a result that is not
  the command restated (in any case, spacing, or backticks); a claim, evidence span, or
  result holding only a `<...>` placeholder counts as missing. `Verified:` is optional.
  Bullets may be `-`, `+`, or `*`; a comment line among the facts is ignored.
- No free prose claims inside Verified facts: a claim there is a Fact block or it is not a
  verified fact. Short level-4 headings of at most five words without sentence punctuation
  may group facts; anything else shaped like a heading is read as a claim, because
  `#### The deploy is green.` is one. Indented continuation bullets are allowed.
- Where a required subsection appears more than once, the one inside current state is
  audited, and every Verified facts section inside it is checked, so a decoy cannot hide
  prose.
- Corrections entries use Believed, Actually, Found by, and Date; the audit requires
  Actually and Found by when there is an entry. Empty corrections logs are valid.
- No chronological session or milestone diary outside corrections: no `Session end`,
  `Where to pick up`, `Drift sweep`, `Previous milestone`, `Last/this/previous session`, or
  `Corrected this pass`; no section titled Log, Changelog, History, Timeline, Journal, or
  Progress; no date-stamped heading (except the baseline). Dates belong in a fact's
  `Verified:` field or a corrections entry. The phrase markers are not applied inside
  Landmines and Blind spots, which may record present-tense mechanics such as "a hook
  registered in this session does not fire until restart"; heading checks still apply there.
- No line anywhere outside comments and fences is still exactly one of the template's
  `<...>` lines (spacing and emphasis ignored), such as `<Current phase, and what "done"
  means for it.>` or `  Verified: <a commit or date, when useful>`, even where the
  section around it has content. Fill it in or drop it; `Verified:` may simply be left out.
  A subsection already reported empty is not reported again line by line.

"Empty" means nothing beyond HTML comments, empty code fences, bare headings, `<...>`
placeholders left from the template, and lines holding only placeholder tokens (TODO, TBD,
FIXME, XXX, "...", or a bare N/A or "Not applicable" with no reason), bold or not.
Landmines and Parked are not audited and can be empty. Keep each landmine's reason; rewrite
current facts when they change and append only corrections of previous beliefs. The audit
reads structure only: it cannot tell whether a fact is true, whether its evidence still
passes, or whether current state matches the code.

HTML comments and code fences are ignored. Backtick and tilde fences can be indented up to
three spaces; a closing fence must use the same marker with at least the opening length.
An unclosed fence/comment does not turn its remaining template content into current state.

## Specialist knowledge files

A specialist that starts cold rereads the project every time and still meets its area as a
stranger. Its knowledge file is what it knows about its area: short enough to read on every
dispatch, current enough to trust. When to create one, the learning loop, and refreshing are
in [orchestration.md](orchestration.md) under Specialists; this is the structure.

The manifest declares the folder, `"knowledge_dir": "docs/agents"`, and each specialist's
file is `<knowledge_dir>/<native name>.md`. Absent means no knowledge files and nothing here
is checked, so scaffolds older than the field keep passing; bootstrap writes it. A
dual-client project declares the same folder in both manifests, and a Claude Code and a
Codex specialist with the same native name share one file.

```markdown
# recorder: recording service and audio capture

Owns: `app/src/main/java/app/recording/`, `app/src/test/java/app/recording/`

## Map

- `app/src/main/java/app/recording/RecorderService.kt`: the foreground service; owns the
  MediaRecorder lifecycle and the notification.
- Audio flows from the service to `app/src/main/java/app/recording/ChunkWriter.kt` (60 s
  chunks), then to the storage index.

## Invariants

- Recording runs only as a foreground service with a user-stoppable notification. Why: Play
  policy and the product promise. Source: the instructions' Constraints section.

## Landmines

- Android 14 refuses a microphone service started from the background, so resume is a user
  tap. Found by: a crash on resume, fixed in `4f2a9c1`.

## Verify

- `powershell -File tools/verify.ps1 -Only recording`: chunking and the service state
  machine. Misses OEM battery kills; check those on a device.

## Open questions

- Whether 60 s chunks survive low storage on minSdk 29 devices.
```

- **Owns:** the paths this specialist owns, as code spans: repo-relative with forward
  slashes. A directory covers everything under it; `*`, `**`, and `?` are git glob patterns.
  Routing, the knowledge report, and where a `Learned:` line goes all read it. A
  cross-cutting role (a security reviewer, a release owner) owns the paths of its concern.
- **Map:** entry points, key files, and how data moves. Name files by repo-relative path in
  code spans, so the knowledge report can tell when one is gone.
- **Invariants:** this area's rules, each with its reason and source, usually the product
  contract.
- **Landmines:** what broke or nearly did, why, and the commit or check that found it. A
  landmine confined to this area lives here; STATUS keeps the cross-cutting ones.
- **Verify:** the narrowest command that checks this area, what it covers, and what it misses.
- **Open questions:** optional.

A refresh that finds the file still right records that on a `Reviewed:` line under the
title (a date and the commit it read; `<audit> knowledge reviewed <name>` writes it), since
any change to the file restarts its count in the knowledge report. Keep the file within 150
lines and 12,000 bytes: every dispatch reads it. Facts, not narrative; when it grows, cut
what the code now says plainly.

Every specialist definition names its file and asks for the `Learned:` line, so the agent
reads it on every dispatch without a hook; the native scaffold reference's specialist example
shows the wording and where it goes.

Checked, when the manifest declares `knowledge_dir`:

- it is a repo-relative path inside the project, and the folder exists;
- every specialist with a valid native name has `<knowledge_dir>/<name>.md`, named exactly
  (case included, the same on every OS) and not empty;
- the definition's visible instructions (not comments or fenced examples) name that path,
  either slash style, and carry `Learned:`;
- before the first level-2 heading, outside fences and comments, an `Owns:` line (bold
  allowed; a list may wrap onto lines that start with a code span or are indented) lists at
  least one code span, and every one is a repo-relative path with forward slashes, no `..`
  segment, and no drive, home, or leading slash;
- level-2 headings `Map`, `Invariants`, `Landmines`, and `Verify` exist outside fences and
  comments; a suffix is allowed (`Map (as of 4f2a9c1)`), a longer word is not (`Mapping`);
- `Map` has content beyond placeholders, and `Verify` holds a command: a code span or a
  fenced block;
- the file is at most 150 lines and 12,000 bytes.

Invariants and Landmines may be empty at bootstrap. A knowledge file that no specialist names
is not a failure; the knowledge report lists it. The audit reads structure only: whether the
file is still true is the knowledge report's question, and whether a specialist uses it is
Milestone 0's.

### The knowledge report

```
<audit> knowledge                       # every knowledge file
<audit> knowledge --quiet --exit-zero   # only what needs attention; `sweep` runs it
```

`<audit>` is the project's audit launcher (`.claude/scaffold-audit/scaffold-audit`, or
`.codex/` in Codex). For each `.md` file in the knowledge folder, the report finds the last
commit that changed it and counts the commits since then, merges aside, that changed its
owned paths. It also checks that every owned entry still matches a tracked or untracked file
and that every path the Map names still exists. A Map path is a code span holding a `/` and
no spaces that starts with a top-level file or folder of the project, so `origin/main` and
`text/plain` are not read as paths. An elided or templated span (`app/schemas/.../<n>.json`,
`src/{a,b}.kt`) names a shape, not a file, and is skipped; a trailing `:line` or `#anchor` is
ignored, and a glob must match a file. Each file gets one line:

- `STALE`: more than `--max-behind` commits (default 10) changed its paths since it was
  updated, an owned entry matches nothing, or a mapped path is gone. The line says which.
- `NEW`: never committed, so its age is unknown; not judged.
- `CURRENT`: none of the above.

`NOTE` lines list knowledge files that no specialist in `.claude/agents/` or `.codex/agents/`
names (a retired specialist's file, to delete) and specialists with no knowledge file. The last
line is `KNOWLEDGE: CURRENT (n files)` (exit 0) or `KNOWLEDGE: STALE (k of n files)` (exit 1),
or `KNOWLEDGE: NONE` (exit 0) when the manifest declares no `knowledge_dir`. `--quiet` prints
only the lines that need attention; `--exit-zero` always exits 0, for a session-start hook;
`--max-behind N` sets the threshold. A usage error, an unreadable manifest or knowledge
folder, or a directory outside git exits 2. Its controls run inside the audit's `selftest`
against a real git fixture.

It cannot tell whether a fact in the file is true: a file twenty commits behind may still be
right, and one updated today may be wrong. It tells the orchestrator where to look.

## Shared failure codes

Both audits use the same policy for STATUS: `STATUS_MISSING`, `STATUS_CURRENT_STATE_HEADING`,
`STATUS_CURRENT_STATE_MUTABLE`, `STATUS_SESSION_LOG`, `STATUS_BASELINE_MISSING`,
`STATUS_BASELINE_MISPLACED`, `STATUS_BASELINE_EMPTY`, `STATUS_BLIND_SPOTS_MISSING`,
`STATUS_BLIND_SPOTS_MISPLACED`, `STATUS_BLIND_SPOTS_EMPTY`, `STATUS_CORRECTIONS_MISSING`,
`STATUS_CORRECTIONS_APPEND_ONLY`, `STATUS_CORRECTION_ENTRY_SHAPE`, `STATUS_FACTS_MISSING`,
`STATUS_FACTS_MISPLACED`, `STATUS_FACTS_EMPTY`, `STATUS_FACTS_PROSE`, `STATUS_FACT_SHAPE`,
`STATUS_FACT_EVIDENCE_NOT_COMMAND`, and `STATUS_TEMPLATE_PLACEHOLDER` (a line still exactly
one of the template's `<...>` lines).

Safety failures use `CLAUDE_MISSING`, `CLAUDE_SAFETY_SECTION`, and `CLAUDE_SAFETY_DEFAULT`
for Claude, and `INSTRUCTIONS_MISSING`, `INSTRUCTIONS_SAFETY_SECTION`, and
`INSTRUCTIONS_SAFETY_DEFAULT` for Codex. A missing or empty Run and ship section is
`CLAUDE_RUN_AND_SHIP_MISSING` / `CLAUDE_RUN_AND_SHIP_EMPTY` for Claude and
`INSTRUCTIONS_RUN_AND_SHIP_MISSING` / `INSTRUCTIONS_RUN_AND_SHIP_EMPTY` for Codex, and a
template line left among filled ones is `CLAUDE_RUN_AND_SHIP_PLACEHOLDER` /
`INSTRUCTIONS_RUN_AND_SHIP_PLACEHOLDER`. Knowledge files use the `KNOWLEDGE_` codes in both
audits; a malformed `knowledge_dir` is `MANIFEST_FIELD` for Claude, and `MANIFEST_FIELD` (not
a string) or `PATH_INVALID` (absolute or escaping) for Codex. The Operating model, runbook,
landing, and Security posture codes are in each client's scaffold reference. Claude runs
every shared check on every audit; Codex also keeps its earlier path, heading, and
fact-shape prechecks, which gate the shared checks as its scaffold reference describes.
