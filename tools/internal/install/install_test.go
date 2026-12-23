package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// fixture mirrors the Python test's setUp: one valid bundle under a temp root and
// a destination whose path contains spaces.
type fixture struct {
	root   string
	source string
	dest   string
	repo   string
	out    *bytes.Buffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := canonicalTempDir(t)
	source := filepath.Join(root, "source", "example")
	mustWrite(t, filepath.Join(source, "SKILL.md"), "---\nname: example\ndescription: Example skill\n---\nExample\n")
	mustWrite(t, filepath.Join(source, "scripts", "check.py"), "print('caf\u00e9')\n")
	mustWrite(t, filepath.Join(source, ".resource"), "hidden resource")
	return &fixture{
		root:   root,
		source: source,
		dest:   filepath.Join(root, "project with spaces", ".agents", "skills"),
		repo:   repoDir(t),
		out:    &bytes.Buffer{},
	}
}

func (f *fixture) bundles() map[string]Bundle {
	return map[string]Bundle{"example": {Source: f.source}}
}

func (f *fixture) install(t *testing.T, bundles map[string]Bundle, dest string, dryRun, overwrite bool) error {
	t.Helper()
	return Install(f.repo, bundles, dest, dryRun, overwrite, f.out)
}

func (f *fixture) mustInstall(t *testing.T, dryRun, overwrite bool) {
	t.Helper()
	if err := f.install(t, f.bundles(), f.dest, dryRun, overwrite); err != nil {
		t.Fatalf("install failed: %v", err)
	}
}

// canonicalTempDir resolves t.TempDir so path comparisons are not tripped by
// symlinked or short-named temp locations.
func canonicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	return dir
}

// repoDir locates the real repository from the package directory. Tests only ever
// read from it; every install target lives under a temp directory.
func repoDir(t *testing.T) string {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo: %v", err)
	}
	if repo, err = filepath.EvalSymlinks(repo); err != nil {
		t.Fatalf("resolve repo: %v", err)
	}
	if !isRepo(repo) {
		t.Fatalf("%s does not hold claude/skills.json and codex/skills.json", repo)
	}
	return repo
}

// fakeRepo writes a minimal repository at root: both profiles list the given
// bundle paths (relative, base name = skill name), each with a valid SKILL.md.
func fakeRepo(t *testing.T, root string, bundles ...string) {
	t.Helper()
	for _, rel := range bundles {
		name := filepath.Base(rel)
		mustWrite(t, filepath.Join(root, filepath.FromSlash(rel), "SKILL.md"),
			fmt.Sprintf("---\nname: %s\ndescription: %s skill\n---\n%s source\n", name, name, name))
	}
	writeProfile(t, root, "claude", bundles)
	writeProfile(t, root, "codex", bundles)
}

func mustLoad(t *testing.T, repo, agent string, selected ...string) map[string]Bundle {
	t.Helper()
	bundles, err := LoadProfile(repo, agent, selected)
	if err != nil {
		t.Fatalf("load %s profile: %v", agent, err)
	}
	return bundles
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o777); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(content)
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info
}

func mustDigest(t *testing.T, root string) map[string]string {
	t.Helper()
	sums, err := Digest(root)
	if err != nil {
		t.Fatalf("digest %s: %v", root, err)
	}
	return sums
}

func assertSameDigest(t *testing.T, source, installed string) {
	t.Helper()
	if want, got := mustDigest(t, source), mustDigest(t, installed); !reflect.DeepEqual(want, got) {
		t.Errorf("digest mismatch for %s:\n want %v\n got  %v", installed, want, got)
	}
}

func assertErrorContains(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error containing %q, got nil", want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("expected error containing %q, got %q", want, err.Error())
	}
}

func assertStopped(t *testing.T, err error, wantStatus string) {
	t.Helper()
	var stopped *stoppedError
	if !errors.As(err, &stopped) {
		t.Fatalf("expected a stoppedError, got %T: %v", err, err)
	}
	if !strings.Contains(stopped.Status(), wantStatus) {
		t.Errorf("status = %q, want it to contain %q", stopped.Status(), wantStatus)
	}
}

// dirNames lists the directory entries of dir that start with prefix.
func dirNames(t *testing.T, dir, prefix string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			names = append(names, entry.Name())
		}
	}
	return names
}

// assertNoLeftovers checks that neither staging nor incoming directories remain.
func assertNoLeftovers(t *testing.T, dest string) {
	t.Helper()
	if stale := dirNames(t, filepath.Dir(dest), stagePrefix); len(stale) > 0 {
		t.Errorf("staging directories left beside the destination: %v", stale)
	}
	if stale := dirNames(t, dest, incomingPrefix); len(stale) > 0 {
		t.Errorf("incoming directories left inside the destination: %v", stale)
	}
}

// backupsOf lists <dest>-backups/*/<name> directories.
func backupsOf(t *testing.T, dest, name string) []string {
	t.Helper()
	backupRoot := filepath.Join(filepath.Dir(dest), filepath.Base(dest)+backupsSuffix)
	var found []string
	for _, holder := range dirNames(t, backupRoot, "") {
		if candidate := filepath.Join(backupRoot, holder, name); exists(candidate) {
			found = append(found, candidate)
		}
	}
	return found
}

