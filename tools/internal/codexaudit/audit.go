// Package codexaudit is the structural Codex scaffold audit specified by
// codex/project-bootstrap/references/scaffold-contract.md. It checks the manifest,
// instructions, runbooks, status file, and native specialists of a project scaffold.
// It does not execute project commands. Failure lines, their order, and the verdict were
// kept identical to the Python implementation this replaced (removed from the repository),
// which was verified line for line against it before removal.
package codexaudit

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"github.com/DangerDay/agent-skills/tools/internal/audittext"
	"github.com/DangerDay/agent-skills/tools/internal/knowledge"
	"github.com/DangerDay/agent-skills/tools/internal/scaffoldaudit"
	"github.com/DangerDay/agent-skills/tools/internal/secretscan"
	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

const (
	manifestPath      = ".codex/scaffold.json"
	instructionsPath  = "AGENTS.md"
	defaultStatusPath = "docs/STATUS.md"
	agentsRelative    = ".codex/agents"
	omissionMarker    = "Did NOT do/check:"
)

var (
	factSplit    = regexp.MustCompile(`(?m)^[-*+] Fact:\s*`)
	factEvidence = regexp.MustCompile("(?m)^[ \\t]+Evidence:[ \\t]+[^\\n]*`[^`\\n]+`")
	factResult   = regexp.MustCompile(`(?m)^\s+Result: [^\s][^\n]*`)
	newlines     = strings.NewReplacer("\r\n", "\n", "\r", "\n")
)

var (
	requiredSubsections = []string{"Phase 0 baseline", "Verified facts", "Blind spots"}
	requiredAgentFields = []string{"name", "description", "developer_instructions"}
)

// Main runs the audit as a command: `scaffold-audit [--root DIR]`. It prints one
// `FAIL <CODE>: <detail>` line per failure followed by the verdict, and returns the
// exit status: 0 when the scaffold passes, 1 when it fails, 2 on a usage error.
func Main(args []string, stdout, stderr io.Writer) int {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		pair := i+1 < len(args) && landingPairs[arg+" "+args[i+1]]
		if arg == "capabilities" {
			return printCapabilities(stdout)
		}
		if landingCommands[arg] || pair {
			command, skip := arg, 1
			if pair {
				command, skip = arg+"-"+args[i+1], 2
			}
			cwd, _ := os.Getwd()
			return scaffoldaudit.RunLanding(command, append(append([]string{}, args[:i]...), args[i+skip:]...), cwd, codexProject, stdout, stderr)
		}
		if arg == "selftest" || arg == "secrets" || arg == "worktrees" || arg == "knowledge" {
			// Launchers can prepend --root before a subcommand.
			rest := append(append([]string{}, args[:i]...), args[i+1:]...)
			if arg == "secrets" {
				return secretscan.Run(rest, os.Stdin, stdout, stderr)
			}
			if arg == "knowledge" {
				return knowledge.Run(rest, manifestPath, stdout, stderr)
			}
			if arg == "worktrees" {
				return worktrees.Run(rest, stdout, stderr)
			}
			return runSelftest(rest, stdout, stderr)
		}
		if arg == "--root" || arg == "-root" {
			// Its value is a path, even when named selftest or secrets.
			i++
		}
	}
	fs := flag.NewFlagSet("scaffold-audit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", "", "project root to audit (default: the working directory)")
	quiet := fs.Bool("quiet", false, "verdict and failures only, no SKIP lines (as scaffold-audit --quiet)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: scaffold-audit [--root DIR] [--quiet]")
		fmt.Fprintln(stderr, "       scaffold-audit selftest")
		fmt.Fprintln(stderr, "       scaffold-audit secrets [--stdin]")
		fmt.Fprintln(stderr, "       scaffold-audit worktrees [--clean] [--quiet] [--min-age 2h] [--main BRANCH] [--only PATH [--discard]] [--exit-zero]")
		fmt.Fprintln(stderr, "       scaffold-audit knowledge [--quiet] [--max-behind 10] [--exit-zero]")
		fmt.Fprintln(stderr, "       scaffold-audit land <branch> [--task T] [--learned \"<name>[/<section>]: <text>\"]... [--learned-file F] [--discard] [--cleanup-only] [--dry-run]")
		fmt.Fprintln(stderr, "       scaffold-audit land --in-place --task T --paths PATH... [--learned ...]")
		fmt.Fprintln(stderr, "       scaffold-audit sweep [--hook] [--quiet] [--exit-zero] [--no-fetch]")
		fmt.Fprintln(stderr, "       scaffold-audit knowledge learn \"<name>[/<section>]: <text>\"... [--file F] [--commit]")
		fmt.Fprintln(stderr, "       scaffold-audit migrate [--dry-run]")
		fmt.Fprintln(stderr, "       scaffold-audit init --committing yes|no --pushing yes|no --branch B [--squash] [--queue backlog|agent-kanban] [--harness CMD] [--worktrees new|in-place] [--dry-run]")
		fmt.Fprintln(stderr, "       scaffold-audit render operating-model|landing|status [--committing yes|no] [--pushing yes|no] [--queue Q] [--hook installed|instruction-only]")
		fmt.Fprintln(stderr, "       scaffold-audit hooks install --sweep|--check [--dry-run]")
		fmt.Fprintln(stderr, "       scaffold-audit check [<branch>] [--tests PATH...] [--run CMD [--fresh]] [--reset]")
		fmt.Fprintln(stderr, "       scaffold-audit probe hygiene --fail-file PATH [--fail-content TEXT] | probe build-dirty | probe sandbox")
		fmt.Fprintln(stderr, "       scaffold-audit fresh-clone [--working-copy] [--keep]")
		fmt.Fprintln(stderr, "       scaffold-audit knowledge diff NAME [--max-bytes 40000] | knowledge reviewed NAME [--commit]")
		fmt.Fprintln(stderr, "       scaffold-audit worktrees new <task> [--card ID] [--no-fetch]")
		fmt.Fprintln(stderr, "       scaffold-audit scaffold-commit [--exclude PATH]... [--include PATH]... [--push] [--dry-run]")
		fmt.Fprintln(stderr, "Audit a Codex agent scaffold. Emits SCAFFOLD: PASS or precise failures.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "scaffold-audit: error: unrecognized arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	if *root == "" {
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(stderr, "scaffold-audit: error: cannot determine the working directory: %v\n", err)
			return 2
		}
		*root = cwd
	}
	if info, err := os.Stat(*root); err != nil || !info.IsDir() {
		fmt.Fprintln(stderr, "scaffold-audit: error: --root must be an existing directory")
		return 2
	}
	failures, skipped := Report(*root)
	for _, failure := range failures {
		fmt.Fprintln(stdout, failure)
	}
	if !*quiet {
		for _, line := range skipped {
			fmt.Fprintln(stdout, line)
		}
	}
	if len(failures) > 0 {
		fmt.Fprintf(stdout, "SCAFFOLD: FAIL (%d failures)\n", len(failures))
		return 1
	}
	fmt.Fprintln(stdout, "SCAFFOLD: PASS")
	return 0
}

