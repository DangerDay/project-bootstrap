package codexaudit

import "strings"

// Executable controls for the documented root instruction precedence. Kept in
// the shipped self-test as well as Go tests so installed bundles prove this too.
func instructionDiscoveryCases() []struct {
	name       string
	files      map[string]string
	code       string
	removeBase bool
} {
	return []struct {
		name       string
		files      map[string]string
		code       string
		removeBase bool
	}{
		{"complete override", map[string]string{"AGENTS.override.md": controlInstructions}, "", false},
		{"override replaces incomplete base", map[string]string{"AGENTS.md": "# Old base", "AGENTS.override.md": controlInstructions}, "", false},
		{"override without base file", map[string]string{"AGENTS.override.md": controlInstructions}, "", true},
		{"empty override falls back", map[string]string{"AGENTS.override.md": "\ufeff \r\n\t"}, "", false},
		{"empty UTF-16 override falls back", map[string]string{"AGENTS.override.md": "\xff\xfe \x00\n\x00"}, "", false},
		{"override with UTF-8 BOM", map[string]string{"AGENTS.override.md": "\ufeff" + controlInstructions}, "", false},
		{"override missing harness", map[string]string{"AGENTS.override.md": strings.ReplaceAll(controlInstructions, "python tools/verify.py", "other command")}, "INSTRUCTIONS_NO_HARNESS", false},
		{"override missing safety defaults", map[string]string{"AGENTS.override.md": strings.ReplaceAll(controlInstructions, controlSafety, "")}, "INSTRUCTIONS_SAFETY_SECTION", false},
		{"override missing run and ship", map[string]string{"AGENTS.override.md": strings.ReplaceAll(controlInstructions, controlRunShip, ""), "AGENTS.md": controlInstructions}, "INSTRUCTIONS_RUN_AND_SHIP_MISSING", false},
		{"override run and ship holds only TODO", map[string]string{"AGENTS.override.md": strings.ReplaceAll(controlInstructions, controlRunShip, "\n## Run and ship\n- TODO\n"), "AGENTS.md": controlInstructions}, "INSTRUCTIONS_RUN_AND_SHIP_EMPTY", false},
		{"override run and ship says N/A with no reason", map[string]string{"AGENTS.override.md": strings.ReplaceAll(controlInstructions, controlRunShip, "\n## Run and ship\nN/A.\n"), "AGENTS.md": controlInstructions}, "INSTRUCTIONS_RUN_AND_SHIP_EMPTY", false},
		{"override run and ship not applicable with a reason", map[string]string{"AGENTS.override.md": strings.ReplaceAll(controlInstructions, controlRunShip, "\n## Run and ship\nNot applicable: library, no releases.\n")}, "", false},
		{"override missing security posture", map[string]string{"AGENTS.override.md": "Run `python tools/verify.py`.\n" + controlSafety}, "SECURITY_POSTURE_MISSING", false},
		{"comment-only override is not empty", map[string]string{"AGENTS.override.md": "<!-- no active rules -->"}, "INSTRUCTIONS_NO_HARNESS", false},
		{"undecodable override fails closed", map[string]string{"AGENTS.override.md": "\xffinvalid"}, "FILE_MISSING", false},
	}
}
