package secretscan

// scaffold-audit secrets - the zero-install floor of a security review.
//
//	scaffold-audit secrets [--root DIR] [--quiet]       # scan the working tree
//	git log -p --all | scaffold-audit secrets --stdin    # scan history, still nothing installed
//
// Scans text files for high-signal secret shapes: private key material, well-known vendor
// tokens, JSON web tokens, credentials embedded in URLs, and secret-looking assignments with
// literal values. Also reports environment files that git tracks. It is deliberately a floor:
// it runs anywhere the audit runs, in a hook or CI, and a dedicated scanner can be layered on
// top when the project's humans allow the install. Matches are redacted in the report.
//
// Exit codes: 0 no findings, 1 findings, 2 usage error.

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	secretsMaxFileBytes = 4 << 20 // larger files are almost never source; skip and say so
	secretsSniffBytes   = 8000    // a NUL in the first 8000 bytes means binary
)

// Directories that hold dependencies, build output, or tool caches - not the project's own
// text. Secrets in them are somebody else's, or copies of findings already made in source.
var secretsSkipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, ".venv": true, "venv": true,
	"__pycache__": true, "dist": true, "build": true, "target": true, ".next": true,
	".cache": true, "coverage": true, ".idea": true, ".vscode": true, ".tox": true,
}

// isLinkedWorktree reports whether dir is the root of a linked git worktree: its .git is a
// file pointing into another repository's worktrees/ folder. Agents' worktrees live inside
// the project, and each holds a copy of the tree plus that agent's unfinished edits;
// scanning them would repeat every finding once per worktree and fail the project's gate on
// work that has not landed. A submodule's .git file points into modules/ and is still
// scanned. Throwaway archive copies live in .scratch/, skipped by name.
func isLinkedWorktree(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return false
	}
	target := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:"))
	// A linked worktree's gitdir is <repo>/.git/worktrees/<id>. A submodule initialised
	// inside a worktree points to .../worktrees/<id>/modules/<name>, which also contains
	// "/worktrees/", so only the immediate parent folder decides.
	return filepath.Base(filepath.Dir(filepath.FromSlash(target))) == "worktrees"
}

type secretRule struct {
	code, name string
	re         *regexp.Regexp
}

