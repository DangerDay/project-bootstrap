package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// summaryShown caps each list in the summary; summaryBlockedShown caps the blocked cards, which
// are listed only so their labels are at hand once a merge unblocks them.
const (
	summaryShown        = 5
	summaryBlockedShown = 3
)

// summaryHead opens every summary. Orchestrators given the summary still ran list first, and
// land after merges the git poller lands by itself; this says plainly that neither is needed.
const summaryHead = "This is the current board; no `list` needed. Merging a card's branch into main lands it; no `land` needed."

// summaryText is the orchestrator's board summary (CONTRACT.md section 4, list --summary). The
// session-start hook puts it in the orchestrator's context at session start, on resume, and
// after a compaction, so it carries what dispatch needs and stays small: lane counts, the Ready
// cards to dispatch with their spawn labels and the one prompt they share, what is In flight,
// and what waits on the orchestrator. It reads only files.
func summaryText(sn *store.Snapshot, session, client, goos string, now time.Time) string {
	bv := sn.BoardView()
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("%s", summaryHead)
	if ls := bv.Orchestrator; ls.Connected && !ls.HeldBy(session) {
		line("Another session (%s) is the orchestrator: read and add cards here, but do not dispatch.", orUnknown(ls.Client))
	}

	var todo, blocked []*store.View
	drafts := 0
	for _, v := range bv.Lanes.Ready {
		switch {
		case v.Card.HasBadge(store.BadgeDraft):
			drafts++
		case len(v.BlockedBy) > 0:
			blocked = append(blocked, v)
		default:
			todo = append(todo, v)
		}
	}
	ready := fmt.Sprintf("%d ready", len(bv.Lanes.Ready))
	if len(bv.Lanes.Ready) > 0 {
		parts := []string{fmt.Sprintf("%d to dispatch", len(todo))}
		if drafts > 0 {
			parts = append(parts, fmt.Sprintf("%d draft", drafts))
		}
		if len(blocked) > 0 {
			parts = append(parts, fmt.Sprintf("%d blocked", len(blocked)))
		}
		ready += " (" + strings.Join(parts, ", ") + ")"
	}
	// Review is landed work the user may look at: it counts as done and needs nothing from the
	// orchestrator, so it is only a count.
	done := fmt.Sprintf("%d done", len(bv.Lanes.Review)+len(bv.Lanes.Done))
	if n := len(bv.Lanes.Review); n > 0 {
		done += fmt.Sprintf(" (%d in review)", n)
	}
	line("Board: %s, %d in flight, %d waiting on me, %s.", ready, len(bv.Lanes.InFlight),
		len(bv.Lanes.WaitingOnMe), done)
	if n := len(sn.Unreadable); n > 0 {
		line("%d card files cannot be read: run check.", n)
	}

	if len(todo) > 0 || len(blocked) > 0 {
		prompt := spawnPrompt("<id>", "<model>", client, goos)
		if client == "codex" {
			line(`Dispatch top first with spawn_agent: task_name = the label with <model> filled in (lowercase, _ for other chars), fork_turns "none", model <model>, message "%s"`, prompt)
		} else {
			line(`Dispatch top first with the Agent tool: name = the label with <model> filled in (lowercase, - for other chars), description "[<model>] <task>", prompt "%s"`, prompt)
		}
		for i, v := range todo {
			if i == summaryShown {
				line("  and %d more (run list)", len(todo)-i)
				break
			}
			line("  k%d %s: %s", v.Card.ID, cut(v.Card.Title, watchTitleMax), briefLabel(v.Card.ID, v.Card.Title, "", client))
		}
		// Blocked cards with their labels: once a merge unblocks one, the orchestrator dispatches it
		// from here instead of running list. The hooks land a merged card it waits on at spawn.
		if len(blocked) > 0 {
			line("Blocked until what they wait on merges:")
			for i, v := range blocked {
				if i == summaryBlockedShown {
					line("  and %d more (run list)", len(blocked)-i)
					break
				}
				line("  k%d %s (after %s): %s", v.Card.ID, cut(v.Card.Title, watchTitleMax), idList(v.BlockedBy),
					briefLabel(v.Card.ID, v.Card.Title, "", client))
			}
		}
	}

	var flying []string
	for _, v := range bv.Lanes.InFlight {
		var parts []string
		if a := v.Card.Agent; a != nil {
			parts = append(parts, a.Label, since(a.Started, now))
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
		if vr := v.Live.Verify; vr != nil {
			parts = append(parts, "verify "+vr.Status)
		}
		item := fmt.Sprintf("k%d %s", v.Card.ID, cut(v.Card.Title, watchTitleMax))
		if len(parts) > 0 {
			item += " (" + strings.Join(parts, ", ") + ")"
		}
		flying = append(flying, item)
	}
	summaryList(&b, "In flight", flying)

	var waiting []string
	for _, v := range bv.Lanes.WaitingOnMe {
		item := fmt.Sprintf("k%d %s", v.Card.ID, cut(v.Card.Title, watchTitleMax))
		if v.Card.Kind == store.KindDecision {
			item += " [decision]"
		} else if v.Card.Ask != nil {
			ask := "ask: " + cut(*v.Card.Ask, watchTitleMax)
			if n := len(v.Card.Options); n > 0 {
				ask += fmt.Sprintf("; %d options", n)
			}
			item += " (" + ask + ")"
		}
		waiting = append(waiting, item)
	}
	summaryList(&b, "Waiting on me", waiting)

	// A task the user answered on the board is back in Ready with the reply; its next brief
	// carries it. Flag it so the orchestrator knows the wait is over.
	var replied []string
	for _, v := range bv.Lanes.Ready {
		if v.Card.Reply != nil {
			replied = append(replied, fmt.Sprintf("k%d answered: %s", v.Card.ID, cut(replyGist(v.Card), watchTextMax)))
		}
	}
	summaryList(&b, "Answered on the board", replied)

	var answered []string
	for _, v := range bv.Lanes.Done {
		c := v.Card
		if c.Kind == store.KindDecision && c.Answer != nil && c.Answer.RecordedIn == nil {
			answered = append(answered, fmt.Sprintf("k%d %s: %s", c.ID, cut(c.Title, watchTitleMax), optionText(c, c.Answer.Option)))
		}
	}
	if summaryList(&b, "Answered, not recorded", answered) {
		line("Record each where it belongs, then `land <id> --recorded-in <path>`.")
	}
	return b.String()
}

// replyGist is a reply in a few words: the chosen option's label, the quoted note, or both.
func replyGist(c *store.Card) string {
	r := c.Reply
	switch {
	case r.Option == nil:
		return quote(r.Note)
	case r.Note == "":
		return c.OptionLabel(*r.Option)
	}
	return c.OptionLabel(*r.Option) + ", note " + quote(r.Note)
}

// summaryList writes "Name: a; b; c" with at most summaryShown items, and reports whether it wrote.
func summaryList(b *strings.Builder, name string, items []string) bool {
	if len(items) == 0 {
		return false
	}
	more := ""
	if len(items) > summaryShown {
		more = fmt.Sprintf("; and %d more (run list)", len(items)-summaryShown)
		items = items[:summaryShown]
	}
	fmt.Fprintf(b, "%s: %s%s\n", name, strings.Join(items, "; "), more)
	return true
}

// cmdListSummary is list --summary: the text the session-start hook injects, for clients
// without hooks. Like the hook, it starts the session's watch cursor if it has none, so a later
// watch reports only what changed after it.
func cmdListSummary(r *runner, p *parsed) error {
	if p.has("lane") || p.has("all") {
		return usagef("list --summary takes no --lane or --all")
	}
	client, err := r.clientFlag(p)
	if err != nil {
		return err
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
	startCursor(st, r.actor.Session, sn.Seq)
	text := summaryText(sn, r.actor.Session, client, r.env.GOOS, r.now().UTC())
	if r.json {
		return r.writeJSON(struct {
			Summary string `json:"summary"`
		}{text})
	}
	r.printf("%s", text)
	return nil
}

// hookSummary is the session-start hook's text: the summary, with the session's watch cursor
// started at the snapshot it shows, so its first prompt-submit reports only what is new.
func (r *runner) hookSummary(st *store.Store, a store.Actor, client string) (string, error) {
	sn, err := st.Snapshot()
	if err != nil {
		return "", err
	}
	sn = settled(st, sn)
	startCursor(st, a.Session, sn.Seq)
	if client != "codex" {
		client = "claude"
	}
	return summaryText(sn, a.Session, client, r.env.GOOS, r.now().UTC()), nil
}
