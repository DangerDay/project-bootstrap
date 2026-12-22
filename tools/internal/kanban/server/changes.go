package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// What a landed card brought in (contract section 5.3): its changed files, and one file's diff or
// content at the landed tip, so a Review card can be reviewed in the page. Read-only git, like
// the poller.

const (
	changesMaxFiles  = 300
	changesMaxText   = 512 << 10
	changesTimeout   = 15 * time.Second
	activityLimit    = 200
	activityLimitMax = 500
)

// changedFile is one file a landing changed. OldPath is set only for a rename.
type changedFile struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	OldPath string `json:"old_path,omitempty"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary"`
}

type changesView struct {
	Base      string        `json:"base"`
	Tip       string        `json:"tip"`
	Files     []changedFile `json:"files"`
	Truncated bool          `json:"truncated"`
}

// landedRange is what card v's landing brought in, as git revisions: tip is the landed tip and
// base main's tip before the merge, from the Review summary when it has them; else tip is the
// card's landed commit and base tip~ahead (the summary's ahead), else tip^, else the empty tree
// for a root commit. tree reports that base is a tree, which takes a two-dot diff.
type landedRange struct {
	base, tip string
	tree      bool
}

// gitErr is a git failure as the page sees it: 503 with git's own words.
func gitErr(err error) error {
	return &httpError{http.StatusServiceUnavailable, "git", "git could not read what landed: " + err.Error()}
}

func (s *server) landedRange(ctx context.Context, v *store.View) (landedRange, error) {
	if v.Card.Landed == nil || strings.TrimSpace(*v.Card.Landed) == "" {
		return landedRange{}, &httpError{http.StatusConflict, "not_landed", "k" + strconv.Itoa(v.Card.ID) + " has no landed commit"}
	}
	if _, err := exec.LookPath("git"); err != nil {
		return landedRange{}, &httpError{http.StatusServiceUnavailable, "git", "git is not on PATH"}
	}
	var sum *store.GitSummary
	if sn, err := s.st.Snapshot(); err == nil && sn.Live != nil {
		if lc := sn.Live.Cards[strconv.Itoa(v.Card.ID)]; lc != nil {
			sum = lc.Git
		}
	}
	root := s.st.Root()
	commit := func(rev string) (string, error) {
		out, _, err := gitOut(ctx, root, 0, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
		sha := strings.TrimSpace(string(out))
		if err == nil && sha == "" {
			err = errors.New("no such commit " + rev)
		}
		return sha, err
	}
	tipRev := strings.TrimSpace(*v.Card.Landed)
	if sum != nil && sum.Tip != "" {
		tipRev = sum.Tip
	}
	tip, err := commit(tipRev)
	if err != nil {
		return landedRange{}, gitErr(err)
	}
	if sum != nil && sum.Base != "" {
		if base, err := commit(sum.Base); err == nil {
			return landedRange{base: base, tip: tip}, nil
		}
	}
	if sum != nil && sum.Ahead > 0 {
		if base, err := commit(tip + "~" + strconv.Itoa(sum.Ahead)); err == nil {
			return landedRange{base: base, tip: tip}, nil
		}
	}
	if base, err := commit(tip + "^"); err == nil {
		return landedRange{base: base, tip: tip}, nil
	}
	// A root commit: everything it holds is new.
	out, _, err := gitOut(ctx, root, 0, "hash-object", "-t", "tree", "--stdin")
	if err != nil {
		return landedRange{}, gitErr(err)
	}
	return landedRange{base: strings.TrimSpace(string(out)), tip: tip, tree: true}, nil
}

// diffArgs is the range a diff reads: base...tip (the tip's own changes since it forked, which
// is what landed even when main moved meanwhile), or base and tip for an empty-tree base.
func (lr landedRange) diffArgs() []string {
	if lr.tree {
		return []string{lr.base, lr.tip}
	}
	return []string{lr.base + "..." + lr.tip}
}

// changedFiles lists base...tip's files with their status and line counts, in git's order.
func (s *server) changedFiles(ctx context.Context, lr landedRange) ([]changedFile, error) {
	root := s.st.Root()
	common := []string{"-c", "core.quotepath=off", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "-M", "-z"}
	status, _, err := gitOut(ctx, root, 0, append(append(append([]string{}, common...), "--name-status"), append(lr.diffArgs(), "--")...)...)
	if err != nil {
		return nil, gitErr(err)
	}
	counts, _, err := gitOut(ctx, root, 0, append(append(append([]string{}, common...), "--numstat"), append(lr.diffArgs(), "--")...)...)
	if err != nil {
		return nil, gitErr(err)
	}
	type count struct {
		added, deleted int
		binary         bool
	}
	byPath := map[string]count{}
	tok := strings.Split(string(counts), "\x00")
	for i := 0; i < len(tok); i++ {
		parts := strings.SplitN(tok[i], "\t", 3)
		if len(parts) != 3 {
			continue
		}
		path := parts[2]
		if path == "" && i+2 < len(tok) {
			path = tok[i+2] // a rename: old and new follow
			i += 2
		}
		c := count{binary: parts[0] == "-" || parts[1] == "-"}
		c.added, _ = strconv.Atoi(parts[0])
		c.deleted, _ = strconv.Atoi(parts[1])
		byPath[path] = c
	}
	files := []changedFile{}
	tok = strings.Split(string(status), "\x00")
	for i := 0; i < len(tok); i++ {
		code := tok[i]
		if code == "" || i+1 >= len(tok) {
			continue
		}
		f := changedFile{Path: tok[i+1]}
		i++
		switch code[0] {
		case 'R', 'C':
			if i+1 >= len(tok) {
				continue
			}
			f.Status = "A"
			if code[0] == 'R' {
				f.Status, f.OldPath = "R", f.Path
			}
			f.Path = tok[i+1]
			i++
		case 'A', 'D':
			f.Status = code[:1]
		default:
			f.Status = "M"
		}
		if boardPath(f.Path) {
			continue // the board's own bookkeeping, not the work
		}
		c := byPath[f.Path]
		f.Added, f.Deleted, f.Binary = c.added, c.deleted, c.binary
		files = append(files, f)
	}
	return files, nil
}

// boardPath reports a file under a .agent-kanban folder.
func boardPath(p string) bool {
	return strings.HasPrefix(p, ".agent-kanban/") || strings.Contains(p, "/.agent-kanban/")
}

// landedCard is card {id} with its range; the card must have landed.
func (s *server) landedCard(r *http.Request) (context.Context, context.CancelFunc, landedRange, error) {
	id, err := cardID(r)
	if err != nil {
		return nil, nil, landedRange{}, err
	}
	v, err := s.st.Get(id)
	if err != nil {
		return nil, nil, landedRange{}, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), changesTimeout)
	lr, err := s.landedRange(ctx, v)
	if err != nil {
		cancel()
		return nil, nil, landedRange{}, err
	}
	return ctx, cancel, lr, nil
}

