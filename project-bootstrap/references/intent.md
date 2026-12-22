# Establish intent

The human owns purpose, exclusions, priorities, and authorization. Source shows
implementation, tests show only what they exercise, instructions express intent, and STATUS
records past observations. Investigate disagreements instead of silently picking a source.
Fix factual drift directly; ask when resolving it needs a product or scope decision. Reuse
answers and authorization already given.

For a new or unclear project, help the user reach a compact shared understanding: outcome and
users, what success looks like, priorities under tradeoffs, and boundaries. Present what is
known, name the material unknowns, and offer concrete choices with consequences. Ask only
questions whose answers change the work, bundled into one message with a recommendation and
its evidence. Ask in plain words, in the user's own terms rather than a category you coined,
and give each question a concrete example of what changes with each answer. No fixed
questionnaire; no re-confirming explicit decisions. For an established project, recover and
reuse settled intent first.

Reflect the intent back in plain language. Attribute decisions to the user or an agreed
source; label recommendations and assumptions separately. Silence or an agent-written summary
does not make them agreed. Continue independent work while a decision is pending, but do not
build behavior that depends on it.

Recover the constraints that decide whether the product works for its users: target users
and tasks, operating conditions, resource or latency budgets, acceptable failure behavior.
Follow linked incident or measurement notes that bear on the work. Keep settled requirements
distinct from historical measurements, implementation choices, and assumptions; never invent
thresholds or promote an incidental workaround to intent. Put each decision-driving constraint
in the startup instructions with its reason, source, and date; detailed measurements go in
STATUS or a linked report. The first repair of any kind that finds constraints with no date
or source lists them all in one message and asks which still hold; the ones kept are
recorded as confirmed by the user that day. After that, a drift repair lists the constraints
that came from a complaint, an incident, or a workaround, with their date and source, and
asks the same way; other repairs leave them. Update or retire stale ones with the reason.
When condensing context, check the retained contract against the original; a pointer to an
archive does not replace a requirement that shapes routine decisions.

Map each constraint to verification: what would violate it, which environment or check
detects that, and what stays unverified. Passing on a fast workstation does not prove usable
latency on supported low-end hardware. Apply such conditions only where the project needs
them; never impose a device, region, benchmark, or deployment process universally.

Every project records how it is run and shipped, as its own facts discovered or asked for,
never invented: the Run and ship template and its rules (recipients, license checks, the
owning specialist) are in [verified-context.md](verified-context.md). A
release that needs a clean copy uses a script written to [commands.md](commands.md)'s
Scratch copies rules, not a worktree or a folder beside the project; a repair converts a runbook that
leaves one behind.

For security, survey the surface first, then have the human choose `none`, `light`, or `full`
using [security-review.md](security-review.md); reuse a decision that
still fits. Record tier and reason in the instructions and manifest, the surface in STATUS.
When the tier will need to rise, record the event that raises it and queue it as a Blocked
item. For `light` and `full`, security-review.md also sets the one-time review of existing
security-critical code.

Initial bootstrap needs a settled tier; a missing historical tier need not block an
independent repair, but limits its completion claim. Also ask the commit and push questions
(orchestration.md, Landing) and confirm the branch work lands on.
