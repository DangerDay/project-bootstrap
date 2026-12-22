package cli

// The help text is the reference models read, so every line earns its place.

const mainHelp = `agent-kanban: a local kanban board for agent work. Cards live in .agent-kanban/.
Run it through .agent-kanban/agent-kanban (PowerShell or cmd: .agent-kanban\agent-kanban.cmd).

Usage: agent-kanban <command> [args] [--json] [--dir D] [--no-server]

Board
  init                            create .agent-kanban/ in the main checkout
  up [--open|--no-open]           start the server; open the page if no tab is open
  down                            stop the server
  list [--lane L] [--all]         the board, lane by lane
  list --summary [--client C]     the orchestrator's summary: what to dispatch, what waits
  show <id>                       one card
  check                           validate the board files
Cards
  add --title T [--why W] [--goal G] [--done-when X]... [--constraint C [--source S]]...
      [--scope P]... [--start-here S]... [--waits-on ID]... [--draft] [--top]
  edit <id> [add's fields] [--ask A] [--branch B] [--clear FIELD]...
  ready <id>                      mark a draft ready
  reviewed <id> | reviewed --all  move landed cards from review to done
  delete <id>
  decide --question Q --option L [--consequence C] --option L ... [--recommend a|b|...|1|2|...]
Orchestrator
  brief <id> --dispatch --model M [--client claude|codex]   the spawn line: label and prompt
  start <id> --agent LABEL --model M [--branch B] [--client claude|codex]   troubleshooting
  land <id> --commit SHA          or: land <id> --recorded-in PATH (answered decision)
  requeue <id> | drop <id>
  wait-on-me <id> --reason TEXT [--option L [--consequence C]]... [--recommend a|1|LABEL]
  watch [--once] [--for 29m]      one line per change to act on
Working agents
  brief <id> --model M            your task, when it is not already in your context
  note <id> "TEXT" [--verify pass|fail]   optional; end your report with VERIFY: instead
  phase <id> working|verifying|landing
Other
  hook <event> [--client claude|codex]   client hooks; reads stdin, exit 0
  statusline [--then CMD]         Claude Code statusLine: keeps plan usage, passes the line through
  serve [--port N] [--open]       run the server in the foreground

Ids are 12 or k12. --json prints card or board views. Exit codes: 0 ok, 1 error, 2 usage,
3 not found, 4 no board, 5 lease held, 6 invalid, 7 stale, 8 lock timeout, 9 schema.
agent-kanban <command> --help for details.
`

