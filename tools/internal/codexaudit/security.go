package codexaudit

import (
	"github.com/DangerDay/agent-skills/tools/internal/audittext"
	"github.com/DangerDay/agent-skills/tools/internal/scaffoldaudit"
)

func (a *auditor) checkSecurity(manifest map[string]interface{}, instructions string, statusPath interface{}) {
	sec, ok := manifest["security"].(map[string]interface{})
	tier, _ := sec["tier"].(string)
	if !ok || (tier != "none" && tier != "light" && tier != "full") {
		a.fail("MANIFEST_FIELD", "security.tier must be none, light, or full")
		return
	}
	status := ""
	if tier != "none" {
		status = a.read(statusPath)
	}
	statusName, _ := statusPath.(string)
	a.failures = append(a.failures, scaffoldaudit.SecurityDocumentFailures(a.instructionsFile, instructions, statusName, status, tier)...)
	if tier == "none" {
		return
	}
	command, commandOK := nonemptyString(sec["command"])
	if !commandOK {
		a.fail("MANIFEST_FIELD", "security.command must be a nonempty string")
	}
	if _, ok := nonemptyString(sec["runbook"]); !ok {
		a.fail("MANIFEST_FIELD", "security.runbook must be a nonempty path")
	} else if book := a.read(sec["runbook"]); commandOK && !audittext.ContainsCommand(audittext.CommandMarkdown(book), command) {
		a.fail("SECURITY_RUNBOOK_NO_COMMAND", "Security runbook must include security.command")
	}
	if tier == "full" {
		if a.hasSecurityReviewer {
			// checkAgents validates the native identity and reporting contract.
			return
		}
		a.fail("SECURITY_SPECIALIST_MISSING", "tier full requires a native security reviewer")
	}
}
