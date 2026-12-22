package store

import (
	"regexp"
	"strconv"
)

// secretPattern is an obvious key shape check warns about in card text. These repeat the
// high-signal rules of tools/internal/secretscan, which exports no scanning function; cards are
// short single-line fields, so the assignment and URL heuristics there are left out.
type secretPattern struct {
	name string
	re   *regexp.Regexp
}

var secretPatterns = []secretPattern{
	{"private key material", regexp.MustCompile(`-----BEGIN (?:[A-Z]+ )?PRIVATE KEY(?: BLOCK)?-----`)},
	{"an AWS access key id", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"a GitHub token", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{22,})\b`)},
	{"a Slack token", regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}\b`)},
	{"a Stripe key", regexp.MustCompile(`\b[sr]k_(?:live|test)_[A-Za-z0-9]{16,}\b`)},
	{"a Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{"an sk- style API key", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`)},
	{"a JSON web token", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
}

// SecretIn names the first obvious key shape in text, redacted, or returns ok=false. The card
// chat runner rejects card-patch values it flags.
func SecretIn(text string) (what string, ok bool) {
	for _, p := range secretPatterns {
		if m := p.re.FindString(text); m != "" {
			return p.name + " (" + redact(m) + ")", true
		}
	}
	return "", false
}

// redact keeps enough of a match to recognise it and not enough to use it.
func redact(match string) string {
	r := []rune(match)
	if len(r) <= 10 {
		return "[redacted]"
	}
	return string(r[:4]) + "..." + string(r[len(r)-2:])
}

// cardTexts lists every text field of a card with its name, for the secret scan.
func cardTexts(c *Card) [][2]string {
	out := [][2]string{{"title", c.Title}, {"why", c.Why}, {"goal", c.Goal}, {"ask", strVal(c.Ask)},
		{"branch", strVal(c.Branch)}, {"question", c.Question}}
	for i, s := range c.DoneWhen {
		out = append(out, [2]string{"done_when[" + strconv.Itoa(i) + "]", s})
	}
	for i, k := range c.Constraints {
		out = append(out, [2]string{"constraints[" + strconv.Itoa(i) + "]", k.Text + " " + k.Source})
	}
	for i, s := range c.Scope {
		out = append(out, [2]string{"scope[" + strconv.Itoa(i) + "]", s})
	}
	for i, s := range c.StartHere {
		out = append(out, [2]string{"start_here[" + strconv.Itoa(i) + "]", s})
	}
	for i, o := range c.Options {
		out = append(out, [2]string{"options[" + strconv.Itoa(i) + "]", o.Label + " " + o.Consequence})
	}
	if c.Answer != nil {
		out = append(out, [2]string{"answer.note", c.Answer.Note})
	}
	return out
}
