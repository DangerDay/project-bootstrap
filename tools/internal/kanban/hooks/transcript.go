package hooks

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// What an agent said and how many tokens it has used so far (CONTRACT.md section 8, agent words
// and running tokens), read from the transcript its client already writes. Each read starts at the
// offset the last one stopped at, so a long run's transcript (they reach tens of MB) is never read
// again from the top while the agent works.

// scanMax bounds one read of new transcript bytes; the rest waits for the next tool call.
const scanMax = 4 << 20

// Message caps: said on the card, a said entry in the activity log, the final report.
const (
	saidMax      = 240
	saidEntryMax = 600
	reportMax    = 4000
)

// message is one assistant message a scan found, with its transcript time.
type message struct {
	at, text string
}

// scanResult is what one read of new transcript lines found.
type scanResult struct {
	tally store.TranscriptTally
	start store.TranscriptTally // the tally the read began from, to detect a racing hook
	msgs  []message
}

// agentTranscript is the file the agent's client writes its own transcript to: for Claude
// agent_transcript_path, else the subagents folder beside the session's transcript; for Codex the
// child's rollout. "" when there is none to read.
func (h *hook) agentTranscript(agentID string) string {
	if h.client == "codex" {
		if ps := h.codexRollouts(agentID); len(ps) > 0 {
			return ps[0]
		}
		return ""
	}
	if p := h.str("agent_transcript_path"); p != "" {
		return p
	}
	if p := h.str("transcript_path"); p != "" && agentID != "" && safeID.MatchString(agentID) {
		return filepath.Join(strings.TrimSuffix(p, ".jsonl"), "subagents", "agent-"+agentID+".jsonl")
	}
	return ""
}

// scanAgent reads the agent's transcript from where prev stopped. ok is false when there is no
// readable transcript.
func (h *hook) scanAgent(agentID string, prev *store.TranscriptTally) (scanResult, bool) {
	var start store.TranscriptTally
	if prev != nil {
		start = *prev
	}
	path := start.Path
	if path == "" {
		path = h.agentTranscript(agentID)
	}
	if path == "" {
		return scanResult{}, false
	}
	res, ok := scanTranscript(path, start)
	res.start = start
	return res, ok
}

// scanTranscript reads complete lines from tally.Off, at most scanMax bytes, and returns the
// tally after them and the assistant messages they hold. A file shorter than the offset was
// replaced: the read starts over from the top with a fresh tally. A last line without its newline
// is left for the next read. A full window with no newline at all is one huge line (a big tool
// result): it is skipped, and the rest of it parses as nothing next time.
func scanTranscript(path string, tally store.TranscriptTally) (scanResult, bool) {
	f, err := os.Open(path)
	if err != nil {
		return scanResult{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return scanResult{}, false
	}
	if tally.Path != path || info.Size() < tally.Off {
		tally = store.TranscriptTally{Path: path}
	}
	res := scanResult{tally: tally}
	n := info.Size() - tally.Off
	if n > scanMax {
		n = scanMax
	}
	if n <= 0 {
		return res, true
	}
	buf := make([]byte, n)
	got, err := f.ReadAt(buf, tally.Off)
	if err != nil && err != io.EOF {
		return scanResult{}, false
	}
	buf = buf[:got]
	end := bytes.LastIndexByte(buf, '\n')
	if end < 0 {
		if int64(got) == scanMax {
			res.tally.Off += int64(got)
		}
		return res, true
	}
	for _, line := range bytes.Split(buf[:end], []byte{'\n'}) {
		res.line(bytes.TrimSpace(line))
	}
	res.tally.Off += int64(end + 1)
	return res, true
}

// line folds one transcript line into the result. A cheap substring test picks the lines worth
// decoding; each decoder checks the line's type itself.
func (r *scanResult) line(line []byte) {
	if bytes.Contains(line, []byte(`"response_item"`)) || bytes.Contains(line, []byte(`"token_count"`)) {
		r.codexLine(line)
	}
	if bytes.Contains(line, []byte(`"assistant"`)) {
		r.claudeLine(line)
	}
}

// claudeLine counts an assistant line's usage as claudeTokens does (a message once, with its
// largest output) and keeps its text blocks.
func (r *scanResult) claudeLine(line []byte) {
	var l struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Message   struct {
			ID      string `json:"id"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Usage *struct {
				Input   int64 `json:"input_tokens"`
				Output  int64 `json:"output_tokens"`
				Created int64 `json:"cache_creation_input_tokens"`
				Read    int64 `json:"cache_read_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &l) != nil || l.Type != "assistant" {
		return
	}
	if u := l.Message.Usage; u != nil {
		t := &r.tally
		in := u.Input + u.Created + u.Read
		switch {
		case l.Message.ID == "":
			t.Sum += in + u.Output
		case l.Message.ID == t.LastID:
			t.LastIn = in
			if u.Output > t.LastOut {
				t.LastOut = u.Output
			}
		default:
			t.Sum += t.LastIn + t.LastOut
			t.LastID, t.LastIn, t.LastOut = l.Message.ID, in, u.Output
		}
	}
	for _, c := range l.Message.Content {
		if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
			r.msgs = append(r.msgs, message{at: l.Timestamp, text: c.Text})
		}
	}
}