// Audit checks the scaffold rooted at root and returns its failure lines, each of the
// form `FAIL <CODE>: <detail>`, in the order the checks run. An empty result is a pass.
func Audit(root string) []string {
	failures, _ := Report(root)
	return failures
}

// Report is Audit plus the `SKIP <group>: ...` lines for check groups an earlier failure
// blocked. Skips never change the verdict.
func Report(root string) (failures, skipped []string) {
	a := &auditor{root: resolveRoot(root), failures: []string{}}
	a.run()
	return a.failures, a.skipped
}

type auditor struct {
	root                string
	instructionsFile    string
	failures            []string
	hasSecurityReviewer bool
	specialists         []knowledge.Specialist
	skipped             []string
	runbookTexts        map[string]string // each runbook checkRunbooks read, by its manifest path
}

func (a *auditor) fail(code, detail string) {
	a.failures = append(a.failures, fmt.Sprintf("FAIL %s: %s", code, detail))
}

// skip records a check group that could not run, so the report says so instead of passing
// it silently. It is not a failure: whatever blocked the group already failed.
func (a *auditor) skip(group, reason string) {
	a.skipped = append(a.skipped, fmt.Sprintf("SKIP %s: blocked by an earlier failure (%s)", group, reason))
}

func (a *auditor) run() {
	manifest, ok := parseManifest(a.read(manifestPath))
	if !ok {
		a.fail("MANIFEST_INVALID", manifestPath+" must be a JSON object")
		a.skip("every other check", "the manifest names the files they read")
		return
	}
	before := len(a.failures)
	instructions := a.readInstructions()
	instructionsRead := len(a.failures) == before
	command, hasCommand := nonemptyString(manifest["harness_command"])
	if !hasCommand {
		a.fail("MANIFEST_FIELD", "harness_command must be a nonempty string")
	} else if !audittext.ContainsCommand(audittext.CommandMarkdown(instructions), command) {
		a.fail("INSTRUCTIONS_NO_HARNESS", a.instructionsFile+" must include harness_command")
	}
	if _, ok := nonemptyString(manifest["harness_entrypoint"]); !ok {
		a.fail("MANIFEST_FIELD", "harness_entrypoint must be a nonempty string")
	} else {
		a.read(manifest["harness_entrypoint"])
	}
	a.checkRunbooks(manifest["runbooks"], command, hasCommand)
	statusPath, present := manifest["status_file"]
	if !present {
		statusPath = defaultStatusPath
	}
	before = len(a.failures)
	a.checkStatus(audittext.VisibleMarkdown(a.read(statusPath)))
	statusSound := len(a.failures) == before
	a.checkAgents()
	a.checkSecurity(manifest, instructions, statusPath)
	// Both clients use the same policy for durable boundaries, the Operating model, and
	// verified state, including history drift. Each half waits only on its own file: the
	// instruction checks on the instructions reading cleanly, the status checks on this
	// adapter's own checks of the status file passing, since they would only repeat those.
	// Anything else that failed does not hide them, and a blocked half says so.
	if instructionsRead {
		a.failures = append(a.failures, scaffoldaudit.InstructionDocumentFailures(a.root, a.instructionsFile, scaffoldaudit.OperatingQueue(manifest))...)
		// A missing or malformed runbooks list is already MANIFEST_FIELD.
		var runbooks []string
		if listed, ok := manifest["runbooks"].([]interface{}); ok {
			for _, r := range listed {
				if name, ok := r.(string); ok {
					runbooks = append(runbooks, name)
				}
			}
		}
		a.failures = append(a.failures, scaffoldaudit.LandingRunbookFailures(a.root, a.instructionsFile, manifestPath, manifest, runbooks, a.runbookTexts)...)
	} else {
		a.skip("Safety defaults, Run and ship, Operating model, landing runbook", a.instructionsFile+" did not read cleanly")
	}
	if statusSound {
		a.failures = append(a.failures, scaffoldaudit.StatusDocumentFailures(a.root, statusPath.(string))...)
	} else {
		a.skip("STATUS current state, session log, Corrections log, Fact evidence", "the status file failed its checks above")
	}
	a.failures = append(a.failures, scaffoldaudit.GitignoreFailures(a.root)...)
	a.failures = append(a.failures, scaffoldaudit.ExecutableFailures(a.root, ".codex/scaffold-audit")...)
	a.checkWorkQueue(manifest)
	a.checkKnowledge(manifest)
}

