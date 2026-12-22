---
name: project-bootstrap
description: Help the user establish project alignment and intent, then preserve it through durable agent context, handoffs, and meaningful verification. Sets up the session the user talks to as the project's orchestrator, delegating work to subagents and choosing each task's model to keep cost down. Use when starting a project, onboarding agents to an existing codebase, or repairing lost intent, stale context, and recurring mistakes.
---

# Project Bootstrap

Agree with the user on what they are building, for whom, why, and what success means; then keep
that intent alive as the project changes. Instructions, specialists, STATUS, and verification
serve that purpose. Keep agreed intent, observed facts, and assumptions distinct. Preserve
existing support for other clients.

The session the user talks to is the project's **orchestrator**: it plans, dispatches work to
subagents, picks each task's model, and owns the verdict, while staying free for the user. That
applies from this skill's first step, and the project's instructions make later sessions work
the same way.

## Pick the run

Say whether this is an **initial bootstrap** or a **targeted repair**.

- **Greenfield:** settle missing scope, create a thin scaffold, build the first runnable check.
- **Existing project:** run relevant checks first; separate baseline failures from new ones.
- **Drift repair:** compare instructions and STATUS with code and observations; repair
  demonstrated discrepancies in place, keeping settled decisions and useful context.
- **Repeated failure:** turn the mistake into a check or an explicit blind spot; do not rebuild a
  working scaffold for it.
- **Older landing scaffold:** `LANDING_RUNBOOK_LEGACY` or `LANDING_CONFIG_MISSING` means run
  `migrate` from this skill's own `audit/scaffold-audit` with `--root <project>`
  ([references/commands.md](references/commands.md)) and decide each `ASK` it prints. A project
  using both clients does so from each client's skill.
- **Outgrown repo:** when a repair finds several separate products where the instructions
  describe one, keep a repo-wide purpose with a path table (folder, what it is, its contract
  file, its tier) and move each product's contract and tier into an instruction file in its
  folder. The root Security posture and the manifest carry the highest tier. Confirm the split
  with the user.

A repair keeps the layout and the settled security tier and changes only what evidence requires.
Rerun discovery, negative controls, and fresh-clone checks when their inputs changed or evidence
is missing. Report unrelated scaffold failures as pre-existing gaps; a repair does not complete
bootstrap. Three duties apply to a repair of any kind:

- Constraints with no date or source: list them all in one message and ask which still hold
  ([references/intent.md](references/intent.md)).
- This project's facts in a client's auto-memory: move them into the repo and say what moved
  ([references/survey.md](references/survey.md)).
- A `light` or `full` tier: do the one-time review of existing security-critical code if it is
  not recorded ([references/security-review.md](references/security-review.md)).

## The steps

Read each file when you reach its step, not before. A repair takes only the steps it needs.

1. **Agent budget.** On an initial bootstrap, ask once how many workers may run at once, before
   the first dispatch: [references/agent-budget-clients.md](references/agent-budget-clients.md).
   Reuse a settled budget. It is a ceiling, not a quota.
2. **Orchestration.** Read [references/orchestration.md](references/orchestration.md) in full
   before your first dispatch. A dispatch made without it drops the model label, the brief
   fields, and the landing rules.
3. **Survey, baseline, security surface.** Dispatch these as three briefs from
   [references/survey.md](references/survey.md); do not survey the project yourself.
4. **Intent.** Talk it through with the user while they run:
   [references/intent.md](references/intent.md). Settle the security tier with
   [references/security-review.md](references/security-review.md), the commit and push
   questions (orchestration.md, Landing), and the branch work lands on.
5. **Scaffold.** Create or repair it with
   [references/scaffold-steps.md](references/scaffold-steps.md). Native formats and the audit's
   rules are in [references/scaffold-contract.md](references/scaffold-contract.md), every
   command in [references/commands.md](references/commands.md), and the document rules in [references/verified-context.md](references/verified-context.md).
6. **Milestone 0.** Prove the loop works, for an initial bootstrap or a replaced verification
   loop: [references/milestone-0.md](references/milestone-0.md).

Agents draft the scaffold files from agreed content and run the controlled break and the
fresh-clone rerun. The orchestrator keeps the alignment conversation, the security tier
decision, the product contract, and the verdict on each Milestone 0 criterion. Each brief
carries the rules that govern its step. If the client cannot delegate, or the user opts out, do
the work directly and record that limit.