// codexLine takes a rollout's cumulative token total and its assistant messages.
func (r *scanResult) codexLine(line []byte) {
	var l struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Payload   struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Info *struct {
				Total struct {
					Total int64 `json:"total_tokens"`
				} `json:"total_token_usage"`
			} `json:"info"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &l) != nil {
		return
	}
	switch {
	case l.Type == "event_msg" && l.Payload.Type == "token_count" && l.Payload.Info != nil:
		r.tally.Sum, r.tally.LastID, r.tally.LastIn, r.tally.LastOut = l.Payload.Info.Total.Total, "", 0, 0
	case l.Type == "response_item" && l.Payload.Type == "message" && l.Payload.Role == "assistant":
		var parts []string
		for _, c := range l.Payload.Content {
			if c.Type == "output_text" && strings.TrimSpace(c.Text) != "" {
				parts = append(parts, c.Text)
			}
		}
		if len(parts) > 0 {
			r.msgs = append(r.msgs, message{at: l.Timestamp, text: strings.Join(parts, "\n")})
		}
	}
}

var (
	listMark  = regexp.MustCompile(`^(?:[-*+]|[0-9]+[.)])\s+`)
	headMark  = regexp.MustCompile(`^#{1,6}\s+`)
	quoteMark = regexp.MustCompile(`^(?:>\s?)+`)
	mdLink    = regexp.MustCompile(`\[([^\]\n]+)\]\([^)\s]+\)`)
	blankRuns = regexp.MustCompile(`\n{3,}`)
)

// sayLine is a message as one plain line of at most max runes: fenced code and headings dropped
// (a message of headings alone keeps them), markdown marks stripped, each line ended as a sentence
// so list items do not run together, whitespace collapsed, cut at a word with an ellipsis. "" for
// nothing left, and for a message holding a secret, which is never shown.
func sayLine(text string, max int) string {
	if _, secret := store.SecretIn(text); secret {
		return ""
	}
	var kept, heads []string
	fence := ""
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(l)
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = t[:3]
			continue
		}
		t = quoteMark.ReplaceAllString(t, "")
		head := headMark.MatchString(t)
		t = headMark.ReplaceAllString(t, "")
		t = listMark.ReplaceAllString(t, "")
		t = mdLink.ReplaceAllString(t, "$1")
		t = strings.TrimSpace(strings.NewReplacer("**", "", "__", "", "`", "").Replace(t))
		switch {
		case t == "":
		case head:
			heads = append(heads, t)
		default:
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		kept = heads
	}
	for i := 0; i < len(kept)-1; i++ {
		kept[i] = endSentence(kept[i])
	}
	return cutWords(store.OneLine(strings.Join(kept, " ")), max)
}

