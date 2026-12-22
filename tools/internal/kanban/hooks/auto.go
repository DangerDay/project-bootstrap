package hooks

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/autoland"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// settle lands merged cards before an auto-start (autoland.Check: the git poller ticks every 10 s,
// and orchestrators spawn the next card right after a merge) and returns the snapshot to go on
// with: a fresh one when anything landed, so the start and the brief see the card unblocked and
// name what landed.
func (h *hook) settle(sn *store.Snapshot) *store.Snapshot {
	if !autoland.Check(h.st, sn) {
		return sn
	}
	if fresh, err := h.st.Snapshot(); err == nil {
		return fresh
	}
	return sn
}

// autoStart starts the card an agent's label names (mapping rule 1, CONTRACT.md section 8), so
// the orchestrator never runs start: a Ready task that is neither draft nor blocked moves to In
// flight with this agent, as `start <id> --agent <label> --model <model> --client <client>` would,
// with the hook as actor and the agent's worktree branch when it has one. A card already In
// flight under the same label is left as it is; under another label it is left too, with one
// line in hook-errors.log. Drafts, blocked cards and other lanes are never started.
func (h *hook) autoStart(sn *store.Snapshot, in agentInfo) error {
	id := labelCard(sn, in.label)
	if id == 0 {
		return nil
	}
	v, ok := sn.View(id)
	if !ok || v.Card.Kind != store.KindTask {
		return nil
	}
	switch {
	case v.Lane == store.InFlight:
		h.sameAgent(v, in.label)
		return nil
	case v.Lane != store.Ready, v.Card.HasBadge(store.BadgeDraft), len(v.BlockedBy) > 0:
		return nil
	}
	client := h.client
	if client != "codex" {
		client = "claude"
	}
	branch := ""
	if cwd := h.str("cwd"); cwd != "" {
		if wt, ok := worktreeBranch(cwd); ok {
			branch = wt.branch
		}
	}
	_, err := h.st.Start(h.actor(), id, store.AgentRef{Label: in.label, Model: modelFor(in), Client: client}, branch)
	switch store.CodeOf(err) {
	case store.CodeInvalid:
		// Something got there first: a start by hand, another hook, or an edit that made it a
		// draft or blocked it.
		if cur, gerr := h.st.Get(id); gerr == nil && cur.Lane == store.InFlight {
			h.sameAgent(cur, in.label)
		}
		return nil
	case store.CodeLeaseHeld:
		h.logLine(fmt.Sprintf("k%d not started for %s: another session is the orchestrator", id, in.label))
		return nil
	}
	return err
}

// briefIntro heads the brief an agent gets in its context. It is plain task data, said openly:
// Codex agents decline to act on text that reads like hidden instructions.
const briefIntro = "Your task card from the agent-kanban board:\n"

// injectBrief puts the brief of the card an agent was spawned for in that agent's context, as
// SubagentStart additionalContext, which only the subagent sees (CONTRACT.md section 8), for the
// card briefTarget picks (a start by hand under a mistyped label still lets the card's real agent
// have it). sn is from before the auto-start, which changes nothing the brief shows.
func (h *hook) injectBrief(sn *store.Snapshot, label, key string) {
	if h.o.Brief == nil {
		return
	}
	if id := h.briefTarget(sn, label, key); id > 0 {
		h.inject("SubagentStart", briefIntro+h.o.Brief(sn, id))
	}
}

// workedBy reports whether a running agent other than key works card id: one mapped to it whose
// own label names it. An agent the timing rule mapped is a guess and does not count.
func workedBy(l *store.Live, id int, key string) bool {
	if l == nil {
		return false
	}
	for k, a := range l.Agents {
		if k == key || a == nil || a.Card != id || a.Stopped != nil {
			continue
		}
		if m := labelRE.FindStringSubmatch(a.Label); m != nil && m[1] == strconv.Itoa(id) {
			return true
		}
	}
	return false
}

// sameAgent leaves an In flight card alone, noting it when another label holds it. A card the
// agent form of brief started (model unknown) is expected to meet its own agent's label later.
func (h *hook) sameAgent(v *store.View, label string) {
	if a := v.Card.Agent; a != nil && a.Label != label && a.Model != "unknown" {
		h.logLine(fmt.Sprintf("k%d is in flight as %s; left it there for %s", v.Card.ID, a.Label, label))
	}
}

var descModel = regexp.MustCompile(`^\s*\[([^\]]+)\]`)

// modelFor is the model start records: the client's, else the [<model>] the dispatch rules put
// at the start of Claude's description, else unknown.
func modelFor(in agentInfo) string {
	m := strings.TrimSpace(in.model)
	switch strings.ToLower(m) {
	case "", "inherit", "default":
		if d := descModel.FindStringSubmatch(in.description); d != nil && strings.TrimSpace(d[1]) != "" {
			return strings.TrimSpace(d[1])
		}
		return "unknown"
	}
	return m
}

// verifyRE is a VERIFY line, tolerating the Markdown an agent may wrap it in: list markers,
// quotes, bold, and backticks.
var verifyRE = regexp.MustCompile("(?i)^([\\s>*_#`-]*)verify[*_`]*\\s*:[\\s*_`]*(pass|fail)(?:ed)?\\b[*_`]*[\\s:,-]*(.*)$")

// verifyLine finds the last `VERIFY: pass|fail <check: result>` line in an agent's final message.
// The instruction quoted back (pass|fail, or the <check: result> placeholder) is not a result.
func verifyLine(msg string) (status, text string, ok bool) {
	lines := strings.Split(strings.ReplaceAll(msg, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		m := verifyRE.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		// Drop what closes a wrapper the line opened: an unpaired backtick, or bold.
		text := strings.TrimSpace(m[3])
		if strings.Count(text, "`")%2 == 1 {
			text = strings.TrimSuffix(text, "`")
		}
		if strings.Contains(m[1], "*") {
			text = strings.TrimRight(text, "*")
		}
		text = strings.TrimSpace(text)
		if strings.HasPrefix(text, "|") || strings.EqualFold(text, "<check: result>") {
			continue
		}
		if text == "" {
			text = "(no details)"
		}
		return strings.ToLower(m[2]), text, true
	}
	return "", "", false
}

// verifyMax is the store's limit for one-line text, which note applies.
const verifyMax = 2000

// recordVerify records the VERIFY line of a stopping agent's final message on its card, exactly
// as `note <id> --verify` does, unless the agent already reported the same result with note.
func (h *hook) recordVerify(card int) error {
	if card <= 0 {
		return nil
	}
	status, text, ok := verifyLine(h.str("last_assistant_message"))
	if !ok {
		return nil
	}
	text = store.OneLine(text)
	if r := []rune(text); len(r) > verifyMax {
		text = string(r[:verifyMax])
	}
	if lc := h.st.PeekLive().Cards[strconv.Itoa(card)]; lc != nil && lc.Verify != nil &&
		lc.Verify.Status == status && lc.Verify.Text == text {
		return nil
	}
	return h.st.Note(h.actor(), card, text, status)
}
