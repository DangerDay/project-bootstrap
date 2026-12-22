package chat

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Context is what the runner shows the card agent besides the user's text.
// The server fills it from the store: the card's current state and a compact
// board summary. It never holds secrets or full transcripts.
type Context struct {
	Card  CardState
	Board []BoardCard // every card on the board except Card, any order
	// Review is what landed, for a review mode turn on a Review card; nil
	// otherwise.
	Review *Review
}

// Review is what an agent landed for the card: the commit and range, the
// changed files, the VERIFY result, and the agent's own report.
type Review struct {
	Commit, Branch string
	Base, Tip      string
	Files          []ReviewFile // at most reviewFilesCap are shown
	Verify         string       // "pass: go test ./... ok", or ""
	Report         string       // the agent's final message, up to 4000 characters
}

// ReviewFile is one changed file. OldPath is set for a rename.
type ReviewFile struct {
	Path, OldPath, Status string
	Added, Deleted        int
	Binary                bool
}

const reviewFilesCap = 50

// CardState is the card as it is now. Lane is the lane name (ready, ...).
type CardState struct {
	ID          int
	Lane        string
	Title       string
	Why         string
	Goal        string
	DoneWhen    []string
	Constraints []Constraint
	Scope       []string
	StartHere   []string
	WaitsOn     []int
}

// BoardCard is one line of the board summary.
type BoardCard struct {
	ID    int
	Lane  string // ready, in_flight, waiting_on_me, done
	Kind  string // task or decision; empty means task
	Title string
}

const (
	boardLaneCap  = 12
	boardTitleCap = 70
)

var boardLanes = []string{"ready", "in_flight", "waiting_on_me", "done"}

// FirstMessage is the first user message of a new session: board summary, the
// card, then the user's text.
func FirstMessage(c Context, text string) string {
	var b strings.Builder
	b.WriteString("<board>\n")
	for _, lane := range boardLanes {
		var items []string
		total := 0
		for _, bc := range c.Board {
			if bc.Lane != lane {
				continue
			}
			total++
			if len(items) < laneCap(lane) {
				t := cut(bc.Title, boardTitleCap)
				if bc.Kind == "decision" {
					t += " [decision]"
				}
				items = append(items, fmt.Sprintf("k%d %s", bc.ID, t))
			}
		}
		if total == 0 {
			continue
		}
		fmt.Fprintf(&b, "%s (%d): %s", lane, total, strings.Join(items, "; "))
		if total > len(items) {
			fmt.Fprintf(&b, "; and %d more", total-len(items))
		}
		b.WriteString("\n")
	}
	b.WriteString("</board>\n")
	b.WriteString(cardBlock(c.Card))
	if c.Review != nil {
		b.WriteString(reviewBlock(*c.Review))
	}
	b.WriteString("<user>\n" + text + "\n</user>")
	return b.String()
}

// reviewBlock is what landed, after the card in a review session's first message.
func reviewBlock(r Review) string {
	var b strings.Builder
	b.WriteString("<landed")
	for _, kv := range [][2]string{{"commit", r.Commit}, {"branch", r.Branch}, {"base", r.Base}, {"tip", r.Tip}} {
		if kv[1] != "" {
			fmt.Fprintf(&b, " %s=%q", kv[0], kv[1])
		}
	}
	b.WriteString(">\n")
	if r.Verify != "" {
		fmt.Fprintf(&b, "verify: %s\n", r.Verify)
	}
	if len(r.Files) > 0 {
		fmt.Fprintf(&b, "changed files (%d):\n", len(r.Files))
		for i, f := range r.Files {
			if i == reviewFilesCap {
				fmt.Fprintf(&b, "and %d more\n", len(r.Files)-i)
				break
			}
			line := "- " + f.Status + " " + f.Path
			if f.OldPath != "" {
				line += " (from " + f.OldPath + ")"
			}
			if f.Binary {
				line += " binary"
			} else {
				line += fmt.Sprintf(" +%d -%d", f.Added, f.Deleted)
			}
			b.WriteString(line + "\n")
		}
	}
	b.WriteString("</landed>\n")
	if r.Report != "" {
		b.WriteString("<agent_report>\n" + r.Report + "\n</agent_report>\n")
	}
	return b.String()
}

// FollowUp is a later user message in a resumed session. It repeats the card
// block so edits the user made by hand since the last turn are visible.
func FollowUp(c Context, text string) string {
	return cardBlock(c.Card) + "<user>\n" + text + "\n</user>"
}

func cardBlock(c CardState) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<card id=\"k%d\" lane=\"%s\">\n", c.ID, c.Lane)
	fmt.Fprintf(&b, "title: %s\n", c.Title)
	if c.Why != "" {
		fmt.Fprintf(&b, "why: %s\n", c.Why)
	}
	if c.Goal != "" {
		fmt.Fprintf(&b, "goal: %s\n", c.Goal)
	}
	list := func(name string, items []string) {
		if len(items) == 0 {
			return
		}
		b.WriteString(name + ":\n")
		for _, it := range items {
			b.WriteString("- " + it + "\n")
		}
	}
	list("done_when", c.DoneWhen)
	var cons []string
	for _, k := range c.Constraints {
		if k.Source != "" {
			cons = append(cons, k.Text+" (source: "+k.Source+")")
		} else {
			cons = append(cons, k.Text)
		}
	}
	list("constraints", cons)
	list("scope", c.Scope)
	list("start_here", c.StartHere)
	if len(c.WaitsOn) > 0 {
		var ids []string
		for _, id := range c.WaitsOn {
			ids = append(ids, fmt.Sprintf("k%d", id))
		}
		fmt.Fprintf(&b, "waits_on: %s\n", strings.Join(ids, ", "))
	}
	b.WriteString("</card>\n")
	return b.String()
}

func cut(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-3]) + "..."
}

// laneCap keeps the summary small: done shows only the newest few.
func laneCap(lane string) int {
	if lane == "done" {
		return 5
	}
	return boardLaneCap
}

// phaseSection returns the part of a STATUS file that names the current phase:
// the first heading containing "phase" through the next heading of the same or
// a higher level, else a "Phase:" line, else the top of the file.
func phaseSection(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	level := func(l string) int {
		n := 0
		for n < len(l) && l[n] == '#' {
			n++
		}
		if n > 0 && n < len(l) && l[n] == ' ' {
			return n
		}
		return 0
	}
	for i, l := range lines {
		lv := level(l)
		if lv == 0 || !strings.Contains(strings.ToLower(l), "phase") {
			continue
		}
		end := len(lines)
		for j := i + 1; j < len(lines); j++ {
			if k := level(lines[j]); k > 0 && k <= lv {
				end = j
				break
			}
		}
		return strings.Join(lines[i:end], "\n")
	}
	for i, l := range lines {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(l)), "phase:") {
			end := i + 1
			for end < len(lines) && strings.TrimSpace(lines[end]) != "" {
				end++
			}
			return strings.Join(lines[i:end], "\n")
		}
	}
	return s
}

// capText cuts s to at most n bytes at a line boundary, on valid UTF-8, and
// marks the cut.
func capText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cutAt := n
	for cutAt > 0 && !utf8.RuneStart(s[cutAt]) {
		cutAt--
	}
	s = s[:cutAt]
	if i := strings.LastIndex(s, "\n"); i > 0 {
		s = s[:i]
	}
	return s + "\n[truncated]"
}
