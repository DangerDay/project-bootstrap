// Package landing is the code behind every write to a project's main branch: `land`,
// `worktrees new`, and `scaffold-commit`. Both audits dispatch to it, passing a Project
// adapter, so this package never imports an audit package.
//
// Every command ends with one result line and prints a `NEXT <ACTION>: <sentence>` line
// under each stop and ask, so the "what now" table is code. Decisions come from plumbing,
// exit codes, and porcelain output, never from git's human-readable messages.
package landing

import (
	"context"
	"errors"
	"io"
	"strings"
)

// Project is what an audit hands the landing commands: the main checkout, the manifest the
// audit already read, and the user's recorded Committing and Pushing answers.
type Project struct {
	// Root is the project root the audit resolved. Commands find the main worktree from it
	// through git's common dir, so a root inside a linked worktree still acts on main.
	Root string
	// ManifestRel is the manifest's project-relative path (.claude/scaffold.json or
	// .codex/scaffold.json); messages name it.
	ManifestRel string
	// Launcher is the project-relative audit launcher printed in NEXT sentences, for
	// example .claude/scaffold-audit/scaffold-audit.
	Launcher string
	// Client is "claude" or "codex".
	Client string
	// Manifest is the parsed manifest; nil when it is missing or unreadable.
	Manifest map[string]any
	// Authorization reads the Operating model answer for label ("Committing" or "Pushing").
	// A missing or placeholder answer is neither authorized nor denied.
	Authorization func(label string) (authorized, denied bool, where string)
	// ScaffoldPaths lists the project-relative paths of the scaffold set, as the audit
	// derives them (2.4 of the design); scaffold-commit takes the dirty ones.
	ScaffoldPaths func() ([]string, error)

	// Instructions lists the instruction files the client loads (entrypoint first, then
	// in-project imports); nil means CLAUDE.md or AGENTS.md alone. migrate reads and edits the
	// Operating model there.
	Instructions func() []string
	// LandingTemplate is the landing runbook template migrate writes; "<audit>" in it is
	// replaced by Launcher.
	LandingTemplate string
	// OperatingTemplate is the current Operating model template; migrate replaces items that
	// still equal an old template item with the item here that has the same lead words.
	OperatingTemplate string
	// SettingsRel is the client file that registers hooks (.claude/settings.json or
	// .codex/hooks.json), and HookCommand the session-start sweep command migrate writes in
	// place of the old worktrees and knowledge entries.
	SettingsRel string
	HookCommand string
	// StatusTemplate, NoCommitTemplate, and BoardQueueTemplate are the other bootstrap
	// templates: STATUS.md, the no-commit Writers item, and the board's Work queue item.
	StatusTemplate     string
	NoCommitTemplate   string
	BoardQueueTemplate string
	// BundleDir is the skill's audit/ folder the running binary ships in ("" when unknown),
	// and AuditDir the project-relative folder init copies it to.
	BundleDir string
	AuditDir  string
	// BoardInstalled reports whether the agent-kanban skill is installed where this client
	// finds skills; nil means it is not.
	BoardInstalled func() bool

	// CheckCommand is the SubagentStop command `hooks install --check` registers.
	CheckCommand string
	// From is the folder the command was started for, before it was resolved to the main
	// checkout: check runs in the worktree that holds it.
	From string
	// Stdin is what `check --hook` reads its event from; nil means the process's own.
	Stdin io.Reader

	// hooks are test seams; the zero value does nothing.
	hooks hooks
}

// hooks are named points in `land` where an in-package test runs code: to move origin or
// main at an exact moment (a rejected push, a moved main) or to stop the run there, as a
// crash would. A hook that returns a non-nil error ends the run at that point with exit 3
// and no further step: no cleanup, no record, nothing undone.
type hooks struct {
	// afterBuild runs after L6 built the candidate commit, before it is tested.
	afterBuild func() error
	// beforeFF runs after the candidate passed its test, just before main is re-read and
	// fast-forwarded (L8).
	beforeFF func() error
	// afterFF runs right after main was fast-forwarded to the candidate, before L9 records
	// learned lines, the board card, and the queue.
	afterFF func() error
	// beforePush runs before each `git push` (L10); attempt is 1 for the first push, 2 after
	// a rebuild.
	beforePush func(attempt int) error
	// board, when set, replaces running the project's board launcher. args are what the
	// launcher would get, for example ["land", "3", "--commit", "<sha>"]. A test can call
	// the kanban CLI in-process here.
	board func(root string, args []string) (output string, exit int)
	// beforeSweepCommit runs in sweep just before its queue commit.
	beforeSweepCommit func() error
}

