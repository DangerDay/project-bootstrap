# Survey, baseline, and security surface

Dispatch these three briefs within the agent budget, in waves if needed. Reports are compact,
with commands, exit statuses, and paths.

1. **Survey:** instructions, runtime, entrypoints, commands, CI, dependencies, git status,
   how the project is run day to day and built or released, existing worktrees and agent
   branches (this skill's `audit/scaffold-audit worktrees --root <project>` report), folders
   beside the project named like it (old release copies), submodules, tracked files a build
   rewrites, resources parallel checks would share (ports, browsers, databases, caches), the
   areas where work recurs with its own rules, traps, or check (candidate specialists), and
   project facts held only in the client's auto-memory for this project.
2. **Baseline:** run the relevant checks and report commands, exit statuses, and verdicts.
3. **Security surface:** the survey in security-review.md.

## Rules for the surveying agents

Survey instructions, STATUS, source, manifests, CI, and runbooks: runtime, entrypoints,
commands, dependencies, environment gaps. Check git status before and after baseline checks.
Preserve unrelated dirty work; ask only on conflict or unclear ownership. Never stash, reset,
or discard someone else's work. Record baseline commands, exit statuses, and verdicts before
changing anything, and keep artifacts the survey generates attributable to it. Never read or
print secret values, credential stores, or key material.

The repo is the memory. A client's auto-memory (kept per machine, such as
`~/.claude/projects/<encoded path>/memory/` for Claude) never reaches another machine, a
teammate, or another client. On bootstrap or repair, read this project's auto-memory where
the client keeps one, move its project facts (constraints, commands, landmines, decisions)
into the instructions or STATUS, and tell the user what moved. Leave personal preferences
where they are, and ask before copying anything personal into a shared file.
