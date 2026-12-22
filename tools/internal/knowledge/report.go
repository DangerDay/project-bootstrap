package knowledge

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Run is the `knowledge` subcommand: `knowledge [--root DIR] [--quiet] [--max-behind N]
// [--exit-zero]`. manifest is the client's manifest, repo-relative. Exit 0 when every
// knowledge file is current, 1 when one is stale, 2 on a usage error, an unreadable manifest
// or knowledge folder, or a directory outside git.
func Run(args []string, manifest string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("knowledge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", "", "project root (default: the working directory)")
	quiet := fs.Bool("quiet", false, "print only what needs attention, and the verdict")
	maxBehind := fs.Int("max-behind", DefaultMaxBehind, "commits to a file's owned paths since it last changed before it counts as stale")
	exitZero := fs.Bool("exit-zero", false, "exit 0 even when a file is stale (for a session-start hook, whose output reaches the session only on exit 0)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: knowledge [--root DIR] [--quiet] [--max-behind N] [--exit-zero]")
		fmt.Fprintln(stderr, "Report how current each specialist's knowledge file is against the commits to its owned paths.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "knowledge: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *maxBehind < 0 {
		fmt.Fprintln(stderr, "knowledge: --max-behind cannot be negative")
		return 2
	}
	dir := *root
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(stderr, "knowledge: %s\n", err)
			return 2
		}
		dir = wd
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "knowledge: not a directory: %s\n", dir)
		return 2
	}
	text, code, err := report(dir, manifest, *maxBehind, *quiet)
	if err != nil {
		fmt.Fprintf(stderr, "knowledge: %s\n", err)
		return 2
	}
	io.WriteString(stdout, text)
	if *exitZero {
		return 0
	}
	return code
}

func report(root, manifest string, maxBehind int, quiet bool) (string, int, error) {
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(manifest)))
	if err != nil {
		return "", 0, fmt.Errorf("cannot read %s", manifest)
	}
	var man map[string]interface{}
	if json.Unmarshal([]byte(decode(raw)), &man) != nil || man == nil {
		return "", 0, fmt.Errorf("%s is not a JSON object; the audit reports it", manifest)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "knowledge: %s (stale after %d commits)\n", root, maxBehind)
	value, declared := man["knowledge_dir"]
	if !declared {
		out.WriteString("KNOWLEDGE: NONE (the manifest declares no knowledge_dir)\n")
		return out.String(), 0, nil
	}
	dir, _ := value.(string)
	if !ValidDir(dir) {
		return "", 0, errors.New("knowledge_dir must be a repo-relative path inside the project; the audit reports it")
	}
	dir = path.Clean(dir)
	if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir))); err != nil || !info.IsDir() {
		return "", 0, fmt.Errorf("knowledge folder %s does not exist; the audit reports it", dir)
	}
	if _, err := git(root, "rev-parse", "--git-dir"); err != nil {
		return "", 0, fmt.Errorf("not inside a git checkout: %s", root)
	}
	names := SpecialistNames(root)
	files := mdFiles(root, dir)
	texts := map[string]string{}
	var specs []string
	for _, file := range sortedKeys(files) {
		text, _ := readText(filepath.Join(root, filepath.FromSlash(dir+"/"+file)))
		texts[file] = text
		d := parse(text)
		for _, p := range append(append([]string{}, d.owns...), mapPaths(root, d)...) {
			specs = append(specs, pathspec(p))
		}
	}
	matched := matchAll(root, specs)
	stale := 0
	for _, file := range sortedKeys(files) {
		rel := dir + "/" + file
		kind, detail := judge(root, rel, texts[file], maxBehind, matched)
		if kind == "STALE" {
			stale++
		}
		if quiet && kind == "CURRENT" {
			continue
		}
		fmt.Fprintf(&out, "%-7s %s: %s\n", kind, strings.TrimSuffix(file, ".md"), detail)
	}
	for _, file := range sortedKeys(files) {
		if name := strings.TrimSuffix(file, ".md"); !names[name] {
			fmt.Fprintf(&out, "NOTE    %s/%s: no specialist in .claude/agents/ or .codex/agents/ is named %s; delete it if that specialist was retired\n", dir, file, name)
		}
	}
	for _, name := range sortedKeys(names) {
		if nameFits(name) && !files[name+".md"] {
			fmt.Fprintf(&out, "NOTE    specialist %s has no knowledge file (%s)\n", name, FileFor(dir, name))
		}
	}
	if stale > 0 {
		fmt.Fprintf(&out, "KNOWLEDGE: STALE (%d of %d files)\n", stale, len(files))
		return out.String(), 1, nil
	}
	fmt.Fprintf(&out, "KNOWLEDGE: CURRENT (%d files)\n", len(files))
	return out.String(), 0, nil
}

