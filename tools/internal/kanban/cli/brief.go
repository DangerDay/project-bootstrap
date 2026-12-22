package cli

import (
	"fmt"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

func cmdBrief(r *runner, p *parsed) error {
	id, err := oneID(p, "brief", 0)
	if err != nil {
		return err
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
	v, ok := sn.View(id)
	if !ok {
		if why, bad := sn.Unreadable[id]; bad {
			return &store.Error{Code: store.CodeInternal, Message: why}
		}
		return &store.Error{Code: store.CodeNotFound, Message: fmt.Sprintf("no card k%d on the board", id)}
	}
	if v.Card.Kind != store.KindTask {
		return &store.Error{Code: store.CodeInvalid, Message: fmt.Sprintf("k%d is a decision; brief takes a task", id)}
	}
	if v.Card.HasBadge(store.BadgeDraft) {
		return &store.Error{Code: store.CodeInvalid, Message: fmt.Sprintf(
			"k%d is a draft the user is still shaping; it gets a brief once marked ready", id)}
	}
	d := newDispatch(v.Card, strings.TrimSpace(p.str("model")), client, r.env.GOOS)
	if r.json {
		return r.writeJSON(struct {
			Label  string `json:"label"`
			Client string `json:"client"`
			Start  string `json:"start"`
			Prompt string `json:"prompt"`
			Spawn  string `json:"spawn"`
			Brief  string `json:"brief"`
		}{d.label, client, d.start, d.prompt, d.spawn(), renderBrief(sn, v)})
	}
	if p.has("dispatch") {
		r.printf("Spawn: %s\n", d.spawn())
		return nil
	}
	// An agent spawned right after a merge: land merged work first, as the hooks do, so its card is
	// unblocked and its brief names what landed.
	if fresh := settled(st, sn); fresh != sn {
		if fv, ok := fresh.View(id); ok {
			sn, v = fresh, fv
		}
	}
	text := renderBrief(sn, v)
	startForAgent(st, v, strings.TrimSpace(p.str("model")), client)
	r.printf("%s", text)
	return nil
}

// startForAgent is the agent form's fallback start. An agent runs its own brief when the hooks
// gave it none, which is also when they could not start its card: no hooks, or a spawn without
// the label they map by (an orchestrator can leave the Agent name out). So a Ready task that is
// not blocked starts here, as actor agent, with a label derived from the card and the model the
// spawn prompt passed (--model; the orchestrator fills it in), else unknown; the hooks' timing
// rule (mapping rule 3) then attaches the agent on its next tool call. It needs no lease, so it
// carries no session: the dispatch already happened. A card already In flight, or in any other
// lane, is left alone. Best effort and silent: the brief prints either way.
func startForAgent(st *store.Store, v *store.View, model, client string) {
	if v.Lane != store.Ready || len(v.BlockedBy) > 0 {
		return
	}
	if model == "" || model == "<model>" {
		model = "unknown"
	}
	ref := store.AgentRef{Label: briefLabel(v.Card.ID, v.Card.Title, model, client), Model: model, Client: client}
	st.Start(store.Actor{By: "agent", Client: client}, v.Card.ID, ref, "")
}

// launcherFor is the project launcher as the client's shell runs it: Codex runs PowerShell on
// Windows, which needs the .cmd; Claude Code runs Git Bash there.
func launcherFor(client, goos string) string {
	if client == "codex" && goos == "windows" {
		return `.agent-kanban\agent-kanban.cmd`
	}
	return ".agent-kanban/agent-kanban"
}

// dispatch is what the orchestrator needs to hand a card to an agent: the label and the one-line
// prompt to spawn it with. Hooks start the card at spawn; start is the command that does it by
// hand, for clients without hooks.
type dispatch struct {
	label, model, client, start, prompt string
}

func newDispatch(c *store.Card, model, client, goos string) dispatch {
	d := dispatch{label: briefLabel(c.ID, c.Title, model, client), model: model, client: client}
	if d.model == "" {
		d.model = "<model>"
	}
	d.start = fmt.Sprintf("%s start %d --agent %s --model %s", launcherFor(client, goos), c.ID, d.label, shellWord(d.model))
	if c.Branch != nil {
		d.start += " --branch " + shellWord(*c.Branch)
	}
	if client == "codex" {
		d.start += " --client codex"
	}
	d.prompt = spawnPrompt(fmt.Sprint(c.ID), d.model, client, goos)
	return d
}

// spawnPrompt is the one line an agent is spawned with; id is a card id, or <id> in the summary's
// template, and model the model, or <model>. The subagent hook puts the brief in the agent's
// context, so the command is only the fallback; it carries the model because without hooks
// nothing else tells the board which one runs the card. Every byte of it is the orchestrator's
// output, paid on every spawn. Claude agents are told the Bash tool, because a PowerShell call
// cannot run the POSIX launcher.
func spawnPrompt(id, model, client, goos string) string {
	run := fmt.Sprintf("`%s brief %s --model %s`", launcherFor(client, goos), id, shellWord(model))
	if client != "codex" {
		run += " (Bash tool)"
	}
	return fmt.Sprintf("You work card k%s. Your brief is in context; if missing, run %s.", id, run)
}

// spawn is brief --dispatch: how to spawn the agent, label and prompt included. Codex forks the
// parent's whole history unless fork_turns says otherwise, which costs the agent the
// orchestrator's context and ignores the model; "none" gives it only its brief and the prompt.
func (d dispatch) spawn() string {
	if d.client == "codex" {
		return fmt.Sprintf(`spawn_agent, task_name "%s", fork_turns "none", model %s, message "%s"`, d.label, shellWord(d.model), d.prompt)
	}
	return fmt.Sprintf(`Agent tool, name "%s", description starting "[%s]", prompt "%s"`, d.label, d.model, d.prompt)
}

// renderBrief is the agent's brief (CONTRACT.md section 9.2), addressed to the agent and kept
// short: it reaches the agent's context on every dispatch. Hooks and git show the agent working
// and the subagent-stop hook records its VERIFY line, so with hooks it makes no other board
// calls. Cards that landed in the same files since the card was written are named
// (landedSection).
func renderBrief(sn *store.Snapshot, v *store.View) string {
	c := v.Card
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("Card k%d: %s", c.ID, c.Title)
	if r := c.Reply; r != nil {
		// The user answered on the board what the card waited on them for; the agent acts on it.
		if c.Ask != nil {
			line("Asked: %s", *c.Ask)
		}
		var parts []string
		if r.Option != nil {
			parts = append(parts, c.OptionLabel(*r.Option))
		}
		if r.Note != "" {
			parts = append(parts, r.Note)
		}
		line("User answered: %s", strings.Join(parts, "; "))
	}
	line("Goal: %s", c.Goal)
	if c.Why != "" {
		line("Why: %s", c.Why)
	}
	if len(c.Constraints) > 0 {
		line("Constraints:")
		for _, k := range c.Constraints {
			if k.Source != "" {
				line("- %s (%s)", k.Text, k.Source)
			} else {
				line("- %s", k.Text)
			}
		}
	}
	if len(c.Scope) > 0 {
		line("Scope: %s", strings.Join(c.Scope, ", "))
	}
	if len(c.StartHere) > 0 {
		line("Start here:")
		for _, s := range c.StartHere {
			line("- %s", s)
		}
	}
	if len(c.WaitsOn) > 0 {
		blocked := map[int]bool{}
		for _, id := range v.BlockedBy {
			blocked[id] = true
		}
		parts := make([]string, len(c.WaitsOn))
		for i, id := range c.WaitsOn {
			parts[i] = fmt.Sprintf("k%d", id)
			if blocked[id] {
				continue
			}
			if lane, _, ok := sn.Board.Lanes.Find(id); ok && store.Landed(lane) {
				parts[i] += " (done)"
			} else if !ok {
				parts[i] += " (gone)"
			}
		}
		line("Waits on: %s", strings.Join(parts, ", "))
	}
	b.WriteString(landedSection(sn, c))
	line("Done when:")
	for _, it := range c.DoneWhen {
		line("- %s", it)
	}
	line("Report: files changed; commands run, exit status, verdict; uncertainty; `Did NOT do/check: ...`.")
	line("End it with one line: `VERIFY: pass|fail <check: result>`. Run the Done when checks once, after your last edit. Work alone; commit on your branch before reporting; never edit .agent-kanban/.")
	return b.String()
}

// agentText is what an agent spawned for card id gets in its context (CONTRACT.md section 9.2):
// the brief, or, for a card that cannot be worked, why it must stop and report instead of
// starting. Drafts, blocked cards, decisions, Done cards and missing cards stop it; the hooks
// start only a Ready task that is neither draft nor blocked.
func agentText(sn *store.Snapshot, id int) string {
	stop := func(why string) string {
		return fmt.Sprintf("Card k%d %s. Do not start work: stop and report that to the orchestrator.\n", id, why)
	}
	v, ok := sn.View(id)
	switch {
	case !ok:
		if _, bad := sn.Unreadable[id]; bad {
			return stop("cannot be read (run agent-kanban check)")
		}
		return stop("is not on the board")
	case v.Card.Kind != store.KindTask:
		return stop("is a decision for the user, not a task")
	case v.Card.HasBadge(store.BadgeDraft):
		return stop("is a draft the user is still shaping")
	case store.Landed(v.Lane):
		return stop("is already done")
	case len(v.BlockedBy) > 0 && v.Lane != store.InFlight:
		return stop("is blocked by " + idList(v.BlockedBy))
	}
	return renderBrief(sn, v)
}

// shellWord quotes s for the start command when it holds anything a shell would split or expand.
func shellWord(s string) string {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._:/@+-<>", r)) {
			return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
		}
	}
	return s
}

