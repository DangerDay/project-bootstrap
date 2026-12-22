package knowledge

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const selftestManifest = ".claude/scaffold.json"

// Selftest runs the knowledge report's controls against a real git fixture: it must call a
// file stale when its paths moved on, when an owned entry or a mapped path is gone, and
// current again once the file is updated; and it must leave alone what only looks like a
// path. It returns the number of failed controls.
func Selftest(stdout io.Writer) int {
	if _, err := exec.LookPath("git"); err != nil {
		fmt.Fprintln(stdout, "ok   knowledge report controls                     not exercised: git not available")
		return 0
	}
	tmp, err := os.MkdirTemp("", "knowledge-selftest-")
	if err != nil {
		fmt.Fprintf(stdout, "FAIL knowledge report controls: %s\n", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	f := &fixture{repo: filepath.Join(tmp, "repo"), config: filepath.Join(tmp, "gitconfig")}
	os.WriteFile(f.config, nil, 0o644)
	// A checkout around the temporary folder must not make the outside-git control pass.
	prev, had := os.LookupEnv("GIT_CEILING_DIRECTORIES")
	os.Setenv("GIT_CEILING_DIRECTORIES", tmp)
	defer func() {
		if had {
			os.Setenv("GIT_CEILING_DIRECTORIES", prev)
		} else {
			os.Unsetenv("GIT_CEILING_DIRECTORIES")
		}
	}()

	failed := 0
	check := func(name string, ok bool, out string) {
		if ok {
			fmt.Fprintf(stdout, "ok   %-58s\n", name)
			return
		}
		failed++
		fmt.Fprintf(stdout, "FAIL %-58s\n%s\n", name, indent(out))
	}
	run := func(args ...string) (string, int) {
		var so, se bytes.Buffer
		code := Run(append([]string{"--root", f.repo}, args...), selftestManifest, &so, &se)
		return so.String() + se.String(), code
	}

	// Outside git: a usage-level error, never a verdict.
	f.write("plain/.claude/scaffold.json", `{"knowledge_dir": "docs/agents"}`)
	f.write("plain/docs/agents/recorder.md", "# recorder\n")
	{
		var so, se bytes.Buffer
		code := Run([]string{"--root", filepath.Join(f.repo, "plain")}, selftestManifest, &so, &se)
		check("outside git exits 2", code == 2 && strings.Contains(se.String(), "not inside a git checkout"), so.String()+se.String())
	}
	os.RemoveAll(filepath.Join(f.repo, "plain"))

	f.git("init", "-q", "-b", "main")
	f.write(".claude/scaffold.json", `{"knowledge_dir": "docs/agents"}`)
	f.write(".claude/agents/recorder.md", "---\nname: recorder\ndescription: Owns recording.\n---\nRead docs/agents/recorder.md.\n")
	f.write(".codex/agents/sync.toml", "name = \"sync\"\ndescription = \"Owns sync.\"\ndeveloper_instructions = \"Read docs/agents/sync.md.\"\n")
	f.write(".codex/agents/uploader.toml", "name = \"uploader\"\ndescription = \"Owns uploads.\"\ndeveloper_instructions = \"x\"\n")
	f.write("src/rec/main.go", "package rec\n")
	f.write("src/rec/chunk.go", "package rec\n")
	f.write("src/sync/a.go", "package sync\n")
	f.write("app/[id]/page.tsx", "export default 1\n")
	f.write("docs/agents/recorder.md", knowledgeFile("`src/rec/`, `app/[id]/`",
		"- `src/rec/main.go:12`: the service. Pushes go to `origin/main`; uploads are `text/plain`.\n- `src/rec/chunk.go` writes chunks.\n"+
			"- Chunks land as `src/rec/.../<n>.part`, then `src/rec/{a,b}.out`.\n"))
	f.write("docs/agents/sync.md", knowledgeFile("`src/sync/*.go`", "- `src/sync/a.go`: the sync loop.\n"))
	f.write("docs/agents/retired.md", knowledgeFile("`src/rec/`", "- Nothing.\n"))
	f.commit("baseline")

	out, code := run()
	check("fresh files are current", code == 0 && strings.Contains(out, "CURRENT recorder: 0 commits (0 files)") &&
		strings.Contains(out, "CURRENT sync:") && strings.HasSuffix(out, "KNOWLEDGE: CURRENT (3 files)\n"), out)
	check("text that only looks like a path is not a mapped path", !strings.Contains(out, "origin/main") &&
		!strings.Contains(out, "text/plain") && !strings.Contains(out, "is gone"), out)
	check("an elided or templated path is not a mapped path", !strings.Contains(out, ".part") && !strings.Contains(out, ".out"), out)
	check("a bracketed route folder is a literal owned path", !strings.Contains(out, "matches no file"), out)
	check("an orphaned knowledge file gets a NOTE", strings.Contains(out, "NOTE    docs/agents/retired.md: no specialist"), out)
	check("a specialist without a file gets a NOTE", strings.Contains(out, "NOTE    specialist uploader has no knowledge file (docs/agents/uploader.md)"), out)
	check("specialists of both clients count as named", !strings.Contains(out, "named sync") && !strings.Contains(out, "named recorder"), out)

	for i := 1; i <= 3; i++ {
		f.write("src/rec/main.go", fmt.Sprintf("package rec\n// change %d\n", i))
		f.commit(fmt.Sprintf("rec change %d", i))
	}
	f.write("src/other.go", "package other\n")
	f.commit("unrelated change")
	out, code = run("--max-behind", "2")
	check("commits past the threshold make a file stale", code == 1 && strings.Contains(out, "STALE   recorder: 3 commits (1 file) to its paths") &&
		strings.Contains(out, "CURRENT sync: 0 commits") && strings.Contains(out, "KNOWLEDGE: STALE (2 of 3 files)"), out)
	out, code = run()
	check("the default threshold is 10 commits", code == 0 && strings.Contains(out, "CURRENT recorder: 3 commits"), out)
	out, code = run("--max-behind", "2", "--quiet")
	check("--quiet hides current files", code == 1 && !strings.Contains(out, "CURRENT") && strings.Contains(out, "STALE   recorder"), out)
	_, code = run("--max-behind", "2", "--exit-zero")
	check("--exit-zero exits 0 on a stale file", code == 0, "")

	f.git("checkout", "-q", "-b", "agent/merge")
	f.write("src/rec/chunk.go", "package rec\n// merged\n")
	f.commit("rec change on a branch")
	f.git("checkout", "-q", "main")
	f.git("merge", "-q", "--no-ff", "-m", "merge agent/merge", "agent/merge")
	out, _ = run()
	check("merge commits are not counted", strings.Contains(out, "CURRENT recorder: 4 commits (2 files)"), out)

	f.write("docs/agents/recorder.md", knowledgeFile("`src/rec/`, `app/[id]/`",
		"- `src/rec/main.go:12`: the service, now with change markers.\n- `src/rec/chunk.go` writes chunks.\n"))
	f.commit("refresh recorder knowledge")
	out, code = run("--max-behind", "2")
	check("updating the file restarts its count", strings.Contains(out, "CURRENT recorder: 0 commits") && strings.Contains(out, "STALE   retired:"), out)

	f.git("rm", "-q", "src/rec/chunk.go")
	f.commit("drop chunk writer")
	out, code = run()
	check("a mapped path that is gone makes a file stale", code == 1 &&
		strings.Contains(out, "STALE   recorder: 1 commit (1 file) to its paths") && strings.Contains(out, "its map names src/rec/chunk.go, which is gone"), out)

	f.git("rm", "-q", "src/sync/a.go")
	f.write("src/sync/README.md", "notes\n")
	f.commit("drop sync loop")
	out, _ = run()
	check("an owned glob that matches nothing makes a file stale", strings.Contains(out, "STALE   sync:") &&
		strings.Contains(out, "owns src/sync/*.go, which matches no file") && strings.Contains(out, "its map names src/sync/a.go, which is gone"), out)

	f.write("docs/agents/uploader.md", knowledgeFile("`src/up/`", "- `src/up/x.go`\n"))
	out, _ = run()
	check("an uncommitted file is NEW, not judged", strings.Contains(out, "NEW     uploader: not committed yet") &&
		!strings.Contains(out, "src/up/"), out)

	f.write(".claude/scaffold.json", `{"harness_command": "x"}`)
	out, code = run()
	check("no knowledge_dir reports NONE and exits 0", code == 0 && strings.Contains(out, "KNOWLEDGE: NONE"), out)
	f.write(".claude/scaffold.json", `{"knowledge_dir": "../elsewhere"}`)
	_, code = run()
	check("a knowledge_dir outside the project exits 2", code == 2, "")
	f.write(".claude/scaffold.json", `{"knowledge_dir": "docs/missing"}`)
	_, code = run()
	check("a missing knowledge folder exits 2", code == 2, "")
	_, code = run("extra")
	check("an unexpected argument exits 2", code == 2, "")

	if f.err != nil {
		failed++
		fmt.Fprintf(stdout, "FAIL knowledge fixture: %s\n", f.err)
	}
	return failed
}

func knowledgeFile(owns, mapBody string) string {
	return "# area\n\nOwns: " + owns + "\n\n## Map\n\n" + mapBody +
		"\n## Invariants\n\n## Landmines\n\n## Verify\n\n- `go test ./...`\n"
}

type fixture struct {
	repo, config string
	err          error
}

func (f *fixture) git(args ...string) {
	if f.err != nil {
		return
	}
	cmd := exec.Command("git", append([]string{"-C", f.repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+f.config, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=selftest", "GIT_AUTHOR_EMAIL=selftest@example.invalid",
		"GIT_COMMITTER_NAME=selftest", "GIT_COMMITTER_EMAIL=selftest@example.invalid")
	if out, err := cmd.CombinedOutput(); err != nil {
		f.err = fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
}

func (f *fixture) commit(message string) {
	f.git("add", "-A")
	f.git("commit", "-q", "-m", message)
}

func (f *fixture) write(rel, content string) {
	if f.err != nil {
		return
	}
	p := filepath.Join(f.repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.err = err
		return
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		f.err = err
	}
}

func indent(s string) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return "     (no output)"
	}
	return "     " + strings.ReplaceAll(s, "\n", "\n     ")
}
