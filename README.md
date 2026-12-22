<div align="center">

# Project Bootstrap

**Turn Claude Code or Codex into a project lead that remembers, delegates and proves its work.**

[![verify](https://github.com/DangerDay/project-bootstrap/actions/workflows/verify.yml/badge.svg)](https://github.com/DangerDay/project-bootstrap/actions/workflows/verify.yml)
![Windows, macOS, Linux](https://img.shields.io/badge/Windows_%7C_macOS_%7C_Linux-475569)
[![MIT license](https://img.shields.io/badge/license-MIT-2f855a)](LICENSE)

</div>

## How it works

<img src="docs/images/bootstrap-workflow.svg" alt="You give intent to an orchestrator that keeps project memory in your repo. For each task it picks the lightest model that can do it well, to keep token costs down, based on how clear and how risky the work is, and moves up one level if a check fails. It tracks the work on Agent Kanban, then verifies it, lands it and hands it to you for review." width="100%">

- 🧠 **Remembers.** Decisions live in your repo, not in a chat you closed.
- 🤝 **Delegates.** One orchestrator briefs the agents and picks the lightest model that can do each job, to keep token costs down.
- ✅ **Proves it.** Your checks have to catch a deliberate break before setup counts as verified.
- 🧪 **Tests it like a user.** One agent writes the tests, another makes them pass, then a careful user and a careless one try it. Three failed fixes and it asks you.
- 📋 **Shows you.** A live local board for watching agents, answering questions and reviewing work.

## Quick start

**Windows**

```powershell
git clone https://github.com/DangerDay/project-bootstrap.git
cd project-bootstrap
.\agent-skills.cmd install --agent claude --project C:\path\to\your-project
```

**macOS / Linux**

```sh
git clone https://github.com/DangerDay/project-bootstrap.git
cd project-bootstrap
./agent-skills install --agent claude --project /path/to/your-project
```

For Codex, use `--agent codex`. Then open your project in the agent and say:

> Bootstrap this project and offer me the Agent Kanban board.

## The board

**Follow a bootstrap from start to finish.** Agents work, one asks you something, and you answer with a click.

<img src="docs/images/bootstrap-demo.gif" alt="Four bootstrap tasks move across the board. One stops to ask how old the tide data may be, the user picks an answer, and all four end up reviewed and done." width="100%">

**Watch every agent at once.** See who is working and what needs you.

<img src="docs/images/agent-kanban-board.png" alt="Agent Kanban: ready tasks, agents at work with live activity and token counts, and questions waiting for an answer" width="100%">

**See what really changed.** Accept it, or send it back with a note.

<img src="docs/images/agent-kanban-review.png" alt="A review card with a failing test, the agent's report and a drafted send-back note" width="100%">

<sub>Real board, scripted demo project. Runs on your machine, with no hosted service.</sub>

## More

<details>
<summary><b>What it does for your project</b></summary>

| Your project | What happens |
| --- | --- |
| Brand new | Settles the scope and builds the first runnable check |
| Already has code | Runs your checks first, so old failures aren't blamed on new work |
| Docs don't match the code | Finds the differences and repairs them in place |
| Several products in one repo | Gives each its own instructions and security tier |
| Same mistake keeps happening | Turns it into a check, or records it as a blind spot |

</details>

<details>
<summary><b>Install options</b></summary>

- `--dry-run` previews the install.
- `--user` installs for all your projects. Use it instead of `--project`.
- `--skill project-bootstrap` or `--skill agent-kanban` installs just one.

You need Git and your own Claude Code or Codex access. The first run downloads the binaries for this
version from [Releases](https://github.com/DangerDay/project-bootstrap/releases) and checks each one
before using it. No download? With Go installed, it builds them instead. If the agent doesn't see the
skills, restart it.

</details>

<details>
<summary><b>What the binaries are</b></summary>

There are three programs, written in Go. Each comes in six builds (Windows, macOS and Linux, Intel/AMD and
ARM), which is why a release has so many files. They're ordinary command-line tools with nothing else to install.

**`agent-skills`, the installer**

- **What it does:** copies the skills into your project or home folder.
- **When it runs:** only when you run it.
- **Reads and writes:** the skills folder you choose. It won't replace a skill you've changed unless you
  pass `--overwrite`, and then it keeps a backup.
- **Connects to:** GitHub, to download these binaries.

**`scaffold-audit`, the checker**

- **What it does:** checks that your project's instructions, status and runbooks are complete, and looks for
  leaked secrets. It also gives each agent its own copy of the code, and runs your tests before merging the work.
- **When it runs:** when an agent calls it during setup, checks and merges. At session start too, if you add the hook.
- **Reads and writes:** your project's files and Git history. It creates the setup files, branches and commits.
- **Connects to:** your own Git remote, to fetch, and to push if you said yes at setup.

**`agent-kanban`, the board**

- **What it does:** keeps the task cards and serves the board page in your browser.
- **When it runs:** when you or an agent opens the board, and from hooks if you add them.
- **Reads and writes:** cards in `.agent-kanban/`. It reads Git to show what changed, and your Claude or
  Codex session logs to show models, activity and token counts.
- **Connects to:** nothing outside your machine. If you chat on a card, it starts your own `claude` or `codex`,
  which connects as it normally does.

The repo holds each binary's checksum, and a download that doesn't match is never run. CI rebuilds every
binary from this source and fails if a checksum differs, so what you download is what you can read here.

</details>

<details>
<summary><b>What it touches</b></summary>

- **Runs locally.** The board listens only on your own machine (`127.0.0.1`).
- **Network.** Only the connections listed above: GitHub for the download, your own Git remote, and
  your own `claude` or `codex` if you chat on a card.
- **No telemetry.** Nothing is reported to us or anyone else.
- **Writes to your project.** The skill folders, `CLAUDE.md` or `AGENTS.md`, `docs/`, `.claude/` or `.codex/`,
  `.gitignore`, and `.agent-kanban/` if you want the board. Hooks only if you ask for them.

</details>

<details>
<summary><b>Uninstall</b></summary>

1. Stop the board: `.agent-kanban/agent-kanban down`
2. Delete the `project-bootstrap` and `agent-kanban` folders from `.claude/skills/` (Codex: `.agents/skills/`).
   If you installed with `--user`, they're in that folder in your home directory.
3. To clear a project too, delete `.agent-kanban/`, plus `scaffold-audit/` and `scaffold.json` in `.claude/`
   (Codex: `.codex/`). Take out any hooks you added that call them.

Your instructions and docs are plain Markdown. Keep them or delete them.

</details>

<details>
<summary><b>What's in the repo</b></summary>

| Path | What it is |
| --- | --- |
| [`project-bootstrap/`](project-bootstrap/) | The skill, for both clients |
| [`claude/`](claude/), [`codex/`](codex/) | The few files only one client needs |
| [`agent-kanban/`](agent-kanban/) | The board, for both |
| [`tools/`](tools/) | Go source for the board, installer and audit |
| [`docs/`](docs/) | Board design notes and a walkthrough page |

</details>

<details>
<summary><b>Build and test</b></summary>

Use the Go version in [`tools/.go-version`](tools/.go-version). CI rebuilds every binary and checks it against `SHA256SUMS`.

```sh
cd tools
go test ./... -count=1
cd ..
sh tools/build.sh
```

On Windows, build with `powershell -File tools/build.ps1`.

</details>

## License

[MIT](LICENSE), by [Stuart Day](https://github.com/DangerDay). Libraries in `tools/vendor` keep their own licenses.
