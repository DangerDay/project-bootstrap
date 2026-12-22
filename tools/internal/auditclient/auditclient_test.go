package auditclient

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOf(t *testing.T) {
	root := t.TempDir()
	skill := func(name, marker string) string {
		dir := filepath.Join(root, name, "project-bootstrap", "audit")
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if marker != "" {
			if err := os.WriteFile(filepath.Join(dir, Marker), []byte(marker), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return filepath.Join(dir, "bin", "scaffold-audit-linux-amd64")
	}
	project := func(dir, name string) string { return filepath.Join(root, "p", dir, "scaffold-audit", "bin", name) }
	for _, c := range []struct{ name, env, exe, want string }{
		{"launcher wins over the marker", "claude", skill("a", "codex\n"), Claude},
		{"launcher names codex", "codex", skill("b", ""), Codex},
		{"unknown name is ignored", "other", skill("c", "codex\r\n"), Codex},
		{"installed codex skill", "", skill("d", "codex\n"), Codex},
		{"no marker", "", skill("e", ""), Claude},
		{"pre-merge codex name", "", project(".codex", "codex-audit-linux-amd64"), Codex},
		{"committed in a codex project", "", project(".codex", "scaffold-audit-linux-amd64"), Codex},
		{"committed in a claude project", "", project(".claude", "scaffold-audit-linux-amd64"), Claude},
		{"a stale variable loses to the project folder", "claude", project(".codex", "scaffold-audit-linux-amd64"), Codex},
		{"no executable path", "", "", Claude},
	} {
		if got := of(c.env, c.exe, nil); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

// A launcher from before the merge names no client and can find the other client's skill.
func TestTheProjectOutranksTheSkillMarker(t *testing.T) {
	dir := t.TempDir()
	audit := filepath.Join(dir, "skills", "project-bootstrap", "audit")
	both := filepath.Join(dir, "both")
	for _, f := range []string{filepath.Join(dir, "cl", ".claude", "scaffold.json"), filepath.Join(dir, "co", ".codex", "scaffold.json"),
		filepath.Join(both, ".claude", "scaffold.json"), filepath.Join(both, ".codex", "scaffold.json"), filepath.Join(audit, Marker)} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("codex\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(audit, "bin", "scaffold-audit-linux-amd64")
	for _, c := range []struct {
		env  string
		args []string
		want string
	}{
		{"", []string{"--root", filepath.Join(dir, "cl"), "sweep"}, Claude},
		{"", []string{"--root=" + filepath.Join(dir, "cl")}, Claude},
		{"", []string{"sweep", "-root", filepath.Join(dir, "co")}, Codex},
		{"", []string{"--root", both}, Codex},
		{"", []string{"--root"}, Codex},
		{"claude", []string{"--root", filepath.Join(dir, "co")}, Claude},
	} {
		if got := of(c.env, exe, c.args); got != c.want {
			t.Errorf("env %q, %v: got %s, want %s", c.env, c.args, got, c.want)
		}
	}
}

func TestTakeDropsTheVariable(t *testing.T) {
	t.Setenv(Env, "codex")
	if got := Take(); got != Codex {
		t.Fatalf("got %s", got)
	}
	if v, ok := os.LookupEnv(Env); ok {
		t.Fatalf("%s is still set to %q, so child processes would inherit it", Env, v)
	}
}
