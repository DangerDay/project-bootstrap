# Milestone 0: prove the loop

For initial bootstrap or a replaced verification loop, demonstrate:

1. A documented command runs the smallest meaningful project check with a clear verdict and
   exit status. Baseline failures stay distinguishable; a failing baseline is never green.
2. The command catches a controlled break in the behavior it claims to check, made in an
   isolated scratch copy the same agent deletes ([commands.md](commands.md), Scratch copies) or
   reversibly without touching human work, then restored with the baseline confirmed. An
   always-failing assertion proves only error propagation.
3. `<audit> fresh-clone` passes: it clones the committed tree into `.scratch/`, runs the
   harness there in a fresh process, and deletes the clone, so undocumented setup fails it.
   Without commit authorization, `fresh-clone --working-copy` counts instead (it adds
   uncommitted tracked changes and untracked files that are not ignored); without version
   control, a copy of the working files in `.scratch/` made by the project's scratch-copy
   script (written to those rules if it has none), leaving out ignored files, local config,
   secrets, and build output. Report either as a working-copy rerun: it does not test a
   committed tree, but it does not hold back bootstrap verified. The verify runbook lists
   every tool and login a new machine needs, and the command also passes on another machine:
   a passing CI run of the committed tree on a fresh runner counts. Without one, queue a
   Blocked item for the user to run it elsewhere; it stays open until done but does not hold
   back bootstrap verified.
4. Verification covers the decision-driving constraints where they apply; blind spots and
   human-only boundaries are in STATUS. Missing required evidence is a readiness gap even
   when the harness passes.
5. The audit reports `SCAFFOLD: PASS` (the project harness runs separately). For `light` and
   `full`, the security command runs and its verdict is recorded against the agreed
   threshold, and the one-time review of existing security-critical code is recorded; an
   unresolved blocking finding prevents completion.
6. The client loads the intended instructions, including the product contract and Operating
   model, and any specialists relied on. Record source paths, or report discovery unverified.
   Each specialist, dispatched cold and read-only with a realistic next change in its area,
   names the invariants, landmines, and check that apply from its knowledge file; fix the
   file where it falls short, and the knowledge report reads `KNOWLEDGE: CURRENT` (it needs
   git; without version control, confirm by hand that each file's owned paths exist and its
   check runs, and say so).
7. Delegation works: the orchestrator dispatches one small real task at a model it chose,
   stays responsive while it runs, verifies it at its risk level, and lands it with the
   work queue updated; on the board, the task shows live while it runs and moves to Review
   (Done when the board skips review) with its commit. Afterwards, with git, `sweep` shows
   no worktree, branch, or scratch copy left from that task; without
   version control, the task left no scratch copy or temp files behind. In a new project,
   drafting a scaffold file such as the verify runbook counts. If delegation is unavailable,
   report it unverified.

Hooks are optional ([scaffold-contract.md](scaffold-contract.md) covers them). When requested, use
the client's current interfaces, preserve existing settings, avoid recursive blocking, and
observe a real trigger before claiming enforcement; a notification is not a gate. Without
hooks, require verification before completion in the instructions, use CI where available,
and record what stays unenforced. Delegation is instruction-only today. A hook meant to tell
the main session from a subagent (for example, to stop the orchestrator running builds
itself) must be tested with a real trigger in both roles before it is relied on or described
as enforcement.