// withRenameHook replaces the package rename for the rest of the test.
func withRenameHook(t *testing.T, hook func(oldPath, newPath string) error) {
	t.Helper()
	previous := rename
	rename = hook
	t.Cleanup(func() { rename = previous })
}

// failingRename fails renames matching fail (on top of performing the others).
func failingRename(fail func(oldPath, newPath string) bool) func(string, string) error {
	return func(oldPath, newPath string) error {
		if fail(oldPath, newPath) {
			return errors.New("simulated rename failure")
		}
		return os.Rename(oldPath, newPath)
	}
}

// makeLink creates a directory alias that EvalSymlinks does not have to resolve
// for the identity check to matter: a junction on Windows, a symlink elsewhere.
func makeLink(t *testing.T, link, target string) {
	t.Helper()
	var err error
	if runtime.GOOS == "windows" {
		out, runErr := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
		if runErr != nil {
			err = fmt.Errorf("%v: %s", runErr, out)
		}
	} else {
		err = os.Symlink(target, link)
	}
	if err != nil {
		t.Skipf("cannot create a directory link here: %v", err)
	}
}

func writeProfile(t *testing.T, root, agent string, skills []string) {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{"skills": skills})
	if err != nil {
		t.Fatalf("encode profile: %v", err)
	}
	mustWrite(t, filepath.Join(root, agent, "skills.json"), string(encoded))
}

func TestInstallCompleteBundleAndIdempotent(t *testing.T) {
	f := newFixture(t)
	f.mustInstall(t, false, false)
	installed := filepath.Join(f.dest, "example")
	assertSameDigest(t, f.source, installed)

	fileBefore := mustStat(t, filepath.Join(installed, "SKILL.md"))
	dirBefore := mustStat(t, installed)
	f.mustInstall(t, false, false)
	if !os.SameFile(fileBefore, mustStat(t, filepath.Join(installed, "SKILL.md"))) {
		t.Error("second install recreated SKILL.md instead of skipping")
	}
	if !os.SameFile(dirBefore, mustStat(t, installed)) {
		t.Error("second install recreated the bundle directory instead of skipping")
	}
	if !strings.Contains(f.out.String(), "SKIP") {
		t.Errorf("expected SKIP in output, got %q", f.out.String())
	}
	assertNoLeftovers(t, f.dest)
}

func TestInstallPreservesSourceModificationTimes(t *testing.T) {
	f := newFixture(t)
	f.mustInstall(t, false, false)
	for _, rel := range []string{"SKILL.md", filepath.Join("scripts", "check.py"), ".resource"} {
		want := mustStat(t, filepath.Join(f.source, rel))
		got := mustStat(t, filepath.Join(f.dest, "example", rel))
		if !want.ModTime().Equal(got.ModTime()) {
			t.Errorf("%s: mtime %v copied as %v", rel, want.ModTime(), got.ModTime())
		}
	}
}

func TestDryRunCreatesNothing(t *testing.T) {
	f := newFixture(t)
	f.mustInstall(t, true, false)
	if exists(filepath.Dir(f.dest)) {
		t.Errorf("dry run created %s", filepath.Dir(f.dest))
	}
	if !strings.HasPrefix(f.out.String(), "DRY-RUN INSTALL ") {
		t.Errorf("expected a DRY-RUN INSTALL line, got %q", f.out.String())
	}
}

func TestVerifyStagesBundlesAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	var out bytes.Buffer
	if err := Verify(f.bundles(), &out); err != nil {
		t.Fatalf("verify failed: %v\n%s", err, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "INSTALL VERIFY: PASS") {
		t.Fatalf("expected PASS, got:\n%s", got)
	}
	if !strings.Contains(got, "VERIFY example: 3 files") {
		t.Fatalf("expected the 3-file bundle line, got:\n%s", got)
	}
	if exists(filepath.Dir(f.dest)) {
		t.Errorf("verify wrote near the destination %s", filepath.Dir(f.dest))
	}
}