var commandHelp = map[string]string{
	"init": `Usage: agent-kanban init [--dir D]
Creates .agent-kanban/ (board, cards, launchers) in the main checkout, or in D, and adds
.agent-kanban/runtime/ to .gitignore. Safe to rerun: it only refreshes launchers that differ.
`,
	"up": `Usage: agent-kanban up [--open | --no-open] [--print-url]
Starts the server if needed, waits up to 3 s, and opens the page unless a tab is connected or
--no-open; --open always opens one. Prints the board URL (--print-url: with its access token).
Exit 1 if it did not start.
`,
	"down": `Usage: agent-kanban down
Stops the server. Prints stopped or not running.
`,
	"serve": `Usage: agent-kanban serve [--port N] [--open] [--detach]
Runs the server in the foreground on 127.0.0.1, on the project's own port unless --port (0: any
free port). --detach starts it in the background and returns. Other commands start it that way.
`,
	"list": `Usage: agent-kanban list [--lane ready|in_flight|waiting_on_me|review|done] [--all]
       agent-kanban list --summary [--client claude|codex]
Lanes in order; review and done show the newest 5 unless --all. --json prints the board view.
--summary is the orchestrator's summary, which the session-start hook injects: lane counts,
the Ready cards to dispatch with their labels and spawn prompt, blocked ones with what they wait
on, in flight, waiting on me, tasks the user answered on the board, and answered decisions
not yet recorded.
`,
	"show": `Usage: agent-kanban show <id>
One card with every field; in flight cards add agent, phase, note, verify, and messages.
`,
	"add": `Usage: agent-kanban add --title T [--why W] [--goal G] [--done-when X]...
         [--constraint C [--source S]]... [--scope P]... [--start-here S]... [--waits-on ID]...
         [--draft] [--top]
Adds a task to the bottom of ready (--top: the top). Without --draft it needs --goal and at
least one --done-when. --source flags pair in order with the --constraint flags before them
(fewer sources go to the last ones). --start-here names where the agent should begin (up to 6
one-line pointers, such as a file and function; no line numbers, they go stale). Keep fields
under 160 characters and done-when to 4 items: every brief carries them. Longer ones warn.
`,
	"edit": `Usage: agent-kanban edit <id> [--title T] [--why W] [--goal G] [--done-when X]...
         [--constraint C [--source S]]... [--scope P]... [--start-here S]... [--waits-on ID]...
         [--ask A] [--branch B] [--clear FIELD]...
Changes only the fields given; a repeated flag replaces that whole list. --clear empties a list
or field (why, goal, done_when, constraints, scope, start_here, waits_on, ask, branch,
recommendation).
Open decisions take --title, --why, --question, --option L [--consequence C]..., and
--recommend LETTER (a, b, c, ... in option order). A task waiting on you takes --option and
--recommend too; elsewhere a task's question is set with wait-on-me.
`,
	"ready": `Usage: agent-kanban ready <id>
Marks a draft ready. It needs a goal and at least one done-when.
`,
	"delete": `Usage: agent-kanban delete <id>
Deletes the card. An in flight card needs the orchestrator lease.
`,
	"decide": `Usage: agent-kanban decide --question Q --option L [--consequence C] --option L ...
         [--recommend LETTER|NUMBER|LABEL] [--title T] [--why W]
Posts a question for the user to waiting on me. Options get the ids a, b, c, ... in the order
given; --recommend takes one of those letters, the option's number (1 is a), or its label.
--consequence applies to the --option before it. The title defaults to the question.
`,
	"brief": `Usage: agent-kanban brief <id> [--dispatch] [--model M] [--client claude|codex]
The task, addressed to the agent. Hooks put it in the agent's context at spawn; an agent runs
this only when it is missing, and it then starts the card too if it is still ready, recording
--model as the model it runs on.
--dispatch is for the orchestrator, which never runs the agent form: the spawn line, with the label (the agent's name, or Codex
task_name; copy it exactly, hooks start and track the card by it) and the one-line prompt.
Without --model the label holds <model>; put in the model you dispatch.
`,
	"start": `Usage: agent-kanban start <id> --agent LABEL --model M [--branch B] [--client claude|codex]
Moves a ready (or waiting) task to in flight. For troubleshooting only: hooks do this when an
agent spawns with the card's label, and an agent's own brief does it without hooks. Run again
for the same label, it is a no-op.
Omit --branch for Claude isolation worktrees: hooks record the real branch. Needs the lease.
`,
	"note": `Usage: agent-kanban note <id> "TEXT" [--verify pass|fail]
One line of progress; prints nothing. --verify records a check result ("command: result").
Agents need neither: the stop hook records the VERIFY: line that ends their report.
`,
	"phase": `Usage: agent-kanban phase <id> working|verifying|landing
Prints nothing.
`,
	"land": `Usage: agent-kanban land <id> --commit SHA
       agent-kanban land <id> --recorded-in PATH
--commit moves a task to review (done with review off) once its work is on main (needs the
lease). The server does it by itself when the card's branch is merged into main (merge commit or
fast-forward); use it for squash or rebase merges and cards with no branch. On a card whose
branch is already merged it lands the branch tip, as the server would. --recorded-in notes where
you recorded an answered decision.
`,
	"requeue": `Usage: agent-kanban requeue <id>
Puts an in flight or waiting task back at the top of ready.
`,
	"drop": `Usage: agent-kanban drop <id>
Abandons a card: done with outcome dropped.
`,
	"reviewed": `Usage: agent-kanban reviewed <id>
       agent-kanban reviewed --all
Moves a landed card (or every one) from review to the top of done. Review blocks nothing, so
the orchestrator never needs this; it is the page's Reviewed button.
`,
	"wait-on-me": `Usage: agent-kanban wait-on-me <id> --reason TEXT
         [--option L [--consequence C]]... [--recommend LETTER|NUMBER|LABEL]
Moves a task to waiting on me with what it needs from the user. When the user must choose, give
2 to 6 --option flags (ids a, b, c, ... as in decide) so they answer with a button on the board;
they can always add a one-line note instead or as well. The answer moves the card to the top of
ready, watch prints "answered", and its next brief starts with it. Rerun on a waiting card to
replace the question.
`,
	"watch": `Usage: agent-kanban watch [--once] [--for DURATION]
Prints one line per batch of changes the orchestrator must act on: ready, answered, message,
stop, deleted while in flight. Run it under Monitor with --for 29m and re-arm; the cursor is per
session, so nothing is lost. --once prints what is pending and exits (Codex: each turn).
Exit 5 when another session is the orchestrator.
`,
	"statusline": `Usage: agent-kanban statusline [--then COMMAND]
For Claude Code's statusLine setting. Reads the session JSON on stdin and keeps its plan usage
(rate_limits) for the board's Status panel. --then runs COMMAND through the shell with the same
stdin and passes its output and exit code through unchanged; without it, prints a short board
line. With no board, or on any error, it only passes through. Opt-in: see references/hooks.md.
`,
	"hook": `Usage: agent-kanban hook <event> [--client claude|codex]
For client hook configs: session-start, prompt-submit, pre-tool-use, subagent-start,
subagent-stop, post-tool-use, session-end, stop. Reads the payload JSON on stdin and always exits
0. session-start (the board summary), prompt-submit (board changes), pre-tool-use (Claude: the
card's brief into the Agent call), and subagent-start (Codex: the brief) print one JSON object;
the others print nothing.
AGENT_KANBAN_HOOK_DEBUG=1 keeps raw payloads in .agent-kanban/runtime/hooks-raw.jsonl.
`,
	"check": `Usage: agent-kanban check
Validates the board files without the server. Exit 0 with only warnings, 1 with a failure.
`,
}
