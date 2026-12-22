package secretscan

// Negative and positive controls for the secrets scan. Every planted token is assembled at
// run time from harmless pieces, so no secret-shaped string sits in this repository for a
// platform scanner to flag.

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func synth(prefix string, ch byte, n int) string { return prefix + strings.Repeat(string(ch), n) }

type secretsCase struct {
	name     string
	files    map[string]string // rel -> content; content "\x00BIN" marks a binary file
	expected string            // "" means the scan must PASS
	needsGit bool
}

var secretsCases = []secretsCase{
	// -- must PASS --
	{"clean source tree", map[string]string{"src/app.js": "const port = 8080;\n"}, "", false},
	{"placeholder values are not findings", map[string]string{
		"config.yml": "api_key: \"<your-api-key-here>\"\npassword: \"${DB_PASSWORD}\"\ntoken = \"changeme-changeme\"\n"}, "", false},
	{"allowlisted line", map[string]string{
		"docs/example.md": synth("AKIA", 'A', 16) + " scaffold-audit:allow-secret\n"}, "", false},
	{"token inside a binary file is skipped", map[string]string{
		"assets/blob.bin": "\x00BIN" + synth("AKIA", 'A', 16)}, "", false},
	{"token inside node_modules is skipped", map[string]string{
		"node_modules/pkg/index.js": "const k = \"" + synth("ghp_", 'a', 36) + "\";\n"}, "", false},
	{"URL with a user but no password", map[string]string{
		"README.md": "clone from https://git@example.com/repo.git\n"}, "", false},
	{"short sk- prefix is not a key", map[string]string{"notes.txt": "sk-abc and sk-1234\n"}, "", false},
	{"tracked .env.example is fine", map[string]string{".env.example": "DB_PASSWORD=\n"}, "", true},
	{"agent worktree inside the project is skipped", map[string]string{
		".claude/worktrees/agent-a/.git":   "gitdir: /repo/.git/worktrees/agent-a\n",
		".claude/worktrees/agent-a/cfg.py": "AWS_KEY = '" + synth("AKIA", 'A', 16) + "'\n"}, "", false},
	{"scratch copy is skipped", map[string]string{
		".scratch/rel/cfg.py": "AWS_KEY = '" + synth("AKIA", 'A', 16) + "'\n"}, "", false},

	// -- must FAIL with the named code --
	{"AWS access key id", map[string]string{"src/cfg.py": "AWS_KEY = '" + synth("AKIA", 'A', 16) + "'\n"}, "SECRET_VENDOR_TOKEN", false},
	{"GitHub token", map[string]string{"ci.sh": "export GH=" + synth("ghp_", 'a', 36) + "\n"}, "SECRET_VENDOR_TOKEN", false},
	{"Slack token", map[string]string{"bot.go": "hook := \"" + synth("xoxb-", '1', 12) + "\"\n"}, "SECRET_VENDOR_TOKEN", false},
	{"Stripe live key", map[string]string{"pay.rb": "Stripe.api_key = '" + synth("sk_live_", 'a', 20) + "'\n"}, "SECRET_VENDOR_TOKEN", false},
	{"Google API key", map[string]string{"maps.html": "key=" + synth("AIza", 'a', 35) + "\n"}, "SECRET_VENDOR_TOKEN", false},
	{"sk- style API key", map[string]string{"llm.py": "client = Client(\"" + synth("sk-", 'a', 24) + "\")\n"}, "SECRET_VENDOR_TOKEN", false},
	{"Azure storage account key", map[string]string{"app.config": "AccountKey=" + synth("", 'Q', 44) + "\n"}, "SECRET_VENDOR_TOKEN", false},
	{"private key material", map[string]string{"deploy/id": "-----BEGIN RSA " + "PRIVATE KEY-----\n"}, "SECRET_PRIVATE_KEY", false},
	{"JSON web token", map[string]string{"test.http": "Authorization: Bearer " +
		synth("eyJ", 'a', 10) + "." + synth("eyJ", 'b', 10) + "." + synth("", 'c', 10) + "\n"}, "SECRET_JWT", false},
	{"password embedded in a URL", map[string]string{"db.env.txt": "DATABASE_URL=postgres://app:" + "hunter22@db.internal/app\n"}, "SECRET_CREDENTIAL_IN_URL", false},
	{"secret-looking assignment", map[string]string{"settings.py": "PASSWORD = \"correct-horse-battery\"\n"}, "SECRET_ASSIGNMENT", false},
	{"tracked .env file", map[string]string{".env": "DB_PASSWORD=x\n"}, "SECRET_ENV_FILE_TRACKED", true},
	{"submodule initialised inside a worktree is still scanned", map[string]string{
		"vendored/.git":   "gitdir: ../.git/worktrees/t1/modules/vendored\n",
		"vendored/cfg.py": "AWS_KEY = '" + synth("AKIA", 'A', 16) + "'\n"}, "SECRET_VENDOR_TOKEN", false},
	{"submodule is still scanned", map[string]string{
		"lib/.git":   "gitdir: ../.git/modules/lib\n",
		"lib/cfg.py": "AWS_KEY = '" + synth("AKIA", 'A', 16) + "'\n"}, "SECRET_VENDOR_TOKEN", false},
}

