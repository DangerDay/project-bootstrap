package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// gitRepo makes root a git repository with everything committed, or skips without git.
func gitRepo(t *testing.T, root string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "x"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

func TestDigestSmallProject(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"package.json":                  `{"name":"greet","scripts":{"test":"node --test","start":"node src/cli.js","zz":"echo"}}`,
		"src/cli.js":                    "console.log(1)\n",
		"test/cli.test.js":              "test\n",
		"AGENTS.md":                     "# greet-cli\n\nRules:\n- No new runtime deps.\n",
		"CLAUDE.md":                     "# greet-cli\n\nRules:\n- No new runtime deps.\n- Claude only: use the Bash tool.\n",
		"docs/STATUS.md":                "# Status\n\n## Overview\nold\n\n## Current phase\nMilestone 2: flags.\n\n## Later\nnot this\n",
		".agent-kanban/board.json":      "{}",
		".agent-kanban/cards/0001.json": "{\"title\": \"Add --version\"}",
	})
	gitRepo(t, root)
	d := BuildDigest(root)
	for _, want := range []string{"<project_digest>\n", "<files count=\"6\">\nAGENTS.md\nCLAUDE.md\ndocs/STATUS.md\npackage.json\nsrc/cli.js\ntest/cli.test.js\n</files>",
		"package.json: npm test [node --test]; npm start [node src/cli.js]; npm run zz [echo]",
		"<file path=\"AGENTS.md\" part=\"start\">\n# greet-cli", "No new runtime deps.",
		"<file path=\"CLAUDE.md\" part=\"lines not in AGENTS.md\">\n- Claude only: use the Bash tool.\n</file>",
		"<file path=\"docs/STATUS.md\" part=\"current phase\">\n## Current phase\nMilestone 2: flags.\n</file>",
		"</project_digest>\n"} {
		if !strings.Contains(d, want) {
			t.Errorf("digest lacks %q:\n%s", want, d)
		}
	}
	for _, bad := range []string{".agent-kanban", "Add --version", "not this", "old\n"} {
		if strings.Contains(d, bad) {
			t.Errorf("digest has %q", bad)
		}
	}
	if strings.ContainsRune(d, rune(0x2014)) {
		t.Error("em dash in digest")
	}
	if again := BuildDigest(root); again != d {
		t.Error("digest is not deterministic")
	}
}

// A big tree keeps every top-level folder, lists small folders in full, and collapses the big
// ones, all inside the cap.
func TestDigestCollapsesBigFolders(t *testing.T) {
	var files []string
	for i := 0; i < 3000; i++ {
		files = append(files, fmt.Sprintf("vendor/github.com/pkg%03d/file%04d.go", i%40, i))
	}
	for i := 0; i < 400; i++ {
		files = append(files, fmt.Sprintf("internal/kanban/store/testdata/case%03d.json", i))
	}
	for i := 0; i < 30; i++ {
		files = append(files, fmt.Sprintf("internal/kanban/store/f%02d.go", i))
	}
	files = append(files, "cmd/tool/main.go", "go.mod", "README.md", "docs/a/b/c/deep.md")
	lines := listFiles(files, digestFilesCap)
	text := strings.Join(lines, "\n")
	if len(text) > digestFilesCap {
		t.Fatalf("listing is %d bytes", len(text))
	}
	for _, want := range []string{"README.md", "go.mod", "cmd/tool/main.go", "docs/a/b/c/deep.md",
		"vendor/ (3000 files)", "internal/kanban/store/f00.go", "internal/kanban/store/testdata/ (400 files)"} {
		if !strings.Contains(text+"\n", want+"\n") {
			t.Errorf("listing lacks %q:\n%s", want, text)
		}
	}

	// More top-level files than fit: the rest are counted.
	var flat []string
	for i := 0; i < 2000; i++ {
		flat = append(flat, fmt.Sprintf("file%04d.txt", i))
	}
	flat = append(flat, "src/a.go")
	lines = listFiles(flat, 1000)
	text = strings.Join(lines, "\n")
	if len(text) > 1000 || !strings.Contains(text, "\nsrc/a.go\n") || !strings.HasSuffix(text, "more files at the top level)") {
		t.Fatalf("flat listing (%d bytes):\n%s", len(text), text)
	}
}

func TestDigestCommandsAndCaps(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"Makefile":           ".PHONY: test\nbuild:\n\tgo build\ntest: build\n\tgo test\nVAR := x\n%.o: %.c\n",
		"tools/go.mod":       "module github.com/x/tools\n\ngo 1.27\n",
		"web/package.json":   `{"scripts":{"build":"vite build","lint":"eslint ."}}`,
		"web/pnpm-lock.yaml": "x",
		"py/pyproject.toml":  "[tool.pytest.ini_options]\n[tool.ruff]\n",
		"py/uv.lock":         "x",
		"rs/Cargo.toml":      "[package]\n",
		"vendor/x/go.mod":    "module skipped\n",
		"AGENTS.md":          strings.Repeat("instruction line\n", 1000),
		"STATUS.md":          "Phase: shipping v2\nmore\n\nunrelated\n",
	})
	gitRepo(t, root)
	d := BuildDigest(root)
	for _, want := range []string{"Makefile: make build; make test\n",
		"py/pyproject.toml (run in py/): uv run pytest; uv run ruff check .",
		"rs/Cargo.toml (run in rs/): cargo test; cargo build",
		"tools/go.mod (module github.com/x/tools; run in tools/): go test ./...; go vet ./...; go build ./...",
		"web/package.json (run in web/): pnpm run build [vite build]; pnpm run lint [eslint .]",
		"[truncated]", "<file path=\"STATUS.md\" part=\"current phase\">\nPhase: shipping v2\nmore\n</file>"} {
		if !strings.Contains(d, want) {
			t.Errorf("digest lacks %q", want)
		}
	}
	if strings.Contains(d, "module skipped") || strings.Contains(d, "make VAR") || strings.Contains(d, "unrelated") {
		t.Errorf("digest has skipped content:\n%s", d)
	}
	if len(d) > digestCap {
		t.Errorf("digest is %d bytes", len(d))
	}
}