var secretRules = []secretRule{
	{"SECRET_PRIVATE_KEY", "private key material",
		regexp.MustCompile(`-----BEGIN (?:[A-Z]+ )?PRIVATE KEY(?: BLOCK)?-----`)},
	{"SECRET_VENDOR_TOKEN", "AWS access key id", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"SECRET_VENDOR_TOKEN", "GitHub token",
		regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{22,})\b`)},
	{"SECRET_VENDOR_TOKEN", "Slack token", regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}\b`)},
	{"SECRET_VENDOR_TOKEN", "Stripe key", regexp.MustCompile(`\b[sr]k_(?:live|test)_[A-Za-z0-9]{16,}\b`)},
	{"SECRET_VENDOR_TOKEN", "Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{"SECRET_VENDOR_TOKEN", "sk- style API key", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`)},
	{"SECRET_VENDOR_TOKEN", "Azure storage account key", regexp.MustCompile(`(?i)AccountKey=[A-Za-z0-9+/=]{40,}`)},
	{"SECRET_JWT", "JSON web token",
		regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
	{"SECRET_CREDENTIAL_IN_URL", "password embedded in a URL",
		regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^/\s:@]+:([^@\s/]{4,})@`)},
	{"SECRET_ASSIGNMENT", "secret-looking assignment with a literal value",
		regexp.MustCompile(`(?i)\b(?:api[_-]?key|apikey|secret(?:[_-]?key)?|access[_-]?token|auth[_-]?token|token|password|passwd|client[_-]?secret)\b\s*[:=]\s*["']([^"'\s]{12,})["']`)},
}

// A line carrying one of these markers is a documented exception, the same convention the
// common scanners use. Values that are obviously placeholders are not findings either.
var (
	secretsAllowMarkers = []string{"scaffold-audit:allow-secret", "pragma: allowlist secret", "gitleaks:allow"}
	placeholderHints    = []string{"<", ">", "${", "{{", "%(", "example", "placeholder", "changeme",
		"change-me", "your", "xxx", "***", "dummy", "sample", "redacted", "insert", "todo",
		"process.env", "os.environ", "getenv", "secret_here", "password_here", "password", "abc123", "123456"}
	envFileName = regexp.MustCompile(`(?i)(^|/)\.env(\.[A-Za-z0-9_-]+)*$`)
	envTemplate = regexp.MustCompile(`(?i)\.(example|sample|template|dist|defaults?)$`)
)

type secretFinding struct {
	code, path string
	line       int
	message    string
}

func (f secretFinding) render() string {
	where := f.path
	if f.line > 0 {
		where = fmt.Sprintf("%s:%d", where, f.line)
	}
	return asciify(fmt.Sprintf("FAIL %s %s - %s", f.code, where, f.message))
}

type secretsStats struct {
	files, skippedBinary, skippedLarge, skippedDirs int
	envCheck                                        string
}

// redact keeps enough of a match to recognise it and not enough to use it.
func redact(match string) string {
	r := []rune(match)
	if len(r) <= 10 {
		return "[redacted]"
	}
	return string(r[:4]) + "..." + string(r[len(r)-2:])
}

func isPlaceholder(value string) bool {
	v := strings.ToLower(value)
	for _, hint := range placeholderHints {
		if strings.Contains(v, hint) {
			return true
		}
	}
	return false
}

func lineAllowlisted(line string) bool {
	for _, m := range secretsAllowMarkers {
		if strings.Contains(line, m) {
			return true
		}
	}
	return false
}

// scanText applies every rule to every line. One finding per rule per line at most.
func scanText(path string, text string) []secretFinding {
	var out []secretFinding
	for i, line := range splitLines(text) {
		if lineAllowlisted(line) {
			continue
		}
		for _, rule := range secretRules {
			m := rule.re.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			// Literal values that are obviously placeholders - in an assignment or as the
			// password part of a URL - are documentation, not leaks.
			if len(m) > 1 && isPlaceholder(m[1]) {
				continue
			}
			out = append(out, secretFinding{rule.code, path, i + 1,
				fmt.Sprintf("%s (%s)", rule.name, redact(m[0]))})
		}
	}
	return out
}

// scanTree walks root, scanning text files and reporting tracked environment files.
func scanTree(root string) ([]secretFinding, secretsStats) {
	var findings []secretFinding
	var stats secretsStats
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entries are skipped, not fatal
		}
		if d.IsDir() {
			if path != root && (secretsSkipDirs[d.Name()] || d.Name() == ".scratch" || isLinkedWorktree(path)) {
				stats.skippedDirs++
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel := filepath.ToSlash(strings.TrimPrefix(strings.TrimPrefix(path, root), string(filepath.Separator)))
		if info.Size() > secretsMaxFileBytes {
			stats.skippedLarge++
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		sniff := raw
		if len(sniff) > secretsSniffBytes {
			sniff = sniff[:secretsSniffBytes]
		}
		if bytes.IndexByte(sniff, 0) >= 0 {
			stats.skippedBinary++
			return nil
		}
		stats.files++
		findings = append(findings, scanText(rel, strings.ToValidUTF8(string(raw), "?"))...)
		return nil
	})
	findings = append(findings, trackedEnvFiles(root, &stats)...)
	return findings, stats
}

// trackedEnvFiles asks git which .env-style files it tracks. Templates (.env.example and
// friends) are fine; a tracked .env is credentials in history. Without git, or outside a
// repository, the check is reported as skipped rather than silently passed.
func trackedEnvFiles(root string, stats *secretsStats) []secretFinding {
	if _, err := exec.LookPath("git"); err != nil {
		stats.envCheck = "tracked-env-file check skipped: git not found"
		return nil
	}
	cmd := exec.Command("git", "-C", root, "ls-files", "-z", "--", ":(glob)**/.env", ":(glob)**/.env.*", ".env", ".env.*")
	out, err := cmd.Output()
	if err != nil {
		stats.envCheck = "tracked-env-file check skipped: not a git repository"
		return nil
	}
	var findings []secretFinding
	for _, name := range strings.Split(string(out), "\x00") {
		if name == "" || !envFileName.MatchString(name) || envTemplate.MatchString(name) {
			continue
		}
		findings = append(findings, secretFinding{"SECRET_ENV_FILE_TRACKED", name, 0,
			"environment file is tracked by git - keep a .env.example, ignore the real one, and rotate what it held"})
	}
	stats.envCheck = "tracked-env-file check ran"
	return findings
}

func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	rootFlag, quiet, fromStdin := "", false, false
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--root" || args[i] == "-root":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "secrets: --root needs a directory")
				return 2
			}
			i++
			rootFlag = args[i]
		case strings.HasPrefix(args[i], "--root="):
			rootFlag = strings.TrimPrefix(args[i], "--root=")
		case args[i] == "--quiet" || args[i] == "-quiet":
			quiet = true
		case args[i] == "--stdin":
			fromStdin = true
		case args[i] == "-h" || args[i] == "--help":
			fmt.Fprintln(stderr, "usage: scaffold-audit secrets [--root DIR] [--quiet] | --stdin")
			return 2
		default:
			fmt.Fprintf(stderr, "secrets: unknown argument %q\n", args[i])
			return 2
		}
	}

	var findings []secretFinding
	var stats secretsStats
	var out strings.Builder
	if fromStdin {
		data, err := io.ReadAll(bufio.NewReader(stdin))
		if err != nil {
			fmt.Fprintf(stderr, "secrets: cannot read stdin: %s\n", err)
			return 2
		}
		findings = scanText("stdin", strings.ToValidUTF8(string(data), "?"))
		out.WriteString("scaffold-audit secrets: stdin\n")
	} else {
		root, _ := os.Getwd()
		if rootFlag != "" {
			abs, err := filepath.Abs(rootFlag)
			if err != nil {
				fmt.Fprintf(stderr, "secrets: bad root: %s\n", err)
				return 2
			}
			root = abs
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			fmt.Fprintf(stderr, "secrets: not a directory: %s\n", root)
			return 2
		}
		findings, stats = scanTree(root)
		fmt.Fprintf(&out, "scaffold-audit secrets: %s\n", root)
	}

	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].path != findings[j].path {
			return findings[i].path < findings[j].path
		}
		return findings[i].line < findings[j].line
	})
	files := map[string]bool{}
	for _, f := range findings {
		out.WriteString(f.render() + "\n")
		files[f.path] = true
	}
	if !quiet && !fromStdin {
		fmt.Fprintf(&out, "scanned %d text files; skipped %d binary, %d oversized, %d dependency/build directories; %s\n",
			stats.files, stats.skippedBinary, stats.skippedLarge, stats.skippedDirs, stats.envCheck)
	}
	code := 0
	if len(findings) > 0 {
		fmt.Fprintf(&out, "SECRETS: FAIL (%d findings in %d files)\n", len(findings), len(files))
		code = 1
	} else {
		out.WriteString("SECRETS: PASS\n")
	}
	io.WriteString(stdout, out.String())
	return code
}
