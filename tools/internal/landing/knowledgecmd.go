package landing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/knowledge"
)

// defaultDiffBytes bounds `knowledge diff`, which a cheap agent reads whole.
const defaultDiffBytes = 40000

// findKnowledgeFile resolves a specialist's knowledge file in the main checkout.
func findKnowledgeFile(p Project, r *repo, name string) (rel string, text string, code, detail string) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, ` /\`) {
		return "", "", "KNOWLEDGE_UNKNOWN", fmt.Sprintf("%q cannot name a knowledge file", name)
	}
	dir, _ := manifestOf(p, r)["knowledge_dir"].(string)
	if strings.TrimSpace(dir) == "" {
		return "", "", "KNOWLEDGE_UNKNOWN", "the manifest declares no knowledge_dir"
	}
	rel = path.Join(path.Clean(dir), name+".md")
	data, err := os.ReadFile(filepath.Join(r.main, filepath.FromSlash(rel)))
	if err != nil {
		return rel, "", "KNOWLEDGE_UNKNOWN", "no knowledge file " + rel
	}
	return rel, string(data), "", ""
}

// runKnowledgeDiff is `knowledge diff NAME [--max-bytes N]`: the commits to the file's owned
// paths since the file last changed, with their patches, bounded, for the agent refreshing it.
func runKnowledgeDiff(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usage(o, "knowledge diff needs a specialist name")
	}
	name := args[0]
	flags, err := parseFlags(args[1:], map[string]bool{"--max-bytes": true}, nil)
	if err != nil {
		return usage(o, err.Error())
	}
	max := defaultDiffBytes
	if v, set := flags["--max-bytes"]; set {
		if max, err = strconv.Atoi(v); err != nil || max <= 0 {
			return usage(o, "--max-bytes must be a positive number")
		}
	}
	subject := "knowledge " + name
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return o.stop("CONFIG_INVALID", subject, err.Error(), actRepair, "run it from the project, or fix --root")
	}
	rel, text, code, detail := findKnowledgeFile(p, r, name)
	if code != "" {
		return o.stop(code, subject, detail, actDecide, "check the specialist's name against the knowledge folder")
	}
	owns := knowledge.Owns(text)
	if len(owns) == 0 {
		return o.stop("NO_OWNS", subject, rel+" has no valid Owns: line, so its paths are unknown", actDecide,
			"have the refresh agent add the Owns: line first (verified-context.md, Specialist knowledge)")
	}
	last := r.line("log", "-1", "--format=%H", "--", rel)
	if last == "" {
		return o.stop("NOT_COMMITTED", subject, rel+" was never committed, so it has no since-point", actDecide,
			"commit the file first; until then it has nothing to be behind")
	}
	specs := []string{}
	for _, own := range owns {
		specs = append(specs, knowledge.PathSpec(own))
	}
	count := r.line(append([]string{"rev-list", "--count", "--no-merges", last + "..HEAD", "--"}, specs...)...)
	res := r.read(append([]string{"log", "-p", "--no-merges", "--no-color", "--format=commit %h %as %s", last + "..HEAD", "--"}, specs...)...)
	if !res.ok() {
		return o.stop("INTERNAL", subject, "git log failed ("+res.detail()+")", actTellUser, "report this output")
	}
	body := res.stdout
	truncated := false
	if len(body) > max {
		body, truncated = body[:max], true
	}
	for _, l := range strings.Split(strings.TrimRight(strings.ReplaceAll(body, "\r\n", "\n"), "\n"), "\n") {
		if body != "" {
			o.line("    " + l)
		}
	}
	verdict := fmt.Sprintf("DIFF %s %s..HEAD: %s commit(s), %d bytes", name, short(last), count, len(body))
	if truncated {
		verdict += ", truncated"
	}
	o.line(verdict)
	return 0
}

// runKnowledgeReviewed is `knowledge reviewed NAME [--commit]`: records that the file was
// checked against the code at HEAD, which resets its count in the knowledge report.
func runKnowledgeReviewed(ctx context.Context, p Project, args []string, stdout io.Writer) int {
	o := &out{w: stdout}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usage(o, "knowledge reviewed needs a specialist name")
	}
	name := args[0]
	flags, err := parseFlags(args[1:], nil, map[string]bool{"--commit": true})
	if err != nil {
		return usage(o, err.Error())
	}
	commit := flags["--commit"] == "yes"
	subject := "knowledge " + name
	r, err := openRepo(ctx, p.Root)
	if err != nil {
		return o.stop("CONFIG_INVALID", subject, err.Error(), actRepair, "run it from the project, or fix --root")
	}
	rel, text, code, detail := findKnowledgeFile(p, r, name)
	if code != "" {
		return o.stop(code, subject, detail, actDecide, "check the specialist's name against the knowledge folder")
	}
	l := &lander{ctx: ctx, p: p, o: o, r: r, opt: landOpts{branch: subject}}
	if commit {
		committing := false
		if p.Authorization != nil {
			committing, _, _ = p.Authorization("Committing")
		}
		if !committing {
			return o.stop("CONFIG_AUTHORIZATION", subject, "Committing: is not authorized, so knowledge reviewed cannot --commit", actDecide,
				"rerun without --commit; the line stays uncommitted for the user")
		}
		lock, stale, err := takeLock(r.common, "knowledge reviewed", defaultHarnessTimeout+lockGrace, time.Now())
		var locked *errLocked
		if errors.As(err, &locked) {
			return o.stop("LOCKED", subject, locked.Error(), actRetry, "another land or sweep is running; rerun when it ends")
		}
		if err != nil {
			return o.stop("INTERNAL", subject, err.Error(), actTellUser, "report this output")
		}
		defer lock.release()
		if stale != nil {
			o.note("LOCK_STALE", "took over a stale lock (pid %d on %s, started %s)", stale.PID, stale.Host, stale.Start)
		}
		if dirty, err := r.status(r.main, true, rel); err != nil || len(dirty) > 0 {
			return o.stop("FILE_DIRTY", subject, rel+" has uncommitted changes", actDecide,
				"land or commit the refresh first, or rerun without --commit")
		}
	}
	head := short(r.revParse("HEAD"))
	next := knowledge.SetReviewed(text, time.Now().UTC().Format("2006-01-02"), head)
	abs := filepath.Join(r.main, filepath.FromSlash(rel))
	if err := os.WriteFile(abs, []byte(next), 0o644); err != nil {
		return o.stop("INTERNAL", subject, err.Error(), actTellUser, "report this output")
	}
	if !commit {
		r.recordWritten(rel)
	}
	o.step("reviewed", "%s at %s", rel, head)
	if commit {
		if state, detail := l.commitPaths(name+" knowledge: reviewed at "+head, trailer(kindKnowledge, name), rel); state != queueCommitted {
			os.WriteFile(abs, []byte(text), 0o644)
			return o.stop("COMMIT_FAILED", subject, detail, actAskUser, "a commit hook or the index refused the commit; look at the main checkout, then rerun")
		}
	}
	o.line(fmt.Sprintf("REVIEWED %s %s", name, head))
	return 0
}
