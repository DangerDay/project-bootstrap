// Package audittext contains document parsing shared by both scaffold audits.
package audittext

import (
	"regexp"
	"strings"
)

var listPrefix = regexp.MustCompile(`^[ \t]*(?:[-*+]|[0-9]{1,9}[.)])[ \t]+`)

// VisibleMarkdown blanks comments and fenced examples while preserving line numbers.
// Fence delimiters must match in character and have at least the opening length.
// Inline code remains evidence, including literal HTML comment markers inside it.
func VisibleMarkdown(text string) string {
	return markdownContent(text, false)
}

// CommandMarkdown removes HTML comments but keeps code examples: runbooks commonly
// put their executable commands in fences. Comment markers inside code are literal.
func CommandMarkdown(text string) string {
	return markdownContent(text, true)
}

func markdownContent(text string, keepCode bool) string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	lines := strings.Split(text, "\n")
	var fence byte
	length := 0
	fenceColumn := 0
	comment := false
	indentedCode := false
	listColumn := 0
	for i, line := range lines {
		indent := indentation(line)
		if fence != 0 && fenceColumn > 0 && strings.TrimSpace(line) != "" && indent < fenceColumn {
			// A list's fenced block ends when its containing list ends, even
			// without a closing delimiter. The next root rule is active again.
			fence = 0
			listColumn = 0
		}
		if fence == 0 && !comment {
			if strings.TrimSpace(line) != "" && indent < listColumn {
				listColumn = 0
			}
			if prefix := listPrefix.FindString(line); prefix != "" && indent < listColumn+4 {
				listColumn = indentationWidth(prefix)
			}
		}
		indented := indent >= listColumn+4
		// An indented code block cannot interrupt a paragraph. In particular,
		// indented Evidence/Result fields continue their Fact block, not code.
		if fence == 0 && !comment && indented && (indentedCode || i == 0 || strings.TrimSpace(lines[i-1]) == "") {
			indentedCode = true
			if !keepCode {
				lines[i] = ""
			}
			continue
		}
		if strings.TrimSpace(line) != "" {
			indentedCode = false
		}
		if fence != 0 {
			ch, n, rest := fenceLine(withoutIndent(line, fenceColumn))
			if ch == fence && n >= length && strings.TrimSpace(rest) == "" {
				fence = 0
			}
			if !keepCode {
				lines[i] = ""
			}
			continue
		}
		if !comment {
			fenceText := withoutIndent(line, listColumn)
			if prefix := listPrefix.FindString(line); prefix != "" && indentationWidth(prefix) == listColumn {
				fenceText = line[len(prefix):]
			}
			ch, n, rest := fenceLine(fenceText)
			if n >= 3 && (ch != '`' || !strings.ContainsRune(rest, '`')) {
				fence, length = ch, n
				fenceColumn = listColumn
				if !keepCode {
					lines[i] = ""
				}
				continue
			}
		}
		var visible strings.Builder
		for pos := 0; pos < len(line); {
			if comment {
				end := strings.Index(line[pos:], "-->")
				if end < 0 {
					break
				}
				pos += end + 3
				comment = false
				continue
			}
			if strings.HasPrefix(line[pos:], "<!--") {
				comment = true
				visible.WriteByte(' ')
				pos += 4
				continue
			}
			if line[pos] == '`' {
				end := pos
				for end < len(line) && line[end] == '`' {
					end++
				}
				marker := line[pos:end]
				if close := strings.Index(line[end:], marker); close >= 0 {
					end += close + len(marker)
				}
				visible.WriteString(line[pos:end])
				pos = end
				continue
			}
			visible.WriteByte(line[pos])
			pos++
		}
		lines[i] = visible.String()
	}
	return strings.Join(lines, "\n")
}

func indentation(line string) int {
	return indentationWidth(line[:len(line)-len(strings.TrimLeft(line, " \t"))])
}

func indentationWidth(prefix string) int {
	column := 0
	for _, ch := range prefix {
		if ch == '\t' {
			column += 4 - column%4
		} else {
			column++
		}
	}
	return column
}

func withoutIndent(line string, columns int) string {
	column, pos := 0, 0
	for column < columns && pos < len(line) {
		switch line[pos] {
		case ' ':
			column++
		case '\t':
			column += 4 - column%4
		default:
			return line
		}
		pos++
	}
	if column < columns {
		return line
	}
	return strings.Repeat(" ", column-columns) + line[pos:]
}

func fenceLine(line string) (byte, int, string) {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if indent > 3 || indent == len(line) {
		return 0, 0, ""
	}
	line = line[indent:]
	ch := line[0]
	if ch != '`' && ch != '~' {
		return 0, 0, ""
	}
	n := 0
	for n < len(line) && line[n] == ch {
		n++
	}
	return ch, n, line[n:]
}

// ContainsCommand matches a complete command occurrence, not a longer executable,
// path, script name, or package task. It preserves case and quoted argument content.
func ContainsCommand(text, command string) bool {
	if command == "" {
		return false
	}
	for start := 0; start <= len(text)-len(command); {
		i := strings.Index(text[start:], command)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(command)
		before := i == 0 || commandBoundary(text[i-1])
		after := end == len(text) || commandBoundary(text[end]) ||
			(text[end] == '.' && (end+1 == len(text) || strings.ContainsRune(" \t\r\n", rune(text[end+1]))))
		if before && after {
			return true
		}
		start = i + 1
	}
	return false
}

func commandBoundary(b byte) bool {
	return strings.ContainsRune(" \t\r\n`\"'()[]{};,&|<>!?", rune(b))
}