func TestVerifyReportsAMissingSource(t *testing.T) {
	f := newFixture(t)
	bundles := map[string]Bundle{"example": {Source: filepath.Join(f.root, "does-not-exist")}}
	var out bytes.Buffer
	if err := Verify(bundles, &out); err == nil {
		t.Fatalf("expected failure for a missing source, got PASS:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "INSTALL VERIFY: FAIL") {
		t.Fatalf("expected a FAIL verdict, got:\n%s", out.String())
	}
}

func TestConflictPreflightPreventsPartialInstall(t *testing.T) {
	f := newFixture(t)
	existing := filepath.Join(f.dest, "example")
	mustWrite(t, filepath.Join(existing, "SKILL.md"), "local work")
	other := filepath.Join(f.root, "second")
	mustWrite(t, filepath.Join(other, "SKILL.md"), "another source")

	err := f.install(t, map[string]Bundle{"second": {Source: other}, "example": {Source: f.source}}, f.dest, false, false)
	assertErrorContains(t, err, "Local contents differ")
	if exists(filepath.Join(f.dest, "second")) {
		t.Error("second bundle was installed despite the conflict")
	}
	if got := mustRead(t, filepath.Join(existing, "SKILL.md")); got != "local work" {
		t.Errorf("local work was replaced: %q", got)
	}
}

func TestOverwriteBacksUpWholeBundleAndRemovesStaleFiles(t *testing.T) {
	f := newFixture(t)
	f.mustInstall(t, false, false)
	installed := filepath.Join(f.dest, "example")
	mustWrite(t, filepath.Join(installed, "obsolete.txt"), "preserve me")
	mustWrite(t, filepath.Join(installed, "SKILL.md"), "local edit")

	f.mustInstall(t, false, true)
	assertSameDigest(t, f.source, installed)
	if exists(filepath.Join(installed, "obsolete.txt")) {
		t.Error("stale file survived the replacement")
	}
	backups := backupsOf(t, f.dest, "example")
	if len(backups) != 1 {
		t.Fatalf("expected exactly one backup, found %v", backups)
	}
	if got := mustRead(t, filepath.Join(backups[0], "SKILL.md")); got != "local edit" {
		t.Errorf("backup SKILL.md = %q", got)
	}
	if got := mustRead(t, filepath.Join(backups[0], "obsolete.txt")); got != "preserve me" {
		t.Errorf("backup obsolete.txt = %q", got)
	}
	if !strings.Contains(f.out.String(), "BACKUP "+backups[0]) {
		t.Errorf("expected BACKUP line for %s, got %q", backups[0], f.out.String())
	}
	if !strings.Contains(f.out.String(), "REPLACE ") {
		t.Errorf("expected REPLACE line, got %q", f.out.String())
	}
	assertNoLeftovers(t, f.dest)
}

func TestSourceOverlapRejected(t *testing.T) {
	f := newFixture(t)
	for _, destination := range []string{filepath.Dir(f.source), filepath.Join(f.source, "nested")} {
		t.Run(destination, func(t *testing.T) {
			err := f.install(t, f.bundles(), destination, false, true)
			assertErrorContains(t, err, "overlaps")
		})
	}
}

func TestDestinationInsideRepositoryRejected(t *testing.T) {
	repo := filepath.Join(canonicalTempDir(t), "repo")
	fakeRepo(t, repo, "alpha")
	bundles := mustLoad(t, repo, "codex")
	for _, dest := range []string{
		filepath.Join(repo, "tools", "skills"),
		filepath.Join(repo, ".agents", "skills"),
		filepath.Join(repo, "brand-new"),
	} {
		t.Run(dest, func(t *testing.T) {
			err := Install(repo, bundles, dest, true, true, &bytes.Buffer{})
			assertErrorContains(t, err, "overlaps")
		})
	}
}

func TestUnknownSkillRejected(t *testing.T) {
	_, err := LoadProfile(repoDir(t), "codex", []string{"typo"})
	assertErrorContains(t, err, "not in codex profile")
}

func TestClientFilesCannotBeOverwritten(t *testing.T) {
	// A copy of the shared skill and one client's files, so a regression can only ever
	// rewrite a temp directory and never the developer's checkout.
	root := filepath.Join(canonicalTempDir(t), "repo")
	fakeRepo(t, root, "example")
	mustWrite(t, filepath.Join(root, "codex", "example", "references", "own.md"), "codex\n")
	err := Install(root, mustLoad(t, root, "claude"), filepath.Join(root, "codex"), false, true, &bytes.Buffer{})
	assertErrorContains(t, err, "overlaps")
	if got := mustRead(t, filepath.Join(root, "codex", "example", "references", "own.md")); got != "codex\n" {
		t.Error("the codex files were rewritten")
	}
}

// Each client gets the shared files plus its own, and never the other client's.
func TestClientFilesAreLayered(t *testing.T) {
	root := filepath.Join(canonicalTempDir(t), "repo")
	fakeRepo(t, root, "example")
	for _, agent := range []string{"claude", "codex"} {
		mustWrite(t, filepath.Join(root, agent, "example", "references", agent+".md"), agent)
	}
	for _, agent := range []string{"claude", "codex"} {
		dest := filepath.Join(filepath.Dir(root), agent, "skills")
		if err := Install(root, mustLoad(t, root, agent), dest, false, false, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if got := sortedKeys(mustDigest(t, filepath.Join(dest, "example"))); !reflect.DeepEqual(got, []string{"SKILL.md", "references/" + agent + ".md"}) {
			t.Errorf("%s installed %v", agent, got)
		}
	}
}

func TestClientFileAlsoInSharedSkillRejected(t *testing.T) {
	root := filepath.Join(canonicalTempDir(t), "repo")
	fakeRepo(t, root, "example")
	mustWrite(t, filepath.Join(root, "codex", "example", "SKILL.md"), "other")
	dest := filepath.Join(filepath.Dir(root), "out", "skills")
	err := Install(root, mustLoad(t, root, "codex"), dest, false, false, &bytes.Buffer{})
	assertErrorContains(t, err, "also exists in the shared skill")
	if exists(dest) {
		t.Error("a refused install wrote files")
	}
}

func TestDuplicateProfileRejected(t *testing.T) {
	f := newFixture(t)
	writeProfile(t, f.root, "codex", []string{"source/example", "source/example"})
	_, err := LoadProfile(f.root, "codex", nil)
	assertErrorContains(t, err, "Duplicate skill")
}

func TestSourceTraversalRejected(t *testing.T) {
	f := newFixture(t)
	writeProfile(t, f.root, "codex", []string{"../outside"})
	_, err := LoadProfile(f.root, "codex", nil)
	assertErrorContains(t, err, "escapes repository")
}

func TestProfileShapeAndSourcePathValidation(t *testing.T) {
	cases := []struct {
		name    string
		profile string
		want    string
	}{
		{"empty list", `{"skills": []}`, "Profile must contain a non-empty skills list"},
		{"not an object", `["source/example"]`, "Profile must contain a non-empty skills list"},
		{"skills not a list", `{"skills": "source/example"}`, "Profile must contain a non-empty skills list"},
		{"absolute path", `{"skills": [ABS]}`, "Invalid source path: "},
		{"rooted drive-less path", `{"skills": ["/tmp/example"]}`, rootedPathError()},
		{"non-string entry", `{"skills": [42]}`, "Invalid source path: 42"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := canonicalTempDir(t)
			encodedRoot, err := json.Marshal(filepath.Join(root, "elsewhere"))
			if err != nil {
				t.Fatal(err)
			}
			profile := strings.ReplaceAll(tc.profile, "ABS", string(encodedRoot))
			mustWrite(t, filepath.Join(root, "codex", "skills.json"), profile)
			_, err = LoadProfile(root, "codex", nil)
			assertErrorContains(t, err, tc.want)
		})
	}
}

// rootedPathError is what pathlib makes of "/tmp/example": absolute (rejected
// outright) on POSIX, root-replaced and therefore escaping the repo on Windows.
func rootedPathError() string {
	if filepath.IsAbs("/tmp/example") {
		return "Invalid source path: '/tmp/example'"
	}
	return "Source escapes repository: /tmp/example"
}

func TestSkillFrontmatterValidation(t *testing.T) {
	longName := strings.Repeat("a", maxSkillNameLength+1)
	const invalid = "Invalid skill name or frontmatter"
	cases := []struct {
		name    string
		folder  string
		content string
		want    string
	}{
		{"valid LF", "example", "---\nname: example\ndescription: Example skill\n---\nBody\n", ""},
		{"valid CRLF", "example", "---\r\nname: example\r\ndescription: Example skill\r\nlicense: MIT\r\n---\r\nBody\r\n", ""},
		{"valid CRLF with trailing tab", "example", "---\r\nname:\texample\t\r\ndescription: Example\r\n---\r\n", ""},
		{"valid without trailing newline", "example", "---\nname: example\ndescription: Example\n---", ""},
		{"BOM", "example", "\ufeff---\nname: example\ndescription: Example\n---\n", "SKILL.md must be UTF-8 without BOM"},
		{"no frontmatter", "example", "# Example\n", invalid},
		{"name mismatch", "example", "---\nname: other\ndescription: Example\n---\n", invalid},
		{"uppercase name", "example", "---\nname: Example\ndescription: Example\n---\n", invalid},
		{"name on next line", "example", "---\nname:\n  example\ndescription: Example\n---\n", invalid},
		{"missing description", "example", "---\nname: example\n---\n", invalid},
		{"empty description", "example", "---\nname: example\ndescription:\n---\n", invalid},
		{"empty description CRLF", "example", "---\r\nname: example\r\ndescription:\r\n---\r\n", invalid},
		{"description on next line", "example", "---\nname: example\ndescription:\n  Example\n---\n", invalid},
		{"name too long", longName, "---\nname: " + longName + "\ndescription: Example\n---\n", invalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := canonicalTempDir(t)
			source := filepath.Join(root, "source", tc.folder)
			mustWrite(t, filepath.Join(source, "SKILL.md"), tc.content)
			writeProfile(t, root, "claude", []string{"source/" + tc.folder})
			bundles, err := LoadProfile(root, "claude", nil)
			if tc.want != "" {
				assertErrorContains(t, err, tc.want)
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := bundles[tc.folder].Source; !samePath(got, source) {
				t.Errorf("bundle path = %q, want %q", got, source)
			}
		})
	}
}

func TestBundleFilesSkipsIgnoredEntries(t *testing.T) {
	f := newFixture(t)
	for _, rel := range []string{
		".git/config", "__pycache__/check.cpython-312.pyc", "node_modules/dep/index.js",
		".venv/bin/python", "scripts/stale.pyc", "docs/guide.md",
	} {
		mustWrite(t, filepath.Join(f.source, filepath.FromSlash(rel)), "x")
	}
	files, err := BundleFiles(f.source)
	if err != nil {
		t.Fatalf("BundleFiles: %v", err)
	}
	got := sortedKeys(files)
	want := []string{".resource", "SKILL.md", "docs/guide.md", "scripts/check.py"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("bundle files = %v, want %v", got, want)
	}
	for rel, abs := range files {
		if !filepath.IsAbs(abs) {
			t.Errorf("%s maps to a relative path %q", rel, abs)
		}
	}
}

func TestTargetThatIsAFileRejected(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.dest, "example"), "a file, not a bundle")
	err := f.install(t, f.bundles(), f.dest, false, true)
	assertErrorContains(t, err, "Destination is not a directory")
}

