package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// laneArg reads --lane; dashes work as well as underscores.
func laneArg(s string) (store.Lane, error) {
	l := store.Lane(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "-", "_"))
	for _, lane := range store.AllLanes {
		if l == lane {
			return l, nil
		}
	}
	return "", usagef("--lane is ready, in_flight, waiting_on_me, review, or done, got %q", s)
}

const doneShown = 5

func cmdList(r *runner, p *parsed) error {
	if err := noArgs(p, "list"); err != nil {
		return err
	}
	if p.has("summary") {
		return cmdListSummary(r, p)
	}
	if p.has("client") {
		return usagef("--client goes with list --summary")
	}
	var only store.Lane
	if v, ok := p.get("lane"); ok {
		l, err := laneArg(v)
		if err != nil {
			return err
		}
		only = l
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	sn, err := st.Snapshot()
	if err != nil {
		return err
	}
	sn = settled(st, sn)
	bv := sn.BoardView()
	if r.json {
		return r.writeJSON(bv)
	}
	if r.server == nil {
		r.server = r.checkServer(st)
	}
	now := r.now().UTC()
	orch := "none"
	switch {
	case bv.Orchestrator.HeldBy(r.actor.Session):
		orch = "this session"
	case bv.Orchestrator.Connected:
		orch = fmt.Sprintf("other session (%s, %s)", orUnknown(bv.Orchestrator.Client), since(bv.Orchestrator.Since, now))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "board: %s | orchestrator: %s | server: %s\n", bv.Project, orch, r.server.status())
	lanes := []struct {
		lane  store.Lane
		views []*store.View
	}{{store.Ready, bv.Lanes.Ready}, {store.InFlight, bv.Lanes.InFlight},
		{store.WaitingOnMe, bv.Lanes.WaitingOnMe}, {store.Review, bv.Lanes.Review}, {store.Done, bv.Lanes.Done}}
	for _, l := range lanes {
		if only != "" && l.lane != only {
			continue
		}
		views := l.views
		if store.Landed(l.lane) && !p.has("all") && len(views) > doneShown {
			fmt.Fprintf(&b, "%s (%d, newest %d)\n", l.lane, len(views), doneShown)
			views = views[:doneShown]
		} else {
			fmt.Fprintf(&b, "%s (%d)\n", l.lane, len(views))
		}
		for _, v := range views {
			b.WriteString("  " + listLine(v, now) + "\n")
		}
	}
	r.printf("%s", b.String())
	return nil
}

// listLine is one card in list.
func listLine(v *store.View, now time.Time) string {
	c := v.Card
	head := fmt.Sprintf("k%d %s", c.ID, c.Title)
	switch v.Lane {
	case store.Ready:
		var tags []string
		if c.HasBadge(store.BadgeDraft) {
			tags = append(tags, "[draft]")
		}
		if len(v.BlockedBy) > 0 {
			tags = append(tags, "[blocked by "+idList(v.BlockedBy)+"]")
		}
		if c.Reply != nil {
			tags = append(tags, "[answered: "+replyText(c)+"]")
		}
		return join(head, " ", tags)
	case store.InFlight:
		var parts []string
		if c.Agent != nil {
			parts = append(parts, c.Agent.Model, since(c.Agent.Started, now))
		}
		if v.Live.Phase != "" {
			parts = append(parts, v.Live.Phase)
		}
		if v.Live.Stale {
			parts = append(parts, "stale")
		}
		if v.Live.Stop != nil {
			parts = append(parts, "stop: "+v.Live.Stop.Then)
		}
		if len(v.BlockedBy) > 0 {
			parts = append(parts, "blocked by "+idList(v.BlockedBy))
		}
		if v.Live.Note != "" {
			parts = append(parts, quote(cut(v.Live.Note, 80)))
		}
		return join(head, " | ", parts)
	case store.WaitingOnMe:
		if c.Kind == store.KindDecision {
			s := head + " [decision]"
			if c.Recommendation != nil {
				s += " rec: " + optionText(c, *c.Recommendation)
			}
			return s
		}
		s := head + " | ask: " + deref(c.Ask)
		if len(c.Options) > 0 {
			opts := make([]string, len(c.Options))
			for i, o := range c.Options {
				opts[i] = o.ID + ") " + o.Label
			}
			s += " | options: " + strings.Join(opts, ", ")
			if c.Recommendation != nil {
				s += " | rec: " + optionText(c, *c.Recommendation)
			}
		}
		return s
	case store.Review, store.Done:
		return join(head, " | ", doneParts(c))
	}
	return head
}

func doneParts(c *store.Card) []string {
	outcome := deref(c.Outcome)
	switch {
	case outcome == store.OutcomeLanded:
		return []string{"landed " + shortSHA(deref(c.Landed))}
	case outcome == store.OutcomeAnswered && c.Answer != nil:
		rec := "not recorded"
		if c.Answer.RecordedIn != nil {
			rec = "recorded in " + *c.Answer.RecordedIn
		}
		return []string{"answered " + optionText(c, c.Answer.Option), rec}
	case outcome != "":
		return []string{outcome}
	}
	return nil
}

// optionText is "b (Redis)".
func optionText(c *store.Card, id string) string {
	for _, o := range c.Options {
		if o.ID == id {
			return fmt.Sprintf("%s (%s)", id, o.Label)
		}
	}
	return id
}

// replyText is a task's reply the way an answer reads: `a (Allow) note: "only here"`, or the
// note alone.
func replyText(c *store.Card) string {
	r := c.Reply
	if r == nil {
		return ""
	}
	var parts []string
	if r.Option != nil {
		parts = append(parts, optionText(c, *r.Option))
	}
	if r.Note != "" {
		parts = append(parts, "note: "+quote(r.Note))
	}
	return strings.Join(parts, " ")
}

// printOptions writes a card's options, `  a) label: consequence`, and its recommendation.
func printOptions(line func(string, ...any), c *store.Card) {
	for _, o := range c.Options {
		if o.Consequence == "" {
			line("  %s) %s", o.ID, o.Label)
		} else {
			line("  %s) %s: %s", o.ID, o.Label, o.Consequence)
		}
	}
	rec := "none"
	if c.Recommendation != nil {
		rec = optionText(c, *c.Recommendation)
	}
	line("recommendation: %s", rec)
}

func join(head, sep string, parts []string) string {
	if len(parts) == 0 {
		return head
	}
	return head + sep + strings.Join(parts, sep)
}

func idList(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprintf("k%d", id)
	}
	return strings.Join(parts, ", ")
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// cut shortens s to n characters, ending in "..." when it was longer.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-3]) + "..."
}

