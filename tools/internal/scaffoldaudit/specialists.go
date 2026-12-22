package scaffoldaudit

import (
	"errors"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Validate native identity separately from the reporting contract. Optional
// client settings remain client-owned; do not reject valid extensions or model
// choices just because this audit does not interpret them.
func (a *audit) checkSpecialistDefinition(path, text string, names map[string]bool) string {
	fields, body, err := specialistFrontmatter(text)
	if err != nil {
		a.fail("specialists", "SPECIALIST_FRONTMATTER", path, 1, err.Error())
		return body
	}
	for _, key := range []string{"name", "description"} {
		if value, ok := fields[key].(string); !ok || strings.TrimSpace(value) == "" {
			a.fail("specialists", "SPECIALIST_FIELD", path, 1, "specialist needs a nonempty string "+key)
		}
	}
	if name, ok := fields["name"].(string); ok && strings.TrimSpace(name) != "" {
		if strings.Contains(name, ":") {
			a.fail("specialists", "SPECIALIST_FIELD", path, 1, "specialist name cannot contain the reserved plugin separator ':'")
		}
		if names[name] {
			a.fail("specialists", "SPECIALIST_DUPLICATE", path, 1, "specialist name duplicates another project definition")
		}
		names[name] = true
	}
	return body
}

// Share native identity parsing with the security-role check. A filename is not
// the agent's identity; malformed definitions still fail the full specialist audit.
func specialistFrontmatter(text string) (map[string]interface{}, string, error) {
	lines := splitLines(text)
	end := -1
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				end = i
				break
			}
		}
	}
	if end < 0 {
		return nil, text, errors.New("specialist needs a closed YAML frontmatter block with name and description")
	}
	body := strings.Join(lines[end+1:], "\n")
	var fields map[string]interface{}
	if err := yaml.Unmarshal([]byte(strings.Join(lines[1:end], "\n")), &fields); err != nil || fields == nil {
		return nil, body, errors.New("specialist frontmatter must be a valid YAML mapping without duplicate keys")
	}
	return fields, body, nil
}