func TestDestinationThatIsAFileRejectedEvenInDryRun(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, f.dest, "a file where the skills root should be")
	for _, dryRun := range []bool{true, false} {
		err := f.install(t, f.bundles(), f.dest, dryRun, true)
		assertErrorContains(t, err, "Destination is not a directory")
	}
	if got := mustRead(t, f.dest); !strings.HasPrefix(got, "a file") {
		t.Error("the file at the destination path was altered")
	}
}

func TestFilesystemRootDestinationRejected(t *testing.T) {
	f := newFixture(t)
	rootDest := filepath.VolumeName(f.root) + string(filepath.Separator)
	err := f.install(t, f.bundles(), rootDest, true, false)
	assertErrorContains(t, err, "Destination must be a directory inside a parent, not a filesystem root")
}

func TestDestinationRoutesProjectUserAndDest(t *testing.T) {
	root := canonicalTempDir(t)
	emptyEnv := func(string) string { return "" }
	configured := func(key string) string {
		if key == "CLAUDE_CONFIG_DIR" {
			return filepath.Join(root, "custom-claude")
		}
		return ""
	}
	cases := []struct {
		name    string
		agent   string
		project string
		user    bool
		dest    string
		env     func(string) string
		want    string
	}{
		{"claude project", "claude", root, false, "", emptyEnv, filepath.Join(root, ".claude", "skills")},
		{"codex project", "codex", root, false, "", emptyEnv, filepath.Join(root, ".agents", "skills")},
		{"claude user", "claude", "", true, "", emptyEnv, filepath.Join(root, ".claude", "skills")},
		{"codex user", "codex", "", true, "", emptyEnv, filepath.Join(root, ".agents", "skills")},
		{"claude user with config dir", "claude", "", true, "", configured, filepath.Join(root, "custom-claude", "skills")},
		{"codex user ignores config dir", "codex", "", true, "", configured, filepath.Join(root, ".agents", "skills")},
		{"explicit dest", "codex", "", false, filepath.Join(root, "staging"), configured, filepath.Join(root, "staging")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Destination(tc.agent, tc.project, tc.user, tc.dest, tc.env, root)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("Destination = %q, want %q", got, tc.want)
			}
		})
	}
	if _, err := Destination("claude", "", false, "", emptyEnv, root); err == nil {
		t.Error("expected an error when no scope is chosen")
	}
	if _, err := Destination("gemini", root, false, "", emptyEnv, root); err == nil {
		t.Error("expected an error for an unknown agent")
	}
}