func gitAvailable() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

func buildSecretsFixture(root string, c secretsCase) error {
	for rel, content := range c.files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		data := []byte(content)
		if strings.HasPrefix(content, "\x00BIN") {
			data = append([]byte{0, 1, 2, 0}, []byte(strings.TrimPrefix(content, "\x00BIN"))...)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
	}
	if c.needsGit {
		for _, argv := range [][]string{
			{"init", "-q"}, {"config", "user.email", "selftest@example.invalid"}, {"config", "user.name", "selftest"},
			{"add", "-A"},
		} {
			cmd := exec.Command("git", append([]string{"-C", root}, argv...)...)
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("git %s: %s", strings.Join(argv, " "), strings.TrimSpace(string(out)))
			}
		}
	}
	return nil
}

// runSecretsSuite returns the number of failed cases; it prints one line per case.
func Selftest(stdout io.Writer) int {
	tmp, err := os.MkdirTemp("", "secrets-selftest-")
	if err != nil {
		fmt.Fprintf(stdout, "secrets selftest: cannot create temp dir: %s\n", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	haveGit := gitAvailable()
	failed, positive, negative := 0, 0, 0
	for i, c := range secretsCases {
		if c.expected == "" {
			positive++
		} else {
			negative++
		}
		if c.needsGit && !haveGit {
			fmt.Fprintf(stdout, "ok   %-46s not exercised: git not available\n", c.name)
			continue
		}
		root := filepath.Join(tmp, fmt.Sprintf("s%02d", i))
		if err := buildSecretsFixture(root, c); err != nil {
			fmt.Fprintf(stdout, "FAIL %-46s fixture error: %s\n", c.name, err)
			failed++
			continue
		}
		findings, _ := scanTree(root)
		codes := map[string]bool{}
		var lines []string
		for _, f := range findings {
			codes[f.code] = true
			lines = append(lines, f.render())
		}
		switch {
		case c.expected == "" && len(findings) == 0:
			fmt.Fprintf(stdout, "ok   %-46s still PASS\n", c.name)
		case c.expected != "" && codes[c.expected]:
			fmt.Fprintf(stdout, "ok   %-46s %s\n", c.name, c.expected)
		case c.expected == "":
			fmt.Fprintf(stdout, "FAIL %-46s expected PASS, got:\n%s\n", c.name, strings.Join(lines, "\n"))
			failed++
		default:
			fmt.Fprintf(stdout, "FAIL %-46s expected %s, got:\n%s\n", c.name, c.expected, strings.Join(lines, "\n"))
			failed++
		}
	}
	// stdin mode: history piped through must be scanned too
	var buf strings.Builder
	code := Run([]string{"--stdin"}, strings.NewReader("+ AWS_KEY="+synth("AKIA", 'A', 16)+"\n"), &buf, io.Discard)
	negative++
	if code == 1 && strings.Contains(buf.String(), "SECRET_VENDOR_TOKEN stdin:1") {
		fmt.Fprintf(stdout, "ok   %-46s SECRET_VENDOR_TOKEN\n", "piped history via --stdin")
	} else {
		fmt.Fprintf(stdout, "FAIL %-46s expected a finding from stdin, got exit %d:\n%s\n", "piped history via --stdin", code, buf.String())
		failed++
	}
	fmt.Fprintf(stdout, "%d secrets cases (%d positive, %d negative), %d failed\n", positive+negative, positive, negative, failed)
	return failed
}
