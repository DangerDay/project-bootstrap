package scaffoldaudit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/landing"
)

// Authorization returns the Committing/Pushing reader the landing commands use: the same
// Operating model parser the audit runs, over instructions and, with followImports, the
// in-project files it imports. where names the file and line of the answer.
func Authorization(root, instructions string, followImports bool) func(label string) (authorized, denied bool, where string) {
	a := &audit{root: root, instructionsFile: instructions, followImports: followImports}
	return func(label string) (bool, bool, string) {
		path, line, authorized, denied := a.authorization(label)
		where := instructions
		if path != "" {
			where = fmt.Sprintf("%s:%d", path, line)
		}
		return authorized, denied, where
	}
}

// InstructionFiles lists the instruction file and, with followImports, every in-project file
// it imports, as the audit loads them.
func InstructionFiles(root, instructions string, followImports bool) []string {
	a := &audit{root: root, instructionsFile: instructions, followImports: followImports}
	docs, entry, ok := a.instructionDocs()
	if !ok {
		return []string{entry}
	}
	var out []string
	for _, d := range docs {
		out = append(out, d.path)
	}
	return out
}

// ReadManifestJSON parses a project manifest; nil when it is missing or invalid.
func ReadManifestJSON(root, rel string) map[string]any {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil
	}
	data = []byte(strings.TrimPrefix(string(data), "\xef\xbb\xbf"))
	var man map[string]any
	if json.Unmarshal(data, &man) != nil {
		return nil
	}
	return man
}

// claudeProject is the landing adapter for a Claude Code project rooted at root.
func claudeProject(root string) landing.Project {
	return landing.Project{
		Root:          root,
		ManifestRel:   manifestPath,
		Launcher:      ".claude/scaffold-audit/scaffold-audit",
		Client:        "claude",
		Manifest:      ReadManifestJSON(root, manifestPath),
		Authorization: Authorization(root, claudePath, true),
		ScaffoldPaths: func() ([]string, error) {
			return landing.ScaffoldSet(root, ReadManifestJSON(root, manifestPath), "claude", InstructionFiles(root, claudePath, true)), nil
		},
		Instructions:       func() []string { return InstructionFiles(root, claudePath, true) },
		LandingTemplate:    LandingTemplate,
		OperatingTemplate:  OperatingTemplate,
		SettingsRel:        settingsPath,
		HookCommand:        ClaudeSweepHook,
		CheckCommand:       ClaudeCheckHook,
		StatusTemplate:     StatusTemplate,
		NoCommitTemplate:   NoCommitWritersTemplate,
		BoardQueueTemplate: BoardQueueTemplate,
		BundleDir:          landing.BundleDir(),
		AuditDir:           ".claude/scaffold-audit",
		BoardInstalled: func() bool {
			return landing.SkillInstalled("agent-kanban", landing.ClientSkillRoots(root, "claude")...)
		},
	}
}

// RunLanding runs one landing command (land, worktrees-new, scaffold-commit) for project,
// built from the main worktree of the --root it is given (default root). Ctrl-C ends a
// running harness with its whole process tree.
func RunLanding(command string, args []string, defaultRoot string, project func(root string) landing.Project, stdout, stderr io.Writer) int {
	root, rest, err := landing.SplitRoot(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if root == "" {
		root = defaultRoot
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "%s: not a directory: %s\n", command, root)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	p := project(landing.MainRoot(root))
	p.From = root
	return landing.Run(ctx, p, append([]string{command}, rest...), stdout)
}

// ClaudeSweepHook is the SessionStart command that runs the sweep in a Claude Code project.
const ClaudeSweepHook = `"$CLAUDE_PROJECT_DIR"/.claude/scaffold-audit/scaffold-audit sweep --hook --quiet --exit-zero`

// ClaudeCheckHook is the SubagentStop command that checks a finishing writer's worktree.
const ClaudeCheckHook = `"$CLAUDE_PROJECT_DIR"/.claude/scaffold-audit/scaffold-audit check --hook`

// printCapabilities is the `capabilities` subcommand the launchers ask before running a landing command.
func printCapabilities(w io.Writer) int { return landing.PrintCapabilities(w) }
