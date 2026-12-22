package landing

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/worktrees"
)

// Defaults for the manifest's landing object.
const (
	defaultHarnessTimeout = 60 * time.Minute
	remote                = "origin"
)

// Values of landing.worktrees.
const (
	worktreesNew       = "new"
	worktreesIsolation = "isolation"
	worktreesInPlace   = "in-place"
)

// config is what the commands read from the manifest and the Operating model.
type config struct {
	branch         string
	squash         bool
	worktrees      string
	shell          string
	harnessTimeout time.Duration
	harness        string
	testDB         *testDB // nil when worktrees share whatever database the tests use
	queue          string // worktrees.QueueBacklog or worktrees.QueueBoard
	knowledgeDir   string // "" when the manifest declares none
	committing     bool
	pushing        bool
}

// queuePaths are the project-relative paths the work queue lives in.
func (c config) queuePaths() []string {
	if c.queue == worktrees.QueueBoard {
		return []string{worktrees.BoardDir + "/"}
	}
	return []string{worktrees.BacklogFile}
}

// isQueuePath: p is the backlog, or lies under the board's folder (whichever queue the
// project uses, so a mid-migration commit of the other kind still counts).
func isQueuePath(p string) bool {
	return p == worktrees.BacklogFile || strings.HasPrefix(p, worktrees.BoardDir+"/")
}

func isBoardPath(p string) bool { return strings.HasPrefix(p, worktrees.BoardDir+"/") }

// configError is a STOP code and its detail.
type configError struct{ code, detail string }

func (e *configError) Error() string { return e.code + " " + e.detail }

// readManifest reads and parses the manifest at root/rel; nil when missing or invalid.
func readManifest(root, rel string) map[string]any {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	var man map[string]any
	if json.Unmarshal(data, &man) != nil {
		return nil
	}
	return man
}

// loadConfig reads the landing object and the authorization answers. needHarness is false
// for commands that never run the harness.
func loadConfig(p Project, root string, needHarness bool) (config, *configError) {
	man := p.Manifest
	if man == nil {
		man = readManifest(root, p.ManifestRel)
	}
	if man == nil {
		return config{}, &configError{"CONFIG_MISSING", p.ManifestRel + " is missing or not valid JSON"}
	}
	c, cerr := parseLanding(man, p.ManifestRel, p.Client)
	if cerr != nil {
		return config{}, cerr
	}
	invalid := func(format string, a ...any) (config, *configError) {
		return config{}, &configError{"CONFIG_INVALID", p.ManifestRel + ": " + fmt.Sprintf(format, a...)}
	}
	if h, ok := man["harness_command"].(string); ok {
		c.harness = strings.TrimSpace(h)
	}
	if needHarness && c.harness == "" {
		return invalid("harness_command is empty; land tests every merge with it")
	}
	c.queue = worktrees.QueueBacklog
	if q, present := man["work_queue"]; present {
		s, _ := q.(string)
		if s != worktrees.QueueBacklog && s != worktrees.QueueBoard {
			return invalid("work_queue must be backlog or agent-kanban")
		}
		c.queue = s
	}
	if d, ok := man["knowledge_dir"].(string); ok && strings.TrimSpace(d) != "" {
		c.knowledgeDir = path.Clean(d)
	}
	if p.Authorization == nil {
		return config{}, &configError{"CONFIG_AUTHORIZATION", "no Operating model reader"}
	}
	for _, label := range []string{"Committing", "Pushing"} {
		auth, denied, where := p.Authorization(label)
		if !auth && !denied {
			if where == "" {
				where = "the Operating model"
			}
			return config{}, &configError{"CONFIG_AUTHORIZATION", label + ": has no answer in " + where + `; record "authorized" or "not authorized" as the user decided`}
		}
		if label == "Committing" {
			c.committing = auth
		} else {
			c.pushing = auth
		}
	}
	return c, nil
}

