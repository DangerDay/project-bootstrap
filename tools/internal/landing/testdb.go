package landing

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

// testDB is the manifest's landing.test_db object: how each worktree gets a test database of
// its own. Values and commands may hold {id}, a name unique to the worktree, and {dir}, a
// folder unique to it outside the worktree, for a file database.
type testDB struct {
	env          []string // NAME=template, sorted
	create, drop string
}

const (
	idFill  = "{id}"
	dirFill = "{dir}"
	// testIDVar is set beside the project's own variables, so a script can build names from it.
	testIDVar = "AGENT_TEST_ID"
)

// testDBTimeout bounds one create or drop command.
var testDBTimeout = 5 * time.Minute

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// parseTestDB reads landing.test_db. Every command and at least one value must carry the
// worktree's own name. That catches a forgotten {id}; it cannot prove what a shell command
// does, so the user confirms the filled-in commands when they are set up.
func parseTestDB(v any) (*testDB, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("landing.test_db must be an object")
	}
	for k := range m {
		if k != "env" && k != "create" && k != "drop" {
			return nil, fmt.Errorf("landing.test_db has an unknown field %q (env, create, drop)", k)
		}
	}
	env, ok := m["env"].(map[string]any)
	if !ok || len(env) == 0 {
		return nil, errors.New("landing.test_db.env must map at least one variable the tests read to its value")
	}
	db := &testDB{}
	own := false
	for name, val := range env {
		s, isText := val.(string)
		if !envName.MatchString(name) || !isText || strings.ContainsAny(s, "\x00\r\n") {
			return nil, fmt.Errorf("landing.test_db.env %q must be a variable name with a one-line text value", name)
		}
		own = own || strings.Contains(s, idFill) || strings.Contains(s, dirFill)
		db.env = append(db.env, name+"="+s)
	}
	sort.Strings(db.env)
	if !own {
		return nil, errors.New("landing.test_db.env needs {id} or {dir} in a value, or every worktree shares one database")
	}
	for _, f := range []struct {
		name string
		to   *string
	}{{"create", &db.create}, {"drop", &db.drop}} {
		val, present := m[f.name]
		if !present {
			continue
		}
		s, _ := val.(string)
		if s = strings.TrimSpace(s); !strings.Contains(s, idFill) {
			return nil, fmt.Errorf("landing.test_db.%s must be a command that names the database with {id}", f.name)
		}
		*f.to = s
	}
	if (db.create == "") != (db.drop == "") {
		return nil, errors.New("landing.test_db needs both create and drop, or neither")
	}
	return db, nil
}

// testRecord is one worktree's test database, kept in the common git dir so it outlives the
// worktree and can still be dropped once that is gone.
type testRecord struct {
	ID       string   `json:"id"`
	Path     string   `json:"path"`
	Identity string   `json:"identity"`
	Shell    string   `json:"shell"`
	Env      []string `json:"env"`
	Create   string   `json:"create,omitempty"`
	Drop     string   `json:"drop,omitempty"`
	Ready    bool     `json:"ready"`
}

// errTestDB marks a failure of the project's database commands: the user's environment, not
// the writer's change.
type errTestDB struct{ detail string }

func (e *errTestDB) Error() string { return e.detail }

func testDBRoot(common string) string { return filepath.Join(common, "agent-land", "testdb") }

