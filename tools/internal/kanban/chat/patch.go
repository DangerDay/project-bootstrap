package chat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Limits from CONTRACT section 1.
const (
	maxTitle  = 200
	maxLine   = 2000
	maxItems  = 50
	maxCardID = 1000000000
	// start_here: a few one-line pointers (CONTRACT section 1.2).
	maxStartHere    = 6
	maxStartHereLen = 200
)

// Constraint is one card constraint with its source (a path or document name).
type Constraint struct {
	Text   string `json:"text"`
	Source string `json:"source"`
}

// Rejection says why one key of a patch (or the whole block) was not accepted.
// Field is empty when the whole block was rejected. The JSON shape matches the
// transcript line's patch.rejected entries.
type Rejection struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// Patch is the last card-patch block of a reply, validated key by key. A nil
// pointer means the key was absent or rejected. Values are already normalized
// (one line, trimmed, no empty list items). The caller applies it as a
// stale-checked edit and adds its own rejections (for example a key the user
// changed meanwhile) to the transcript.
type Patch struct {
	Title       *string
	Why         *string
	Goal        *string
	DoneWhen    *[]string
	Constraints *[]Constraint
	Scope       *[]string
	StartHere   *[]string
	WaitsOn     *[]int
	// Ready is the agent's suggestion. It never moves the card; it only sets
	// live suggest_ready.
	Ready    bool
	Rejected []Rejection
}

// Fields lists the content keys the patch carries, in card order.
func (p *Patch) Fields() []string {
	if p == nil {
		return nil
	}
	var out []string
	add := func(ok bool, k string) {
		if ok {
			out = append(out, k)
		}
	}
	add(p.Title != nil, "title")
	add(p.Why != nil, "why")
	add(p.Goal != nil, "goal")
	add(p.DoneWhen != nil, "done_when")
	add(p.Constraints != nil, "constraints")
	add(p.Scope != nil, "scope")
	add(p.StartHere != nil, "start_here")
	add(p.WaitsOn != nil, "waits_on")
	return out
}

// Empty reports whether nothing usable came out of the patch (no content keys
// and no ready suggestion).
func (p *Patch) Empty() bool { return p == nil || (len(p.Fields()) == 0 && !p.Ready) }

var patchBlock = regexp.MustCompile("(?s)```card-patch[ \t]*\r?\n(.*?)```")

// ExtractPatch removes every card-patch block from text and validates the last
// one. The returned patch is nil when the text had no block. An unparsable
// block yields a patch with one whole-block rejection.
func ExtractPatch(text string) (clean string, p *Patch) {
	matches := patchBlock.FindAllStringSubmatch(text, -1)
	clean = strings.TrimSpace(patchBlock.ReplaceAllString(text, ""))
	// A block cut off mid-stream (no closing fence) is dropped too.
	if i := strings.Index(clean, "```card-patch"); i >= 0 {
		clean = strings.TrimSpace(clean[:i])
	}
	if len(matches) == 0 {
		return clean, nil
	}
	return clean, ParsePatch(matches[len(matches)-1][1])
}

// ParsePatch validates the JSON body of one card-patch block.
func ParsePatch(body string) *Patch {
	p := &Patch{}
	dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(body)))
	var raw map[string]json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		p.Rejected = append(p.Rejected, Rejection{Reason: "card-patch is not one JSON object: " + trimErr(err)})
		return p
	}
	if dec.More() {
		p.Rejected = append(p.Rejected, Rejection{Reason: "card-patch holds more than one JSON value"})
		return p
	}
	// Report in a stable order: card order first, then unknown keys sorted.
	order := []string{"title", "why", "goal", "done_when", "constraints", "scope", "start_here", "waits_on", "ready"}
	known := map[string]bool{}
	for _, k := range order {
		known[k] = true
	}
	var unknown []string
	for k := range raw {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	sortStrings(unknown)
	reject := func(k, why string) { p.Rejected = append(p.Rejected, Rejection{Field: k, Reason: why}) }
	for _, k := range order {
		v, ok := raw[k]
		if !ok {
			continue
		}
		switch k {
		case "title", "why", "goal":
			s, err := oneLine(v, k == "title")
			if err != nil {
				reject(k, err.Error())
				continue
			}
			lim := maxLine
			if k == "title" {
				lim = maxTitle
			}
			if utf8.RuneCountInString(s) > lim {
				reject(k, fmt.Sprintf("longer than %d characters", lim))
				continue
			}
			if looksSecret(s) {
				reject(k, secretReason)
				continue
			}
			switch k {
			case "title":
				p.Title = &s
			case "why":
				p.Why = &s
			default:
				p.Goal = &s
			}
		case "done_when", "scope", "start_here":
			list, err := stringList(v)
			if err == nil && k == "start_here" {
				err = startHereLimits(list)
			}
			if err != nil {
				reject(k, err.Error())
				continue
			}
			if joinSecret(list) {
				reject(k, secretReason)
				continue
			}
			switch k {
			case "done_when":
				p.DoneWhen = &list
			case "scope":
				p.Scope = &list
			default:
				p.StartHere = &list
			}
		case "constraints":
			list, err := constraintList(v)
			if err != nil {
				reject(k, err.Error())
				continue
			}
			p.Constraints = &list
		case "waits_on":
			ids, err := idList(v)
			if err != nil {
				reject(k, err.Error())
				continue
			}
			p.WaitsOn = &ids
		case "ready":
			var b bool
			if err := json.Unmarshal(v, &b); err != nil {
				reject(k, "must be true or false")
				continue
			}
			p.Ready = b
		}
	}
	for _, k := range unknown {
		reject(k, "unknown key")
	}
	return p
}

