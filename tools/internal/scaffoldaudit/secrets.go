package scaffoldaudit

import (
	"io"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/knowledge"
	"github.com/DangerDay/agent-skills/tools/internal/secretscan"
	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

func runSecrets(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	for _, arg := range args {
		if arg == "--root" || arg == "-root" || strings.HasPrefix(arg, "--root=") {
			return secretscan.Run(args, stdin, stdout, stderr)
		}
	}
	return secretscan.Run(append([]string{"--root", defaultRoot()}, args...), stdin, stdout, stderr)
}

func runSecretsSuite(stdout io.Writer) int { return secretscan.Selftest(stdout) }

func runWorktrees(args []string, stdout, stderr io.Writer) int {
	for _, arg := range args {
		if arg == "--root" || arg == "-root" || strings.HasPrefix(arg, "--root=") {
			return worktrees.Run(args, stdout, stderr)
		}
	}
	return worktrees.Run(append([]string{"--root", defaultRoot()}, args...), stdout, stderr)
}

func runWorktreesSuite(stdout io.Writer) int { return worktrees.Selftest(stdout) }

func runKnowledge(args []string, stdout, stderr io.Writer) int {
	for _, arg := range args {
		if arg == "--root" || arg == "-root" || strings.HasPrefix(arg, "--root=") {
			return knowledge.Run(args, manifestPath, stdout, stderr)
		}
	}
	return knowledge.Run(append([]string{"--root", defaultRoot()}, args...), manifestPath, stdout, stderr)
}

func runKnowledgeSuite(stdout io.Writer) int { return knowledge.Selftest(stdout) }
