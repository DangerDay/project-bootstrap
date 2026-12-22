package landing

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// posixBinary names a binary built for a POSIX platform, which must run from a checkout.
var posixBinary = regexp.MustCompile(`-(?:linux|darwin)-(?:amd64|arm64)$`)

// executable reports whether a scaffold file must be committed with mode 100755: the POSIX
// launchers (the audit's and the board's) and the non-Windows binaries in the audit's bin/.
// git on Windows (core.filemode=false) would otherwise record them 100644, and a POSIX clone
// could not run them.
func executable(rel, auditDir string) bool {
	if rel == boardLauncher {
		return true
	}
	if auditDir == "" {
		return false
	}
	if rel == auditDir+"/scaffold-audit" {
		return true
	}
	return path.Dir(rel) == auditDir+"/bin" && posixBinary.MatchString(path.Base(rel))
}

// modeFixes lists committed launchers and binaries that should be executable but are
// recorded 100644: an earlier commit from Windows.
func (l *lander) modeFixes(auditDir string) []string {
	specs := []string{boardLauncher}
	if auditDir != "" {
		specs = append(specs, auditDir+"/")
	}
	res := l.r.read(append([]string{"ls-tree", "-r", "-z", "HEAD", "--"}, specs...)...)
	if !res.ok() {
		return nil
	}
	var out []string
	for _, f := range zList(res.stdout) {
		meta, p, ok := strings.Cut(f, "\t")
		if ok && strings.HasPrefix(meta, "100644 ") && executable(p, auditDir) {
			out = append(out, p)
		}
	}
	return out
}

