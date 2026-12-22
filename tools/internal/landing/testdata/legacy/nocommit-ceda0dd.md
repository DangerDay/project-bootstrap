- Writers work in the main checkout one at a time, read-only agents alongside; they leave
  changes uncommitted and report the diff. No agent writes to Git. Checks using the shared
  resources in STATUS run one at a time. At session start (with git), a cheap agent runs
  `<audit> worktrees` and `<audit> knowledge --quiet` read-only and reports what needs a
  decision.
