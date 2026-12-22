package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// maxSkillNameLength is the longest skill name either client accepts.
const maxSkillNameLength = 64

var (
	frontmatterPattern = regexp.MustCompile(`(?s)\A---\r?\n(.*?)\r?\n---(?:\r?\n|\z)`)
	// Values must sit on the same line as their key; a CR before the line end is
	// tolerated so CRLF files validate, but nothing may spill onto the next line.
	namePattern        = regexp.MustCompile(`(?m)^name:[ \t]*([a-z0-9-]+)[ \t]*\r?$`)
	descriptionPattern = regexp.MustCompile(`(?m)^description:[ \t]*[^ \t\r\n]`)
	utf8BOM            = []byte{0xef, 0xbb, 0xbf}
)

// LoadProfile reads <repo>/<agent>/skills.json and returns the selected bundles as
// skill name -> bundle, layering the client's own files from <repo>/<agent>/<skill> over
// the shared source when that folder exists. Every listed bundle is validated even
// when only some are selected, so a broken profile never installs partially.
func LoadProfile(repo, agent string, selected []string) (map[string]Bundle, error) {
	repoRoot, err := resolvePath(repo)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(repoRoot, agent, "skills.json"))
	if err != nil {
		return nil, err
	}
	sources, err := profileSources(raw)
	if err != nil {
		return nil, err
	}
	bundles := map[string]Bundle{}
	for _, value := range sources {
		source, err := profileSource(repoRoot, value)
		if err != nil {
			return nil, err
		}
		name, err := validateSkill(source)
		if err != nil {
			return nil, err
		}
		if _, duplicate := bundles[name]; duplicate {
			return nil, fmt.Errorf("Duplicate skill name in %s profile: %s", agent, name)
		}
		bundle, err := layered(repoRoot, agent, name, source)
		if err != nil {
			return nil, err
		}
		bundles[name] = bundle
	}
	return selectBundles(agent, bundles, selected)
}

// profileSources extracts the raw "skills" list from a profile document.
func profileSources(raw []byte) ([]any, error) {
	var profile any
	if err := json.Unmarshal(raw, &profile); err != nil {
		return nil, err
	}
	object, _ := profile.(map[string]any)
	sources, _ := object["skills"].([]any)
	if len(sources) == 0 {
		return nil, errors.New("Profile must contain a non-empty skills list")
	}
	return sources, nil
}

// profileSource turns one profile entry into a resolved directory inside the repo.
func profileSource(repoRoot string, value any) (string, error) {
	text, ok := value.(string)
	if !ok || filepath.IsAbs(text) {
		return "", fmt.Errorf("Invalid source path: %s", pyRepr(value))
	}
	joined := filepath.Join(repoRoot, text)
	if strings.HasPrefix(text, "/") || strings.HasPrefix(text, "\\") {
		// pathlib treats a drive-less rooted path as replacing the root (Windows
		// only reaches here: elsewhere IsAbs already rejected it), so it lands
		// outside the repository and fails the escape check below.
		joined = filepath.VolumeName(repoRoot) + text
	}
	source, err := resolvePath(joined)
	if err != nil {
		return "", err
	}
	if !isRelativeTo(source, repoRoot) {
		return "", fmt.Errorf("Source escapes repository: %s", text)
	}
	return source, nil
}

// pyRepr approximates Python's repr for the JSON scalars a profile can hold, so
// the "Invalid source path" message reads the same as the original tool's.
func pyRepr(value any) string {
	switch typed := value.(type) {
	case string:
		escaped := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(typed)
		return "'" + escaped + "'"
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	default:
		return fmt.Sprintf("%v", typed)
	}
}

// validateSkill checks a bundle's SKILL.md frontmatter and returns its name.
func validateSkill(source string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(source, "SKILL.md"))
	if err != nil {
		return "", err
	}
	if bytes.HasPrefix(raw, utf8BOM) {
		return "", fmt.Errorf("SKILL.md must be UTF-8 without BOM: %s", source)
	}
	if !utf8.Valid(raw) {
		return "", fmt.Errorf("SKILL.md is not valid UTF-8: %s", source)
	}
	invalid := fmt.Errorf("Invalid skill name or frontmatter: %s", source)
	frontmatter := frontmatterPattern.FindSubmatch(raw)
	if frontmatter == nil {
		return "", invalid
	}
	name := namePattern.FindSubmatch(frontmatter[1])
	if name == nil || !descriptionPattern.Match(frontmatter[1]) {
		return "", invalid
	}
	skill := string(name[1])
	if skill != filepath.Base(source) || len(skill) > maxSkillNameLength {
		return "", invalid
	}
	return skill, nil
}

// selectBundles narrows bundles to the selected names, rejecting unknown ones.
func selectBundles(agent string, bundles map[string]Bundle, selected []string) (map[string]Bundle, error) {
	if len(selected) == 0 {
		return bundles, nil
	}
	missing := map[string]bool{}
	chosen := map[string]Bundle{}
	for _, name := range selected {
		source, ok := bundles[name]
		if !ok {
			missing[name] = true
			continue
		}
		chosen[name] = source
	}
	if len(missing) > 0 {
		names := make([]string, 0, len(missing))
		for name := range missing {
			names = append(names, name)
		}
		sort.Strings(names)
		return nil, fmt.Errorf("Skills not in %s profile: %s", agent, strings.Join(names, ", "))
	}
	return chosen, nil
}