func TestProfilesInstallCorrectVariantsAndAllResources(t *testing.T) {
	repo := repoDir(t)
	root := canonicalTempDir(t)
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			bundles := mustLoad(t, repo, agent)
			want := []string{"agent-kanban", "project-bootstrap"}
			if got := sortedKeys(bundles); !reflect.DeepEqual(got, want) {
				t.Errorf("public profile bundles = %v, want %v", got, want)
			}
			if got := bundles["agent-kanban"].Source; !samePath(got, filepath.Join(repo, "agent-kanban")) {
				t.Errorf("agent-kanban = %q", got)
			}
			got := bundles["project-bootstrap"]
			if !samePath(got.Source, filepath.Join(repo, "project-bootstrap")) || !samePath(got.Overlay, filepath.Join(repo, agent, "project-bootstrap")) {
				t.Errorf("project-bootstrap = %+v", got)
			}
			destination := filepath.Join(root, agent, "skills")
			if err := Install(repo, bundles, destination, false, false, &bytes.Buffer{}); err != nil {
				t.Fatalf("install: %v", err)
			}
			for name, bundle := range bundles {
				want, err := bundle.Digest()
				if err != nil {
					t.Fatal(err)
				}
				if got := mustDigest(t, filepath.Join(destination, name)); !reflect.DeepEqual(want, got) {
					t.Errorf("%s installed differently from its sources", name)
				}
			}
			for _, unexpected := range []string{"_marketplace", "understand"} {
				if exists(filepath.Join(destination, unexpected)) {
					t.Errorf("%s was installed", unexpected)
				}
			}
			assertNoLeftovers(t, destination)
		})
	}
}

