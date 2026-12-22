// Package install installs a curated Claude or Codex skill profile without silently
// overwriting local work.
//
//	agent-skills install --agent claude|codex (--project DIR | --user | --dest DIR)
//	                     [--skill NAME]... [--dry-run] [--overwrite] [--repo DIR]
//	agent-skills install --agent claude|codex --verify [--skill NAME]... [--repo DIR]
package install

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/prebuilt"
)

// errorPrefix labels every failure the command reports, as the Python tool did.
const errorPrefix = "install-skills: "

// profileFiles must both exist in a directory for it to be the repository root.
var profileFiles = []string{
	filepath.Join("claude", "skills.json"),
	filepath.Join("codex", "skills.json"),
}

var errNoRepo = errors.New("cannot locate the agent-skills repository (run from inside it)")

// usageError is an argument problem detected after flag parsing succeeded.
type usageError struct{ message string }

func (e usageError) Error() string { return e.message }

// options holds the parsed command line.
type options struct {
	agent     string
	project   string
	dest      string
	repo      string
	user      bool
	dryRun    bool
	verify    bool
	overwrite bool
	skills    []string
}

// stringList collects a repeatable flag.
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return errors.New("skill name must not be empty")
	}
	*s = append(*s, v)
	return nil
}

// Main runs the install command and returns its exit status: 0 on success, 1 when
// the install is refused or fails, 2 for a command-line usage error.
func Main(args []string, stdout, stderr io.Writer) int {
	opts, err := parseArgs(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	var usage usageError
	if errors.As(err, &usage) {
		fmt.Fprintf(stderr, "%s%s\n", errorPrefix, usage.message)
		return 2
	}
	if err != nil {
		return 2 // The flag package has already reported the problem.
	}
	if err := run(opts, stdout); err != nil {
		var stopped *stoppedError
		if errors.As(err, &stopped) {
			fmt.Fprintf(stderr, "%s%s\n", errorPrefix, stopped.Status())
		}
		fmt.Fprintf(stderr, "%s%v\n", errorPrefix, err)
		return 1
	}
	return 0
}

func parseArgs(args []string, stderr io.Writer) (options, error) {
	var opts options
	var skills stringList
	set := flag.NewFlagSet("agent-skills install", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.StringVar(&opts.agent, "agent", "", "Profile to install: claude or codex (required)")
	set.StringVar(&opts.project, "project", "", "Project to receive agent-specific skills")
	set.BoolVar(&opts.user, "user", false, "Install into the documented personal skills root")
	set.StringVar(&opts.dest, "dest", "", "Explicit skills root (also useful for staging)")
	set.Var(&skills, "skill", "Install only this name; repeat to select several")
	set.BoolVar(&opts.dryRun, "dry-run", false, "Print the plan without writing anything")
	set.BoolVar(&opts.verify, "verify", false, "Stage each selected bundle into a temp dir and confirm every file copies intact; writes nothing and needs no destination")
	set.BoolVar(&opts.overwrite, "overwrite", false, "Back up and replace differing bundles")
	set.StringVar(&opts.repo, "repo", "", "Repository root (default: discovered from the binary or working directory)")
	if err := set.Parse(args); err != nil {
		return opts, err
	}
	opts.skills = skills
	if set.NArg() > 0 {
		return opts, usageError{"unrecognized arguments: " + strings.Join(set.Args(), " ")}
	}
	if opts.agent != "claude" && opts.agent != "codex" {
		return opts, usageError{"--agent is required and must be one of: claude, codex"}
	}
	if opts.verify {
		// Verify stages into a temporary directory and writes nothing to any skills
		// root, so it neither takes nor needs a --project/--user/--dest scope.
		return opts, nil
	}
	scopes := 0
	for _, chosen := range []bool{opts.project != "", opts.user, opts.dest != ""} {
		if chosen {
			scopes++
		}
	}
	if scopes != 1 {
		return opts, usageError{"exactly one of --project, --user, or --dest is required"}
	}
	return opts, nil
}

func run(opts options, stdout io.Writer) error {
	repo, err := locateRepo(opts.repo)
	if err != nil {
		return err
	}
	bundles, err := LoadProfile(repo, opts.agent, opts.skills)
	if err != nil {
		return err
	}
	if err := fetchBinaries(repo, bundles, stdout); err != nil {
		return err
	}
	if opts.verify {
		return Verify(bundles, stdout)
	}
	home := ""
	if opts.user {
		if home, err = os.UserHomeDir(); err != nil {
			return err
		}
	}
	destination, err := Destination(opts.agent, opts.project, opts.user, opts.dest, os.Getenv, home)
	if err != nil {
		return err
	}
	return Install(repo, bundles, destination, opts.dryRun, opts.overwrite, stdout)
}

// fetchBinaries completes the checkout's own copy of each selected skill: git holds the
// checksums, not the binaries. It runs for --dry-run and --verify too, since both compare the
// whole bundle.
func fetchBinaries(repo string, bundles map[string]Bundle, stdout io.Writer) error {
	for _, name := range sortedKeys(bundles) {
		for _, rel := range binaryDirs {
			dir := filepath.Join(bundles[name].Source, rel)
			missing, err := prebuilt.Missing(dir)
			if err != nil {
				return err
			}
			if len(missing) == 0 {
				continue
			}
			fetch, err := prebuilt.Release(repo)
			if err != nil {
				return err
			}
			if err := prebuilt.Ensure(dir, fetch, stdout); err != nil {
				if buildErr := prebuilt.Build(repo, dir, stdout); buildErr != nil {
					return fmt.Errorf("could not get the binaries for %s: %w; %w", name, err, buildErr)
				}
			}
		}
	}
	return nil
}

// binaryDirs are the folders of a skill that can hold prebuilt binaries.
var binaryDirs = []string{"bin", filepath.Join("audit", "bin")}

// Destination routes the scope flags to a skills root exactly as the Python CLI did:
// --dest wins, --project maps to <project>/.claude/skills or <project>/.agents/skills,
// and --user maps to $CLAUDE_CONFIG_DIR/skills (falling back to ~/.claude/skills) for
// claude or ~/.agents/skills for codex.
func Destination(agent, project string, user bool, dest string, env func(string) string, home string) (string, error) {
	folder, err := agentFolder(agent)
	if err != nil {
		return "", err
	}
	switch {
	case dest != "":
		return dest, nil
	case project != "":
		return filepath.Join(project, folder, "skills"), nil
	case user && agent == "claude":
		base := env("CLAUDE_CONFIG_DIR")
		if base == "" {
			base = filepath.Join(home, ".claude")
		}
		return filepath.Join(base, "skills"), nil
	case user:
		return filepath.Join(home, ".agents", "skills"), nil
	default:
		return "", usageError{"exactly one of --project, --user, or --dest is required"}
	}
}

func agentFolder(agent string) (string, error) {
	switch agent {
	case "claude":
		return ".claude", nil
	case "codex":
		return ".agents", nil
	default:
		return "", usageError{"--agent is required and must be one of: claude, codex"}
	}
}

// locateRepo honours an explicit --repo (which must hold both profiles), otherwise
// discovers the checkout.
func locateRepo(explicit string) (string, error) {
	if explicit == "" {
		return FindRepo()
	}
	repo, err := resolvePath(explicit)
	if err != nil {
		return "", err
	}
	if !isRepo(repo) {
		return "", errNoRepo
	}
	return repo, nil
}

// FindRepo walks up from the executable's directory (symlinks resolved) and then
// from the working directory until it finds a directory holding both profiles.
func FindRepo() (string, error) {
	for _, start := range discoveryStarts() {
		if repo, ok := findRepoFrom(start); ok {
			return repo, nil
		}
	}
	return "", errNoRepo
}

func discoveryStarts() []string {
	var starts []string
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			starts = append(starts, filepath.Dir(resolved))
		}
	}
	if wd, err := os.Getwd(); err == nil {
		if resolved, err := resolvePath(wd); err == nil {
			starts = append(starts, resolved)
		}
	}
	return starts
}

func findRepoFrom(dir string) (string, bool) {
	for {
		if isRepo(dir) {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

func isRepo(dir string) bool {
	for _, profile := range profileFiles {
		info, err := os.Stat(filepath.Join(dir, profile))
		if err != nil || info.IsDir() {
			return false
		}
	}
	return true
}