// checkKnowledge: each specialist has its knowledge file, wired into its instructions, in
// the folder the manifest declares. Absent means no knowledge files, unchecked, so scaffolds
// older than the field keep passing.
func (a *auditor) checkKnowledge(manifest map[string]interface{}) {
	value, present := manifest["knowledge_dir"]
	if !present {
		return
	}
	dir, ok := nonemptyString(value)
	if !ok {
		a.fail("MANIFEST_FIELD", "knowledge_dir must be a nonempty string")
		return
	}
	if !knowledge.ValidDir(dir) {
		a.fail("PATH_INVALID", "knowledge_dir: "+dir)
		return
	}
	for _, f := range knowledge.Check(a.root, dir, a.specialists) {
		a.fail(f.Code, f.Path+": "+f.Message)
	}
}

// checkWorkQueue: the queue the manifest declares exists, and a board keeps the minimal
// contract the worktree sweep reads, read here without running the board's binary. Absent
// means the backlog, unchecked, so scaffolds older than the field keep passing.
func (a *auditor) checkWorkQueue(manifest map[string]interface{}) {
	value, present := manifest["work_queue"]
	if !present {
		return
	}
	queue, _ := value.(string)
	if queue != worktrees.QueueBacklog && queue != worktrees.QueueBoard {
		a.fail("MANIFEST_FIELD", "work_queue must be backlog or agent-kanban, got "+pyRepr(value))
		return
	}
	if code, _, message := worktrees.CheckQueue(a.root, queue); code != "" {
		a.fail(code, message)
	}
}

// Codex loads the first nonempty root entrypoint, with an override taking priority.
// Do not fall back from an unreadable or escaping override to reassuring base rules.
// Global/nested instructions and client loading still need runtime verification.
func (a *auditor) readInstructions() string {
	a.instructionsFile = instructionsPath
	const override = "AGENTS.override.md"
	if _, err := os.Lstat(filepath.Join(a.root, override)); !os.IsNotExist(err) {
		path, valid := a.resolve(override)
		if !valid {
			a.instructionsFile = override
			return a.read(override)
		}
		raw, err := os.ReadFile(path)
		if err != nil || strings.TrimSpace(string(decodeBOM(raw))) != "" {
			a.instructionsFile = override
		}
	}
	return a.read(a.instructionsFile)
}

