package server

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

var (
	safeSession = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	// safeModel matches what the chat runner accepts as a model argument.
	safeModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]*$`)
)

const modelTail = 256 << 10

// sessionModel is the model an orchestrator session last used, read best-effort from the
// client's own session log, or "" when it cannot be told. Claude keeps
// <config>/projects/<project>/<session>.jsonl with the model on each assistant message; Codex
// keeps <home>/sessions/YYYY/MM/DD/rollout-*-<thread>.jsonl with turn_context lines. Both
// formats are undocumented, so any surprise falls back to the client's default model.
func sessionModel(client, session string) string {
	if !safeSession.MatchString(session) {
		return ""
	}
	home, _ := os.UserHomeDir()
	var pattern string
	switch client {
	case "claude":
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			dir = filepath.Join(home, ".claude")
		}
		pattern = filepath.Join(dir, "projects", "*", session+".jsonl")
	case "codex":
		dir := os.Getenv("CODEX_HOME")
		if dir == "" {
			dir = filepath.Join(home, ".codex")
		}
		pattern = filepath.Join(dir, "sessions", "*", "*", "*", "rollout-*"+session+".jsonl")
	default:
		return ""
	}
	if home == "" && !filepath.IsAbs(pattern) {
		return ""
	}
	matches, _ := filepath.Glob(pattern)
	sort.Slice(matches, func(i, j int) bool { return modTime(matches[i]) > modTime(matches[j]) })
	for _, m := range matches {
		if model := lastModel(m); model != "" {
			return model
		}
	}
	return ""
}

func modTime(p string) int64 {
	if info, err := os.Stat(p); err == nil {
		return info.ModTime().UnixNano()
	}
	return 0
}

// lastModel scans the tail of a JSONL session log, newest line first, for a model name.
func lastModel(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	start := info.Size() - modelTail
	if start < 0 {
		start = 0
	}
	data, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
	if err != nil {
		return ""
	}
	lines := bytes.Split(data, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		if i == 0 && start > 0 {
			break // possibly cut mid-line
		}
		if m := modelOfLine(bytes.TrimSpace(lines[i])); m != "" {
			return m
		}
	}
	return ""
}

func modelOfLine(line []byte) string {
	if len(line) == 0 || !bytes.Contains(line, []byte(`"model"`)) {
		return ""
	}
	var probe struct {
		Type    string `json:"type"`
		Message struct {
			Model string `json:"model"`
		} `json:"message"`
		Payload struct {
			Model string `json:"model"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &probe) != nil {
		return ""
	}
	for _, m := range []string{probe.Message.Model, probe.Payload.Model} {
		if safeModel.MatchString(m) {
			return m
		}
	}
	return ""
}