// judge rates one knowledge file: STALE, NEW, or CURRENT, with the reason.
func judge(root, rel, text string, maxBehind int, matched func(p, spec string) bool) (string, string) {
	last, _ := git(root, "log", "-1", "--format=%H %cs", "--", rel)
	fields := strings.Fields(last)
	if len(fields) < 2 {
		return "NEW", "not committed yet, so its age is unknown"
	}
	sha, date := fields[0], fields[1]
	d := parse(text)
	var problems []string
	behind, changed := 0, 0
	if len(d.owns) == 0 {
		problems = append(problems, "no valid Owns: line, so its paths are unknown")
	} else {
		specs := make([]string, len(d.owns))
		for i, p := range d.owns {
			specs[i] = pathspec(p)
		}
		count, _ := git(root, append([]string{"rev-list", "--count", "--no-merges", sha + "..HEAD", "--"}, specs...)...)
		behind, _ = strconv.Atoi(strings.TrimSpace(count))
		names, _ := git(root, append([]string{"diff", "--name-only", sha, "HEAD", "--"}, specs...)...)
		changed = len(nonEmptyLines(names))
		for i, p := range d.owns {
			if !matched(p, specs[i]) {
				problems = append(problems, "owns "+p+", which matches no file")
			}
		}
	}
	for _, p := range mapPaths(root, d) {
		if !matched(p, pathspec(p)) {
			problems = append(problems, "its map names "+p+", which is gone")
		}
	}
	since := fmt.Sprintf("%d commit%s (%d file%s) to its paths since it was updated %s (%s)",
		behind, plural(behind), changed, plural(changed), date, sha[:7])
	if behind > maxBehind || len(problems) > 0 {
		return "STALE", strings.Join(append([]string{since}, problems...), "; ")
	}
	return "CURRENT", since
}

// pathspec turns an owned entry into a git pathspec: `*` and `?` make it a glob; anything
// else is literal, so a route folder such as `app/[id]/` means itself.
func pathspec(p string) string {
	if strings.ContainsAny(p, "*?") {
		return ":(glob)" + p
	}
	return ":(literal)" + p
}

// matches: the entry names a tracked or untracked (not ignored) file, or, when literal, a
// path that exists.
func matches(root, p, spec string) bool {
	out, err := git(root, "ls-files", "--cached", "--others", "--exclude-standard", "--", spec)
	if err == nil && strings.TrimSpace(out) != "" {
		return true
	}
	if strings.ContainsAny(p, "*?") {
		return false
	}
	_, err = os.Stat(filepath.Join(root, filepath.FromSlash(p)))
	return err == nil
}

// matchAll answers matches for every spec with one `git ls-files --error-unmatch` per batch
// of specs instead of one per spec: git names each spec that matched no file. A batch git
// cannot answer that way falls back to matches, spec by spec.
func matchAll(root string, specs []string) func(p, spec string) bool {
	unmatched := map[string]bool{}
	answered := map[string]bool{}
	seen := map[string]bool{}
	var unique []string
	for _, s := range specs {
		if !seen[s] {
			seen[s] = true
			unique = append(unique, s)
		}
	}
	const prefix, suffix = "error: pathspec '", "' did not match any file(s) known to git"
	for start := 0; start < len(unique); {
		end, size := start, 0
		for end < len(unique) && (end == start || size+len(unique[end]) < 16000) {
			size += len(unique[end]) + 1
			end++
		}
		batch := unique[start:end]
		start = end
		cmd := exec.Command("git", append([]string{"-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--error-unmatch", "--"}, batch...)...)
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		var se bytes.Buffer
		cmd.Stdout, cmd.Stderr = io.Discard, &se
		err := cmd.Run()
		if _, isExit := err.(*exec.ExitError); err != nil && !isExit {
			continue
		}
		missed, clean := map[string]bool{}, true
		for _, line := range strings.Split(strings.ReplaceAll(se.String(), "\r\n", "\n"), "\n") {
			switch {
			case strings.TrimSpace(line) == "", strings.HasPrefix(line, "Did you forget"):
			case strings.HasPrefix(line, prefix) && strings.HasSuffix(line, suffix):
				missed[strings.TrimSuffix(strings.TrimPrefix(line, prefix), suffix)] = true
			default:
				clean = false
			}
		}
		if !clean || (err != nil && len(missed) == 0) {
			continue
		}
		for _, s := range batch {
			answered[s] = true
			unmatched[s] = missed[s]
		}
	}
	return func(p, spec string) bool {
		if !answered[spec] {
			return matches(root, p, spec)
		}
		if !unmatched[spec] {
			return true
		}
		if strings.ContainsAny(p, "*?") {
			return false
		}
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(p)))
		return err == nil
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// git runs git in dir without taking optional locks, so a report never changes the index.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(se.String())
		if msg == "" {
			msg = err.Error()
		}
		return so.String(), errors.New(msg)
	}
	return so.String(), nil
}
