package scaffoldaudit

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

// DocumentFailures applies the same durable-safety, run-and-ship, operating-model, and
// verified-state policy to either client's instruction file. queue is OperatingQueue of the
// client's manifest. It does not inspect native hooks or agents.
func DocumentFailures(root, instructions, status, queue string) []string {
	return append(InstructionDocumentFailures(root, instructions, queue), StatusDocumentFailures(root, status)...)
}

// InstructionDocumentFailures is the instruction-file half of DocumentFailures: Safety
// defaults, Run and ship, and the Operating model. A client runs it whenever its
// instruction file reads cleanly, whatever else failed.
func InstructionDocumentFailures(root, instructions, queue string) []string {
	a := &audit{root: root, instructionsFile: instructions}
	a.checkClaudeSafety()
	a.checkRunAndShip()
	a.checkOperatingModel(queue)
	return portableFailures(a.failures)
}

// StatusDocumentFailures is the status-file half of DocumentFailures: current state,
// session log, Corrections log, and Fact evidence.
func StatusDocumentFailures(root, status string) []string {
	a := &audit{root: root}
	a.checkStatus(status)
	return portableFailures(a.failures)
}

// OperatingQueue is the work queue the Operating model must name: the manifest's work_queue,
// backlog when absent, or "" when the value is invalid (a MANIFEST_FIELD failure already).
func OperatingQueue(manifest map[string]interface{}) string {
	value, present := manifest["work_queue"]
	if !present {
		return worktrees.QueueBacklog
	}
	if queue, _ := value.(string); queue == worktrees.QueueBacklog || queue == worktrees.QueueBoard {
		return queue
	}
	return ""
}

// GitignoreFailures checks that the root .gitignore ignores the agent paths both clients
// write: .worktrees/ and .scratch/. Claude's audit also requires .claude/worktrees/.
func GitignoreFailures(root string) []string {
	a := &audit{root: root}
	a.checkGitignore(sharedAgentPaths)
	return portableFailures(a.failures)
}

// SecurityDocumentFailures shares posture and evidence checks between clients.
// Inputs are text already read through the calling adapter's path safeguards.
func SecurityDocumentFailures(instructionsPath, instructions, statusPath, status, tier string) []string {
	a := &audit{instructionsFile: instructionsPath, contents: map[string]string{
		instructionsPath: instructions,
		statusPath:       status,
	}}
	a.checkSecurityPosture(tier)
	if tier != "none" {
		a.checkSecuritySurface(statusPath)
	}
	return portableFailures(a.failures)
}

// portableFailures prints failures as the Codex report does: "FAIL CODE: path:line: message", the
// line left out when there is none, and CLAUDE_ read as INSTRUCTIONS_.
func portableFailures(found []failure) []string {
	var failures []string
	for _, f := range found {
		code := strings.Replace(f.code, "CLAUDE_", "INSTRUCTIONS_", 1)
		at := f.path
		if f.line > 0 {
			at += fmt.Sprintf(":%d", f.line)
		}
		failures = append(failures, "FAIL "+code+": "+at+": "+f.message)
	}
	return failures
}

// DocumentSelftest runs the same document controls through the Codex adapter.
// The expected failures come from the contract suite, not the implementation.
func DocumentSelftest(stdout io.Writer) int {
	var negative []failCase
	for _, c := range cases {
		if strings.HasPrefix(c.expected, "STATUS_") || strings.HasPrefix(c.expected, "CLAUDE_") {
			c.expected = strings.Replace(c.expected, "CLAUDE_", "INSTRUCTIONS_", 1)
			negative = append(negative, c)
		}
	}
	impl := implementation{label: "shared document policy through Codex", run: func(root string) (int, string) {
		if data, err := os.ReadFile(filepath.Join(root, "CLAUDE.md")); err == nil {
			if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), data, 0644); err != nil {
				return 2, err.Error()
			}
		}
		data, _ := os.ReadFile(filepath.Join(root, manifestPath))
		var fields map[string]interface{}
		json.Unmarshal(data, &fields) // unparseable reads as absent: the backlog
		failures := DocumentFailures(root, "AGENTS.md", statusFile, OperatingQueue(fields))
		// Security evidence uses the same Fact contract; cover it when a fixture
		// raises the tier, including failures classified as STATUS_FACT_*.
		var manifest struct{ Security struct{ Tier string } }
		if json.Unmarshal(data, &manifest) == nil && manifest.Security.Tier != "" {
			instructions, _ := os.ReadFile(filepath.Join(root, "AGENTS.md"))
			status, _ := os.ReadFile(filepath.Join(root, statusFile))
			failures = append(failures, SecurityDocumentFailures("AGENTS.md", string(instructions), statusFile, string(status), manifest.Security.Tier)...)
		}
		if len(failures) > 0 {
			return 1, strings.Join(failures, "\n") + "\nSCAFFOLD: FAIL\n"
		}
		return 0, "SCAFFOLD: PASS\n"
	}}
	return runControls(impl, passes, negative, stdout)
}
