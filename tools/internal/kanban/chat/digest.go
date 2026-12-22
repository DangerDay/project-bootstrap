package chat

import (
	"bytes"
	"container/heap"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// The project digest (CONTRACT section 10) is what a card agent knows about the project before
// it reads anything: the tracked files, the test and build commands the manifests name, the
// start of the root instructions, and the current STATUS phase. The binary builds it from the
// repository with no model call. It sits right after the card agent prompt and before anything
// card-specific, so back-to-back turns on any card send a byte-identical prefix the client can
// cache. Building is deterministic: the same repository state gives the same bytes.

const (
	digestCap         = 12 << 10 // bytes, the whole digest
	digestFilesCap    = 5632
	digestCommandsCap = 1200
	digestInstrCap    = 3000
	digestStatusCap   = 1500
	digestMaxFiles    = 20000 // files read from git or the folder walk
	digestManifests   = 6
	// digestVersion is the cache file's schema; bump it when the digest's format changes so
	// cached copies are rebuilt.
	digestVersion = 1
	// DigestFile is the cache under .agent-kanban/runtime/.
	DigestFile = "card-agent-digest.json"
)

const digestIntro = "Project digest, built by agent-kanban from the repository with no model. Files are git's tracked files; folders shown as \"dir/ (N files)\" are collapsed. Commands are read from manifests, not run. Answer from this first; read a file only when it cannot answer.\n"

// digestKeyFiles are the files whose size and modification time join HEAD in the cache key:
// what the digest quotes or reads commands from at the root.
var digestKeyFiles = []string{"AGENTS.md", "CLAUDE.md", "docs/STATUS.md", "STATUS.md", "package.json",
	"go.mod", "Makefile", "makefile", "GNUmakefile", "pyproject.toml", "Cargo.toml"}

type digestCache struct {
	Schema int    `json:"schema"`
	Key    string `json:"key"`
	Text   string `json:"text"`
}

// ProjectDigest is the digest for the project at root. It comes from
// .agent-kanban/runtime/card-agent-digest.json while that file's key (HEAD plus the size and
// modification time of the instruction files and root manifests) still matches; otherwise it is
// rebuilt and the cache rewritten. An empty string means the project offers nothing to show.
func ProjectDigest(root string) string {
	key := digestKey(root)
	cache := filepath.Join(root, ".agent-kanban", "runtime", DigestFile)
	var c digestCache
	if data, err := os.ReadFile(cache); err == nil && json.Unmarshal(data, &c) == nil &&
		c.Schema == digestVersion && c.Key == key {
		return c.Text
	}
	text := BuildDigest(root)
	if data, err := json.Marshal(digestCache{Schema: digestVersion, Key: key, Text: text}); err == nil {
		writeAtomic(cache, append(data, '\n'))
	}
	return text
}

func digestKey(root string) string {
	head := "-"
	if out, err := gitOutput(root, "rev-parse", "HEAD"); err == nil {
		head = strings.TrimSpace(string(out))
	}
	parts := []string{fmt.Sprintf("v%d", digestVersion), head}
	for _, rel := range digestKeyFiles {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s:%d:%d", rel, info.Size(), info.ModTime().UnixNano()))
	}
	return strings.Join(parts, "|")
}

// BuildDigest builds the digest for root without the cache.
func BuildDigest(root string) string {
	files := projectFiles(root)
	var sections []string
	if len(files) > 0 {
		lines := listFiles(files, digestFilesCap)
		sections = append(sections, fmt.Sprintf("<files count=\"%d\">\n%s\n</files>\n", len(files), strings.Join(lines, "\n")))
	}
	if cmds := commandLines(root, files); len(cmds) > 0 {
		sections = append(sections, "<commands>\n"+capText(strings.Join(cmds, "\n"), digestCommandsCap)+"\n</commands>\n")
	}
	sections = append(sections, instructionFiles(root)...)
	for _, name := range []string{"docs/STATUS.md", "STATUS.md"} {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil || len(bytes.TrimSpace(data)) == 0 {
			continue
		}
		sections = append(sections, fmt.Sprintf("<file path=\"%s\" part=\"current phase\">\n%s\n</file>\n", name,
			strings.TrimSpace(capText(phaseSection(string(data)), digestStatusCap))))
		break
	}
	if len(sections) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<project_digest>\n" + digestIntro)
	for _, s := range sections {
		if b.Len()+len(s)+len("</project_digest>\n") > digestCap {
			break
		}
		b.WriteString(s)
	}
	b.WriteString("</project_digest>\n")
	return b.String()
}

// projectFiles lists the project's files as slash paths, sorted: git's tracked files, or a
// bounded walk when root is not a git checkout. The board's own folder is left out: its cards
// describe the work, and the card agent sees the board summary anyway.
func projectFiles(root string) []string {
	var files []string
	if out, err := gitOutput(root, "ls-files", "-z"); err == nil {
		for _, f := range strings.Split(string(out), "\x00") {
			if f != "" && utf8.ValidString(f) {
				files = append(files, f)
			}
			if len(files) >= digestMaxFiles {
				break
			}
		}
	} else {
		files = walkFiles(root)
	}
	kept := files[:0]
	for _, f := range files {
		if f != ".agent-kanban" && !strings.HasPrefix(f, ".agent-kanban/") {
			kept = append(kept, f)
		}
	}
	sort.Strings(kept)
	return kept
}

var walkSkip = map[string]bool{".git": true, ".agent-kanban": true, "node_modules": true, ".venv": true,
	"venv": true, "__pycache__": true, "target": true, "dist": true, "build": true}

func walkFiles(root string) []string {
	var files []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || len(files) >= digestMaxFiles {
			if d != nil && d.IsDir() && p != root {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p != root && walkSkip[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		if rel, err := filepath.Rel(root, p); err == nil && d.Type().IsRegular() {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	return files
}

func gitOutput(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	ownProcessGroup(cmd)
	return cmd.Output()
}

// dirNode is one folder of the file tree. path ends in "/" except for the root's "".
type dirNode struct {
	path  string
	files []string // full paths of the files directly inside
	dirs  []*dirNode
	total int // files at any depth
}

func buildTree(files []string) *dirNode {
	root := &dirNode{}
	index := map[string]*dirNode{"": root}
	var dirOf func(p string) *dirNode
	dirOf = func(p string) *dirNode {
		if d, ok := index[p]; ok {
			return d
		}
		parent := dirOf(parentDir(p))
		d := &dirNode{path: p}
		parent.dirs = append(parent.dirs, d)
		index[p] = d
		return d
	}
	for _, f := range files {
		d := dirOf(parentDir(f))
		d.files = append(d.files, f)
		for x := d; ; x = index[parentDir(x.path)] {
			x.total++
			if x.path == "" {
				break
			}
		}
	}
	return root
}

// parentDir is "src/lib/" for "src/lib/a.go" and for "src/lib/x/", and "" at the top.
func parentDir(p string) string {
	p = strings.TrimSuffix(p, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i+1]
	}
	return ""
}

func collapsedLine(d *dirNode) string {
	if d.total == 1 {
		return d.path + " (1 file)"
	}
	return fmt.Sprintf("%s (%d files)", d.path, d.total)
}

// expandCost is the bytes listing d's direct contents adds over its one collapsed line.
func expandCost(d *dirNode) int {
	n := 0
	for _, f := range d.files {
		n += len(f) + 1
	}
	for _, s := range d.dirs {
		n += len(collapsedLine(s)) + 1
	}
	return n - (len(collapsedLine(d)) + 1)
}

type dirHeap []*dirNode

func (h dirHeap) Len() int { return len(h) }
func (h dirHeap) Less(i, j int) bool {
	ci, cj := expandCost(h[i]), expandCost(h[j])
	if ci != cj {
		return ci < cj
	}
	return h[i].path < h[j].path
}
func (h dirHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *dirHeap) Push(x any)   { *h = append(*h, x.(*dirNode)) }
func (h *dirHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// listSkip are folders that never open in the listing: dependencies, fixtures and build
// output, whose file names say little about where a task's code lives.
var listSkip = map[string]bool{"vendor": true, "node_modules": true, "testdata": true, "fixtures": true,
	"third_party": true, "dist": true, "build": true, "out": true, "target": true, "coverage": true,
	"__snapshots__": true, ".yarn": true}

// listFiles lists files in about budget bytes. Every top-level folder shows; folders open
// cheapest first, so small folders list in full and big ones (vendor, fixtures, generated
// output) stay one "dir/ (N files)" line.
func listFiles(files []string, budget int) []string {
	root := buildTree(files)
	open := map[*dirNode]bool{root: true}
	used := expandCost(root) + len(collapsedLine(root)) + 1
	rootFiles := root.files
	if used > budget {
		// More top-level entries than fit: keep the folders and as many files as fit.
		used = 0
		for _, s := range root.dirs {
			used += len(collapsedLine(s)) + 1
		}
		n := 0
		for n < len(root.files) && used+len(root.files[n])+1 <= budget-40 {
			used += len(root.files[n]) + 1
			n++
		}
		rootFiles = root.files[:n]
	}
	h := &dirHeap{}
	push := func(dirs []*dirNode) {
		for _, s := range dirs {
			if !listSkip[path.Base(s.path)] {
				heap.Push(h, s)
			}
		}
	}
	push(root.dirs)
	for h.Len() > 0 {
		d := heap.Pop(h).(*dirNode)
		cost := expandCost(d)
		if used+cost > budget {
			break // the heap is ordered by cost: nothing left fits either
		}
		used += cost
		open[d] = true
		push(d.dirs)
	}
	var out []string
	var walk func(d *dirNode, files []string)
	walk = func(d *dirNode, files []string) {
		type entry struct {
			name string
			dir  *dirNode
		}
		var entries []entry
		for _, f := range files {
			entries = append(entries, entry{name: f})
		}
		for _, s := range d.dirs {
			entries = append(entries, entry{name: s.path, dir: s})
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
		for _, e := range entries {
			switch {
			case e.dir == nil:
				out = append(out, e.name)
			case open[e.dir]:
				walk(e.dir, e.dir.files)
			default:
				out = append(out, collapsedLine(e.dir))
			}
		}
	}
	walk(root, rootFiles)
	if len(rootFiles) < len(root.files) {
		out = append(out, fmt.Sprintf("(and %d more files at the top level)", len(root.files)-len(rootFiles)))
	}
	return out
}

var manifestNames = map[string]bool{"package.json": true, "go.mod": true, "Makefile": true, "makefile": true,
	"GNUmakefile": true, "pyproject.toml": true, "Cargo.toml": true}

var manifestSkip = map[string]bool{"node_modules": true, "vendor": true, "testdata": true, "fixtures": true,
	"examples": true, "third_party": true}

// commandLines is one line per manifest at the root or one folder down: what to run there.
func commandLines(root string, files []string) []string {
	have := map[string]bool{}
	for _, f := range files {
		have[f] = true
	}
	var manifests []string
	for _, f := range files {
		dir, name := path.Split(f)
		if !manifestNames[name] || strings.Count(f, "/") > 1 || manifestSkip[strings.TrimSuffix(dir, "/")] {
			continue
		}
		manifests = append(manifests, f)
	}
	sort.SliceStable(manifests, func(i, j int) bool {
		di, dj := strings.Count(manifests[i], "/"), strings.Count(manifests[j], "/")
		if di != dj {
			return di < dj
		}
		return manifests[i] < manifests[j]
	})
	if len(manifests) > digestManifests {
		manifests = manifests[:digestManifests]
	}
	var out []string
	for _, m := range manifests {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(m)))
		if err != nil {
			continue
		}
		if len(data) > 256<<10 {
			data = data[:256<<10]
		}
		dir, name := path.Split(m)
		var cmds []string
		var about string
		switch name {
		case "package.json":
			about, cmds = npmCommands(data, dir, have)
		case "go.mod":
			about, cmds = goCommands(data)
		case "Makefile", "makefile", "GNUmakefile":
			cmds = makeTargets(data)
		case "pyproject.toml":
			cmds = pythonCommands(data, dir, have)
		case "Cargo.toml":
			cmds = []string{"cargo test", "cargo build"}
		}
		line := m
		var notes []string
		if about != "" {
			notes = append(notes, about)
		}
		if dir != "" {
			notes = append(notes, "run in "+dir)
		}
		if len(notes) > 0 {
			line += " (" + strings.Join(notes, "; ") + ")"
		}
		if len(cmds) == 0 {
			cmds = []string{"no commands found"}
		}
		out = append(out, line+": "+strings.Join(cmds, "; "))
	}
	return out
}

func npmCommands(data []byte, dir string, have map[string]bool) (string, []string) {
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return "unreadable", nil
	}
	pm := "npm"
	switch {
	case have[dir+"pnpm-lock.yaml"]:
		pm = "pnpm"
	case have[dir+"yarn.lock"]:
		pm = "yarn"
	case have[dir+"bun.lockb"] || have[dir+"bun.lock"]:
		pm = "bun"
	}
	var names []string
	for n := range pkg.Scripts {
		names = append(names, n)
	}
	rank := map[string]int{"test": 0, "build": 1, "lint": 2, "typecheck": 3, "start": 4, "dev": 5}
	sort.Slice(names, func(i, j int) bool {
		ri, iok := rank[names[i]]
		rj, jok := rank[names[j]]
		switch {
		case iok && jok:
			return ri < rj
		case iok != jok:
			return iok
		}
		return names[i] < names[j]
	})
	if len(names) > 8 {
		names = names[:8]
	}
	var cmds []string
	for _, n := range names {
		run := pm + " run " + n
		if n == "test" || n == "start" {
			run = pm + " " + n
		}
		cmds = append(cmds, run+" ["+cut(pkg.Scripts[n], 80)+"]")
	}
	return "", cmds
}

var goModule = regexp.MustCompile(`(?m)^module\s+(\S+)`)

func goCommands(data []byte) (string, []string) {
	about := ""
	if m := goModule.FindSubmatch(data); m != nil {
		about = "module " + string(m[1])
	}
	return about, []string{"go test ./...", "go vet ./...", "go build ./..."}
}

var makeTarget = regexp.MustCompile(`(?m)^([A-Za-z0-9][A-Za-z0-9_./-]*)[ \t]*:([^=]|$)`)

func makeTargets(data []byte) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range makeTarget.FindAllSubmatch(data, -1) {
		t := string(m[1])
		if seen[t] || strings.Contains(t, "%") {
			continue
		}
		seen[t] = true
		out = append(out, "make "+t)
		if len(out) == 10 {
			break
		}
	}
	return out
}

func pythonCommands(data []byte, dir string, have map[string]bool) []string {
	text := string(data)
	prefix := ""
	switch {
	case have[dir+"uv.lock"]:
		prefix = "uv run "
	case have[dir+"poetry.lock"] || strings.Contains(text, "[tool.poetry"):
		prefix = "poetry run "
	}
	var out []string
	for _, tool := range []struct{ word, cmd string }{{"pytest", "pytest"}, {"ruff", "ruff check ."}, {"mypy", "mypy ."},
		{"tox", "tox"}, {"nox", "nox"}} {
		if strings.Contains(text, tool.word) {
			out = append(out, prefix+tool.cmd)
		}
	}
	return out
}

// instructionFiles quotes the start of the root AGENTS.md, then the lines of CLAUDE.md that
// AGENTS.md does not already hold, sharing one cap. Claude Code's own CLAUDE.md loading is off
// for card agents and Codex's AGENTS.md loading too, so this is their copy.
func instructionFiles(root string) []string {
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(strings.ReplaceAll(string(data), "\r\n", "\n"))
	}
	agents, claude := read("AGENTS.md"), read("CLAUDE.md")
	var out []string
	left := digestInstrCap
	if agents != "" {
		text := strings.TrimSpace(capText(agents, left))
		left -= len(text)
		out = append(out, "<file path=\"AGENTS.md\" part=\"start\">\n"+text+"\n</file>\n")
	}
	if claude == "" || left < 200 {
		return out
	}
	part := "start"
	if agents != "" {
		seen := map[string]bool{}
		for _, l := range strings.Split(agents, "\n") {
			seen[strings.TrimSpace(l)] = true
		}
		var own []string
		for _, l := range strings.Split(claude, "\n") {
			if t := strings.TrimSpace(l); t != "" && !seen[t] {
				own = append(own, l)
			}
		}
		claude = strings.Join(own, "\n")
		part = "lines not in AGENTS.md"
	}
	if strings.TrimSpace(claude) == "" {
		return out
	}
	text := strings.TrimSpace(capText(claude, left))
	return append(out, "<file path=\"CLAUDE.md\" part=\""+part+"\">\n"+text+"\n</file>\n")
}

// writeAtomic writes through a temporary file and a rename, so a card agent starting at the same
// moment never reads half a file. Failures are ignored: the next turn tries again.
func writeAtomic(p string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp)
		if werr != nil {
			return werr
		}
		return cerr
	}
	for i := 0; ; i++ {
		err = os.Rename(tmp, p)
		if err == nil || i == 10 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