// Run is the entry point both audits call. args[0] is the command: "land",
// "worktrees-new", "scaffold-commit", "sweep", "knowledge-learn", or "migrate"; the rest are
// its arguments. Output goes to stdout only, one keyword per line, the result line last.
// Exit status: 0 for LANDED, EMPTY, WORKTREE, COMMITTED, NOTHING, LEARNED, MIGRATED, and
// SWEEP: CLEAN; 1 for STOP, HELD, and SWEEP: ATTENTION; 2 for usage errors; 3 when a test
// hook ended the run.
func Run(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	if len(args) == 0 {
		io.WriteString(stdout, usageText)
		return 2
	}
	switch args[0] {
	case "land":
		return runLand(ctx, p, args[1:], stdout)
	case "worktrees-new":
		return runWorktreesNew(ctx, p, args[1:], stdout)
	case "check":
		return runCheck(ctx, p, args[1:], stdout)
	case "scaffold-commit":
		return runScaffoldCommit(ctx, p, args[1:], stdout)
	case "sweep":
		return runSweep(ctx, p, args[1:], stdout)
	case "knowledge-learn":
		return runLearn(ctx, p, args[1:], stdout)
	case "init":
		return runInit(ctx, p, args[1:], stdout)
	case "render":
		return runRender(ctx, p, args[1:], stdout)
	case "hooks-install":
		return runHooksInstall(ctx, p, args[1:], stdout)
	case "probe":
		return runProbe(ctx, p, args[1:], stdout)
	case "fresh-clone":
		return runFreshClone(ctx, p, args[1:], stdout)
	case "knowledge-diff":
		return runKnowledgeDiff(ctx, p, args[1:], stdout)
	case "knowledge-reviewed":
		return runKnowledgeReviewed(ctx, p, args[1:], stdout)
	case "migrate":
		return runMigrate(ctx, p, args[1:], stdout)
	}
	io.WriteString(stdout, usageText)
	return 2
}

const usageText = `usage: land <branch> [--task "<summary>"] [--learned "<name>[/<section>]: <text>"]...
            [--learned-file PATH] [--discard] [--cleanup-only] [--dry-run]
       land --in-place --task "<summary>" --paths PATH... [--learned ...]
       sweep [--hook] [--quiet] [--exit-zero] [--no-fetch]
       knowledge learn "<name>[/<section>]: <text>"... [--file PATH] [--commit]
       migrate [--dry-run]
       init --committing yes|no --pushing yes|no --branch B [--squash] [--queue backlog|agent-kanban]
            [--harness CMD] [--worktrees new|isolation|in-place] [--dry-run]
       render operating-model|landing|status [--committing yes|no] [--pushing yes|no]
            [--queue backlog|agent-kanban] [--hook installed|instruction-only]
       hooks install --sweep|--check [--dry-run]
       check [<branch>] [--tests PATH...] [--run CMD [--fresh]] [--reset]
       probe hygiene --fail-file PATH [--fail-content TEXT] | probe build-dirty | probe sandbox
       fresh-clone [--working-copy] [--keep]
       knowledge diff NAME [--max-bytes 40000]
       knowledge reviewed NAME [--commit]
       worktrees new <task> [--card ID] [--no-fetch]
       scaffold-commit [--exclude PATH]... [--include PATH]... [--push] [--dry-run]
`

// MainRoot is the main worktree of the repository containing dir, so an adapter reads the
// manifest and Operating model the landing acts on even when run from a linked worktree. It
// returns dir when dir is not in a git repository.
func MainRoot(dir string) string {
	r, err := openRepo(context.Background(), dir)
	if err != nil {
		return dir
	}
	return r.main
}

// SplitRoot takes --root DIR (or --root=DIR) out of args, as the launchers prepend it.
func SplitRoot(args []string) (root string, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--root" || a == "-root":
			if i+1 >= len(args) {
				return "", nil, errors.New("--root needs a directory")
			}
			root = args[i+1]
			i++
		case strings.HasPrefix(a, "--root="):
			root = strings.TrimPrefix(a, "--root=")
		default:
			rest = append(rest, a)
		}
	}
	return root, rest, nil
}

// Capabilities are the landing commands this binary has, one per line for `capabilities`.
// The launchers ask a committed binary for the command they are about to run and fall back
// to the installed skill's binary when it predates it.
var Capabilities = []string{"land", "sweep", "scaffold-commit", "migrate", "init", "render", "probe", "fresh-clone",
	"worktrees-new", "knowledge-learn", "knowledge-diff", "knowledge-reviewed", "hooks-install", "check", "capabilities"}

// PrintCapabilities is the `capabilities` subcommand.
func PrintCapabilities(stdout io.Writer) int {
	io.WriteString(stdout, strings.Join(Capabilities, "\n")+"\n")
	return 0
}