const secretReason = "looks like a secret; no secrets in cards"

func trimErr(err error) string {
	s := err.Error()
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// normalizeLine applies CONTRACT 1.3: whitespace runs holding a line break
// become one space, tabs become spaces, other control characters are dropped,
// both ends trimmed.
func normalizeLine(s string) string {
	var b strings.Builder
	pendingBreak := false
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == ' ' || r == ' ':
			pendingBreak = true
			b.WriteRune('\n')
		case r == '\t':
			b.WriteRune(' ')
		case r < 0x20 || r == 0x7f:
		default:
			b.WriteRune(r)
		}
	}
	out := b.String()
	if pendingBreak {
		out = regexp.MustCompile(`[ ]*\n[\s]*`).ReplaceAllString(out, " ")
	}
	return strings.TrimSpace(out)
}

func oneLine(raw json.RawMessage, required bool) (string, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("must be a string")
	}
	s = normalizeLine(s)
	if required && s == "" {
		return "", fmt.Errorf("must not be empty")
	}
	return s, nil
}

func stringList(raw json.RawMessage) ([]string, error) {
	var in []string
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("must be an array of strings")
	}
	out := []string{}
	for _, s := range in {
		s = normalizeLine(s)
		if s == "" {
			continue
		}
		if utf8.RuneCountInString(s) > maxLine {
			return nil, fmt.Errorf("an item is longer than %d characters", maxLine)
		}
		out = append(out, s)
	}
	if len(out) > maxItems {
		return nil, fmt.Errorf("more than %d items", maxItems)
	}
	return out, nil
}

func startHereLimits(list []string) error {
	if len(list) > maxStartHere {
		return fmt.Errorf("at most %d pointers, got %d", maxStartHere, len(list))
	}
	for _, s := range list {
		if utf8.RuneCountInString(s) > maxStartHereLen {
			return fmt.Errorf("a pointer is longer than %d characters", maxStartHereLen)
		}
	}
	return nil
}

func constraintList(raw json.RawMessage) ([]Constraint, error) {
	var in []Constraint
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return nil, fmt.Errorf("must be an array of {text, source}")
	}
	out := []Constraint{}
	for _, c := range in {
		c.Text, c.Source = normalizeLine(c.Text), normalizeLine(c.Source)
		if c.Text == "" {
			continue
		}
		if utf8.RuneCountInString(c.Text) > maxLine || utf8.RuneCountInString(c.Source) > maxLine {
			return nil, fmt.Errorf("an item is longer than %d characters", maxLine)
		}
		if looksSecret(c.Text) || looksSecret(c.Source) {
			return nil, errors.New(secretReason)
		}
		out = append(out, c)
	}
	if len(out) > maxItems {
		return nil, fmt.Errorf("more than %d items", maxItems)
	}
	return out, nil
}

