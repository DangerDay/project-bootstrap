package landing

// testProject builds a Claude Project for the repository at root, as scaffold-audit's
// adapter would, with stub Committing and Pushing answers. Manifest stays nil, so every
// command reads .claude/scaffold.json from root when it runs; the scaffold set comes from
// ScaffoldSet with CLAUDE.md as the only instruction file. Set p.hooks fields to stage races.
func testProject(root string, committing, pushing bool) Project {
	answer := map[string]bool{"Committing": committing, "Pushing": pushing}
	return Project{
		Root:        root,
		ManifestRel: ".claude/scaffold.json",
		Launcher:    ".claude/scaffold-audit/scaffold-audit",
		Client:      "claude",
		Authorization: func(label string) (bool, bool, string) {
			return answer[label], !answer[label], "CLAUDE.md"
		},
		ScaffoldPaths: func() ([]string, error) {
			return ScaffoldSet(root, readManifest(root, ".claude/scaffold.json"), "claude", []string{"CLAUDE.md"}), nil
		},
	}
}