func quote(s string) string { return `"` + s + `"` }

// since is the age of an RFC 3339 stamp, such as 12m; "?" when it does not parse.
func since(stamp string, now time.Time) string {
	t, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return "?"
	}
	return ageString(now.Sub(t))
}

// showCard prints one card in full.
func (r *runner) showCard(st *store.Store, v *store.View) {
	c := v.Card
	now := r.now().UTC()
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	list := func(name string, items []string) {
		if len(items) == 0 {
			line("%s: none", name)
			return
		}
		line("%s:", name)
		for _, it := range items {
			line("  - %s", it)
		}
	}
	badges := "none"
	if len(v.Badges) > 0 {
		badges = strings.Join(v.Badges, ", ")
	}
	line("k%d %s", c.ID, c.Title)
	line("lane: %s | kind: %s | badges: %s | rev: %s", v.Lane, c.Kind, badges, v.Rev)
	line("why: %s", orNone(c.Why))
	if c.Kind == store.KindDecision {
		line("question: %s", c.Question)
		printOptions(line, c)
		answer := "none"
		if a := c.Answer; a != nil {
			answer = optionText(c, a.Option)
			if a.Note != "" {
				answer += " note: " + quote(a.Note)
			}
			if a.RecordedIn != nil {
				answer += " | recorded in " + *a.RecordedIn
			} else {
				answer += " | not recorded"
			}
		}
		line("answer: %s", answer)
		if c.Outcome != nil {
			line("outcome: %s", *c.Outcome)
		}
		line("created: %s | updated: %s", c.Created, c.Updated)
		r.printf("%s", b.String())
		return
	}
	line("goal: %s", orNone(c.Goal))
	list("done when", c.DoneWhen)
	cons := make([]string, len(c.Constraints))
	for i, k := range c.Constraints {
		cons[i] = k.Text
		if k.Source != "" {
			cons[i] += " (" + k.Source + ")"
		}
	}
	list("constraints", cons)
	list("scope", c.Scope)
	if len(c.StartHere) > 0 {
		list("start here", c.StartHere)
	}
	waits := "none"
	if len(c.WaitsOn) > 0 {
		waits = idList(c.WaitsOn)
		if len(v.BlockedBy) > 0 {
			waits += " | blocked by " + idList(v.BlockedBy)
		}
	}
	line("waits on: %s", waits)
	if c.Ask != nil {
		line("ask: %s", *c.Ask)
		if len(c.Options) > 0 {
			printOptions(line, c)
		}
	}
	if c.Reply != nil {
		line("reply: %s", replyText(c))
	}
	cost := fmt.Sprintf("%d tokens", c.Cost.Tokens)
	if c.Cost.USD != nil && *c.Cost.USD > 0 { // boards saved before the store fix can hold 0 for "no dollars"
		cost += fmt.Sprintf(" ($%.2f)", *c.Cost.USD)
	}
	line("branch: %s | landed: %s | cost: %s", orNone(deref(c.Branch)), orNone(deref(c.Landed)), cost)
	if c.Outcome != nil {
		line("outcome: %s", *c.Outcome)
	}
	if c.ReopenedFrom != nil {
		line("reopened from: k%d", *c.ReopenedFrom)
	}
	line("created: %s | updated: %s", c.Created, c.Updated)
	if a := c.Agent; a != nil {
		line("agent: %s | %s | %s | started %s ago", a.Label, a.Model, a.Client, since(a.Started, now))
	}
	if v.Lane == store.InFlight {
		lv := v.Live
		phase := orNone(lv.Phase)
		if lv.Stale {
			phase += " | stale (no activity since " + orNone(lv.LastActivity) + ")"
		}
		line("phase: %s", phase)
		if lv.Note != "" {
			line("note: %s (%s ago)", quote(lv.Note), since(lv.NoteAt, now))
		} else {
			line("note: none")
		}
		if lv.Verify != nil {
			line("verify: %s %s (%s ago)", lv.Verify.Status, quote(lv.Verify.Text), since(lv.Verify.At, now))
		} else {
			line("verify: none")
		}
		if lv.Stop != nil {
			line("stop: %s (requested %s ago)", lv.Stop.Then, since(lv.Stop.Requested, now))
		}
		for _, a := range lv.Agents {
			state := "running"
			if a.Stopped != nil {
				state = "stopped " + since(*a.Stopped, now) + " ago"
			}
			line("hook agent: %s %s (%s, %s) %s", a.Key, orNone(a.Label), orNone(a.AgentType), orNone(a.Model), state)
		}
		if msgs := unreadMessages(st, v); len(msgs) > 0 {
			line("unread messages:")
			for _, m := range msgs {
				line("  - %s ago: %s", since(m.At, now), quote(m.Text))
			}
		}
	}
	r.printf("%s", b.String())
}

