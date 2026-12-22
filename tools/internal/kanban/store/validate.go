package store

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// problem is one rule a card or board breaks. code is the check code (CONTRACT.md section 4.2);
// mutations turn problems into an invalid error.
type problem struct {
	code, msg string
}

const (
	codeRequired = "KANBAN_REQUIRED"
	codeField    = "KANBAN_FIELD"
	codeBadge    = "KANBAN_BADGE"
	codeKindLane = "KANBAN_KIND_LANE"
	codeWaitsOn  = "KANBAN_WAITS_ON"
	codeSettings = "KANBAN_SETTINGS"
)

var shaRE = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// validateCard checks a normalized card against the rules for its kind in lane.
func validateCard(c *Card, lane Lane) []problem {
	var ps []problem
	add := func(code, format string, args ...any) {
		ps = append(ps, problem{code, fmt.Sprintf(format, args...)})
	}
	text := func(name, v string, limit int) {
		if strings.ContainsAny(v, "\r\n") {
			add(codeField, "%s must be one line; put multi-line content in a list", name)
		}
		if n := utf8.RuneCountInString(v); n > limit {
			add(codeField, "%s is %d characters; the limit is %d", name, n, limit)
		}
	}
	list := func(name string, items []string) {
		if len(items) > maxListLen {
			add(codeField, "%s has %d items; the limit is %d", name, len(items), maxListLen)
		}
		for i, it := range items {
			if strings.TrimSpace(it) == "" {
				add(codeField, "%s[%d] is empty", name, i)
			}
			text(fmt.Sprintf("%s[%d]", name, i), it, maxText)
		}
	}
	stamp := func(name, v string) {
		if _, err := time.Parse(time.RFC3339, v); err != nil {
			add(codeField, "%s must be an RFC 3339 time, got %q", name, v)
		}
	}
	// options checks c.Options and c.Recommendation, which both kinds use, and returns the ids.
	options := func() map[string]bool {
		ids := map[string]bool{}
		for i, o := range c.Options {
			if len(o.ID) != 1 || !strings.Contains(optionIDSet, o.ID) || ids[o.ID] {
				add(codeField, "options[%d].id must be a distinct letter a to f, got %q", i, o.ID)
			}
			ids[o.ID] = true
			if strings.TrimSpace(o.Label) == "" {
				add(codeRequired, "options[%d].label is required", i)
			}
			text(fmt.Sprintf("options[%d].label", i), o.Label, maxTitle)
			text(fmt.Sprintf("options[%d].consequence", i), o.Consequence, maxText)
		}
		if r := c.Recommendation; r != nil && !ids[*r] {
			add(codeField, "recommendation %q is not one of the option ids", *r)
		}
		return ids
	}
	outcome := strVal(c.Outcome)

	if c.ID < 1 || c.ID > maxID {
		add(codeField, "id must be between 1 and %d", maxID)
	}
	if strings.TrimSpace(c.Title) == "" {
		add(codeRequired, "title is required")
	}
	text("title", c.Title, maxTitle)
	text("why", c.Why, maxText)
	stamp("created", c.Created)
	stamp("updated", c.Updated)

	seen := map[string]bool{}
	for _, b := range c.Badges {
		switch {
		case seen[b]:
			add(codeBadge, "badge %q appears twice", b)
		case b == BadgeBlocked || b == BadgeVerifying || b == BadgeStopping:
			add(codeBadge, "badge %q is derived and never stored", b)
		case b != BadgeDraft:
			add(codeBadge, "unknown badge %q", b)
		case lane != Ready || c.Kind != KindTask:
			add(codeBadge, "only task cards in ready can be drafts")
		}
		seen[b] = true
	}

	if Landed(lane) {
		if c.Outcome == nil {
			add(codeRequired, "cards in %s need an outcome", lane)
		}
	} else if c.Outcome != nil {
		add(codeField, "outcome is set only in review and done, got %q in %s", outcome, lane)
	}

	switch c.Kind {
	case KindTask:
		text("goal", c.Goal, maxText)
		list("done_when", c.DoneWhen)
		list("scope", c.Scope)
		if len(c.StartHere) > MaxStartHere {
			add(codeField, "start_here has %d items; the limit is %d", len(c.StartHere), MaxStartHere)
		}
		for i, it := range c.StartHere {
			if strings.TrimSpace(it) == "" {
				add(codeField, "start_here[%d] is empty", i)
			}
			text(fmt.Sprintf("start_here[%d]", i), it, MaxStartHereLen)
		}
		if len(c.Constraints) > maxListLen {
			add(codeField, "constraints has %d items; the limit is %d", len(c.Constraints), maxListLen)
		}
		for i, k := range c.Constraints {
			if strings.TrimSpace(k.Text) == "" {
				add(codeField, "constraints[%d].text is empty", i)
			}
			text(fmt.Sprintf("constraints[%d].text", i), k.Text, maxText)
			text(fmt.Sprintf("constraints[%d].source", i), k.Source, maxText)
		}
		ws := map[int]bool{}
		for _, w := range c.WaitsOn {
			switch {
			case w < 1 || w > maxID:
				add(codeField, "waits_on holds %d, not a card id", w)
			case w == c.ID:
				add(codeWaitsOn, "k%d waits on itself", c.ID)
			case ws[w]:
				add(codeField, "waits_on lists k%d twice", w)
			}
			ws[w] = true
		}
		if len(c.WaitsOn) > maxListLen {
			add(codeField, "waits_on has %d items; the limit is %d", len(c.WaitsOn), maxListLen)
		}
		if c.Ask != nil {
			text("ask", *c.Ask, maxText)
		}
		if c.Branch != nil {
			text("branch", *c.Branch, maxText)
		}
		if c.Landed != nil && !shaRE.MatchString(*c.Landed) {
			add(codeField, "landed must be a commit sha (7 to 64 hex characters), got %q", *c.Landed)
		}
		if c.ReopenedFrom != nil && (*c.ReopenedFrom < 1 || *c.ReopenedFrom > maxID) {
			add(codeField, "reopened_from must be a card id")
		}
		if c.Cost.Tokens < 0 {
			add(codeField, "cost.tokens must not be negative")
		}
		if c.Cost.USD != nil && *c.Cost.USD < 0 {
			add(codeField, "cost.usd must not be negative")
		}
		if a := c.Agent; a != nil {
			if a.Label == "" || a.Model == "" {
				add(codeRequired, "agent needs a label and a model")
			}
			if a.Client != "claude" && a.Client != "codex" {
				add(codeField, "agent.client must be claude or codex, got %q", a.Client)
			}
			text("agent.label", a.Label, maxTitle)
			text("agent.model", a.Model, maxTitle)
			stamp("agent.started", a.Started)
		}

		needsBody := (lane == Ready && !c.HasBadge(BadgeDraft)) || lane == InFlight ||
			(Landed(lane) && outcome == OutcomeLanded)
		if needsBody {
			if strings.TrimSpace(c.Goal) == "" {
				add(codeRequired, "goal is required once a card leaves draft")
			}
			if len(c.DoneWhen) == 0 {
				add(codeRequired, "done_when needs at least one check once a card leaves draft")
			}
		}
		if lane == InFlight && c.Agent == nil {
			add(codeRequired, "cards in in_flight need the agent that start registered")
		}
		if lane == WaitingOnMe && strVal(c.Ask) == "" {
			add(codeRequired, "cards in waiting_on_me need an ask (what they wait on you for)")
		}
		if lane != WaitingOnMe && c.Ask != nil && c.Reply == nil {
			add(codeField, "ask is set only in waiting_on_me, or kept with the reply that answered it")
		}
		if n := len(c.Options); n > 0 && (n < minOptions || n > maxOptions) {
			add(codeField, "a task asking the user to choose offers %d to %d options, got %d", minOptions, maxOptions, n)
		}
		if (len(c.Options) > 0 || c.Recommendation != nil) && c.Ask == nil {
			add(codeField, "options and recommendation belong to an ask")
		}
		ids := options()
		if r := c.Reply; r != nil {
			if lane == WaitingOnMe {
				add(codeField, "a replied task leaves waiting_on_me")
			}
			if r.Option == nil && r.Note == "" {
				add(codeRequired, "reply needs an option, a note, or both")
			}
			if r.Option != nil && !ids[*r.Option] {
				add(codeField, "reply.option %q is not one of the option ids", *r.Option)
			}
			text("reply.note", r.Note, maxText)
			stamp("reply.answered", r.Answered)
		}
		if Landed(lane) {
			switch outcome {
			case OutcomeLanded:
				if c.Landed == nil {
					add(codeRequired, "landed cards need the landing commit in landed")
				}
			case OutcomeDropped, "":
				if lane == Review && outcome != "" {
					add(codeField, "cards in review are landed work, got outcome %q", outcome)
				}
			default:
				add(codeField, "a task's outcome is landed or dropped, got %q", outcome)
			}
		}
	case KindDecision:
		if lane == Ready || lane == InFlight || lane == Review {
			add(codeKindLane, "decision cards live in waiting_on_me or done, not %s", lane)
		}
		if strings.TrimSpace(c.Question) == "" {
			add(codeRequired, "question is required")
		}
		text("question", c.Question, maxText)
		if len(c.Options) < minOptions {
			add(codeRequired, "a decision needs at least %d options", minOptions)
		}
		if len(c.Options) > maxOptions {
			add(codeField, "a decision has at most %d options, got %d", maxOptions, len(c.Options))
		}
		ids := options()
		if a := c.Answer; a != nil {
			if !ids[a.Option] {
				add(codeField, "answer.option %q is not one of the option ids", a.Option)
			}
			text("answer.note", a.Note, maxText)
			stamp("answer.answered", a.Answered)
			if a.RecordedIn != nil {
				text("answer.recorded_in", *a.RecordedIn, maxText)
			}
		}
		if lane == WaitingOnMe && c.Answer != nil {
			add(codeField, "an answered decision belongs in done")
		}
		if lane == Done {
			switch outcome {
			case OutcomeAnswered:
				if c.Answer == nil {
					add(codeRequired, "answered decisions need their answer")
				}
			case OutcomeDropped, "":
			default:
				add(codeField, "a decision's outcome is answered or dropped, got %q", outcome)
			}
		}
	default:
		add("KANBAN_KIND", "kind must be task or decision, got %q", c.Kind)
	}
	return ps
}