// endSentence adds a full stop to a line that ends without punctuation, for joining lines.
func endSentence(s string) string {
	r, _ := utf8.DecodeLastRuneInString(s)
	if strings.ContainsRune(".!?:;,…", r) {
		return s
	}
	return s + "."
}

// cutWords cuts s to at most max runes, at a word boundary when one is near, ending in "…".
func cutWords(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)[:max-1]
	if i := strings.LastIndexByte(string(r), ' '); i > len(string(r))/2 {
		r = []rune(string(r)[:i])
	}
	return strings.TrimRight(string(r), " ,;:.-") + "…"
}

// reportText is an agent's final message for the activity log: its lines and markdown kept,
// control characters dropped, blank runs shortened, at most reportMax runes. "" for a message
// holding a secret.
func reportText(text string) string {
	if _, secret := store.SecretIn(text); secret {
		return ""
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || (r >= 0x20 && r != 0x7f) {
			return r
		}
		return -1
	}, text)
	text = strings.TrimSpace(blankRuns.ReplaceAllString(text, "\n\n"))
	if utf8.RuneCountInString(text) <= reportMax {
		return text
	}
	r := string([]rune(text)[:reportMax-1])
	if i := strings.LastIndexByte(r, '\n'); i > len(r)/2 {
		r = r[:i]
	}
	return strings.TrimRight(r, " \n") + "…"
}

// heard is what a scan found, ready for the agent's live entry and the activity log: the newest
// message as said, a said entry per message, and the running total.
type heard struct {
	said, saidAt string
	entries      []store.ActivityEntry
	raws         []string // each entry's message as written
	tokens       int64
	lastRaw      string // the newest message as written
}

// without is the said entries except those for final, the message the report already holds.
func (hd heard) without(final string) []store.ActivityEntry {
	final = strings.TrimSpace(final)
	var out []store.ActivityEntry
	for i, e := range hd.entries {
		if hd.raws[i] != final {
			out = append(out, e)
		}
	}
	return out
}

// hear turns a scan into what the hooks record. A message with a secret is skipped; said keeps
// the newest message that has words left.
func (h *hook) hear(key string, res scanResult) heard {
	out := heard{tokens: res.tally.Total()}
	for _, m := range res.msgs {
		at := m.at
		if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
			at = stamp(t)
		} else {
			at = stamp(h.now)
		}
		out.lastRaw = strings.TrimSpace(m.text)
		line := sayLine(m.text, saidEntryMax)
		if line == "" {
			continue
		}
		out.entries = append(out.entries, store.ActivityEntry{At: at, Agent: key, Kind: store.ActivitySaid, Text: line})
		out.raws = append(out.raws, out.lastRaw)
		out.said, out.saidAt = sayLine(m.text, saidMax), at
	}
	return out
}

// sameStart reports whether the agent's tally is still where a scan began, so no other hook
// recorded those lines meanwhile.
func sameStart(cur *store.TranscriptTally, start store.TranscriptTally) bool {
	if cur == nil {
		return start.Path == "" && start.Off == 0
	}
	return cur.Path == start.Path && cur.Off == start.Off
}

// applyHeard records a scan on the agent's live entry: the new tally, the running total, and the
// newest message. It reports whether it applied (false when another hook moved the tally).
func applyHeard(a *store.LiveAgent, res scanResult, hd heard) bool {
	if !sameStart(a.Tally, res.start) {
		return false
	}
	t := res.tally
	a.Tally = &t
	if hd.tokens > 0 {
		a.RunTokens = hd.tokens
	}
	if hd.said != "" {
		a.Said, a.SaidAt = hd.said, hd.saidAt
	}
	return true
}
