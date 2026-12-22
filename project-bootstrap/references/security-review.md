# Security review

Both client variants use this workflow. The human owns the tier and authorization; the
survey establishes facts. Structural audit success does not prove security.

## Survey before asking

Use targeted source searches and manifest reads to locate:

| Surface | Evidence to collect |
| --- | --- |
| Inbound | listeners, routes, declared ports, uploads, WebSockets, reachable interfaces |
| Outbound | HTTP clients, cloud/payment/email SDKs, webhooks and destinations |
| Identity and data | auth middleware, authorization checks, credential variable names, stores, personal data |
| Dangerous sinks | untrusted input reaching shell/eval/deserialization, file paths, SQL, or HTML |
| Dependencies and infrastructure | lockfiles, install scripts, base images, CI permissions, IAM, public resources |

Search source and configuration without printing secret values or credential files. Run the
bundled redacting secrets scan; record paths, rule codes, and verdicts, never matched values.
Write findings as Fact/Evidence/Result blocks under `### Security surface` inside Current
verified state. Search hits identify candidates; inspect their use before asserting exposure.

## Set the tier

Present the exposure, data, and consequences. Ask only for missing decisions: who can reach
it, what sensitive data it touches, existing obligations, available tooling, and human-only
actions. Reuse previously settled answers.

| Tier | Scope | Required outcome |
| --- | --- | --- |
| `none` | No meaningful security surface and low consequence, or an explicit human exception | Tier and reason in instructions and manifest |
| `light` | Limited surface and low consequence | Surface facts, executable security runbook, findings and blind spots |
| `full` | Public exposure, sensitive data, or substantial consequences | Everything in light, plus a native security reviewer and short threat model |

Recommend `full` for listeners reachable beyond localhost, credentials or personal data,
payments, or untrusted input reaching dangerous sinks. Recommend `light` for other detected
surface. Do not recommend `none` without evidence; if the human chooses a lower tier, record
why. An unresolved tier decision stays explicit and prevents claiming bootstrap complete.

When the tier will need to rise as the project grows, record the event that raises it with
the tier, for example: light now; full before connecting production backends, real
credentials, or a live network, and before that integration merges. Add a Blocked item to
the work queue that waits on that event, so the change shows up where work is planned.

## Record and execute

Use the current client's native locations:

| Artifact | Claude Code | Codex |
| --- | --- | --- |
| Durable posture | `CLAUDE.md` | `AGENTS.md` or the active `AGENTS.override.md` |
| Manifest | `.claude/scaffold.json` | `.codex/scaffold.json` |
| Audit launcher | `.claude/scaffold-audit/scaffold-audit` | `.codex/scaffold-audit/scaffold-audit` |
| Reviewer | `.claude/agents/security-reviewer.md` | `.codex/agents/security-reviewer.toml` |

On Windows use the `.cmd` launcher. Put `## Security posture` in durable instructions with
`- Tier: <tier> - <reason>; decided by <human>, <date>.`, adding `Raises to <tier> before:
<event>.` when a trigger applies. Fill in every `<...>`: a Tier line still reading
`Tier: <tier>` names no tier (`SECURITY_POSTURE_MISSING`), and one that still holds
`<reason>`, `<human>`, `<date>`, the trigger's `<tier>`, or `<event>` fails as
`SECURITY_NO_REASON`. Record exposure, data, and resulting constraints for tiers above
`none`. Use the native reviewer schema in the scaffold reference
and the same reporting and omission contract as any specialist.

The manifest requires `"security": {"tier": "none"}` for an explicitly selected none tier.
For `light` and `full`, also set `security.command` and `security.runbook` to real values.
Use `docs/runbooks/security-review.md` unless a useful runbook already exists. Record working
directory, prerequisites, exact command, verdict and exit code, severity threshold, findings
procedure, and manual steps. Include the security runbook in `runbooks` too.

Both binaries provide `scaffold-audit secrets [--root DIR] [--quiet]` and
`scaffold-audit secrets --stdin`. Invoke the appropriate launcher above. The latter can scan
piped Git history without printing raw diffs into the conversation. It reports redacted
matches, skipped files, and `SECRETS: PASS|FAIL` (exit 0/1; usage error 2). It detects common
secret shapes, not all secrets. Confirm findings before treating placeholders as credentials.
Confirmed exposed credentials need revocation or rotation within existing authorization;
explicitly hand off any human-only action.

Start the security command with that scan, then add relevant checks already available in the
project's toolchain. Use a wrapper to aggregate exit codes and apply the agreed threshold.
Add tooling within the user's authorization. If a needed check is unavailable, record the gap;
do not silently lower the threshold or claim coverage. Demonstrate the command in a fresh
shell and a safe negative control.

Check that the runbook's claimed automated coverage matches the command: exercise representative
allowed and disallowed cases for each claimed check, including findings below the blocking
threshold. A nonblocking finding must still be reported even when the command exits 0. Label
manual or uncovered findings explicitly; a passing corrected copy proves only the cases tested.
For data-access checks, verify both the decision and the returned data: a denial status can
still leak a protected response body. Exercise authenticated non-owners and unauthenticated
callers, and confirm that the intended owner retains access.

## Review beyond scanners

Inspect dependency findings, configuration, authorization for each resource/action, and input
validation within the agreed scope. Trace untrusted data to dangerous sinks. For tier `full`,
keep a short threat model in `docs/`: assets, entrypoints, trust boundaries, and plausible
attacks. Verify niche claims against current authoritative framework guidance. Run dynamic
checks against local/test instances; external targets require authorization.

For `light` and `full`, review the security-critical code as it stands once, at bootstrap or
at the first repair that finds no such review recorded, even when the tier was settled long
ago: what the survey flagged and anything the instructions call non-negotiable
(authentication and authorization, redirects and URL handling, uploads, untrusted input
reaching dangerous sinks, credential handling). The security reviewer does it
where the tier has one, otherwise an agent other than the surveyor. A rule that reviews only
changed code leaves an existing hole open until an unrelated change happens to touch its
file. After this review, review on change takes over.

Record confirmed findings with evidence, consequence, remediation, owner, and uncertainty.
Findings at the agreed blocking threshold prevent a green review. Record accepted risk as
a human decision with its reason. Never suppress a finding just to make checks pass.

## Blind spots and maintenance

Record unmeasured business authorization, secrets outside the repository, production-only
configuration, third-party behavior, and administrative access wherever relevant. Name the
owner of human-only checks. Update surface facts and rerun checks when the surface changes.
A missed vulnerability needs a regression check or a blind spot. Revisit the tier when new
evidence changes its basis or its recorded trigger arrives; do not repeat a settled interview
for routine work.
