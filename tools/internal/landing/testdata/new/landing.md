# Landing runbook

Only the landing owner runs these. `land` and `sweep` read the branch, squash, push, and
harness settings from the manifest and the Operating model, and refuse to run twice at once.

## Land a verified branch

For each branch in your brief, from the main checkout:

    <audit> land <branch> --task "<task>" --learned "<name>: <line>"   # one --learned per line

Add `--discard` only for a worktree your brief names as superseded. Its last line is the
result: `LANDED` or `EMPTY` is done; `STOP` and `HELD` end your run. Run no other git command
to fix anything. Report every line from `NOTE`, `ASK`, `NEXT`, `STOP`, `HELD`, and the result.

## Sweep (session start and before a milestone report)

    <audit> sweep

Report its output whole; the orchestrator decides each line.