// chatMessage is the part of a chat.message event's transcript line show needs.
type chatMessage struct {
	At   string `json:"at"`
	To   string `json:"to"`
	Role string `json:"role"`
	Text string `json:"text"`
}

// unreadMessages are the newest five messages the user sent the orchestrator on an In flight
// card since the card's latest note, which is how the orchestrator answers them. They come from
// the event log, so a trimmed log can drop very old ones.
func unreadMessages(st *store.Store, v *store.View) []chatMessage {
	evs, err := st.ReadEvents(0)
	if err != nil {
		return nil
	}
	afterT, _ := time.Parse(time.RFC3339Nano, v.Live.NoteAt)
	if v.Card.Agent != nil {
		if t, err := time.Parse(time.RFC3339Nano, v.Card.Agent.Started); err == nil && t.After(afterT) {
			afterT = t
		}
	}
	var out []chatMessage
	for _, ev := range evs {
		if ev.Type != "chat.message" || ev.Card != v.Card.ID {
			continue
		}
		var data struct {
			Message chatMessage `json:"message"`
		}
		if json.Unmarshal(ev.Data, &data) != nil {
			continue
		}
		m := data.Message
		if m.To != "orchestrator" || m.Role != "user" {
			continue
		}
		if at, err := time.Parse(time.RFC3339Nano, m.At); err == nil && !afterT.IsZero() && !at.After(afterT) {
			continue
		}
		out = append(out, m)
	}
	if len(out) > 5 {
		out = out[len(out)-5:]
	}
	return out
}