// The skill here has no binaries: with the real ones, Main would download what a fresh clone lacks.
func TestMainReportsErrorsAndExitCodes(t *testing.T) {
	root := canonicalTempDir(t)
	repo := filepath.Join(root, "repo")
	fakeRepo(t, repo, "agent-kanban")
	dest := filepath.Join(root, "skills")

	var stdout, stderr bytes.Buffer
	code := Main([]string{"--agent", "codex", "--dest", dest, "--skill", "typo", "--repo", repo}, &stdout, &stderr)
	if code != 1 {
		t.Errorf("unknown skill: exit %d, want 1 (stderr %q)", code, stderr.String())
	}
	if !strings.HasPrefix(stderr.String(), "install-skills: Skills not in codex profile: typo") {
		t.Errorf("stderr = %q", stderr.String())
	}
	if exists(dest) {
		t.Error("a refused install created the destination")
	}

	stderr.Reset()
	notARepo := filepath.Join(root, "not-a-repo")
	mustMkdir(t, notARepo)
	if code := Main([]string{"--agent", "claude", "--dest", dest, "--repo", notARepo}, &stdout, &stderr); code != 1 {
		t.Errorf("--repo without profiles: exit %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "install-skills: cannot locate the agent-skills repository") {
		t.Errorf("--repo without profiles: stderr = %q", stderr.String())
	}

	usageCases := map[string][]string{
		"missing agent":    {"--dest", dest},
		"bad agent":        {"--agent", "gemini", "--dest", dest},
		"no scope":         {"--agent", "claude"},
		"two scopes":       {"--agent", "claude", "--dest", dest, "--user"},
		"unknown flag":     {"--agent", "claude", "--dest", dest, "--bogus"},
		"stray positional": {"--agent", "claude", "--dest", dest, "extra"},
		"empty skill":      {"--agent", "claude", "--dest", dest, "--skill", ""},
		"blank skill":      {"--agent", "claude", "--dest", dest, "--skill", "  "},
	}
	for name, args := range usageCases {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Main(args, &stdout, &stderr); code != 2 {
				t.Errorf("exit %d, want 2 (stderr %q)", code, stderr.String())
			}
		})
	}

	stdout.Reset()
	stderr.Reset()
	code = Main([]string{"--agent", "claude", "--dest", dest, "--skill", "agent-kanban", "--dry-run", "--repo", repo}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("dry run: exit %d, stderr %q", code, stderr.String())
	}
	if !strings.HasPrefix(stdout.String(), "DRY-RUN INSTALL ") || !strings.Contains(stdout.String(), " -> "+filepath.Join(dest, "agent-kanban")) {
		t.Errorf("dry run stdout = %q", stdout.String())
	}
	if exists(dest) {
		t.Error("dry run created the destination")
	}

	stdout.Reset()
	code = Main([]string{"--agent", "claude", "--dest", dest, "--skill", "agent-kanban", "--repo", repo}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("install: exit %d, stderr %q", code, stderr.String())
	}
	assertSameDigest(t, filepath.Join(repo, "agent-kanban"), filepath.Join(dest, "agent-kanban"))
}

func TestFindRepoFromWorkingDirectory(t *testing.T) {
	repo, err := FindRepo()
	if err != nil {
		t.Fatalf("FindRepo: %v", err)
	}
	if want := repoDir(t); !samePath(repo, want) {
		t.Errorf("FindRepo = %q, want %q", repo, want)
	}
	if _, ok := findRepoFrom(canonicalTempDir(t)); ok {
		t.Error("an empty temp dir should not be treated as the repository")
	}
}

func TestSortedKeysIsDeterministic(t *testing.T) {
	got := sortedKeys(map[string]string{"b": "", "a": "", "c": ""})
	want := []string{"a", "b", "c"}
	if !sort.StringsAreSorted(got) || !reflect.DeepEqual(got, want) {
		t.Errorf("sortedKeys = %v, want %v", got, want)
	}
}