func (s *server) changes(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel, lr, err := s.landedCard(r)
	if err != nil {
		return err
	}
	defer cancel()
	files, err := s.changedFiles(ctx, lr)
	if err != nil {
		return err
	}
	out := changesView{Base: lr.base, Tip: lr.tip, Files: files}
	if len(files) > changesMaxFiles {
		out.Files, out.Truncated = files[:changesMaxFiles], true
	}
	s.writeJSON(w, http.StatusOK, out)
	return nil
}

type fileView struct {
	Path      string `json:"path"`
	View      string `json:"view"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
	Binary    bool   `json:"binary"`
}

// changesFile is one changed file: its diff (view=diff, the default) or its content at the tip
// (view=file). Only a file the landing changed can be read, never any other path.
func (s *server) changesFile(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	view := q.Get("view")
	if view == "" {
		view = "diff"
	}
	if view != "diff" && view != "file" {
		return badRequest("view is diff or file, got %q", view)
	}
	path := q.Get("path")
	if path == "" {
		return badRequest("path is required")
	}
	ctx, cancel, lr, err := s.landedCard(r)
	if err != nil {
		return err
	}
	defer cancel()
	files, err := s.changedFiles(ctx, lr)
	if err != nil {
		return err
	}
	var f *changedFile
	for i := range files {
		if files[i].Path == path {
			f = &files[i]
			break
		}
	}
	if f == nil {
		return notFound("the landing did not change " + path)
	}
	out := fileView{Path: f.Path, View: view, Binary: f.Binary}
	root := s.st.Root()
	var text []byte
	switch view {
	case "file":
		if f.Status == "D" {
			return notFound(path + " was deleted; it has no content at the tip")
		}
		text, out.Truncated, err = gitOut(ctx, root, changesMaxText, "cat-file", "blob", lr.tip+":"+f.Path)
	default:
		args := append([]string{"-c", "core.quotepath=off", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "-M"}, lr.diffArgs()...)
		args = append(args, "--")
		if f.OldPath != "" {
			args = append(args, f.OldPath)
		}
		text, out.Truncated, err = gitOut(ctx, root, changesMaxText, append(args, f.Path)...)
	}
	if err != nil {
		return gitErr(err)
	}
	if bytes.IndexByte(text[:min(len(text), 8000)], 0) >= 0 {
		out.Binary = true
	}
	if !out.Binary {
		out.Text = string(bytes.ToValidUTF8(text, []byte("�")))
	}
	s.writeJSON(w, http.StatusOK, out)
	return nil
}

// gitOut runs a read-only git command in dir under ctx. max > 0 keeps at most max bytes of its
// output and reports the cut; the rest is read and dropped so git never blocks on a full pipe.
func gitOut(ctx context.Context, dir string, max int, args ...string) ([]byte, bool, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	hideWindow(cmd)
	out := &capWriter{max: max}
	var errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.b.Bytes(), out.cut, errors.New(msg)
	}
	return out.b.Bytes(), out.cut, nil
}

// capWriter keeps the first max bytes written to it (all of them when max is 0).
type capWriter struct {
	b   bytes.Buffer
	max int
	cut bool
}

func (c *capWriter) Write(p []byte) (int, error) {
	if c.max <= 0 {
		return c.b.Write(p)
	}
	if room := c.max - c.b.Len(); room < len(p) {
		if room > 0 {
			c.b.Write(p[:room])
		}
		c.cut = true
		return len(p), nil
	}
	return c.b.Write(p)
}

// cardActivity is card {id}'s activity log (contract section 1.4): its newest limit entries,
// oldest first.
func (s *server) cardActivity(w http.ResponseWriter, r *http.Request) error {
	id, err := cardID(r)
	if err != nil {
		return err
	}
	limit := activityLimit
	if q := r.URL.Query().Get("limit"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 || n > activityLimitMax {
			return badRequest("limit is 1 to %d, got %q", activityLimitMax, q)
		}
		limit = n
	}
	if _, err := s.st.Get(id); err != nil {
		return err
	}
	items, err := s.st.ReadActivity(id)
	if err != nil {
		return err
	}
	if len(items) > limit {
		items = items[len(items)-limit:]
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}