// briefLabel is k<id>-<slug>-<model> for Claude and k<id>_<slug>_<model> for Codex.
func briefLabel(id int, title, model, client string) string {
	sep := "-"
	if client == "codex" {
		sep = "_"
	}
	parts := []string{fmt.Sprintf("k%d", id)}
	if slug := slugify(title, sep); slug != "" {
		parts = append(parts, slug)
	}
	if model == "" {
		parts = append(parts, "<model>")
	} else if m := strings.Join(words(model), sep); m != "" {
		parts = append(parts, m)
	} else {
		parts = append(parts, "<model>")
	}
	return strings.Join(parts, sep)
}

// words lowercases s and splits it on every run of characters other than ASCII letters and
// digits.
func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
}

// slugStop are words a slug never ends on, so "Add --json flag to export" gives add-json-flag
// rather than add-json-flag-to.
var slugStop = map[string]bool{"a": true, "an": true, "the": true, "to": true, "of": true, "for": true,
	"and": true, "or": true, "in": true, "on": true, "at": true, "by": true, "with": true, "from": true,
	"into": true, "as": true, "is": true}

const slugMax = 24

// slugify is the label's middle: the title's first four words, without a dangling connector
// word, at most 24 characters.
func slugify(title, sep string) string {
	w := words(title)
	if len(w) > 4 {
		w = w[:4]
	}
	for {
		for len(w) > 1 && slugStop[w[len(w)-1]] {
			w = w[:len(w)-1]
		}
		if len(w) <= 1 || len(strings.Join(w, sep)) <= slugMax {
			break
		}
		w = w[:len(w)-1]
	}
	s := strings.Join(w, sep)
	if len(s) > slugMax {
		s = s[:slugMax]
	}
	return s
}