// read returns the UTF-8 text of a manifest-relative file, recording PATH_INVALID,
// FILE_MISSING, or FILE_EMPTY as the Python original does. Like Python's read_text it
// normalizes newlines, and it treats undecodable content as missing.
func (a *auditor) read(relative interface{}) string {
	name, ok := nonemptyString(relative)
	if !ok {
		a.fail("PATH_INVALID", pyRepr(relative))
		return ""
	}
	path, ok := a.resolve(name)
	if !ok {
		a.fail("PATH_INVALID", name)
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		a.fail("FILE_MISSING", name)
		return ""
	}
	data = decodeBOM(data)
	if !utf8.Valid(data) {
		a.fail("FILE_MISSING", name)
		return ""
	}
	text := newlines.Replace(string(data))
	if strings.TrimSpace(text) == "" {
		a.fail("FILE_EMPTY", name)
	}
	return text
}

// resolve mirrors `(root / relative).resolve()` together with the is_absolute and
// is_relative_to guards: the path must be relative and must stay inside the root.
func (a *auditor) resolve(relative string) (string, bool) {
	if isRooted(relative) {
		return "", false
	}
	path := filepath.Join(a.root, relative)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if !isWithin(a.root, path) {
		return "", false
	}
	return path, true
}

func (a *auditor) checkRunbooks(value interface{}, command string, hasCommand bool) {
	runbooks, ok := value.([]interface{})
	if !ok || len(runbooks) == 0 {
		a.fail("MANIFEST_FIELD", "runbooks must be a nonempty list")
		return
	}
	found := false
	for _, path := range runbooks {
		body := a.read(path)
		if hasCommand && audittext.ContainsCommand(audittext.CommandMarkdown(body), command) {
			found = true
		}
		if name, ok := path.(string); ok {
			a.failures = append(a.failures, scaffoldaudit.RunbookPlaceholderFailures(name, body)...)
			if a.runbookTexts == nil {
				a.runbookTexts = map[string]string{}
			}
			a.runbookTexts[name] = body
		}
	}
	if hasCommand && !found {
		a.fail("RUNBOOK_NO_HARNESS", "A runbook must include harness_command")
	}
}

func (a *auditor) checkStatus(status string) {
	current := a.section(status, "Current verified state", 2)
	a.section(status, "Corrections log", 2)
	for _, heading := range requiredSubsections {
		inCurrent := sectionHeading(heading, 3).MatchString(current)
		container := status
		if inCurrent {
			container = current
		}
		body := a.section(container, heading, 3)
		if body == "" {
			a.fail("STATUS_EMPTY", heading)
		}
		if !inCurrent {
			a.fail("STATUS_MISPLACED", heading)
		}
		if heading == "Verified facts" {
			a.checkFacts(body)
		}
	}
}

// section returns the trimmed body under a heading of the given level, ending at the
// next heading of that level or higher, or "" (recording STATUS_SECTION) when absent.
func (a *auditor) section(status, heading string, level int) string {
	start := sectionHeading(heading, level)
	loc := start.FindStringIndex(status)
	if loc == nil {
		a.fail("STATUS_SECTION", heading)
		return ""
	}
	rest := status[loc[1]:]
	end := regexp.MustCompile(fmt.Sprintf(`(?m)^ {0,3}#{1,%d}[ \t]+`, level)).FindStringIndex(rest)
	if end != nil {
		rest = rest[:end[0]]
	}
	return strings.TrimSpace(rest)
}

func sectionHeading(heading string, level int) *regexp.Regexp {
	words := strings.Split(regexp.QuoteMeta(heading), " ")
	return regexp.MustCompile(`(?mi)^ {0,3}` + strings.Repeat("#", level) + `[ \t]+` + strings.Join(words, `[ \t]+`) + `(?:[ \t]+[^\n]*)?[ \t]*$`)
}

func (a *auditor) checkFacts(body string) {
	facts := factSplit.Split(body, -1)
	if len(facts) < 2 {
		a.fail("STATUS_FACT", "No Fact blocks")
		return
	}
	for _, fact := range facts[1:] {
		if !isCompleteFact(fact) {
			a.fail("STATUS_FACT", "Each fact needs a claim, evidence command, and result")
		}
	}
}

func isCompleteFact(fact string) bool {
	claim, _, _ := strings.Cut(fact, "\n")
	return strings.TrimSpace(claim) != "" && factEvidence.MatchString(fact) && factResult.MatchString(fact)
}