## Check every dispatch before sending it

- **Model:** chosen for the task and passed explicitly on the spawn call.
- **Label:** the model's actual name visible where the client lists running agents, in
  orchestration.md's format for this client; never "inherit" or "default".
- **Brief:** Goal, Constraints, Scope, Done when, and Report with `Did NOT do/check:`.
- **Run:** in the background where supported; the agent does its brief itself and spawns no
  agents unless the brief allows it.
- **Writes to main:** only through the landing owner's commands (the session-start hook's
  `sweep` aside).
- **Isolation:** read-only agents in the main checkout. Writers drafting the scaffold work
  there too, on separate files, since `scaffold-commit` commits them from there; after that,
  each writer gets a worktree from `worktrees new`. Without commit authorization or version
  control, writers take turns in the main checkout.

## Rules for every step

- **Human work:** check git status first and preserve unrelated dirty work. Never stash, reset,
  or discard someone else's work; ask only on conflict or unclear ownership.
- **Secrets:** never read or print secret values, credential stores, or key material.
- **Authorization:** a test command does not authorize installs or external actions. A
  permission or policy denial covers the action across every tool, shell, and path: do not route
  around it or change protection settings. Keep it as a blocker and continue only independent
  work. An error limited to an unsafe invocation may be corrected within policy. An operation
  needing approval stays pending until granted, whatever another tool accepts.
- **Who decides:** the human owns purpose, exclusions, priorities, and authorization. Fix factual
  drift directly; ask when resolving it needs a product or scope decision. Reuse answers already
  given. Silence or an agent-written summary is not agreement.
- **Questions:** ask only what changes the work, bundled in one message, in plain words, with a
  recommendation and an example of what each answer changes. While an answer is pending, continue
  independent work and build nothing that depends on it.
- **Constraints:** never invent thresholds or promote a workaround to intent. A local win (fewer
  exceptions, faster code) never justifies breaking the product contract.
- **The repo is the memory:** a client's auto-memory never reaches another machine, a teammate,
  or another client. Project facts belong in the instructions or STATUS.

## Before claiming completion

Handoff status is **bootstrap verified** (all seven Milestone 0 criteria met), **repair
verified** (the repair's own checks pass, unrelated gaps disclosed), or **blocked/unverified**.
Include scope, commands and results, baseline failures, and remaining boundaries. File creation,
a harness pass, or an audit PASS never substitutes for unverified discovery, denied files, or
blocking security findings. A failing baseline can prove detection, but the project is still
failing; say so.

Run appropriate checks, fix regressions this work introduced, and keep pre-existing failures
separate. Reread instructions, STATUS, work queue, runbooks, and the report against the latest
results and actual files. After a failed or denied action, correct every affected claim, not just
the summary. Keep skipped checks unverified. Keep going while evidence supports a next step;
report a persistent blocker instead of stacking speculative changes.

## Maintain verified context

Check new requests against agreed intent. When one would change an agreed priority or boundary,
cite the decision and source, explain the conflict, and ask before dependent work: "We agreed X
because Y [source]. This would change Z. Revise that, or keep X and adapt?" A conflicting request
is not a confirmed revision; ordinary implementation choices are not changes of intent; do not
re-ask a confirmed conflict. After confirmation, update the contract, affected briefs, work
queue, and checks together, keeping the reason and marking what was superseded.

- Correct disproven claims where they live and append the correction to STATUS.
- Turn recurring, mechanically detectable mistakes into checks with a note of why; a bug the
  harness missed needs a regression check or a recorded blind spot.
- Update the security surface when listeners, routes, dependencies, calls, or credential paths
  change, and revisit the tier when evidence undermines it or its recorded trigger arrives.
- Rerun the audit when its referenced files change.
- After an intent-loss repair, test a cold handoff: a fresh reader with only the startup
  instructions and referenced evidence should find the constraints relevant to a realistic next
  change and avoid an incompatible recommendation. Without an authorized independent evaluation,
  mark that test unperformed. Headings, token checks, and audit PASS do not prove intent survived.

When maintaining this skill, use [references/evaluation.md](references/evaluation.md) alongside
the audit self-tests.
