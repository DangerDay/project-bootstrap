# Create or repair the scaffold

Native formats and the audit contract:
[scaffold-contract.md](scaffold-contract.md).

Once the commit and push questions and the landing branch are answered, an agent runs this
skill's `audit/scaffold-audit --root <project> init --committing yes|no --pushing yes|no
--branch <branch>` (add `--squash`, `--harness "<command>"`, `--worktrees` as settled). It
copies the audit into the project, adds the `.gitignore` lines, and writes the manifest with
its `landing` object and, where commits are authorized, the landing runbook. It never
overwrites a file: each `ASK EXISTS` is kept or merged by hand. `<audit>` below is the
launcher it copied. Then:

- **Durable instructions:** purpose, users and operating conditions, decision-driving
  constraints, exclusions, settled decisions, how to verify, and rules to compare new requests
  with agreed intent and confirm revisions before dependent work. Safety rules: preserve human
  work, never expose secrets, respect authorization. An **Operating model** section from
  `<audit> render operating-model` (with `--queue` and `--hook` as answered), with no model
  names or tiers, then adapted. On a repair, compare the existing section with that rendering:
  add the rules it lacks, and drop landing and sweep mechanics it carries, which the commands
  now do. Later sessions see only this section, not orchestration.md. A **Run and ship**
  section from [verified-context.md](verified-context.md)'s template with the
  facts settled in [intent.md](intent.md), inline or linking a runbook that holds them.
- **`docs/STATUS.md`:** from `<audit> render status` (verified-context.md's template).
  Rewrite current state in place; corrections are append-only. No session diaries.
- **Work queue:** `docs/BACKLOG.md` with In flight, Ready, and Blocked work, per
  orchestration.md. Only when `init` prints `BOARD_AVAILABLE yes`, offer the agent-kanban
  board instead, once; on a yes, run `agent-kanban init` and rerun `init` with
  `--queue agent-kanban`, and follow orchestration.md's The agent-kanban board instead of
  writing BACKLOG.md. The answer is recorded as `work_queue` and in the Operating model;
  never offer it again.
- **`docs/runbooks/verify.md`:** `init --harness` writes it with the command filled in; fill in
  the working directory, prerequisites (every tool and login a new machine needs: runtimes,
  package managers, CLI logins for releases), expected verdict and exit status, baseline
  failures, and troubleshooting. Keep useful existing runbooks; add others only for repeated
  procedures or the agreed security review.
- **Specialists:** one per area of the code where work recurs with its own rules, traps, or
  check, owning that area's paths; tier `full` includes a security reviewer. Each gets a
  knowledge file, `docs/agents/<name>.md` (orchestration.md, Specialists), drafted from the
  survey and checked against the code. Define ownership, verification, and reporting with
  `Learned:` and `Did NOT do/check:`; the definition names its knowledge file and follows the
  scaffold reference's example. Leave the model unset unless the user asks. More can be
  added as patterns emerge.
- **Worktree hygiene:** the tool exclusions in orchestration.md (Parallel work and landing),
  proven by `<audit> probe hygiene --fail-file <path>` (`PROBE hygiene: PASS`); and
  `<audit> probe build-dirty`, which finds a build that rewrites tracked files. Offer the
  session-start `sweep` as a hook by default where this client's scaffold reference supports
  one, so cleanup does not rest on memory. Say plainly that where commits are authorized it
  commits the work queue unattended, by path with an `Agent-Land: queue` trailer, besides
  removing worktrees that hold no work. On a yes, `<audit> hooks install --sweep`, then
  observe it fire in a fresh session; otherwise record the session-start sweep as
  instruction-only.
- **Tests per worktree:** where the tests use a database, set the manifest's
  `landing.test_db` (the scaffold reference has the fields and an example) so each worktree
  gets its own, and prove it with two worktrees passing `<audit> check` at the same time.
  First show the user the create and drop commands with a real name filled in, and get a yes:
  the audit checks that each names `{id}`, not what else it does. Offer the check hook,
  `<audit> hooks install --check`: it runs the harness when a writer finishes, sends failures
  back, and stops after three failed fixes. Say how long the harness takes, since every writer
  waits for it.
- **Manifest and audit:** complete what `init` wrote: entrypoint, runbooks, security tier,
  and the knowledge folder (`knowledge_dir`). Keep the audit binaries developers and CI
  need. Once the scaffold is drafted, and after a repair that changed it, dispatch the
  landing owner for `scaffold-commit`. It commits what the commands wrote and, in the first
  `scaffold-commit` only, files created where none existed; any other change to a scaffold
  path, then or later, is an `ASK PREEXISTING_CHANGE`, committed with `--include` only once
  the user agrees. An orchestrator change the user asked for (adding a specialist, say)
  already has that agreement.

For dual-client projects, share facts, runbooks, and the work queue; keep each client's
entrypoint, configuration, native agents, and manifest: each client's `init` writes its own,
and the shared landing runbook then defines `<audit>` for both. Move common instructions
only after preserving their meaning; never replace a detailed entrypoint with a lossy pointer.

Briefs for specialists and fresh sessions include the relevant product constraints and their
sources, and ask the change to name the constraints it affects and the checks covering them.
A local win (fewer exceptions, faster code) never justifies breaking the contract. Keep this
proportional; do not reopen settled intent for a targeted repair.

The Operating model is the standing authorization to delegate. If the user opts out or the
client cannot delegate, record that and run role contracts in the main session. A specialist
file does not prove discovery; never claim a specialist reviewed work it never received.

Confirm which instructions actually load where work happens, including overrides and nested
files, through the client's read-only inspection commands or a fresh session; a local prompt
preview can show this without a model call. Inspect only the relevant rules and paths.