func (a *auditor) checkAgents() {
	agentsDir := filepath.Join(a.root, agentsRelative)
	if _, err := os.Stat(agentsDir); err == nil {
		resolved := agentsDir
		if r, err := filepath.EvalSymlinks(agentsDir); err == nil {
			resolved = r
		}
		if !isWithin(a.root, resolved) {
			a.fail("PATH_INVALID", agentsRelative)
			return
		}
	}
	names := map[string]bool{}
	for _, name := range tomlNames(agentsDir) {
		a.checkAgent(filepath.Join(agentsRelative, name), names)
	}
}

func (a *auditor) checkAgent(relative string, names map[string]bool) {
	var agent map[string]interface{}
	if _, err := toml.Decode(a.read(relative), &agent); err != nil {
		a.fail("AGENT_TOML", relative+": "+err.Error())
		return
	}
	for _, field := range requiredAgentFields {
		if _, ok := nonemptyString(agent[field]); !ok {
			a.fail("AGENT_FIELD", relative+": "+field)
		}
	}
	duplicate := false
	if name, ok := agent["name"].(string); ok {
		if names[name] {
			a.fail("AGENT_DUPLICATE", name)
			duplicate = true
		}
		names[name] = true
		if strings.Contains(strings.ToLower(name), "security") {
			a.hasSecurityReviewer = true
		}
	}
	instructions, present := agent["developer_instructions"]
	if !present {
		instructions = ""
	}
	visible := audittext.VisibleMarkdown(pyStr(instructions))
	if !strings.Contains(visible, omissionMarker) {
		a.fail("AGENT_OMISSIONS", relative)
	}
	if name, ok := nonemptyString(agent["name"]); ok && !duplicate {
		a.specialists = append(a.specialists, knowledge.Specialist{Name: name, Path: filepath.ToSlash(relative), Text: visible})
	}
}

// tomlNames lists the *.toml entries of dir in the order sorted(dir.glob("*.toml"))
// yields them; a missing or unreadable directory yields none, since specialists are
// optional. pathlib matches and orders case-insensitively on Windows only.
func tomlNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if hasTOMLSuffix(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	sort.SliceStable(names, func(i, j int) bool { return pathSortKey(names[i]) < pathSortKey(names[j]) })
	return names
}

func hasTOMLSuffix(name string) bool {
	if runtime.GOOS == "windows" {
		return len(name) >= 5 && strings.EqualFold(name[len(name)-5:], ".toml")
	}
	return strings.HasSuffix(name, ".toml")
}

// pathSortKey mirrors how pathlib compares paths: case-folded on Windows, exact elsewhere.
func pathSortKey(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(name)
	}
	return name
}

func parseManifest(text string) (map[string]interface{}, bool) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var value interface{}
	if err := dec.Decode(&value); err != nil {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	manifest, ok := value.(map[string]interface{})
	return manifest, ok
}

func nonemptyString(value interface{}) (string, bool) {
	s, ok := value.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", false
	}
	return s, true
}

// resolveRoot mirrors Path(root).resolve(): absolute, cleaned, symlinks followed.
func resolveRoot(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = filepath.Clean(root)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

// isRooted reports whether pathlib would treat relative as absolute or as replacing
// the root's own path when joined (drive-qualified or root-relative on Windows).
func isRooted(relative string) bool {
	if filepath.IsAbs(relative) || filepath.VolumeName(relative) != "" {
		return true
	}
	return runtime.GOOS == "windows" && (strings.HasPrefix(relative, "/") || strings.HasPrefix(relative, `\`))
}

// isWithin mirrors path.is_relative_to(root) on two cleaned absolute paths.
func isWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// decodeBOM strips a UTF-8 byte-order mark and transcodes UTF-16 (either byte order) to
// UTF-8. PowerShell 5.1's Out-File writes a UTF-8 BOM by default and its ISE writes UTF-16,
// and a manifest saved either way is still the manifest.
func decodeBOM(data []byte) []byte {
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		return data[3:]
	}
	if len(data) >= 2 && ((data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF)) {
		big := data[0] == 0xFE
		units := make([]uint16, 0, len(data)/2)
		for i := 2; i+1 < len(data); i += 2 {
			if big {
				units = append(units, uint16(data[i])<<8|uint16(data[i+1]))
			} else {
				units = append(units, uint16(data[i+1])<<8|uint16(data[i]))
			}
		}
		return []byte(string(utf16.Decode(units)))
	}
	return data
}
