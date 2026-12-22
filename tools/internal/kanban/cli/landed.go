package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// Landed since (CONTRACT.md section 9.2). Cards are written before the work ahead of them lands.
// When a landed card changed the files a later card names, that card's brief goes stale: its
// start_here lines move, and nothing says to keep the new behavior working. The brief then lists
// those landed cards, so the agent knows before it reads the code.

const (
	// landedShown caps the cards the section lists.
	landedShown = 3
	// landedGitMax caps the git calls one brief makes to read what a landed commit changed, and
	// landedGitWait bounds them together: a brief rides in a hook with a 3 s deadline.
	landedGitMax  = 5
	landedGitWait = time.Second
)

// landedSection is the brief's "Landed since" lines for card c, or "" when no card landed since c
// was written in the files c names. A card not yet started was written at its updated time; a
// started card's updated time is the start (or later), so the window is from its creation to its
// start instead, the code its agent began from. A landed card's updated time is when it landed.
// Overlap is a path-prefix match, by whole segments and ignoring case, between c's scope and the
// paths its start_here items lead with, and the landed card's scope plus the files its landing
// commit changed against its first parent. Cards in Review and Done count, newest landing first.
func landedSection(sn *store.Snapshot, c *store.Card) string {
	mine := cardPaths(c)
	if len(mine) == 0 {
		return ""
	}
	from, ok := stampTime(c.Updated)
	var until time.Time
	if c.Agent != nil {
		from, ok = stampTime(c.Created)
		until, _ = stampTime(c.Agent.Started)
	}
	if !ok {
		return ""
	}
	g := &landedGit{root: sn.Root}
	defer g.close()
	type landing struct {
		card *store.Card
		at   time.Time
	}
	var since []landing
	for _, id := range append(append([]int{}, sn.Board.Lanes.Review...), sn.Board.Lanes.Done...) {
		l := sn.Cards[id]
		if l == nil || l.ID == c.ID || l.Kind != store.KindTask || deref(l.Outcome) != store.OutcomeLanded || l.Landed == nil {
			continue
		}
		at, ok := stampTime(l.Updated)
		if !ok || at.Before(from) || (!until.IsZero() && at.After(until)) {
			continue
		}
		since = append(since, landing{l, at})
	}
	// Review and Done are each newest first; a card reviewed since keeps its landing time.
	sort.SliceStable(since, func(i, j int) bool { return since[i].at.After(since[j].at) })
	var hits []string
	for _, s := range since {
		l := s.card
		if !overlaps(mine, scopePaths(l.Scope)) && !overlaps(mine, g.files(*l.Landed)) {
			continue
		}
		hits = append(hits, fmt.Sprintf("- k%d %s (%s)", l.ID, cut(l.Title, watchTitleMax), shortSHA(*l.Landed)))
		if len(hits) == landedShown {
			break
		}
	}
	if len(hits) == 0 {
		return ""
	}
	return "Landed since this card was written (same files; keep their behavior working, line numbers above may have moved):\n" +
		strings.Join(hits, "\n") + "\n"
}

func stampTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}

// cardPaths are the paths card c names: its scope, and the path each start_here item leads with.
func cardPaths(c *store.Card) []string {
	out := scopePaths(c.Scope)
	for _, s := range c.StartHere {
		if p := pathKey(leadingPath(s)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// scopePaths are scope items normalized by pathKey. An item that leads with a path ("src/cli.js
// (flag parsing)") is that path; any other item ("CLI flags") is compared whole.
func scopePaths(scope []string) []string {
	var out []string
	for _, s := range scope {
		p := leadingPath(s)
		if p == "" {
			p = s
		}
		if p = pathKey(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var lineSuffix = regexp.MustCompile(`(:[0-9]*)+$`)

// leadingPath is the path text s starts with, without a :line suffix or #anchor: "src/cli.js:42
// parseArgs()" gives src/cli.js. "" when the first word holds no / or . and so names no file.
func leadingPath(s string) string {
	f := strings.Fields(s)
	if len(f) == 0 {
		return ""
	}
	p := strings.Trim(f[0], "`\"'(),;")
	if i := strings.IndexByte(p, '#'); i >= 0 {
		p = p[:i]
	}
	p = strings.Trim(lineSuffix.ReplaceAllString(p, ""), "`\"'(),;")
	if !strings.ContainsAny(p, "/.") {
		return ""
	}
	return p
}

// pathKey normalizes a path for overlaps: forward slashes, no leading ./ or /, no trailing /,
// lower case, and a glob cut back to the folder before it. "" for the project root or a glob with
// no folder, which would match everything.
func pathKey(p string) string {
	p = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(p, `\`, "/")))
	if i := strings.IndexAny(p, "*?[{"); i >= 0 {
		p = p[:strings.LastIndexByte(p[:i], '/')+1]
	}
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	p = strings.Trim(p, "/")
	if p == "." {
		return ""
	}
	return p
}

// overlaps reports whether a path in a equals one in b or lies inside it, or the other way round.
func overlaps(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y || strings.HasPrefix(x, y+"/") || strings.HasPrefix(y, x+"/") {
				return true
			}
		}
	}
	return false
}

var commitRE = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// landedGit reads what landing commits changed, within landedGitMax calls and landedGitWait.
type landedGit struct {
	root   string
	calls  int
	ctx    context.Context
	cancel context.CancelFunc
	off    bool
}

// files are the paths commit sha changed against its first parent (`git diff --name-only <sha>^
// <sha>`), relative to the board's folder and normalized by pathKey; nil when git cannot tell. For
// a merge commit that is the whole merged branch; for a branch tip, its last commit.
func (g *landedGit) files(sha string) []string {
	if g.off || g.calls >= landedGitMax || !commitRE.MatchString(sha) {
		return nil
	}
	if g.ctx == nil {
		if _, err := exec.LookPath("git"); err != nil {
			g.off = true
			return nil
		}
		g.ctx, g.cancel = context.WithTimeout(context.Background(), landedGitWait)
	}
	g.calls++
	out, err := gitRun(g.ctx, g.root, "diff", "--name-only", "--relative", "-z", sha+"^", sha, "--")
	if err != nil {
		if g.ctx.Err() != nil {
			g.off = true
		}
		return nil
	}
	var list []string
	for _, p := range strings.Split(out, "\x00") {
		if p = pathKey(p); p != "" {
			list = append(list, p)
		}
	}
	return list
}

func (g *landedGit) close() {
	if g.cancel != nil {
		g.cancel()
	}
}

// gitRun runs a read-only git command in dir and returns its stdout. GIT_OPTIONAL_LOCKS=0 keeps
// it from refreshing the index, as the server's git poller does.
func gitRun(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.Output()
	return string(out), err
}
