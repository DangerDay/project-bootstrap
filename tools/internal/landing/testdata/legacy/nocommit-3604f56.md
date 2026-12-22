- Writers work in the main checkout one at a time, read-only agents alongside; they leave
  changes uncommitted and report the diff. No agent commits or removes a worktree. A writer
  dispatched for it adds the `Learned:` lines that hold up to their knowledge files. Checks
  using the shared resources in STATUS run one at a time. At session start (with git), a
  cheap agent runs `<audit> worktrees` and `<audit> knowledge --quiet` read-only and reports
  what needs a decision.
  Session-start hook: <installed and observed / not installed: instruction-only>.
