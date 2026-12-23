package install

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Both clients read one SKILL.md, so everything it links to must exist for each of them: in the
// shared folder or, under the same name, in both clients' own folders.
func TestBootstrapClientFilesMatch(t *testing.T) {
	repo := repoDir(t)
	link := regexp.MustCompile(`\]\((references/[^)#]+)`)
	skill := mustRead(t, filepath.Join(repo, "project-bootstrap", "SKILL.md"))
	for _, agent := range []string{"claude", "codex"} {
		files, err := mustLoad(t, repo, agent, "project-bootstrap")["project-bootstrap"].Files()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range link.FindAllStringSubmatch(skill, -1) {
			if files[m[1]] == "" {
				t.Errorf("%s: SKILL.md links to %s, which it does not install", agent, m[1])
			}
		}
		if marker := files["audit/client"]; marker == "" || strings.TrimSpace(mustRead(t, marker)) != agent {
			t.Errorf("%s: audit/client does not name the client", agent)
		}
	}
}

// Shell inputs must work directly from Windows checkouts used through WSL.
func TestPOSIXBuildInputsUseLF(t *testing.T) {
	repo := repoDir(t)
	for _, name := range []string{"agent-skills", "project-bootstrap/audit/scaffold-audit", "tools/build.sh", "tools/.go-version"} {
		data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("\r")) {
			t.Errorf("%s contains CR bytes: POSIX shells cannot execute this Windows checkout", name)
		}
	}
}

// buildMissingAudit puts this platform's audit binary into a staged bundle that has none. Git
// holds only checksums, so a fresh clone has no binaries until tools/build.sh runs. A binary
// that was built, as in CI, is the one tested.
func buildMissingAudit(t *testing.T, repo, bin string) {
	t.Helper()
	name := "scaffold-audit-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(bin, name)
	if _, err := os.Stat(path); err == nil {
		return
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-mod=vendor", "-buildvcs=false", "-o", path, "./cmd/scaffold-audit")
	build.Dir = filepath.Join(repo, "tools")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building %s: %v\n%s", name, err, out)
	}
}

// Test the actual distributable: local Markdown links must resolve after staging,
// and the platform launcher must find its bundled executable from an unrelated cwd.
func TestBootstrapStagedResources(t *testing.T) {
	repo := repoDir(t)
	links := regexp.MustCompile(`\]\(([^)]+)\)`)
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "installed skills")
			bundles := mustLoad(t, repo, agent, "project-bootstrap")
			var out bytes.Buffer
			if err := Install(repo, bundles, dest, true, false, &out); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatal("dry run wrote staging directory")
			}
			if err := Install(repo, bundles, dest, false, false, &out); err != nil {
				t.Fatal(err)
			}
			bundle := filepath.Join(dest, "project-bootstrap")
			if err := filepath.WalkDir(bundle, func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() || filepath.Ext(path) != ".md" {
					return err
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				for _, link := range links.FindAllStringSubmatch(string(data), -1) {
					ref := strings.SplitN(link[1], "#", 2)[0]
					if ref == "" || strings.Contains(ref, "://") {
						continue
					}
					target := filepath.Join(filepath.Dir(path), filepath.FromSlash(ref))
					rel, err := filepath.Rel(bundle, target)
					if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
						t.Errorf("resource escapes installed bundle: %s -> %s", path, ref)
					}
					if _, err := os.Stat(target); err != nil {
						t.Errorf("missing installed resource: %s -> %s: %v", path, ref, err)
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			buildMissingAudit(t, repo, filepath.Join(bundle, "audit", "bin"))
			launcher := filepath.Join(bundle, "audit", "scaffold-audit")
			cwd := t.TempDir()
			// A binary copied a moment ago can fail to start while a virus scanner holds it, which
			// happens under a full parallel `go test ./...` on Windows. That is not the launcher's
			// fault, so a run that never reached the selftest is retried; one that ran and
			// failed is not.
			var output []byte
			var err error
			for try := 0; try < 3; try++ {
				var command *exec.Cmd
				if runtime.GOOS == "windows" {
					command = exec.Command("cmd.exe", "/d", "/c", launcher+".cmd", "selftest")
				} else {
					command = exec.Command("sh", launcher, "selftest")
				}
				command.Dir = cwd
				if output, err = command.CombinedOutput(); bytes.Contains(output, []byte("SELFTEST:")) {
					break
				}
				time.Sleep(time.Duration(try+1) * time.Second)
			}
			if err != nil || !bytes.Contains(output, []byte("SELFTEST: PASS")) {
				t.Fatalf("staged launcher: %v\n%s", err, output)
			}
		})
	}
}