func idList(raw json.RawMessage) ([]int, error) {
	var in []int
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("must be an array of card ids (numbers)")
	}
	seen := map[int]bool{}
	out := []int{}
	for _, id := range in {
		if id <= 0 || id >= maxCardID {
			return nil, fmt.Errorf("card id %d out of range", id)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if len(out) > maxItems {
		return nil, fmt.Errorf("more than %d items", maxItems)
	}
	return out, nil
}

// Obvious key shapes only. The store's check has a similar list; this one
// stops a secret before it is written into a committed card.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`AIza[0-9A-Za-z_-]{35}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{5,}`),
	regexp.MustCompile(`(?i)\b(api[_-]?key|secret|token|passw(or)?d)\b\s*[:=]\s*["']?[A-Za-z0-9/+_\-.]{12,}`),
}

func looksSecret(s string) bool {
	for _, re := range secretPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

func joinSecret(list []string) bool {
	for _, s := range list {
		if looksSecret(s) {
			return true
		}
	}
	return false
}

var sendBackBlock = regexp.MustCompile("(?s)```send-back[ \t]*\r?\n(.*?)```")

// sendBackMax caps a send-back note, the longest why a card takes.
const sendBackMax = maxLine

// ExtractSendBack removes every send-back block from a review reply and returns
// the last one's note as one line: its lines trimmed and joined with spaces, at
// most 2000 characters. "" when there is none, or when it holds a secret. A
// block cut off mid-stream is dropped from the text too.
func ExtractSendBack(text string) (clean, note string) {
	matches := sendBackBlock.FindAllStringSubmatch(text, -1)
	clean = strings.TrimSpace(sendBackBlock.ReplaceAllString(text, ""))
	if i := strings.Index(clean, sendBackOpen); i >= 0 {
		clean = strings.TrimSpace(clean[:i])
	}
	if len(matches) == 0 {
		return clean, ""
	}
	note = normalizeLine(matches[len(matches)-1][1])
	if looksSecret(note) {
		return clean, ""
	}
	if utf8.RuneCountInString(note) > sendBackMax {
		note = string([]rune(note)[:sendBackMax])
	}
	return clean, note
}

// patchFilter hides card-patch and send-back blocks from streamed text. Text
// goes in as deltas; what may be shown comes out. It holds back a tail that
// could still turn into the start of a block, and drops everything from the
// start of a block through its closing fence.
type patchFilter struct {
	buf     string
	inBlock bool
}

const (
	patchOpen    = "```card-patch"
	sendBackOpen = "```send-back"
)

// hiddenOpens are the fences whose blocks never show while a reply streams.
var hiddenOpens = []string{patchOpen, sendBackOpen}

func (f *patchFilter) Write(s string) string {
	f.buf += s
	var out strings.Builder
	for {
		if f.inBlock {
			i := strings.Index(f.buf, "```")
			if i < 0 {
				// Keep only a tail that could be a partial fence.
				f.buf = tailPrefix(f.buf, "```")
				return out.String()
			}
			f.buf = f.buf[i+3:]
			f.inBlock = false
			continue
		}
		i, open := -1, ""
		for _, o := range hiddenOpens {
			if j := strings.Index(f.buf, o); j >= 0 && (i < 0 || j < i) {
				i, open = j, o
			}
		}
		if i >= 0 {
			out.WriteString(strings.TrimRight(f.buf[:i], " \t\r\n"))
			f.buf = f.buf[i+len(open):]
			f.inBlock = true
			continue
		}
		keep := 0
		for _, o := range hiddenOpens {
			if k := tailPrefixLen(f.buf, o); k > keep {
				keep = k
			}
		}
		// Whitespace before a possible block is held too, so it can be dropped.
		for len(f.buf)-keep > 0 && strings.ContainsRune(" \t\r\n", rune(f.buf[len(f.buf)-keep-1])) {
			keep++
		}
		out.WriteString(f.buf[:len(f.buf)-keep])
		f.buf = f.buf[len(f.buf)-keep:]
		return out.String()
	}
}

// Flush returns held text at the end of the stream. An unfinished block stays
// hidden.
func (f *patchFilter) Flush() string {
	if f.inBlock {
		f.buf = ""
		return ""
	}
	out := strings.TrimRight(f.buf, " \t\r\n")
	f.buf = ""
	return out
}

func tailPrefixLen(s, marker string) int {
	max := len(marker) - 1
	if max > len(s) {
		max = len(s)
	}
	for n := max; n > 0; n-- {
		if strings.HasSuffix(s, marker[:n]) {
			return n
		}
	}
	return 0
}

func tailPrefix(s, marker string) string { return s[len(s)-tailPrefixLen(s, marker):] }
