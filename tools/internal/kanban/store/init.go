package store

import (
	"bytes"
	"errors"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LauncherFile is one launcher init writes into .agent-kanban/. Its contents come from
// tools/internal/kanban/launchers; the store only places it.
type LauncherFile struct {
	Name       string // file name inside .agent-kanban/, such as agent-kanban.cmd
	Content    []byte
	Executable bool
}

// InitOptions are init's inputs.
type InitOptions struct {
	Launchers []LauncherFile
	Now       func() time.Time
}

// InitResult says what init did, as paths relative to the project folder with forward slashes.
type InitResult struct {
	Root     string
	Created  []string
	Updated  []string
	Appended []string
	Existing bool // the board was already there; only launchers and ignore entries were touched
}

// SearchIgnore is the board folder's .ignore file. ripgrep, and the search tools built on it
// (Claude Code's Grep and Glob, Codex's rg), skip everything under a folder whose .ignore says
// "*", so an agent's first grep for its task finds the code rather than the card that describes
// it. git does not read .ignore: the cards stay tracked and committed.
const (
	SearchIgnore        = ".ignore"
	searchIgnoreContent = "*\n"
)

// The .gitignore entry init appends, and the lines that already cover it.
const gitignoreEntry = ".agent-kanban/runtime/"

var gitignoreEquivalents = []string{
	".agent-kanban/runtime/", ".agent-kanban/runtime", "/.agent-kanban/runtime/", "/.agent-kanban/runtime",
	".agent-kanban/runtime/*", "/.agent-kanban/runtime/*", ".agent-kanban/runtime/**", "/.agent-kanban/runtime/**",
}

// Init creates the board layout in root (CONTRACT.md section 4.2, init). It is idempotent: an
// existing board is left alone, launchers that differ are rewritten, and the ignore entries are
// added only when missing. It makes no model calls and no network calls.
func Init(root string, opts InitOptions) (*Store, *InitResult, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, nil, err
	}
	s := newStore(abs)
	if opts.Now != nil {
		s.Now = opts.Now
	}
	res := &InitResult{Root: abs}
	rel := func(p string) string {
		r, err := filepath.Rel(abs, p)
		if err != nil {
			return filepath.ToSlash(p)
		}
		return filepath.ToSlash(r)
	}
	for _, launcher := range opts.Launchers {
		if launcher.Name == "" || strings.ContainsAny(launcher.Name, `/\`) || launcher.Name == "board.json" {
			return nil, nil, errorf(CodeBadRequest, "launcher name %q must be a plain file name", launcher.Name)
		}
	}
	for _, dir := range []string{s.dir, s.path("cards"), s.path("runtime")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, nil, err
		}
	}
	release, err := lockFile(s.path("runtime", "board.lock"), s.lockTimeout())
	if err != nil {
		return nil, nil, err
	}
	defer release()

	ignore := s.path("runtime", ".gitignore")
	if _, err := os.Stat(ignore); errors.Is(err, fs.ErrNotExist) {
		if err := writeFileAtomic(ignore, []byte("*\n"), 0o644); err != nil {
			return nil, nil, err
		}
		res.Created = append(res.Created, rel(ignore))
	}

	boardPath := s.path("board.json")
	if data, err := readFile(boardPath); err == nil {
		if _, _, err := decodeBoard(data); err != nil && CodeOf(err) == CodeSchema {
			return nil, nil, err
		}
		res.Existing = true
		if created, err := s.ensureSearchIgnore(); err != nil {
			return nil, nil, err
		} else if created {
			res.Created = append(res.Created, rel(s.path(SearchIgnore)))
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		b := &Board{Schema: schemaVersion, NextID: 1, Settings: DefaultSettings(), Cats: []Cat{seedCat(abs)}}
		for _, lane := range AllLanes {
			b.Lanes.set(lane, nil)
		}
		data, err := encodeCanonical(b)
		if err != nil {
			return nil, nil, err
		}
		if err := writeFileAtomic(boardPath, data, 0o644); err != nil {
			return nil, nil, err
		}
		res.Created = append(res.Created, rel(boardPath))
		if created, err := s.ensureSearchIgnore(); err != nil {
			return nil, nil, err
		} else if created {
			res.Created = append(res.Created, rel(s.path(SearchIgnore)))
		}
	} else {
		return nil, nil, err
	}

	for _, launcher := range opts.Launchers {
		p := s.path(launcher.Name)
		perm := fs.FileMode(0o644)
		if launcher.Executable {
			perm = 0o755
		}
		old, err := readFile(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := writeFileAtomic(p, launcher.Content, perm); err != nil {
				return nil, nil, err
			}
			res.Created = append(res.Created, rel(p))
		case err != nil:
			return nil, nil, err
		case !bytes.Equal(old, launcher.Content):
			if err := writeFileAtomic(p, launcher.Content, perm); err != nil {
				return nil, nil, err
			}
			res.Updated = append(res.Updated, rel(p))
		default:
			if info, err := os.Stat(p); err == nil && launcher.Executable && info.Mode().Perm()&0o111 == 0 {
				os.Chmod(p, perm)
			}
		}
	}

	gi := filepath.Join(abs, ".gitignore")
	appended, err := appendGitignore(gi)
	if err != nil {
		return nil, nil, err
	}
	if appended {
		res.Appended = append(res.Appended, rel(gi))
	}
	return s, res, nil
}

// ensureSearchIgnore writes .agent-kanban/.ignore when it is missing, and leaves an existing one
// alone, whatever it holds.
func (s *Store) ensureSearchIgnore() (bool, error) {
	p := s.path(SearchIgnore)
	if _, err := os.Lstat(p); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return true, writeFileAtomic(p, []byte(searchIgnoreContent), 0o644)
}

// appendGitignore adds the runtime entry to path unless an equivalent line is there, keeping the
// file's line endings.
func appendGitignore(path string) (bool, error) {
	data, err := readFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, string(rune(0xFEFF))))
		for _, eq := range gitignoreEquivalents {
			if line == eq {
				return false, nil
			}
		}
	}
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	out := append([]byte{}, data...)
	if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, eol...)
	}
	out = append(out, gitignoreEntry+eol...)
	perm := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	return true, writeFileAtomic(path, out, perm)
}

var catNames = []string{"Miso", "Tofu", "Pixel", "Mochi", "Biscuit", "Nori", "Pepper", "Toast",
	"Juniper", "Olive", "Sesame", "Waffle"}

// seedCat is the project's first cat, picked by hashing the project folder name so the same
// project always gets the same cat.
func seedCat(root string) Cat {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(filepath.Base(root))))
	n := h.Sum32()
	return Cat{
		Name:        catNames[n%uint32(len(catNames))],
		Coat:        coats[(n/7)%uint32(len(coats))],
		Personality: personalities[(n/13)%uint32(len(personalities))],
	}
}
