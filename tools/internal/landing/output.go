package landing

import (
	"fmt"
	"io"
	"strings"
)

// NEXT actions (design 2.0).
const (
	actRedispatch   = "REDISPATCH"
	actResumeWriter = "RESUME_WRITER"
	actAskUser      = "ASK_USER"
	actTellUser     = "TELL_USER"
	actRetry        = "RETRY"
	actRepair       = "REPAIR"
	actDecide       = "DECIDE"
)

// out writes the line contract: STEP, NOTE, ASK, and NEXT lines, then one result line, always
// last. A STOP or HELD result has its NEXT line directly above it.
type out struct {
	w io.Writer
}

// clean keeps every line one line: a detail that quotes git or a file never breaks the
// keyword-per-line contract.
func clean(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.ReplaceAll(s, "\n", " ")
}

func (o *out) line(s string) { io.WriteString(o.w, s+"\n") }

func (o *out) step(name, format string, a ...any) {
	o.line("STEP " + name + " " + clean(fmt.Sprintf(format, a...)))
}

func (o *out) note(code, format string, a ...any) {
	o.line("NOTE " + code + " " + clean(fmt.Sprintf(format, a...)))
}

func (o *out) ask(code, format string, a ...any) {
	o.line("ASK " + code + " " + clean(fmt.Sprintf(format, a...)))
}

func (o *out) next(action, format string, a ...any) {
	o.line("NEXT " + action + ": " + clean(fmt.Sprintf(format, a...)))
}

// indented prints lines as context for the line that follows (a log tail, a path list);
// they start with spaces, so no reader takes them for a keyword.
func (o *out) indented(lines []string) {
	for _, l := range lines {
		o.line("    " + clean(l))
	}
}

// stop ends a run with its NEXT, then the STOP result; it returns exit 1.
func (o *out) stop(code, subject, detail, action, next string) int {
	o.next(action, "%s", next)
	o.line(fmt.Sprintf("STOP %s %s: %s", code, subject, clean(detail)))
	return 1
}

// held ends a run with its NEXT, then the HELD result (landed on local main, not pushed);
// it returns 1.
func (o *out) held(code, branch, sha, detail, action, next string) int {
	o.next(action, "%s", next)
	o.line(fmt.Sprintf("HELD %s %s %s: %s", code, branch, short(sha), clean(detail)))
	return 1
}
