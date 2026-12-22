// Package auditclient decides whose scaffold the audit binary is working on. One binary serves
// Claude Code and Codex; their rules stay in scaffoldaudit and codexaudit.
package auditclient

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	Claude = "claude"
	Codex  = "codex"
	// Env is how the launchers name the client.
	Env = "SCAFFOLD_AUDIT_CLIENT"
	// Marker is the file beside the launcher that names the client an installed skill serves.
	Marker = "client"
)

// Take returns the client for this process and drops Env, so a harness this process runs
// does not hand the answer to some other project's audit.
func Take() string {
	named := os.Getenv(Env)
	os.Unsetenv(Env)
	exe, err := os.Executable()
	if err != nil {
		exe = ""
	} else if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return of(named, exe, os.Args[1:])
}

// of prefers what cannot be stale: the binary's pre-merge Codex name, then the project folder it
// is committed under. Next is what the launcher named. A launcher from before the merge names
// nothing and may find the other client's skill, so the project it passes as --root comes before
// the marker of the skill the binary ships in.
func of(named, exe string, args []string) string {
	if strings.HasPrefix(strings.ToLower(filepath.Base(exe)), "codex-audit") {
		return Codex
	}
	audit := filepath.Dir(filepath.Dir(exe))
	if c := known(strings.TrimPrefix(filepath.Base(filepath.Dir(audit)), ".")); c != "" {
		return c
	}
	if c := known(named); c != "" {
		return c
	}
	if c := ofProject(rootArg(args)); c != "" {
		return c
	}
	if data, err := os.ReadFile(filepath.Join(audit, Marker)); err == nil {
		if c := known(string(data)); c != "" {
			return c
		}
	}
	return Claude
}

// rootArg is the value of --root, which every launcher in a project passes.
func rootArg(args []string) string {
	for i, a := range args {
		name, value, joined := strings.Cut(a, "=")
		if name != "--root" && name != "-root" {
			continue
		}
		if joined {
			return value
		}
		if i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// ofProject is the client whose scaffold root holds, or "" when it holds neither or both.
func ofProject(root string) string {
	if root == "" {
		return ""
	}
	has := func(client string) bool {
		_, err := os.Stat(filepath.Join(root, "."+client, "scaffold.json"))
		return err == nil
	}
	claude, codex := has(Claude), has(Codex)
	switch {
	case claude && !codex:
		return Claude
	case codex && !claude:
		return Codex
	}
	return ""
}

func known(name string) string {
	switch c := strings.ToLower(strings.TrimSpace(name)); c {
	case Claude, Codex:
		return c
	}
	return ""
}
