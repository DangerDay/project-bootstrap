package codexaudit

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// pyStr mirrors Python's str(): a string is itself, anything else is its repr.
func pyStr(value interface{}) string {
	if s, ok := value.(string); ok {
		return s
	}
	return pyRepr(value)
}

// pyRepr approximates Python's repr() for the JSON and TOML values the audit can meet,
// so PATH_INVALID details read like the original's: None, a quoted string, ['a'], 42.
// Map keys are emitted sorted; numbers keep their JSON spelling.
func pyRepr(value interface{}) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case string:
		return pyReprString(v)
	case bool:
		if v {
			return "True"
		}
		return "False"
	case json.Number:
		return v.String()
	case []interface{}:
		items := make([]string, len(v))
		for i, item := range v {
			items[i] = pyRepr(item)
		}
		return "[" + strings.Join(items, ", ") + "]"
	case map[string]interface{}:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		items := make([]string, len(keys))
		for i, key := range keys {
			items[i] = pyReprString(key) + ": " + pyRepr(v[key])
		}
		return "{" + strings.Join(items, ", ") + "}"
	default:
		return fmt.Sprintf("%v", v)
	}
}

// pyReprString quotes s the way Python's repr does: single quotes unless the text
// contains a single quote and no double quote, with backslash escapes for the quote,
// backslashes, and control characters.
func pyReprString(s string) string {
	quote := '\''
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		quote = '"'
	}
	var b strings.Builder
	b.WriteRune(quote)
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == quote:
			b.WriteRune('\\')
			b.WriteRune(quote)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteRune(quote)
	return b.String()
}
