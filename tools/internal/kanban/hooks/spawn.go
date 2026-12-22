package hooks

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// Claude Code's Agent tool calls pass through the pre-tool-use hook before the agent exists
// (CONTRACT.md section 8). That is where a Claude agent gets its card: the call's input holds
// the label and the prompt, it is the documented hook interface, it needs no waiting, and it
// handles several spawns in one message. Codex encrypts its spawn message, so Codex agents get
// their brief at SubagentStart instead.

// spawnStash is runtime/spawns/<tool_use_id>.json: what pre-tool-use decided for one Agent call,
// so that the agent it spawns maps to the card once its meta file names the call (toolUseId).
type spawnStash struct {
	Schema    int    `json:"schema"`
	Session   string `json:"session"`
	ToolUseID string `json:"tool_use_id"`
	Card      int    `json:"card"`
	Label     string `json:"label"`
	Model     string `json:"model"`
	At        string `json:"at"`
}

const (
	stashDir = "spawns"
	stashTTL = 24 * time.Hour
	// stashRecent is how long after a pre-tool-use capture SubagentStart takes it that the hook
	// is installed for the session, and skips waiting for the meta file.
	stashRecent = time.Hour
)

// preToolUse puts a card's brief into the Agent call that spawns its agent (Claude Code only).
// The call's label is its name, else the label the card its prompt names would get (the board's
// spawn line, "You work card k<id>"); its card is chosen as for SubagentStart injection. The hook
// starts a Ready card as auto-start does, records the call in runtime/spawns/, and prints
// updatedInput: the call's own input with the brief appended to its prompt. No permissionDecision:
// the user's permission rules apply as before. A call for no card prints nothing.
func (h *hook) preToolUse() error {
	if h.client == "codex" || h.agentID() != "" || h.o.Brief == nil {
		return nil
	}
	if tool := h.str("tool_name"); tool != "Agent" && tool != "Task" {
		return nil
	}
	input, ok := h.payload["tool_input"].(map[string]any)
	if !ok {
		return nil
	}
	prompt, _ := input["prompt"].(string)
	call := spawnCall{ID: h.str("tool_use_id"), Prompt: prompt}
	call.Name, _ = input["name"].(string)
	call.Description, _ = input["description"].(string)
	call.Model, _ = input["model"].(string)
	var in agentInfo
	in.fromSpawn(call)
	sn, err := h.st.Snapshot()
	if err != nil {
		return err
	}
	h.promptLabel(sn, &in)
	id := h.briefTarget(sn, in.label, "")
	if id <= 0 {
		return nil
	}
	sn = h.settle(sn)
	if err := h.autoStart(sn, in); err != nil {
		h.logError(err)
	}
	if call.ID != "" && safeID.MatchString(call.ID) {
		h.saveStash(spawnStash{Schema: 1, Session: h.session(), ToolUseID: call.ID, Card: id, Label: in.label,
			Model: modelFor(in), At: stamp(h.now)})
	}
	updated := map[string]any{}
	for k, v := range input {
		updated[k] = v
	}
	updated["prompt"] = strings.TrimRight(prompt, "\n") + "\n\n" + briefIntro + h.o.Brief(sn, id)
	var out preToolUseOutput
	out.HookSpecificOutput.HookEventName = "PreToolUse"
	out.HookSpecificOutput.UpdatedInput = updated
	h.output(out)
	return nil
}

// preToolUseOutput is the documented PreToolUse output that rewrites a tool call's input.
type preToolUseOutput struct {
	HookSpecificOutput struct {
		HookEventName string         `json:"hookEventName"`
		UpdatedInput  map[string]any `json:"updatedInput"`
	} `json:"hookSpecificOutput"`
}

// output sets the event's output to v as one JSON line, HTML characters unescaped.
func (h *hook) output(v any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) == nil {
		h.out = b.String()
	}
}

// briefTarget is the card an agent labelled label gets the brief of: the card a k<id> prefix
// names (a card that is gone gets the stop line), else the In flight card whose agent label it is.
// A card In flight under another label that a running agent of its own works (one other than key)
// is that agent's: 0, so a helper given the card's id is left alone.
func (h *hook) briefTarget(sn *store.Snapshot, label, key string) int {
	if label == "" {
		return 0
	}
	id := 0
	if m := labelRE.FindStringSubmatch(label); m != nil {
		id, _ = strconv.Atoi(m[1])
	} else {
		for _, c := range sn.Board.Lanes.InFlight {
			if card := sn.Cards[c]; card != nil && card.Agent != nil && card.Agent.Label == label {
				id = c
			}
		}
	}
	if id <= 0 {
		return 0
	}
	if v, ok := sn.View(id); ok && v.Lane == store.InFlight && v.Card.Agent != nil && v.Card.Agent.Label != label && workedBy(sn.Live, id, key) {
		return 0
	}
	return id
}

// saveStash records a pre-tool-use decision and drops records a day old.
func (h *hook) saveStash(s spawnStash) {
	h.st.WriteRuntime(stashDir+"/"+s.ToolUseID+".json", s)
	for _, old := range h.stashes() {
		if at, err := time.Parse(time.RFC3339Nano, old.At); err == nil && h.now.Sub(at) > stashTTL {
			h.st.RemoveRuntime(stashDir + "/" + old.ToolUseID + ".json")
		}
	}
}

// stash is the pre-tool-use record of Agent call toolUseID.
func (h *hook) stash(toolUseID string) (spawnStash, bool) {
	var s spawnStash
	if toolUseID == "" || !safeID.MatchString(toolUseID) {
		return s, false
	}
	if err := h.st.ReadRuntime(stashDir+"/"+toolUseID+".json", &s); err != nil || s.Schema != 1 || s.Label == "" {
		return spawnStash{}, false
	}
	return s, true
}

// stashes are every pre-tool-use record.
func (h *hook) stashes() []spawnStash {
	dir, err := h.st.RuntimePath(stashDir)
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []spawnStash
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() {
			continue
		}
		var s spawnStash
		if h.st.ReadRuntime(stashDir+"/"+e.Name(), &s) == nil && s.Schema == 1 && s.ToolUseID == name {
			out = append(out, s)
		}
	}
	return out
}

// preToolUseActive reports whether pre-tool-use recorded an Agent call for this session in the
// last hour: the hook is installed, so the brief went into the spawn and the agent maps through
// the record once its meta file is there.
func (h *hook) preToolUseActive() bool {
	session := h.session()
	for _, s := range h.stashes() {
		if at, err := time.Parse(time.RFC3339Nano, s.At); err == nil && s.Session == session && h.now.Sub(at) < stashRecent {
			return true
		}
	}
	return false
}

// fromStash fills the label and model from the pre-tool-use record of the call that spawned the
// agent, when there is one.
func (in *agentInfo) fromStash(s spawnStash) {
	in.label = s.Label
	if in.model == "" || in.model == "unknown" {
		in.model = s.Model
	}
}
