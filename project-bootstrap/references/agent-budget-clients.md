# Agent budget by client

## Ask before the first dispatch

Before asking, show a short two-client comparison: stock default, configurable ceiling
(if documented), and the active client's effective limit when the runtime exposes it.
Label a configured value as configured, not effective, unless the session confirms it.
Do not spawn probes to discover the limit. These are worker counts unless labeled total slots.

Use the active client's reported limit over these reference defaults. If not exposed, say
"effective limit not verified" rather than treating the stock default as the live cap.
For a custom choice above a known effective limit, explain the restriction and keep the
actual dispatch at or below it until a supported change is confirmed.

On initial bootstrap, ask once how many concurrent **workers** this project should allow,
not counting the orchestrator. Suggest **3** for independent work across a typical project,
**1** for a small or tightly coupled project, or **keep the client default**. Accept a custom
positive whole number. Reuse a settled project budget on later starts and targeted repairs;
ask again only if the user wants to change it or the existing settings conflict. If the answer
is pending, do not change settings; continue alignment and queue independent work without
expanding concurrency.

The number is a ceiling, not a quota. Count all running workers for this project, including
nested workers; don't fill slots just because they're available. Queue the initial survey,
baseline, and security briefs in waves if needed. If dispatch hits a lower client or workspace
limit, wait for an existing worker or close an idle one as appropriate; do not keep retrying
or bypass the limit. Keep the existing worktree, model-routing, and landing rules.

After the user chooses a custom cap, follow only the active client's supported adapter
below. Do not configure the
other client or override managed limits.

Record the agreed budget and whether it is natively enforced in the project's Operating model
(`CLAUDE.md` or `AGENTS.md`, as appropriate). Leave native settings unchanged if the user
chooses the default. Never edit global settings. Verify the effective limit in a fresh project
session if the client exposes it; otherwise call it unverified and enforce the budget in
dispatch. Do not restart the session or spawn extra agents just to prove the count.

## What to show before asking

- **Claude Code:** [ordinary subagents](https://code.claude.com/docs/en/sub-agents#concurrent-subagent-limit)
  default to at least **20** concurrent workers. In v2.1.217+, the documented setting accepts
  any positive integer; the docs specify no fixed maximum, and a setting is not a throughput
  guarantee. [Dynamic Workflows](https://code.claude.com/docs/en/workflows#behavior-and-limits)
  separately default to up to **16** (CPU-dependent) and support **1–256** in v2.1.269+.
  Do not present 256 as the ordinary subagent maximum.
- **Codex:** the [upstream source](https://github.com/openai/codex/blob/main/codex-rs/core/src/config/mod.rs#:~:text=DEFAULT_AGENT_MAX_THREADS)
  defaults to **3 workers** in Multi-Agent V2 (4 total slots); older code uses a 6-thread
  default. The [worker limit is configurable](https://learn.chatgpt.com/docs/config-file/config-reference#:~:text=agents.max_concurrent_threads_per_session)
  above stock defaults. No universal numeric maximum is documented; show a higher limit
  only when the active surface advertises it. Do not promise that a custom value will
  override app, workspace, or session restrictions.

## Apply the approved project cap

Use only the active client's adapter and only for an approved custom cap.

### Claude Code

For Claude Code v2.1.217 or later, merge the approved positive number as a string under
`env.CLAUDE_CODE_MAX_CONCURRENT_SUBAGENTS` in the project's `.claude/settings.local.json`
for a personal project override. Use `.claude/settings.json` only if the user wants the
team to inherit it. Preserve unrelated keys and keep hand-created local settings out of git.
The native limit is for ordinary Agent tool subagents; Ultracode, Agent Teams, and Dynamic
Workflows can follow different limits. Follow the agreed dispatch budget even there.
[Claude Code subagent limits](https://code.claude.com/docs/en/sub-agents#concurrent-subagent-limit).

### Codex

For a trusted project using a Codex version that supports it, merge the approved number into
the project's `.codex/config.toml` as `max_concurrent_threads_per_session = N` under
`[agents]`. Preserve other keys and tables; reconcile an existing legacy `max_threads`
alias instead of adding a conflicting value. For a one-off CLI launch, use
`codex -c agents.max_concurrent_threads_per_session=N` from the project. Don't broaden
workspace trust or change a managed limit.
[Codex project config](https://learn.chatgpt.com/docs/config-file/config-advanced#project-config-files-codexconfigtoml)
and [subagent settings](https://learn.chatgpt.com/docs/config-file/config-reference#:~:text=agents.max_concurrent_threads_per_session).