// parseLanding reads the manifest's landing object: branch, squash, worktrees, shell,
// harness_timeout, and test_db. shell cmd is valid only on Windows, for land and the audit alike: cmd runs
// nowhere else.
func parseLanding(man map[string]any, manifestRel, client string) (config, *configError) {
	var c config
	land, ok := man["landing"].(map[string]any)
	if !ok {
		if _, present := man["landing"]; present {
			return config{}, &configError{"CONFIG_INVALID", manifestRel + ": landing must be an object"}
		}
		return config{}, &configError{"CONFIG_MISSING", manifestRel + " has no landing object (branch, squash, worktrees, shell, harness_timeout)"}
	}
	invalid := func(format string, a ...any) (config, *configError) {
		return config{}, &configError{"CONFIG_INVALID", manifestRel + ": " + fmt.Sprintf(format, a...)}
	}
	b, ok := land["branch"].(string)
	if !ok || strings.TrimSpace(b) == "" {
		return invalid("landing.branch must name the branch work lands on")
	}
	if !validBranchName(b) {
		return invalid("landing.branch %q is not a valid branch name", b)
	}
	c.branch = b
	if v, present := land["squash"]; present {
		s, ok := v.(bool)
		if !ok {
			return invalid("landing.squash must be true or false")
		}
		c.squash = s
	}
	c.worktrees = worktreesNew
	if v, present := land["worktrees"]; present {
		s, _ := v.(string)
		switch s {
		case worktreesNew, worktreesInPlace:
		case worktreesIsolation:
			if client != "claude" {
				return invalid("landing.worktrees isolation is Claude Code's; use new or in-place")
			}
		default:
			return invalid("landing.worktrees must be new, isolation, or in-place")
		}
		c.worktrees = s
	}
	c.shell = "sh"
	if runtime.GOOS == "windows" {
		c.shell = "cmd"
	}
	if v, present := land["shell"]; present {
		s, _ := v.(string)
		if s != "sh" && s != "cmd" {
			return invalid("landing.shell must be sh or cmd")
		}
		if s == "cmd" && runtime.GOOS != "windows" {
			return invalid("landing.shell cmd needs Windows; this machine runs %s, so use sh", runtime.GOOS)
		}
		c.shell = s
	}
	c.harnessTimeout = defaultHarnessTimeout
	if v, present := land["harness_timeout"]; present {
		s, _ := v.(string)
		d, err := time.ParseDuration(s)
		if err != nil || d <= 0 {
			return invalid("landing.harness_timeout must be a duration such as 60m")
		}
		c.harnessTimeout = d
	}
	if v, present := land["test_db"]; present {
		db, err := parseTestDB(v)
		if err != nil {
			return invalid("%v", err)
		}
		c.testDB = db
	}
	return c, nil
}

// validBranchName is a conservative check that keeps a name usable as one argument and one
// ref: what `git check-ref-format --branch` accepts, minus anything that could read as an
// option.
func validBranchName(b string) bool {
	if b == "" || strings.HasPrefix(b, "-") || strings.HasPrefix(b, "/") || strings.HasSuffix(b, "/") ||
		strings.HasSuffix(b, ".lock") || strings.HasSuffix(b, ".") || strings.Contains(b, "..") ||
		strings.Contains(b, "//") || strings.Contains(b, "@{") || b == "@" || b == "HEAD" {
		return false
	}
	for _, r := range b {
		if r <= ' ' || r == 0x7f || strings.ContainsRune("~^:?*[\\", r) {
			return false
		}
	}
	return true
}

// ManifestLanding is the manifest's landing object as the landing commands read it, defaults
// filled in.
type ManifestLanding struct {
	Branch    string
	Squash    bool
	Worktrees string // new, isolation, or in-place
}

// CheckManifestLanding reads man's landing object with the parser the commands use, so the
// audit and `land` never disagree, shell cmd off Windows included. code is
// "" when the object is valid, CONFIG_MISSING when there is none, and CONFIG_INVALID when it
// is not an object or a field is bad; detail says which.
func CheckManifestLanding(man map[string]any, manifestRel, client string) (l ManifestLanding, code, detail string) {
	c, cerr := parseLanding(man, manifestRel, client)
	if cerr != nil {
		return ManifestLanding{}, cerr.code, cerr.detail
	}
	return ManifestLanding{Branch: c.branch, Squash: c.squash, Worktrees: c.worktrees}, "", ""
}
