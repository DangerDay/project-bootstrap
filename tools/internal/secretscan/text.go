package secretscan

import "strings"

func splitLines(text string) []string {
	return strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n")
}

func asciify(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 127 || (r < 32 && r != '\n' && r != '\t' && r != '\r') {
			return '?'
		}
		return r
	}, text)
}
