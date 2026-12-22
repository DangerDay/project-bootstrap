package codexaudit

import (
	"io"

	"github.com/DangerDay/agent-skills/tools/internal/landing"
	"github.com/DangerDay/agent-skills/tools/internal/scaffoldaudit"
)

// codexProject is the landing adapter for a Codex project rooted at root. The Operating model
// is read from the instruction file Codex loads (AGENTS.override.md over AGENTS.md), with the
// audit's own parser and no imports, as Codex has none.
func codexProject(root string) landing.Project {
	a := &auditor{root: root}
	a.readInstructions()
	instructions := a.instructionsFile
	return landing.Project{
		Root:          root,
		ManifestRel:   manifestPath,
		Launcher:      ".codex/scaffold-audit/scaffold-audit",
		Client:        "codex",
		Manifest:      scaffoldaudit.ReadManifestJSON(root, manifestPath),
		Authorization: scaffoldaudit.Authorization(root, instructions, false),
		ScaffoldPaths: func() ([]string, error) {
			return landing.ScaffoldSet(root, scaffoldaudit.ReadManifestJSON(root, manifestPath), "codex", []string{instructions}), nil
		},
		Instructions:       func() []string { return []string{instructions} },
		LandingTemplate:    scaffoldaudit.LandingTemplate,
		OperatingTemplate:  scaffoldaudit.OperatingTemplate,
		SettingsRel:        ".codex/hooks.json",
		HookCommand:        CodexSweepHook,
		CheckCommand:       CodexCheckHook,
		StatusTemplate:     scaffoldaudit.StatusTemplate,
		NoCommitTemplate:   scaffoldaudit.NoCommitWritersTemplate,
		BoardQueueTemplate: scaffoldaudit.BoardQueueTemplate,
		BundleDir:          landing.BundleDir(),
		AuditDir:           ".codex/scaffold-audit",
		BoardInstalled: func() bool {
			return landing.SkillInstalled("agent-kanban", landing.ClientSkillRoots(root, "codex")...)
		},
	}
}

// CodexSweepHook is the SessionStart command that runs the sweep in a Codex project.
const CodexSweepHook = `"$(git rev-parse --show-toplevel)/.codex/scaffold-audit/scaffold-audit" sweep --hook --quiet --exit-zero`

// CodexCheckHook is the SubagentStop command that checks a finishing writer's worktree.
const CodexCheckHook = `"$(git rev-parse --show-toplevel)/.codex/scaffold-audit/scaffold-audit" check --hook`

// landingCommands and landingPairs are the subcommands Main hands to the landing package.
var (
	landingCommands = map[string]bool{"land": true, "scaffold-commit": true, "sweep": true, "migrate": true,
		"init": true, "render": true, "probe": true, "fresh-clone": true, "check": true}
	landingPairs = map[string]bool{"worktrees new": true, "knowledge learn": true, "knowledge diff": true,
		"knowledge reviewed": true, "hooks install": true}
)

// printCapabilities is the `capabilities` subcommand the launchers ask before running a landing command.
func printCapabilities(w io.Writer) int { return landing.PrintCapabilities(w) }