// hookStep runs one of the project's commit hooks (`git hook run`, so git finds it as git
// commit would) with env, and prints its output whether it passes or not.
func (l *lander) hookStep(env []string, name string, args ...string) gitResult {
	res := gitRun(l.ctx, l.r.main, false, nil, env, append([]string{"hook", "run", "--ignore-missing", name, "--"}, args...)...)
	var lines []string
	for _, s := range []string{res.stdout, res.stderr} {
		lines = append(lines, nonEmpty(strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n"))...)
	}
	if len(lines) > 0 {
		l.o.step("hook", "%s", name)
		l.o.indented(lines)
	}
	return res
}

// setExecutable gives a file on disk the executable bits, so a POSIX working tree matches the
// 100755 just committed or written. On Windows there are none to set.
func setExecutable(file string) {
	if runtime.GOOS == "windows" {
		return
	}
	if info, err := os.Lstat(file); err == nil && info.Mode().IsRegular() {
		os.Chmod(file, info.Mode().Perm()|0o111)
	}
}

// commitScaffold is scaffold-commit's commit: paths as one commit, the executable ones as
// 100755. It returns the commit ("" when nothing changed) and the paths it changed.
func (l *lander) commitScaffold(paths []string, auditDir, message string) (string, []string, error) {
	commit, changed, err := l.commitByPath(paths, auditDir, message, trailer(kindScaffold))
	if err != nil || commit == "" {
		return commit, nil, err
	}
	exec := 0
	for _, p := range changed {
		if executable(p, auditDir) {
			exec++
			setExecutable(filepath.Join(l.r.main, filepath.FromSlash(p)))
		}
	}
	subject, _, _ := strings.Cut(message, "\n")
	l.o.step("commit", "%s (%d paths, %d executable)", subject, len(changed), exec)
	return commit, changed, nil
}

// trailerShaped matches a "Token: value" line, as git's trailer parser reads one.
var trailerShaped = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*[ \t]*:`)

// ensureTrailer returns message with trailerLine as its one Agent-Land line, in the final
// trailer block as git's own trailer parser reads it: a hook may have rewritten the message,
// dropped the trailer, changed it, repeated it, or pushed it up by adding a paragraph. The
// first paragraph (the subject) and body prose are left as written, even a line there that
// reads like a trailer; only paragraphs made up of trailer lines lose their Agent-Land lines,
// and one left empty goes with the blank lines before it.
func (r *repo) ensureTrailer(message, trailerLine string) string {
	want := strings.Join(strings.Fields(trailerLine), " ")
	isKey := func(line string) bool {
		k, _, ok := strings.Cut(strings.TrimSpace(line), ":")
		return ok && strings.EqualFold(strings.TrimSpace(k), trailerKey)
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(message, "\r\n", "\n"), "\n"), "\n")
	blank := func(i int) bool { return strings.TrimSpace(lines[i]) == "" }
	// Paragraphs as [start, end) line ranges.
	var paras [][2]int
	for i := 0; i < len(lines); {
		if blank(i) {
			i++
			continue
		}
		j := i
		for j < len(lines) && !blank(j) {
			j++
		}
		paras = append(paras, [2]int{i, j})
		i = j
	}
	drop := make([]bool, len(lines))
	keyed, exactLast := 0, false
	for n, p := range paras {
		if n == 0 {
			continue // the subject's paragraph
		}
		shaped := true
		for i := p[0]; i < p[1]; i++ {
			if !trailerShaped.MatchString(lines[i]) && !strings.HasPrefix(lines[i], " ") && !strings.HasPrefix(lines[i], "\t") {
				shaped = false
			}
		}
		if !shaped {
			continue
		}
		left := 0
		for i := p[0]; i < p[1]; i++ {
			if isKey(lines[i]) {
				keyed++
				exactLast = n == len(paras)-1 && strings.Join(strings.Fields(lines[i]), " ") == want
				drop[i] = true
			} else {
				left++
			}
		}
		if left == 0 {
			for i := paras[n-1][1]; i < p[0]; i++ {
				drop[i] = true // the blank lines before an emptied paragraph
			}
		}
	}
	if keyed == 1 && exactLast {
		res := gitRun(r.ctx, r.main, true, strings.NewReader(message), nil, "interpret-trailers", "--parse")
		if res.ok() {
			for _, line := range strings.Split(strings.ReplaceAll(res.stdout, "\r\n", "\n"), "\n") {
				if strings.Join(strings.Fields(line), " ") == want {
					return message
				}
			}
		}
	}
	// The message without its trailer-block Agent-Land lines, then the one trailer added.
	var kept []string
	for i, line := range lines {
		if !drop[i] {
			kept = append(kept, line)
		}
	}
	stripped := strings.TrimRight(strings.Join(kept, "\n"), "\n") + "\n"
	res := gitRun(r.ctx, r.main, true, strings.NewReader(stripped), nil, "interpret-trailers", "--if-exists", "add", "--trailer", trailerLine)
	if !res.ok() {
		return strings.TrimRight(stripped, "\n") + "\n\n" + trailerLine + "\n"
	}
	return res.stdout
}

// commitByPath commits paths, with message, as one commit on the checked-out branch: every
// tool commit that runs the project's hooks. The executable ones (auditDir's launchers and
// binaries, the board's launcher) go in as 100755. `git commit --only` takes a file's mode
// from the working tree, which on Windows never has the executable bit, and a commit-msg hook
// could drop the trailer, so the commit is built in a scratch index the way git commit builds
// one: read-tree HEAD and add the paths, then the pre-commit hook (a formatter there may
// re-stage files into the same index), write-tree, the prepare-commit-msg and commit-msg
// hooks, the trailer put back when a hook dropped it, commit-tree, a move of the branch from
// the old commit to the new one, and post-commit. The real index then takes, for every path
// the commit changed, exactly the committed entry, so anything else a human staged stays
// staged. It returns the commit ("" when the tree did not change) and the changed paths.
func (l *lander) commitByPath(paths []string, auditDir, message, trailerLine string) (string, []string, error) {
	r := l.r
	head := r.revParse("HEAD")
	if head == "" {
		return "", nil, errors.New("HEAD has no commit")
	}
	// The real index takes the committed entries at the end, so a lock on it refuses the
	// commit up front, as git commit would.
	if _, err := os.Stat(filepath.Join(r.common, "index.lock")); err == nil {
		return "", nil, errors.New("index.lock exists in the main checkout: another git process holds its index")
	}
	dir := filepath.Join(r.common, "agent-land")
	os.MkdirAll(dir, 0o755)
	idx := filepath.Join(dir, "index.commit")
	os.Remove(idx)
	defer os.Remove(idx)
	env := []string{"GIT_INDEX_FILE=" + idx}
	run := func(args ...string) gitResult { return gitRun(l.ctx, r.main, false, nil, env, args...) }
	if res := run("read-tree", "HEAD"); !res.ok() {
		return "", nil, errors.New("git read-tree failed (" + res.detail() + ")")
	}
	if res := run(append([]string{"add", "-A", "--"}, literalSpecs(paths)...)...); !res.ok() {
		return "", nil, errors.New("git add failed (" + res.detail() + ")")
	}
	chmod := func() error {
		var exec []string
		for _, p := range paths {
			if executable(p, auditDir) {
				if _, err := os.Lstat(filepath.Join(r.main, filepath.FromSlash(p))); err == nil {
					exec = append(exec, p)
				}
			}
		}
		if len(exec) == 0 {
			return nil
		}
		if res := run(append([]string{"update-index", "--chmod=+x", "--"}, exec...)...); !res.ok() {
			return errors.New("git update-index --chmod=+x failed (" + res.detail() + ")")
		}
		return nil
	}
	if err := chmod(); err != nil {
		return "", nil, err
	}
	if res := l.hookStep(env, "pre-commit"); !res.ok() {
		return "", nil, errors.New("the pre-commit hook refused the commit (" + res.detail() + ")")
	}
	// A hook that re-stages a file re-adds it with the working tree's mode; set the bits again.
	if err := chmod(); err != nil {
		return "", nil, err
	}
	res := run("write-tree")
	if !res.ok() {
		return "", nil, errors.New("git write-tree failed (" + res.detail() + ")")
	}
	tree := strings.TrimSpace(res.stdout)
	if tree == r.line("rev-parse", "HEAD^{tree}") {
		return "", nil, nil
	}
	msgFile := filepath.Join(dir, "COMMIT_MSG")
	if err := os.WriteFile(msgFile, []byte(message), 0o644); err != nil {
		return "", nil, err
	}
	defer os.Remove(msgFile)
	if res := l.hookStep(env, "prepare-commit-msg", msgFile, "message"); !res.ok() {
		return "", nil, errors.New("the prepare-commit-msg hook refused the commit (" + res.detail() + ")")
	}
	if res := l.hookStep(env, "commit-msg", msgFile); !res.ok() {
		return "", nil, errors.New("the commit-msg hook refused the commit (" + res.detail() + ")")
	}
	if data, err := os.ReadFile(msgFile); err == nil {
		message = string(data)
	}
	message = r.ensureTrailer(message, trailerLine)
	commit, err := r.commitTree(tree, message, head)
	if err != nil {
		return "", nil, err
	}
	subject, _, _ := strings.Cut(message, "\n")
	if res := r.write("update-ref", "-m", "commit: "+subject, "HEAD", commit, head); !res.ok() {
		return "", nil, errors.New("git update-ref failed (" + res.detail() + "); HEAD moved meanwhile")
	}
	// The real index: every path the commit changed, as committed.
	changed, _ := r.changedPaths(head, commit)
	if len(changed) > 0 {
		listed := r.read(append([]string{"ls-tree", "-z", "--full-tree", commit, "--"}, literalSpecs(changed)...)...)
		present := map[string]bool{}
		if listed.ok() {
			var info strings.Builder
			for _, f := range zList(listed.stdout) {
				if _, p, ok := strings.Cut(f, "\t"); ok {
					present[p] = true
				}
				info.WriteString(f + "\x00")
			}
			gitRun(l.ctx, r.main, false, strings.NewReader(info.String()), nil, "update-index", "-z", "--index-info")
		}
		var gone []string
		for _, p := range changed {
			if !present[p] {
				gone = append(gone, p)
			}
		}
		if len(gone) > 0 {
			r.write(append([]string{"update-index", "--force-remove", "--"}, gone...)...)
		}
	}
	l.hookStep(nil, "post-commit")
	return commit, changed, nil
}

// writtenFile records the blob of each file a tool wrote, so scaffold-commit can tell the
// tools' own writes from anyone else's edits: "<blob> <path>" per line.
const writtenFile = "written.txt"

// readWritten is the record: path to blob.
func readWritten(common string) map[string]string {
	data, err := os.ReadFile(filepath.Join(common, "agent-land", writtenFile))
	rec := map[string]string{}
	if err != nil {
		return rec
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if blob, p, ok := strings.Cut(strings.TrimSpace(line), " "); ok && !strings.HasPrefix(line, "#") {
			rec[p] = blob
		}
	}
	return rec
}

func writeWritten(common string, rec map[string]string) {
	dir := filepath.Join(common, "agent-land")
	os.MkdirAll(dir, 0o755)
	var paths []string
	for p := range rec {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	text := "# the blob of each file a landing tool wrote; scaffold-commit commits a scaffold path only while it still has it\n"
	for _, p := range paths {
		text += rec[p] + " " + p + "\n"
	}
	os.WriteFile(filepath.Join(dir, writtenFile), []byte(text), 0o644)
}

// blobOf is the blob git would store for the file at rel in the main checkout (its clean
// filters, line-ending conversion included), or "" when it cannot be read.
func (r *repo) blobOf(rel string) string {
	res := r.read("hash-object", "--path="+rel, "--", filepath.Join(r.main, filepath.FromSlash(rel)))
	if !res.ok() {
		return ""
	}
	return strings.TrimSpace(res.stdout)
}

// stdinBlob is the blob git would store for data written at rel (its clean filters applied).
func (r *repo) stdinBlob(rel string, data []byte) string {
	res := gitRun(r.ctx, r.main, true, strings.NewReader(string(data)), nil, "hash-object", "--stdin", "--path="+rel)
	if !res.ok() {
		return ""
	}
	return strings.TrimSpace(res.stdout)
}

// baseBlob is the index's blob for rel, or HEAD's when the index has none; "" for neither.
func (r *repo) baseBlob(rel string) string {
	res := r.read("ls-files", "-s", "-z", "--", ":(literal)"+rel)
	if res.ok() {
		for _, f := range zList(res.stdout) {
			meta, p, ok := strings.Cut(f, "\t")
			if fields := strings.Fields(meta); ok && p == rel && len(fields) >= 2 {
				return fields[1]
			}
		}
	}
	return r.line("rev-parse", "--verify", "--quiet", "HEAD:"+rel)
}

// unchangedWrite reports whether writing data at rel would change nothing git sees: the file
// is there, and both data and the file clean to the committed blob (the index's, else HEAD's).
// A tool then leaves the file alone, so its line endings or stat never dirty the checkout.
func (r *repo) unchangedWrite(rel string, data []byte) bool {
	if _, err := os.Lstat(filepath.Join(r.main, filepath.FromSlash(rel))); err != nil {
		return false
	}
	base := r.baseBlob(rel)
	return base != "" && r.stdinBlob(rel, data) == base && r.blobOf(rel) == base
}

// sameContent reports whether the file at rel holds blob's content, line endings aside: it
// cleans to blob, or the two match once CRLF is LF (a CRLF file where autocrlf is off).
func (r *repo) sameContent(rel, blob string) bool {
	if blob == "" {
		return false
	}
	if r.blobOf(rel) == blob {
		return true
	}
	data, err := os.ReadFile(filepath.Join(r.main, filepath.FromSlash(rel)))
	if err != nil {
		return false
	}
	res := r.read("cat-file", "blob", blob)
	if !res.ok() {
		return false
	}
	lf := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	return lf(string(data)) == lf(res.stdout)
}

// sameAsIndex reports a working-tree-only modification that holds the index's content and
// mode, line endings aside: a file that differs only in stat or line endings. A mode change
// is a change (core.filemode reports it; where it is false the two modes always match).
func (r *repo) sameAsIndex(e statusEntry) bool {
	if e.kind != '1' || e.isSub || e.blob == "" || e.staged() || !e.unstaged() || e.xy[1] != 'M' || e.mI != e.mW {
		return false
	}
	return r.sameContent(e.path, e.blob)
}

// modeOnly reports an ordinary entry whose content matches HEAD's, line endings aside, but
// whose mode, staged or in the working tree, does not.
func (r *repo) modeOnly(e statusEntry) bool {
	if e.kind != '1' || e.isSub || e.base == "" || e.base != e.blob || e.mH == "000000" || e.mW == "000000" {
		return false
	}
	if e.mH == e.mI && e.mI == e.mW {
		return false
	}
	return !e.unstaged() || r.sameContent(e.path, e.blob)
}

// executableAsCommitted reports a file the executable rule wants as 100755, committed and
// staged that way, whose only difference is a working tree without the executable bit:
// a Windows checkout, or a POSIX one made before the repair commit. That is the tools' own
// state, never an edit, and it is left as it is (re-adding it would stage 100644).
func (r *repo) executableAsCommitted(e statusEntry, auditDir string) bool {
	if e.kind != '1' || e.isSub || e.base == "" || e.base != e.blob || !executable(e.path, auditDir) {
		return false
	}
	if e.mH != "100755" || e.mI != "100755" || e.mW != "100644" {
		return false
	}
	return r.sameContent(e.path, e.blob)
}

// modeRepair reports a mode-only change that gives a file the executable rule wants as
// 100755 that mode, staged or in the working tree: the repair scaffold-commit makes itself.
// The index side counts because a Windows working tree never holds the executable bit.
func modeRepair(e statusEntry, auditDir string) bool {
	if e.mH != "100644" || (e.mI != "100755" && e.mW != "100755") || !executable(e.path, auditDir) {
		return false
	}
	return (e.mI == "100644" || e.mI == "100755") && (e.mW == "100644" || e.mW == "100755")
}

// scaffoldCommitted reports whether a scaffold-commit has landed: HEAD's history holds a
// commit with the scaffold trailer.
func (r *repo) scaffoldCommitted() bool {
	return r.line("log", "-1", "--format=%H", "--fixed-strings", "--grep="+trailer(kindScaffold), "HEAD", "--") != ""
}

// scaffoldChange is one changed scaffold path, as the sweep and scaffold-commit both see it.
type scaffoldChange struct {
	statusEntry
	own    bool // a landing tool's: committed without asking
	repair bool // only the mode changed, to the 100755 the executable rule wants
}

// scaffoldChanges is the one classifier the sweep and scaffold-commit share, so they never
// disagree about a path. It lists the changed paths under set (the ones that exist or are
// tracked), files that differ only in stat or line endings left out. A change is the tools'
// own when it is the work queue, holds exactly what a landing tool last wrote, is named by
// includes, or is a new file where nothing existed at init or migrate, before any
// scaffold-commit has landed. A change of mode alone is the tools' own only when it is the
// 100644 to 100755 repair the executable rule wants (auditDir's launchers and binaries, the
// board's launcher). Anything else is someone's edit, committed only on a yes.
// With refresh it first refreshes the index's stat information (no paths: given paths,
// update-index would stage them), so a file touched but unchanged reads as clean.
func (r *repo) scaffoldChanges(set, includes []string, auditDir string, refresh bool) ([]scaffoldChange, error) {
	if refresh {
		r.write("update-index", "-q", "--refresh")
	}
	var specs []string
	for _, s := range set {
		_, statErr := os.Lstat(filepath.Join(r.main, filepath.FromSlash(strings.TrimSuffix(s, "/"))))
		if statErr == nil || r.read("ls-files", "--error-unmatch", "--", s).ok() {
			specs = append(specs, s)
		}
	}
	if len(specs) == 0 {
		return nil, nil
	}
	entries, err := r.status(r.main, true, specs...)
	if err != nil {
		return nil, err
	}
	rec := readWritten(r.common)
	absent := readAbsent(r.common)
	committed := len(absent) == 0 || r.scaffoldCommitted()
	var out []scaffoldChange
	var restat []string
	for _, e := range entries {
		if r.sameAsIndex(e) {
			if refresh && r.blobOf(e.path) == e.blob {
				restat = append(restat, e.path)
			}
			continue
		}
		if r.executableAsCommitted(e, auditDir) {
			continue
		}
		if r.modeOnly(e) {
			repair := modeRepair(e, auditDir)
			out = append(out, scaffoldChange{e, repair || excluded(e.path, includes), repair})
			continue
		}
		draft := !committed && e.kind == '?' && absentAt(absent, e.path)
		own := isQueuePath(e.path) || draft || r.recordedWrite(rec, e.path) || excluded(e.path, includes)
		out = append(out, scaffoldChange{e, own, false})
	}
	if len(restat) > 0 {
		// git trusts a size change without hashing (a CRLF file under autocrlf, whose blob is
		// LF), so --refresh leaves it modified. Re-adding it stores the same blob with the
		// file's own stat, and git status reads it as clean.
		r.write(append([]string{"update-index", "--"}, restat...)...)
	}
	return out, nil
}

// recordWritten notes that a tool wrote these files, as they are now.
func (r *repo) recordWritten(rels ...string) {
	rec := readWritten(r.common)
	for _, rel := range rels {
		if blob := r.blobOf(rel); blob != "" {
			rec[rel] = blob
		}
	}
	writeWritten(r.common, rec)
}

// recordedWrite reports whether the file at rel still holds what a tool wrote, line endings
// aside.
func (r *repo) recordedWrite(rec map[string]string, rel string) bool {
	return r.sameContent(rel, rec[rel])
}

func containsPath(list []string, p string) bool {
	for _, x := range list {
		if x == p {
			return true
		}
	}
	return false
}

// ownable reports whether a tool may record rel as its own write: the file is committed and
// unchanged, absent, or still holds what a tool last wrote. A file someone else has changed
// stays theirs even after a tool edits it, so scaffold-commit asks about it.
func (r *repo) ownable(rel string) bool {
	entries, err := r.status(r.main, true, rel)
	if err != nil {
		return false
	}
	return len(entries) == 0 || r.recordedWrite(readWritten(r.common), rel)
}

// absentFile lists scaffold paths (files, and folders ending in "/") that did not exist when
// init or migrate ran. A new untracked file there can only be this bootstrap's draft, so the
// first scaffold-commit takes it without --include. Once any scaffold-commit has landed, a
// new file there is someone's edit like any other.
const absentFile = "absent.txt"

// bootstrapDrafts are the paths a bootstrap agent drafts besides the scaffold set the
// manifest names, which init writes before the manifest knows about them.
var bootstrapDrafts = []string{"CLAUDE.md", "AGENTS.md", "docs/STATUS.md", "docs/BACKLOG.md", "docs/runbooks/",
	"docs/agents/", ".claude/agents/", ".codex/agents/", ".claude/settings.json", ".codex/hooks.json"}

func readAbsent(common string) map[string]bool {
	set := map[string]bool{}
	data, err := os.ReadFile(filepath.Join(common, "agent-land", absentFile))
	if err != nil {
		return set
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			set[line] = true
		}
	}
	return set
}

func writeAbsent(common string, set map[string]bool) {
	dir := filepath.Join(common, "agent-land")
	os.MkdirAll(dir, 0o755)
	var paths []string
	for p := range set {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	text := "# scaffold paths that did not exist when init or migrate ran; a new file there is the bootstrap's own\n"
	for _, p := range paths {
		text += p + "\n"
	}
	os.WriteFile(filepath.Join(dir, absentFile), []byte(text), 0o644)
}

// recordAbsent adds the scaffold paths (and the usual drafts) that do not exist now.
func (r *repo) recordAbsent(set []string) {
	rec := readAbsent(r.common)
	for _, s := range append(append([]string{}, set...), bootstrapDrafts...) {
		if _, err := os.Lstat(filepath.Join(r.main, filepath.FromSlash(strings.TrimSuffix(s, "/")))); err == nil {
			continue
		}
		if r.read("ls-files", "--error-unmatch", "--", s).ok() {
			continue // tracked, though deleted in the working tree: not a new path
		}
		rec[s] = true
	}
	writeAbsent(r.common, rec)
}

// absentAt reports whether a new file at rel lies where nothing existed at init or migrate.
func absentAt(rec map[string]bool, rel string) bool {
	for p := range rec {
		if p == rel || (strings.HasSuffix(p, "/") && strings.HasPrefix(rel, p)) {
			return true
		}
	}
	return false
}

// forgetAbsent drops the entries committed paths used: from then on, a change there is a
// change to a committed file, asked about like any other.
func (r *repo) forgetAbsent(committed []string) {
	rec := readAbsent(r.common)
	for p := range rec {
		for _, c := range committed {
			if p == c || (strings.HasSuffix(p, "/") && strings.HasPrefix(c, p)) {
				delete(rec, p)
				break
			}
		}
	}
	writeAbsent(r.common, rec)
}