// Without git the digest walks the folder; an empty project has no digest.
func TestDigestWithoutGit(t *testing.T) {
	root := t.TempDir()
	if BuildDigest(root) != "" {
		t.Error("an empty folder should give no digest")
	}
	writeTree(t, root, map[string]string{"main.go": "package main\n", "node_modules/x/index.js": "x", ".agent-kanban/board.json": "{}"})
	d := BuildDigest(root)
	if !strings.Contains(d, "<files count=\"1\">\nmain.go\n</files>") {
		t.Errorf("walked digest:\n%s", d)
	}
}

// The cache serves the digest until HEAD or an instruction file changes.
func TestDigestCache(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"AGENTS.md": "first\n", "a.go": "package a\n"})
	gitRepo(t, root)
	d1 := ProjectDigest(root)
	cache := filepath.Join(root, ".agent-kanban", "runtime", DigestFile)
	var c digestCache
	data, err := os.ReadFile(cache)
	if err != nil || json.Unmarshal(data, &c) != nil || c.Text != d1 || c.Schema != digestVersion {
		t.Fatalf("cache %s %v", data, err)
	}
	// A stale cache entry with the right key is served as is.
	c.Text = "cached text"
	data, _ = json.Marshal(c)
	os.WriteFile(cache, data, 0o644)
	if got := ProjectDigest(root); got != "cached text" {
		t.Fatalf("cache not used: %q", got)
	}
	// Editing AGENTS.md changes the key.
	os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("second, longer\n"), 0o644)
	if got := ProjectDigest(root); !strings.Contains(got, "second, longer") {
		t.Fatalf("instruction edit not picked up: %q", got)
	}
	// A new commit changes HEAD.
	writeTree(t, root, map[string]string{"b.go": "package a\n"})
	gitRepo(t, root)
	if got := ProjectDigest(root); !strings.Contains(got, "b.go") {
		t.Fatalf("new commit not picked up: %q", got)
	}
}

// Claude gets the digest at the end of its system prompt and none in the message; Codex gets it
// at the head of the first message only. Both prefixes are the same for every card.
func TestDigestPlacement(t *testing.T) {
	r, root, log := harness(t, "CHAT_FAKE_FIXTURE="+fixture(t, "claude-first.jsonl"))
	writeTree(t, root, map[string]string{"AGENTS.md": "# Rules\n- No new runtime deps.\n", "src/app.go": "package src\n"})
	for _, id := range []int{1, 2} {
		ctxData := &Context{Card: CardState{ID: id, Lane: "ready", Title: "New card"}}
		if _, err := r.Run(context.Background(), Request{CardID: id, Message: "card " + fmt.Sprint(id), Context: ctxData, Client: Claude, Root: root}, nil); err != nil {
			t.Fatal(err)
		}
	}
	sys, err := os.ReadFile(filepath.Join(root, ".agent-kanban", "runtime", "card-agent-system.md"))
	if err != nil {
		t.Fatal(err)
	}
	digest := ProjectDigest(root)
	if string(sys) != SystemPrompt(digest) || !strings.HasPrefix(string(sys), claudePreamble+cardAgentPrompt) ||
		!strings.HasSuffix(string(sys), "</project_digest>\n") || !strings.Contains(string(sys), "src/app.go") {
		t.Fatalf("system prompt:\n%s", sys)
	}
	calls := readCalls(t, log)
	for _, c := range calls {
		if strings.Contains(c.Stdin, "project_digest") || !strings.HasPrefix(c.Stdin, "<board>") {
			t.Errorf("claude message carries the digest or does not start with the board: %q", c.Stdin)
		}
	}

	rc, root2, log2 := harness(t, "CHAT_FAKE_FIXTURE="+fixture(t, "codex-first.jsonl"))
	writeTree(t, root2, map[string]string{"AGENTS.md": "# Rules\n- No new runtime deps.\n"})
	for _, id := range []int{1, 2} {
		ctxData := &Context{Card: CardState{ID: id, Lane: "ready", Title: "Card " + fmt.Sprint(id)}}
		if _, err := rc.Run(context.Background(), Request{CardID: id, Message: "hi", Context: ctxData, Client: Codex, Root: root2}, nil); err != nil {
			t.Fatal(err)
		}
	}
	codexCalls := readCalls(t, log2)
	prefix := codexPreamble(ProjectDigest(root2))
	for _, c := range codexCalls {
		if !strings.HasPrefix(c.Stdin, prefix) || !strings.Contains(prefix, "No new runtime deps.") ||
			!strings.HasPrefix(c.Stdin[len(prefix):], "<board>") {
			t.Errorf("codex first message: %q", c.Stdin)
		}
	}
	if _, err := rc.Run(context.Background(), Request{CardID: 1, Message: "again", Client: Codex, Root: root2, SessionID: "t1"}, nil); err != nil {
		t.Fatal(err)
	}
	if last := readCalls(t, log2)[2]; strings.Contains(last.Stdin, "project_digest") {
		t.Error("a resumed codex turn repeats the digest")
	}
}
