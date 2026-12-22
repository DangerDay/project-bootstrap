package scaffoldaudit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DangerDay/agent-skills/tools/internal/landing"
)

// fencedBlock is the body of the first ```markdown fence in text whose first line is first.
func fencedBlock(text, first string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i+1 < len(lines); i++ {
		if lines[i] != "```markdown" || lines[i+1] != first {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			if lines[j] == "```" {
				return strings.Join(lines[i+1:j], "\n") + "\n", true
			}
		}
	}
	return "", false
}

// A fill whose old string the template no longer holds would leave a fill-in unfilled, and
// the "filled in" controls would fail for a reason that has nothing to do with the audit.
func TestTemplateFillsMatch(t *testing.T) {
	// FillLanding's old strings, paired like the other fills.
	landing := []string{"<audit>", ""}
	for _, tc := range []struct {
		name, template string
		fills          []string
	}{
		{"StatusTemplate", StatusTemplate, statusFills},
		{"RunShipTemplate", RunShipTemplate, runShipFills},
		{"OperatingTemplate", OperatingTemplate, operatingFills},
		{"LandingTemplate", LandingTemplate, landing},
	} {
		for i := 0; i < len(tc.fills); i += 2 {
			if !strings.Contains(tc.template, tc.fills[i]) {
				t.Errorf("%s no longer holds the fill-in %q; update its fill in selftest_placeholders.go", tc.name, tc.fills[i])
			}
		}
	}
}

// The shipped self-test copies these templates verbatim; a copy that drifted from the skill
// would prove the audit against a template nobody writes any more.
func TestEmbeddedTemplatesMatchReferences(t *testing.T) {
	repo := filepath.Join("..", "..", "..")
	for _, tc := range []struct{ name, file, embedded string }{
		{"StatusTemplate", "verified-context.md", StatusTemplate},
		{"RunShipTemplate", "verified-context.md", RunShipTemplate},
		{"OperatingTemplate", "operating-templates.md", OperatingTemplate},
		{"LandingTemplate", "operating-templates.md", LandingTemplate},
		{"NoCommitWritersTemplate", "operating-templates.md", NoCommitWritersTemplate},
		{"BoardQueueTemplate", "operating-templates.md", BoardQueueTemplate},
	} {
		first := tc.embedded[:strings.Index(tc.embedded, "\n")]
		for _, dir := range []string{
			filepath.Join(repo, "project-bootstrap", "references"),
		} {
			path := filepath.Join(dir, tc.file)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			block, found := fencedBlock(string(raw), first)
			if !found {
				t.Errorf("%s: no ```markdown block opening with %q for %s", path, first, tc.name)
				continue
			}
			if block != tc.embedded {
				t.Errorf("%s drifted from the block in %s; paste the block into templates.go\n--- reference\n%s--- embedded\n%s",
					tc.name, path, block, tc.embedded)
			}
		}
	}
}

// A bootstrap that copies a manifest example and answers Committing: authorized must not fail
// LANDING_RUNBOOK_MISSING for a runbook the example forgot.
func TestManifestExamplesListLandingRunbook(t *testing.T) {
	repo := filepath.Join("..", "..", "..")
	for _, path := range []string{
		filepath.Join(repo, "claude", "project-bootstrap", "references", "scaffold-contract.md"),
		filepath.Join(repo, "codex", "project-bootstrap", "references", "scaffold-contract.md"),
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		examples := 0
		for _, block := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "```json\n")[1:] {
			var manifest struct{ Runbooks []string }
			if json.Unmarshal([]byte(block[:strings.Index(block, "\n```")]), &manifest) != nil || manifest.Runbooks == nil {
				continue
			}
			examples++
			listed := false
			for _, r := range manifest.Runbooks {
				listed = listed || isLandingRunbook(r)
			}
			if !listed {
				t.Errorf("%s: manifest example's runbooks %v lists no landing.md", path, manifest.Runbooks)
			}
		}
		if examples == 0 {
			t.Errorf("%s: no ```json manifest example with runbooks", path)
		}
	}
}

// A bootstrap that copies a manifest example must get a landing object land accepts, read by
// land's own parser.
func TestManifestExamplesLandingValid(t *testing.T) {
	repo := filepath.Join("..", "..", "..")
	for _, tc := range []struct{ path, client string }{
		{filepath.Join(repo, "claude", "project-bootstrap", "references", "scaffold-contract.md"), "claude"},
		{filepath.Join(repo, "codex", "project-bootstrap", "references", "scaffold-contract.md"), "codex"},
	} {
		raw, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		examples := 0
		for _, block := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "```json\n")[1:] {
			var manifest map[string]interface{}
			if json.Unmarshal([]byte(block[:strings.Index(block, "\n```")]), &manifest) != nil || manifest["landing"] == nil {
				continue
			}
			examples++
			if _, code, detail := landing.CheckManifestLanding(manifest, manifestPath, tc.client); code != "" {
				t.Errorf("%s: manifest example's landing object: %s %s", tc.path, code, detail)
			}
		}
		if examples == 0 {
			t.Errorf("%s: no ```json manifest example with a landing object", tc.path)
		}
	}
}