// invalidFrom turns problems into one invalid error naming the card.
func invalidFrom(id int, ps []problem) error {
	if len(ps) == 0 {
		return nil
	}
	msgs := make([]string, len(ps))
	for i, p := range ps {
		msgs[i] = p.msg
	}
	return errorf(CodeInvalid, "k%d: %s", id, strings.Join(msgs, "; "))
}

var (
	coats         = []string{"orange", "gray", "tuxedo", "calico", "black"}
	personalities = []string{"sleepy", "curious", "zoomies"}
)

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// validateSettings checks board settings and the cat roster.
func validateSettings(s Settings, cats []Cat) []problem {
	var ps []problem
	add := func(format string, args ...any) {
		ps = append(ps, problem{codeSettings, fmt.Sprintf(format, args...)})
	}
	if !contains([]string{"auto", "claude", "codex"}, s.CardAgent.Client) {
		add("settings.card_agent.client must be auto, claude, or codex, got %q", s.CardAgent.Client)
	}
	if m := s.CardAgent.Model; m == "" || strings.ContainsAny(m, "\r\n") || utf8.RuneCountInString(m) > maxTitle {
		add("settings.card_agent.model must be fast, orchestrator, or a model name, got %q", m)
	}
	if len(cats) > maxCats {
		add("cats holds %d cats; the limit is %d", len(cats), maxCats)
	}
	for i, c := range cats {
		if n := utf8.RuneCountInString(c.Name); n < 1 || n > maxCatName || strings.ContainsAny(c.Name, "\r\n") {
			add("cats[%d].name must be 1 to %d characters on one line", i, maxCatName)
		}
		if !contains(coats, c.Coat) {
			add("cats[%d].coat must be one of %s, got %q", i, strings.Join(coats, ", "), c.Coat)
		}
		if !contains(personalities, c.Personality) {
			add("cats[%d].personality must be one of %s, got %q", i, strings.Join(personalities, ", "), c.Personality)
		}
	}
	return ps
}