func TestPathIdentityAndOverlapThroughLink(t *testing.T) {
	root := canonicalTempDir(t)
	real := filepath.Join(root, "real")
	beta := filepath.Join(real, "skills", "beta")
	mustMkdir(t, beta)
	mustMkdir(t, filepath.Join(root, "other"))
	alias := filepath.Join(root, "alias")
	makeLink(t, alias, real)

	if id := pathIdentity(beta); !id.exact || len(id.chain) == 0 {
		t.Fatalf("existing path: exact=%v chain=%d", id.exact, len(id.chain))
	}
	if id := pathIdentity(filepath.Join(beta, "new", "deeper")); id.exact || len(id.chain) == 0 {
		t.Fatalf("missing path: exact=%v chain=%d", id.exact, len(id.chain))
	}
	betaID := pathIdentity(beta)
	cases := []struct {
		name string
		path string
		want bool
	}{
		{"same directory via alias", filepath.Join(alias, "skills", "beta"), true},
		{"new child via alias", filepath.Join(alias, "skills", "beta", "new", "x"), true},
		{"ancestor via alias", alias, true},
		{"sibling directory", filepath.Join(root, "other"), false},
		{"new sibling under shared ancestor", filepath.Join(root, "missing", "x"), false},
		{"new child of alias sibling", filepath.Join(alias, "skills", "gamma"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := overlapsIdentity(pathIdentity(tc.path), betaID); got != tc.want {
				t.Errorf("overlapsIdentity(%s, beta) = %v, want %v", tc.path, got, tc.want)
			}
			if got := overlapsIdentity(betaID, pathIdentity(tc.path)); got != tc.want {
				t.Errorf("overlapsIdentity(beta, %s) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

// substAlias maps target to the first free drive letter via subst and returns
// the letter (e.g. "Q:"); the mapping is removed when the test ends. A letter in
// use (including a disconnected network drive) makes subst fail fast, so trying
// each letter is more reliable than probing with Stat.
func substAlias(t *testing.T, target string) string {
	t.Helper()
	var lastErr string
	for letter := 'Z'; letter >= 'H'; letter-- {
		drive := string(letter) + ":"
		out, err := exec.Command("cmd", "/c", "subst", drive, target).CombinedOutput()
		if err == nil {
			t.Cleanup(func() { _ = exec.Command("cmd", "/c", "subst", drive, "/D").Run() })
			return drive
		}
		lastErr = fmt.Sprintf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	t.Skipf("subst unavailable on every candidate letter (last: %s)", lastErr)
	return ""
}

func TestSubstAliasOfRepositoryIsRefused(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("subst drive aliases are Windows-only")
	}
	root := canonicalTempDir(t)
	repo := filepath.Join(root, "repo")
	fakeRepo(t, repo, "skills/beta") // nested, so the aliased destination is not a drive root
	letter := substAlias(t, repo)
	aliasSkills := letter + `\skills`
	sourceFile := filepath.Join(repo, "skills", "beta", "SKILL.md")
	before := mustRead(t, sourceFile)

	realBundles := mustLoad(t, repo, "codex")
	aliasBundles := mustLoad(t, letter+`\`, "codex")
	cases := []struct {
		name      string
		repo      string
		bundles   map[string]Bundle
		dest      string
		dryRun    bool
		overwrite bool
	}{
		{"alias destination with overwrite", repo, realBundles, aliasSkills, false, true},
		{"alias destination without overwrite", repo, realBundles, aliasSkills, false, false},
		{"alias destination dry run", repo, realBundles, aliasSkills, true, false},
		{"alias repository, real destination", letter + `\`, aliasBundles, filepath.Join(repo, "skills"), false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := Install(tc.repo, tc.bundles, tc.dest, tc.dryRun, tc.overwrite, &out)
			assertErrorContains(t, err, "overlaps")
			if strings.Contains(out.String(), "SKIP") || strings.Contains(out.String(), "REPLACE") {
				t.Errorf("plan was printed for an aliased source: %q", out.String())
			}
		})
	}
	if got := mustRead(t, sourceFile); got != before {
		t.Fatal("the repository source bundle was modified through the alias")
	}
}

func TestStaleStagingDirectoriesAreCleaned(t *testing.T) {
	f := newFixture(t)
	parent := filepath.Dir(f.dest)
	staleStage := filepath.Join(parent, stagePrefix+"old")
	staleIncoming := filepath.Join(f.dest, incomingPrefix+"old")
	keepDir := filepath.Join(f.dest, ".keep-me")
	keepFile := filepath.Join(parent, stagePrefix+"file")
	mustWrite(t, filepath.Join(staleStage, "example", "junk.txt"), "junk")
	mustWrite(t, filepath.Join(staleIncoming, "example", "junk.txt"), "junk")
	mustMkdir(t, keepDir)
	mustWrite(t, keepFile, "not a directory")

	f.mustInstall(t, true, false)
	if !exists(staleStage) || !exists(staleIncoming) {
		t.Fatal("dry run removed staging leftovers")
	}
	f.mustInstall(t, false, false)
	for _, gone := range []string{staleStage, staleIncoming} {
		if exists(gone) {
			t.Errorf("%s was not cleaned up", gone)
		}
		if !strings.Contains(f.out.String(), "CLEANUP "+gone) {
			t.Errorf("expected CLEANUP line for %s, got %q", gone, f.out.String())
		}
	}
	for _, kept := range []string{keepDir, keepFile} {
		if !exists(kept) {
			t.Errorf("%s should not have been removed", kept)
		}
	}
	assertSameDigest(t, f.source, filepath.Join(f.dest, "example"))
}

func TestFailedFinalRenameRestoresOldBundle(t *testing.T) {
	f := newFixture(t)
	f.mustInstall(t, false, false)
	installed := filepath.Join(f.dest, "example")
	mustWrite(t, filepath.Join(installed, "SKILL.md"), "local edit")
	withRenameHook(t, failingRename(func(oldPath, newPath string) bool {
		return strings.Contains(oldPath, incomingPrefix) && samePath(newPath, installed)
	}))

	err := f.install(t, f.bundles(), f.dest, false, true)
	assertErrorContains(t, err, "simulated rename failure")
	assertStopped(t, err, "stopped after 0 of 1 bundles; example was not changed")
	if got := mustRead(t, filepath.Join(installed, "SKILL.md")); got != "local edit" {
		t.Errorf("old bundle not restored: SKILL.md = %q", got)
	}
	if backups := backupsOf(t, f.dest, "example"); len(backups) != 0 {
		t.Errorf("backup left behind after a successful restore: %v", backups)
	}
	if holders := dirNames(t, filepath.Join(filepath.Dir(f.dest), "skills-backups"), ""); len(holders) != 0 {
		t.Errorf("empty backup holders left behind: %v", holders)
	}
	assertNoLeftovers(t, f.dest)
}

func TestFailedRestoreIsReportedWithBackupLocation(t *testing.T) {
	f := newFixture(t)
	f.mustInstall(t, false, false)
	installed := filepath.Join(f.dest, "example")
	mustWrite(t, filepath.Join(installed, "SKILL.md"), "local edit")
	withRenameHook(t, failingRename(func(_, newPath string) bool { return samePath(newPath, installed) }))

	err := f.install(t, f.bundles(), f.dest, false, true)
	assertStopped(t, err, "could not be restored, its previous contents are at")
	backups := backupsOf(t, f.dest, "example")
	if len(backups) != 1 {
		t.Fatalf("expected the backup to be kept, found %v", backups)
	}
	if got := mustRead(t, filepath.Join(backups[0], "SKILL.md")); got != "local edit" {
		t.Errorf("backup SKILL.md = %q", got)
	}
	var stopped *stoppedError
	if errors.As(err, &stopped) && !samePath(stopped.Backup, backups[0]) {
		t.Errorf("reported backup %q, actual %q", stopped.Backup, backups[0])
	}
	assertNoLeftovers(t, f.dest)
}

func TestIncomingRenameFailureLeavesOldBundleUntouched(t *testing.T) {
	f := newFixture(t)
	f.mustInstall(t, false, false)
	installed := filepath.Join(f.dest, "example")
	mustWrite(t, filepath.Join(installed, "SKILL.md"), "local edit")
	withRenameHook(t, failingRename(func(_, newPath string) bool { return strings.Contains(newPath, incomingPrefix) }))

	err := f.install(t, f.bundles(), f.dest, false, true)
	assertStopped(t, err, "example was not changed")
	if strings.Contains(f.out.String(), "BACKUP") {
		t.Errorf("old bundle was moved before the new one was proven placeable: %q", f.out.String())
	}
	if got := mustRead(t, filepath.Join(installed, "SKILL.md")); got != "local edit" {
		t.Errorf("old bundle disturbed: SKILL.md = %q", got)
	}
	if exists(filepath.Join(filepath.Dir(f.dest), "skills-backups")) {
		t.Error("a backups directory was created although nothing was moved")
	}
	assertNoLeftovers(t, f.dest)
}

func TestBackupFailureMidRunStopsCleanly(t *testing.T) {
	root := canonicalTempDir(t)
	repo := filepath.Join(root, "repo")
	fakeRepo(t, repo, "alpha", "beta")
	dest := filepath.Join(root, "project", ".agents", "skills")
	if code := Main([]string{"--agent", "codex", "--repo", repo, "--dest", dest}, &bytes.Buffer{}, &bytes.Buffer{}); code != 0 {
		t.Fatalf("seed install exit %d", code)
	}
	mustWrite(t, filepath.Join(dest, "alpha", "SKILL.md"), "local alpha")
	mustWrite(t, filepath.Join(dest, "beta", "SKILL.md"), "local beta")
	withRenameHook(t, failingRename(func(oldPath, newPath string) bool {
		return filepath.Base(oldPath) == "beta" && strings.Contains(newPath, backupsSuffix)
	}))

	var stdout, stderr bytes.Buffer
	code := Main([]string{"--agent", "codex", "--repo", repo, "--dest", dest, "--overwrite"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit %d, want 1 (stderr %q)", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "install-skills: stopped after 1 of 2 bundles; beta was not changed\n") {
		t.Errorf("stderr = %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "install-skills: simulated rename failure") {
		t.Errorf("underlying error missing from stderr: %q", stderr.String())
	}
	if got := mustRead(t, filepath.Join(dest, "alpha", "SKILL.md")); !strings.Contains(got, "alpha source") {
		t.Errorf("alpha should have been replaced before the failure: %q", got)
	}
	if got := mustRead(t, filepath.Join(dest, "beta", "SKILL.md")); got != "local beta" {
		t.Errorf("beta should be untouched: %q", got)
	}
	backupRoot := filepath.Join(filepath.Dir(dest), "skills-backups")
	holders := dirNames(t, backupRoot, "")
	if len(holders) != 1 || !strings.HasPrefix(holders[0], "alpha-") {
		t.Errorf("expected only alpha's backup holder, found %v", holders)
	}
	if len(dirNames(t, backupRoot, "beta-")) != 0 {
		t.Error("an empty holder for beta was left behind")
	}
	assertNoLeftovers(t, dest)
}
