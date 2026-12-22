- Writers work in the main checkout one at a time, read-only agents alongside; they leave
  changes uncommitted and report the diff. No agent commits or removes a worktree. A cheap
  agent records the `Learned:` lines that hold up with `<audit> knowledge learn`. At session
  start (with git), a cheap agent runs `<audit> sweep` (read-only here) and reports what
  needs a decision. Checks using the shared resources in STATUS run one at a time.
  Session-start hook: <installed and observed / not installed: instruction-only>.