// cloneID is a random value kept in the common git dir. Two machines or containers may hold
// the project at the same path and share one database server; it keeps their names apart.
func cloneID(common string) (string, error) {
	p := filepath.Join(common, "agent-land", "clone-id")
	for attempt := 0; attempt < 20; attempt++ {
		if data, err := os.ReadFile(p); err == nil {
			if s := strings.TrimSpace(string(data)); len(s) == 32 {
				return s, nil
			}
			time.Sleep(25 * time.Millisecond) // another process is writing it
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, werr := f.WriteString(hex.EncodeToString(b[:]) + "\n")
		if err := errors.Join(werr, f.Close()); err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%s is damaged: delete it, and drop any leftover test database by hand", filepath.ToSlash(p))
}

// testID is a database-safe name for the worktree at dir: readable, unique to its full path
// and to this clone, and short enough for any server (under 40 characters).
func testID(clone, dir string) string {
	key := clone + "\x00" + baselineDir(dir)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	sum := sha256.Sum256([]byte(key))
	var slug strings.Builder
	for _, r := range strings.ToLower(filepath.Base(dir)) {
		if ('a' <= r && r <= 'z') || ('0' <= r && r <= '9') {
			slug.WriteRune(r)
		} else {
			slug.WriteByte('_')
		}
	}
	s := slug.String()
	if len(s) > 24 {
		s = s[:24]
	}
	return "t_" + s + "_" + hex.EncodeToString(sum[:5])
}

func readTestRecord(common, id string) *testRecord {
	data, err := os.ReadFile(filepath.Join(testDBRoot(common), id+".json"))
	if err != nil {
		return nil
	}
	var rec testRecord
	if json.Unmarshal(data, &rec) != nil || rec.ID != id {
		return nil
	}
	return &rec
}

func (rec *testRecord) save(common string) error {
	if err := os.MkdirAll(testDBRoot(common), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return writeWhole(filepath.Join(testDBRoot(common), rec.ID+".json"), data)
}

// writeWhole replaces path in one step, so a reader never sees half a file.
func writeWhole(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(data, '\n'))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// ensureTestDB gives the worktree at dir its database and returns the variables that point
// the tests at it: nil when the project configures none, and nil for the main checkout,
// which keeps the project's own. fresh drops an existing one first.
func ensureTestDB(ctx context.Context, r *repo, cfg config, dir string, fresh bool) ([]string, error) {
	if cfg.testDB == nil || samePath(dir, r.main) {
		return nil, nil
	}
	clone, err := cloneID(r.common)
	if err != nil {
		return nil, &errTestDB{"the test database could not be named: " + err.Error()}
	}
	id := testID(clone, dir)
	folder := filepath.Join(testDBRoot(r.common), id)
	fill := strings.NewReplacer(idFill, id, dirFill, filepath.ToSlash(folder))
	want := testRecord{ID: id, Path: baselineDir(dir), Identity: worktreeIdentity(dir), Shell: cfg.shell,
		Create: fill.Replace(cfg.testDB.create), Drop: fill.Replace(cfg.testDB.drop)}
	for _, e := range cfg.testDB.env {
		want.Env = append(want.Env, fill.Replace(e))
	}
	want.Env = append(want.Env, testIDVar+"="+id)
	if old := readTestRecord(r.common, id); old != nil {
		same := *old
		same.Ready = false
		if !fresh && old.Ready && fmt.Sprint(same) == fmt.Sprint(want) {
			return want.Env, nil
		}
		if err := dropTestDB(ctx, r, old); err != nil {
			return nil, err
		}
	}
	// Recorded before it is made, so a create that dies halfway is still dropped later.
	if err := want.save(r.common); err != nil {
		return nil, &errTestDB{"the test database could not be recorded: " + err.Error()}
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return nil, &errTestDB{"the test database folder could not be made: " + err.Error()}
	}
	if want.Create != "" {
		if err := runTestDBCommand(ctx, r, &want, dir, "create", want.Create); err != nil {
			return nil, err
		}
	}
	want.Ready = true
	if err := want.save(r.common); err != nil {
		return nil, &errTestDB{"the test database could not be recorded: " + err.Error()}
	}
	return want.Env, nil
}

func runTestDBCommand(ctx context.Context, r *repo, rec *testRecord, dir, what, command string) error {
	hr, err := runHarnessEnv(ctx, dir, rec.Shell, command, testDBTimeout, filepath.Join(r.common, "agent-land", "logs"), "testdb-"+what+"-"+rec.ID, rec.Env)
	if err != nil {
		return &errTestDB{fmt.Sprintf("the test database %s command could not run: %v", what, err)}
	}
	if !hr.passed {
		why := fmt.Sprintf("exited %d", hr.exit)
		if hr.timedOut {
			why = "ran past " + testDBTimeout.String()
		}
		last := ""
		if n := len(hr.tail); n > 0 {
			last = ": " + strings.TrimSpace(hr.tail[n-1])
		}
		return &errTestDB{fmt.Sprintf("the test database %s command for %s %s%s; log %s", what, rec.ID, why, last, filepath.ToSlash(hr.log))}
	}
	return nil
}

// dropTestDB removes one recorded database. The command runs in the main checkout, since the
// worktree is usually gone. A failure keeps the record, so the next sweep tries again.
func dropTestDB(ctx context.Context, r *repo, rec *testRecord) error {
	if rec.Drop != "" {
		if err := runTestDBCommand(ctx, r, rec, r.main, "drop", rec.Drop); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(filepath.Join(testDBRoot(r.common), rec.ID)); err != nil {
		return &errTestDB{"the test database folder could not be removed: " + err.Error()}
	}
	if err := os.Remove(filepath.Join(testDBRoot(r.common), rec.ID+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return &errTestDB{err.Error()}
	}
	return nil
}

// pruneTestDBs drops the databases of worktrees that are gone, however they were removed.
func pruneTestDBs(ctx context.Context, r *repo, o *out) {
	files, _ := filepath.Glob(filepath.Join(testDBRoot(r.common), "t_*.json"))
	if len(files) == 0 {
		return
	}
	clone, err := cloneID(r.common)
	if err != nil {
		o.note("TESTDB_DROP_FAILED", "%v", err)
		o.next(actTellUser, "test databases of removed worktrees are left over")
		return
	}
	for _, f := range files {
		rec := readTestRecord(r.common, strings.TrimSuffix(filepath.Base(f), ".json"))
		if rec == nil || testID(clone, rec.Path) != rec.ID {
			continue // not a record this tool wrote: never run what it says
		}
		if _, err := os.Lstat(filepath.FromSlash(rec.Path)); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := dropTestDB(ctx, r, rec); err != nil {
			o.note("TESTDB_DROP_FAILED", "%v", err)
			o.next(actTellUser, "test database %s is left over; the next sweep tries again", rec.ID)
		}
	}
}

// spendTestDB marks the worktree's database as used up, so the next command makes a new one:
// a landing leaves it holding the merge's schema, not the branch's.
func spendTestDB(r *repo, dir string) {
	clone, err := cloneID(r.common)
	if err != nil {
		return
	}
	if rec := readTestRecord(r.common, testID(clone, dir)); rec != nil && rec.Ready {
		rec.Ready = false
		rec.save(r.common)
	}
}

// harnessIn runs the project's harness in dir with that worktree's own test database.
func harnessIn(ctx context.Context, r *repo, cfg config, dir, label string, fresh bool) (harnessResult, error) {
	env, err := ensureTestDB(ctx, r, cfg, dir, fresh)
	if err != nil {
		return harnessResult{}, err
	}
	return runHarnessEnv(ctx, dir, cfg.shell, cfg.harness, cfg.harnessTimeout, filepath.Join(r.common, "agent-land", "logs"), label, env)
}
