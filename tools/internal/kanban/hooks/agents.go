package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/autoland"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// agentInfo is what the client says about a subagent beyond its id. description is Claude's
// Agent tool description, which starts with [<model>] by the dispatch rules. metaSeen says Claude's
// meta file was there; promptCard is the card the agent's own prompt names, read only when
// there is no label.
type agentInfo struct {
	label, model, agentType, description string
	metaSeen                             bool
	promptCard                           int
}

// The start hook waits up to metaWait for a Claude subagent's label. Claude Code 2.1.288 wrote the
// meta file it lives in 24 to 360 ms after SubagentStart fired; 2.1.289 writes it, and the first
// line of the agent's transcript, only after the SubagentStart hooks return, so there the label
// comes from the Agent call in the parent's transcript instead (claudeSpawn), which is re-read at
// most every spawnStep. Variables so tests can shorten them.
var (
	metaWait  = 800 * time.Millisecond
	metaStep  = 10 * time.Millisecond
	spawnStep = 50 * time.Millisecond
)

// rolloutLineMax bounds the first line of a Codex rollout, which holds the base instructions.
const rolloutLineMax = 4 << 20

// info reads the subagent's label, model, and type, retrying for up to wait while the label is
// missing. For Claude it also looks for the Agent call that spawned the agent; one without a name
// still names the card in its prompt. With neither, the agent's own prompt is read from its
// transcript: a meta file without a name means the spawn gave none, and once the transcript's
// first line is there too, waiting longer finds nothing more.
func (h *hook) info(agentID string, wait time.Duration) agentInfo {
	deadline := time.Now().Add(wait)
	var spawn *spawnCall
	var spawnAt time.Time
	for {
		in := h.readInfo(agentID)
		if h.client == "codex" {
			if in.label != "" || !time.Now().Before(deadline) {
				return in
			}
			time.Sleep(metaStep)
			continue
		}
		if in.label == "" && spawn == nil && time.Since(spawnAt) >= spawnStep {
			spawnAt = time.Now()
			if sp, ok := h.claudeSpawn(agentID); ok {
				spawn = &sp
			}
		}
		if in.label == "" && spawn != nil {
			if s, ok := h.stash(spawn.ID); ok {
				in.fromStash(s)
			} else {
				in.fromSpawn(*spawn)
			}
		}
		prompted := false
		if in.label == "" && spawn == nil {
			in.promptCard, prompted = h.promptCard(agentID)
		}
		if in.label != "" || spawn != nil || (in.metaSeen && prompted) || !time.Now().Before(deadline) {
			return in
		}
		time.Sleep(metaStep)
	}
}

// spawnCall is the input of the Agent tool call that spawned a Claude subagent.
type spawnCall struct {
	ID           string `json:"-"`
	Name         string `json:"name"`
	Prompt       string `json:"prompt"`
	Description  string `json:"description"`
	Model        string `json:"model"`
	SubagentType string `json:"subagent_type"`
}

// fromSpawn fills what the meta file did not give from the spawning call: its name is the label;
// without one, the card its prompt names.
func (in *agentInfo) fromSpawn(sp spawnCall) {
	in.label = strings.TrimSpace(sp.Name)
	if in.label == "" {
		if m := spawnPromptRE.FindStringSubmatch(sp.Prompt); m != nil {
			in.promptCard, _ = strconv.Atoi(m[1])
		}
	}
	if in.description == "" {
		in.description = sp.Description
	}
	if in.model == "" {
		in.model = strings.TrimSpace(sp.Model)
	}
}

// parentTail bounds how much of the parent's transcript claudeSpawn reads: the spawning call is in
// its last lines.
const parentTail = 512 << 10

var launchedRE = regexp.MustCompile(`agentId: ([A-Za-z0-9_-]+)`)

// claudeSpawn finds the Agent tool call that spawned Claude subagent agentID in the tail of the
// parent session's transcript (transcript_path), which Claude writes before SubagentStart fires.
// A call is this agent's when its result names the agent (a background launch's result says
// "agentId: <id>"), else when it is the only Agent call of the agent's type that no other
// subagent claims, by its launch result or by the toolUseId of its meta file. Parallel foreground
// spawns can leave more than one unclaimed call: then ok is false and nothing is guessed.
func (h *hook) claudeSpawn(agentID string) (call spawnCall, ok bool) {
	parent := h.str("transcript_path")
	if parent == "" || agentID == "" || !safeID.MatchString(agentID) {
		return spawnCall{}, false
	}
	f, err := os.Open(parent)
	if err != nil {
		return spawnCall{}, false
	}
	data, err := readTail(f, parentTail)
	f.Close()
	if err != nil {
		return spawnCall{}, false
	}
	var calls []spawnCall
	claimed := map[string]bool{}
	type block struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		if !bytes.Contains(line, []byte(`"tool_use`)) && !bytes.Contains(line, []byte(`"tool_result"`)) {
			continue
		}
		var entry struct {
			Message struct {
				Content []block `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil {
			continue
		}
		for _, b := range entry.Message.Content {
			switch {
			case b.Type == "tool_use" && (b.Name == "Agent" || b.Name == "Task"):
				var sp spawnCall
				if json.Unmarshal(b.Input, &sp) == nil {
					sp.ID = b.ID
					calls = append(calls, sp)
				}
			case b.Type == "tool_result":
				if m := launchedRE.FindSubmatch(b.Content); m != nil {
					if string(m[1]) == agentID {
						for _, c := range calls {
							if c.ID == b.ToolUseID {
								return c, true
							}
						}
					}
					claimed[b.ToolUseID] = true
				}
			}
		}
	}
	dir := filepath.Join(strings.TrimSuffix(parent, ".jsonl"), "subagents")
	metas, _ := filepath.Glob(filepath.Join(dir, "agent-*.meta.json"))
	for _, p := range metas {
		if strings.HasSuffix(p, "agent-"+agentID+".meta.json") {
			continue
		}
		var m struct {
			ToolUseID string `json:"toolUseId"`
		}
		if data, err := os.ReadFile(p); err == nil && json.Unmarshal(data, &m) == nil && m.ToolUseID != "" {
			claimed[m.ToolUseID] = true
		}
	}
	agentType := h.str("agent_type")
	var open []spawnCall
	for _, c := range calls {
		t := c.SubagentType
		if t == "" {
			t = "general-purpose"
		}
		if !claimed[c.ID] && (agentType == "" || t == agentType) {
			open = append(open, c)
		}
	}
	if len(open) != 1 {
		return spawnCall{}, false
	}
	return open[0], true
}

// readTail reads the last max bytes of f, from the first line that starts inside them.
func readTail(f *os.File, max int64) ([]byte, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := info.Size() - max
	if off < 0 {
		off = 0
	}
	data := make([]byte, info.Size()-off)
	n, err := f.ReadAt(data, off)
	if err != nil && err != io.EOF {
		return nil, err
	}
	data = data[:n]
	if off > 0 {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	return data, nil
}

// readInfo is the label, model, and type: for Claude from the meta file beside the subagent's
// transcript (undocumented, read best-effort); for Codex from the payload, else from the child
// rollout's session_meta, whose agent_path ends in the spawn's task_name.
func (h *hook) readInfo(agentID string) agentInfo {
	in := agentInfo{agentType: h.str("agent_type"), model: h.str("model")}
	if h.client != "claude" {
		in.label = h.str("task_name", "agent_name", "name", "nickname")
		if in.agentType == "" {
			in.agentType = h.str("role")
		}
		if in.label == "" {
			in.label = h.codexLabel(agentID)
		}
	}
	if h.client != "codex" && in.label == "" {
		meta := h.claudeMeta(agentID)
		in.metaSeen = meta != nil
		in.label = asString(meta["name"])
		if m := asString(meta["model"]); m != "" {
			in.model = m
		}
		if in.agentType == "" {
			in.agentType = asString(meta["agentType"])
		}
		in.description = asString(meta["description"])
		// An unnamed spawn: the pre-tool-use record of the call the meta file names has its label.
		if s, ok := h.stash(asString(meta["toolUseId"])); ok && in.label == "" {
			in.fromStash(s)
		}
	}
	return in
}

// claudeMeta is agent-<id>.meta.json: beside agent_transcript_path, else in the session's
// subagents folder next to transcript_path.
func (h *hook) claudeMeta(agentID string) map[string]any {
	var paths []string
	if p := h.str("agent_transcript_path"); p != "" {
		paths = append(paths, strings.TrimSuffix(p, ".jsonl")+".meta.json")
	}
	if p := h.str("transcript_path"); p != "" && agentID != "" && !strings.ContainsAny(agentID, `/\`) {
		paths = append(paths, filepath.Join(strings.TrimSuffix(p, ".jsonl"), "subagents", "agent-"+agentID+".meta.json"))
	}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, metaMax))
		f.Close()
		if err != nil {
			continue
		}
		var m map[string]any
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if dec.Decode(&m) == nil {
			return m
		}
	}
	return nil
}

// spawnPromptRE is the board's one-line spawn prompt (CONTRACT.md section 9.1), "You work card
// k12. ...".
var spawnPromptRE = regexp.MustCompile(`^\s*You work card k([0-9]+)\b`)

// promptMax bounds the first line of a Claude subagent transcript, which holds its prompt.
const promptMax = 1 << 20

// promptCard is the card a Claude subagent's own prompt names, from the first line of its
// transcript (agent-<id>.jsonl beside the meta file), 0 when it is not the board's spawn prompt;
// read reports whether that first line was there. It is the fallback for a spawn without the
// Agent name the label lives in, which a model can leave out.
func (h *hook) promptCard(agentID string) (card int, read bool) {
	var paths []string
	if p := h.str("agent_transcript_path"); p != "" {
		paths = append(paths, p)
	}
	if p := h.str("transcript_path"); p != "" && agentID != "" && safeID.MatchString(agentID) {
		paths = append(paths, filepath.Join(strings.TrimSuffix(p, ".jsonl"), "subagents", "agent-"+agentID+".jsonl"))
	}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		var first struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		err = json.NewDecoder(io.LimitReader(f, promptMax)).Decode(&first)
		f.Close()
		if err != nil || first.Type != "user" {
			continue
		}
		read = true
		text := ""
		if json.Unmarshal(first.Message.Content, &text) != nil {
			var parts []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			json.Unmarshal(first.Message.Content, &parts)
			for _, part := range parts {
				if part.Type == "text" {
					text = part.Text
					break
				}
			}
		}
		if m := spawnPromptRE.FindStringSubmatch(text); m != nil {
			if id, err := strconv.Atoi(m[1]); err == nil {
				return id, true
			}
		}
	}
	return 0, read
}

// promptLabel gives an agent spawned without a label the one its dispatch would have had, for
// the card its prompt names: the label the brief prints (k<id>-<slug>-<model>), with the model from
// the client or the description. Mapping, auto-start, and the brief then work as for a label.
func (h *hook) promptLabel(sn *store.Snapshot, in *agentInfo) {
	if in.label != "" || in.promptCard <= 0 || h.o.Label == nil {
		return
	}
	if c := sn.Cards[in.promptCard]; c != nil && c.Kind == store.KindTask {
		client := h.client
		if client != "codex" {
			client = "claude"
		}
		in.label = h.o.Label(c, modelFor(*in), client)
	}
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// codexLabel finds the child's rollout (agent_transcript_path or transcript_path, which Codex
// sets to the child's rollout on the subagent's own events, else rollout-*-<id>.jsonl beside
// them) and returns the last segment of its session_meta agent_path, or its nickname.
func (h *hook) codexLabel(agentID string) string {
	var paths []string
	for _, p := range []string{h.str("agent_transcript_path"), h.str("transcript_path")} {
		if p != "" {
			paths = append(paths, p)
		}
	}
	if agentID != "" && safeID.MatchString(agentID) {
		for _, p := range paths {
			if more, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "rollout-*-"+agentID+".jsonl")); len(more) > 0 {
				paths = append(paths, more...)
			}
		}
	}
	for _, p := range paths {
		if label := rolloutLabel(p, agentID); label != "" {
			return label
		}
	}
	return ""
}

// rolloutLabel reads a Codex rollout's first line. It names the agent only when it is a
// session_meta for agentID (or agentID is unknown).
func rolloutLabel(path, agentID string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var first struct {
		Type    string `json:"type"`
		Payload struct {
			ID            string          `json:"id"`
			AgentPath     string          `json:"agent_path"`
			AgentNickname string          `json:"agent_nickname"`
			Source        json.RawMessage `json:"source"`
		} `json:"payload"`
	}
	if json.NewDecoder(io.LimitReader(f, rolloutLineMax)).Decode(&first) != nil || first.Type != "session_meta" {
		return ""
	}
	m := first.Payload
	if agentID != "" && m.ID != "" && m.ID != agentID {
		return ""
	}
	agentPath, nickname := m.AgentPath, m.AgentNickname
	if agentPath == "" {
		// Older shapes keep it only under source.subagent.thread_spawn; source is a plain
		// string for a session that is not a subagent.
		var src struct {
			Subagent struct {
				ThreadSpawn struct {
					AgentPath     string `json:"agent_path"`
					AgentNickname string `json:"agent_nickname"`
				} `json:"thread_spawn"`
			} `json:"subagent"`
		}
		if json.Unmarshal(m.Source, &src) == nil {
			agentPath = src.Subagent.ThreadSpawn.AgentPath
			if nickname == "" {
				nickname = src.Subagent.ThreadSpawn.AgentNickname
			}
		}
	}
	if trimmed := strings.TrimRight(strings.TrimSpace(agentPath), "/"); trimmed != "" {
		return trimmed[strings.LastIndex(trimmed, "/")+1:]
	}
	return strings.TrimSpace(nickname)
}

var labelRE = regexp.MustCompile(`(?i)^k([0-9]+)[-_]`)

// labelCard is mapping rule 1: the existing card a k<id>- or k<id>_ label names, else 0.
func labelCard(sn *store.Snapshot, label string) int {
	if m := labelRE.FindStringSubmatch(label); m != nil {
		if id, err := strconv.Atoi(m[1]); err == nil {
			if _, _, ok := sn.Board.Lanes.Find(id); ok {
				return id
			}
		}
	}
	return 0
}

// mapAgent picks the agent's card (CONTRACT.md section 8), first match wins: the k<id> label
// prefix of an existing card; the label of an In flight card; the one In flight card of this
// client started in the last 120 s with no agent mapped yet. 0 when none.
func mapAgent(sn *store.Snapshot, l *store.Live, client, label, key string, now time.Time) int {
	if id := labelCard(sn, label); id > 0 {
		return id
	}
	if label != "" {
		for _, id := range sn.Board.Lanes.InFlight {
			if c := sn.Cards[id]; c != nil && c.Agent != nil && c.Agent.Label == label {
				return id
			}
		}
	}
	var cands []int
	for _, id := range sn.Board.Lanes.InFlight {
		c := sn.Cards[id]
		if c == nil || c.Agent == nil || c.Agent.Client != client {
			continue
		}
		started, err := time.Parse(time.RFC3339Nano, c.Agent.Started)
		if err != nil || now.Sub(started) > mapWindow {
			continue
		}
		if hasAgent(l, id, started, key) {
			continue
		}
		cands = append(cands, id)
	}
	if len(cands) == 1 {
		return cands[0]
	}
	return 0
}

// hasAgent reports whether another agent is already mapped to card id for this dispatch.
func hasAgent(l *store.Live, id int, started time.Time, except string) bool {
	for k, a := range l.Agents {
		if k == except || a == nil || a.Card != id {
			continue
		}
		if st, err := time.Parse(time.RFC3339Nano, a.Started); err != nil || !st.Before(started.Add(-agentWindow)) {
			return true
		}
	}
	return false
}

func (h *hook) key(agentID string) string {
	client := h.client
	if client != "claude" && client != "codex" {
		client = "unknown"
	}
	return client + ":" + agentID
}

func (h *hook) subagentStart() error {
	id := h.agentID()
	if id == "" {
		return nil
	}
	key := h.key(id)
	// With Claude's pre-tool-use hook installed the spawn already carries the brief and is
	// recorded; the agent maps through that record once its meta file names the call, so there is
	// nothing to wait for and nothing to inject.
	pre := h.client != "codex" && h.preToolUseActive()
	wait := metaWait
	if pre {
		wait = 0
	}
	in := h.info(id, wait)
	sn, err := h.st.Snapshot()
	if err != nil {
		return err
	}
	h.promptLabel(sn, &in)
	sn = h.settle(sn)
	if err := h.autoStart(sn, in); err != nil {
		h.logError(err)
	}
	if !pre {
		h.injectBrief(sn, in.label, key)
	}
	card := 0
	err = h.st.UpdateLive(h.actor(), func(l *store.Live, emit store.EmitFunc) error {
		a := h.upsert(l, key, id, in)
		if c := mapAgent(sn, l, h.client, a.Label, key, h.now); c > 0 {
			a.Card = c
		}
		a.Stopped = nil
		card = a.Card
		h.touchCard(l, a.Card)
		emit("agent.started", a.Card, map[string]any{"agent": public(a)})
		return nil
	})
	if err != nil {
		return err
	}
	return h.fillBranch(card)
}

// public is the agent's live entry as events carry it: the transcript bookkeeping stays in
// live.json.
func public(a *store.LiveAgent) store.LiveAgent {
	c := *a
	c.Tally = nil
	return c
}

// logActivity appends to card's activity log; a failure is only logged, never the hook's error.
func (h *hook) logActivity(card int, entries ...store.ActivityEntry) {
	if card <= 0 || len(entries) == 0 {
		return
	}
	if err := h.st.AppendActivity(card, entries...); err != nil {
		h.logError(err)
	}
}

func (h *hook) subagentStop() error {
	id := h.agentID()
	if id == "" {
		return nil
	}
	key := h.key(id)
	var in agentInfo
	var sn *store.Snapshot
	peek := h.st.PeekLive().Agents[key]
	if peek == nil || peek.Card == 0 || peek.Label == "" {
		in = h.info(id, 0)
		var err error
		if sn, err = h.st.Snapshot(); err != nil {
			return err
		}
	}
	// Read the transcript before taking the lock. A stop seen again (a resumed agent) adds only
	// what the transcript grew by. The incremental read catches the messages since the last tool
	// call's; the final message is the agent's report.
	tokens, counted := h.agentTokens(id)
	var prev *store.TranscriptTally
	if peek != nil {
		prev = peek.Tally
	}
	sc, scanned := h.scanAgent(id, prev)
	hd := h.hear(key, sc)
	final := h.str("last_assistant_message")
	if final == "" {
		final = hd.lastRaw
	}
	report := reportText(final)
	var added, stoppedTokens int64
	card, applied := 0, false
	err := h.st.UpdateLive(h.actor(), func(l *store.Live, emit store.EmitFunc) error {
		a := h.upsert(l, key, id, in)
		if counted && tokens > a.Tokens {
			added, a.Tokens = tokens-a.Tokens, tokens
		}
		if sn != nil && a.Card == 0 {
			a.Card = mapAgent(sn, l, h.client, a.Label, key, h.now)
		}
		if scanned && a.Card > 0 {
			applied = applyHeard(a, sc, hd)
		}
		at := stamp(h.now)
		if s := sayLine(report, saidMax); s != "" {
			a.Said, a.SaidAt = s, at
		}
		stoppedTokens = max(a.Tokens, a.RunTokens)
		a.Stopped = &at
		card = a.Card
		h.touchCard(l, a.Card)
		emit("agent.stopped", a.Card, map[string]any{"agent": public(a)})
		return nil
	})
	if err != nil {
		return err
	}
	if card > 0 {
		var entries []store.ActivityEntry
		if applied {
			entries = hd.without(final)
		}
		at := stamp(h.now)
		if report != "" {
			entries = append(entries, store.ActivityEntry{At: at, Agent: key, Kind: store.ActivityReport, Text: report})
		}
		entries = append(entries, store.ActivityEntry{At: at, Agent: key, Kind: store.ActivityStopped, Tokens: stoppedTokens})
		h.logActivity(card, entries...)
	}
	if card > 0 && added > 0 {
		// Tokens only: model prices are not known here, so the card's usd stays as it is.
		if _, err := h.st.AddCost(h.actor(), card, added, nil); err != nil {
			h.logError(err)
		}
	}
	return h.recordVerify(card)
}

func (h *hook) postToolUse() error {
	id := h.agentID()
	if id == "" {
		// The main session's tool call may have merged, or follows an agent that did: land what is
		// merged now rather than at the poller's next tick. A few file reads when main did not move.
		autoland.AfterTool(h.st)
		h.orchestrator(orchWorking, h.str("tool_name", "tool"), h.payload["tool_input"])
		h.codexUsage()
		err := h.mainHeartbeat()
		h.inject("PostToolUse", h.stopNotes())
		return err
	}
	key := h.key(id)
	live := h.st.PeekLive()
	peek := live.Agents[key]
	tool := h.str("tool_name", "tool")
	target, haveTarget := "", false
	targetOf := func() string {
		if !haveTarget {
			target, haveTarget = h.toolTarget(tool, h.payload["tool_input"]), true
		}
		return target
	}
	toolEntry := func() store.ActivityEntry {
		return store.ActivityEntry{At: stamp(h.now), Agent: key, Kind: store.ActivityTool, Tool: tool, Target: targetOf()}
	}
	// Every tool call of a mapped agent goes into its card's activity log, inside the 10 s or not:
	// one append, no lock.
	logged := 0
	if peek != nil && peek.Card > 0 {
		h.logActivity(peek.Card, toolEntry())
		logged = peek.Card
	}
	// Activity is recorded at most once per agent per 10 s. An agent still unmapped or unlabelled in
	// its first two minutes tries to map on every tool call instead, so a label the client writes
	// just after SubagentStart is picked up at once.
	eager := peek != nil && (peek.Card == 0 || peek.Label == "") && h.young(peek.Started)
	if peek != nil && h.recent(peek.LastSeen) && !eager {
		return nil
	}
	var in agentInfo
	var sn *store.Snapshot
	if peek == nil || peek.Card == 0 || peek.Label == "" {
		in = h.info(id, 0)
		var err error
		if sn, err = h.st.Snapshot(); err != nil {
			return err
		}
		h.promptLabel(sn, &in)
		if eager && h.recent(peek.LastSeen) && mapAgent(sn, live, h.client, orStr(in.label, peek.Label), key, h.now) == 0 {
			return nil // still unmapped, and its activity is under 10 s old: nothing to write
		}
	}
	if sn != nil && (peek == nil || peek.Card == 0) {
		// A mapping retry: the label can arrive after SubagentStart (Codex writes the child's
		// rollout late), so this is also where its card gets started.
		ai := in
		if peek != nil {
			ai.label = orStr(in.label, peek.Label)
			ai.model = orStr(in.model, peek.Model)
		}
		sn = h.settle(sn)
		if err := h.autoStart(sn, ai); err != nil {
			h.logError(err)
		}
	}
	targetOf()
	// What the agent said since the last write, read before taking the lock.
	var prev *store.TranscriptTally
	if peek != nil {
		prev = peek.Tally
	}
	sc, scanned := h.scanAgent(id, prev)
	hd := h.hear(key, sc)
	card, applied := 0, false
	err := h.st.UpdateLive(h.actor(), func(l *store.Live, emit store.EmitFunc) error {
		prev := l.Agents[key]
		existed, wasCard, wasRecent, prevLabel := prev != nil, 0, false, ""
		if existed {
			wasCard, wasRecent, prevLabel = prev.Card, h.recent(prev.LastSeen), prev.Label
		}
		mapped := 0
		if sn != nil {
			mapped = mapAgent(sn, l, h.client, orStr(in.label, prevLabel), key, h.now)
		}
		// A label that just arrived is written even inside the 10 s, so the card shows who works it,
		// and a label naming another card corrects a timing-rule guess.
		labelNew := prevLabel == "" && in.label != ""
		if wasRecent && (wasCard > 0 || mapped == 0) && !labelNew {
			return nil
		}
		a := h.upsert(l, key, id, in)
		a.LastTool, a.LastTarget = tool, target
		if mapped > 0 {
			a.Card = mapped
		}
		// An unmapped agent's lines are left unread until it maps, so its card's log gets them.
		if scanned && a.Card > 0 {
			applied = applyHeard(a, sc, hd)
		}
		card = a.Card
		h.touchCard(l, a.Card)
		if !existed || (a.Card > 0 && a.Card != wasCard) {
			emit("agent.started", a.Card, map[string]any{"agent": public(a)})
		}
		if !wasRecent {
			emit("agent.activity", a.Card, map[string]any{"agent": key, "tool": tool, "target": target,
				"last_activity": a.LastSeen, "said": a.Said, "said_at": a.SaidAt, "run_tokens": a.RunTokens})
		}
		return nil
	})
	if err != nil {
		return err
	}
	if card > 0 {
		var entries []store.ActivityEntry
		if logged != card {
			entries = append(entries, toolEntry())
		}
		if applied {
			entries = append(entries, hd.entries...)
		}
		h.logActivity(card, entries...)
	}
	return h.fillBranch(card)
}

// young reports whether an agent started within the mapping window.
func (h *hook) young(started string) bool {
	t, err := time.Parse(time.RFC3339Nano, started)
	return err == nil && h.now.Sub(t) < mapWindow
}

func orStr(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}

func (h *hook) recent(at string) bool {
	t, err := time.Parse(time.RFC3339Nano, at)
	return err == nil && h.now.Sub(t) < activityEvery && !t.After(h.now.Add(time.Minute))
}

// upsert is the live entry for the agent, created if missing, refreshed with what this event
// knows.
func (h *hook) upsert(l *store.Live, key, id string, in agentInfo) *store.LiveAgent {
	now := stamp(h.now)
	a := l.Agents[key]
	if a == nil {
		a = &store.LiveAgent{Client: strings.SplitN(key, ":", 2)[0], AgentID: id, Started: now}
		l.Agents[key] = a
	}
	if s := h.session(); s != "" {
		a.Session = s
	}
	if in.label != "" {
		a.Label = in.label
	}
	if in.agentType != "" {
		a.AgentType = in.agentType
	}
	if in.model != "" {
		a.Model = in.model
	}
	a.LastSeen = now
	return a
}

// touchCard counts the event as activity on the card. The store drops the entry again unless
// the card is In flight.
func (h *hook) touchCard(l *store.Live, card int) {
	if card > 0 {
		l.Card(card).LastActivity = stamp(h.now)
	}
}

// fillBranch records the agent's worktree branch on its card (CONTRACT.md section 8, branch
// auto-fill): when the card has none, or when the one recorded does not exist in git because an
// orchestrator made a name up, in which case a note says so. Both edits are stale-checked against
// the branch read, so a branch someone set meanwhile is never overwritten.
func (h *hook) fillBranch(card int) error {
	if card <= 0 {
		return nil
	}
	cwd := h.str("cwd")
	if cwd == "" {
		return nil
	}
	wt, ok := worktreeBranch(cwd)
	if !ok {
		return nil
	}
	v, err := h.st.Get(card)
	if err != nil || v.Card.Kind != store.KindTask || store.Landed(v.Lane) {
		return nil
	}
	old := ""
	if v.Card.Branch != nil {
		old = *v.Card.Branch
		if old == wt.branch || branchExists(wt.common, old, cwd) {
			return nil
		}
	}
	_, err = h.st.Edit(h.actor(), card, store.Patch{Branch: &wt.branch}, &store.Patch{Branch: &old}, "edit")
	if store.CodeOf(err) == store.CodeStale || store.CodeOf(err) == store.CodeInvalid {
		return nil
	}
	if err != nil || old == "" {
		return err
	}
	return h.st.Note(h.actor(), card, fmt.Sprintf("branch %s does not exist in git; recorded the agent's worktree branch %s", old, wt.branch), "")
}

// worktree is the linked worktree holding a folder: its checked-out branch and the repository's
// common git dir.
type worktree struct {
	branch, common string
}

// worktreeBranch is the linked worktree holding dir. A main checkout, a submodule, a detached
// HEAD, or no git gives ok=false.
func worktreeBranch(dir string) (worktree, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return worktree{}, false
	}
	for d := abs; ; {
		gitPath := filepath.Join(d, ".git")
		if info, err := os.Lstat(gitPath); err == nil {
			if !info.Mode().IsRegular() {
				return worktree{}, false
			}
			return branchFromGitFile(d, gitPath)
		}
		parent := filepath.Dir(d)
		if parent == d {
			return worktree{}, false
		}
		d = parent
	}
}

func branchFromGitFile(top, gitPath string) (worktree, bool) {
	data, err := os.ReadFile(gitPath)
	if err != nil {
		return worktree{}, false
	}
	line := strings.TrimSpace(string(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})))
	gitdir, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return worktree{}, false
	}
	gitdir = filepath.FromSlash(strings.TrimSpace(gitdir))
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(top, gitdir)
	}
	common, err := os.ReadFile(filepath.Join(gitdir, "commondir"))
	if err != nil {
		return worktree{}, false // a submodule or --separate-git-dir checkout: its own main checkout
	}
	cdir := filepath.FromSlash(strings.TrimSpace(string(common)))
	if !filepath.IsAbs(cdir) {
		cdir = filepath.Join(gitdir, cdir)
	}
	head, err := os.ReadFile(filepath.Join(gitdir, "HEAD"))
	if err != nil {
		return worktree{}, false
	}
	ref, ok := strings.CutPrefix(strings.TrimSpace(string(head)), "ref:")
	if !ok {
		return worktree{}, false // detached
	}
	branch := strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/")
	if branch == "" || strings.HasPrefix(branch, "refs/") {
		return worktree{}, false
	}
	return worktree{branch: branch, common: filepath.Clean(cdir)}, true
}

// branchExists reports whether refs/heads/<branch> exists: a loose ref, a packed-refs line, or,
// for a reftable repository, what git says. When it cannot tell it says yes, so a recorded
// branch is never replaced on a guess.
func branchExists(common, branch, dir string) bool {
	if branch == "" || strings.Contains(branch, "..") || strings.HasPrefix(branch, "/") || strings.ContainsAny(branch, " ~^:?*[\\") {
		return false // not a valid branch name, so not a branch
	}
	if info, err := os.Stat(filepath.Join(common, "refs", "heads", filepath.FromSlash(branch))); err == nil && !info.IsDir() {
		return true
	}
	if data, err := os.ReadFile(filepath.Join(common, "packed-refs")); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasSuffix(strings.TrimRight(line, "\r"), " refs/heads/"+branch) {
				return true
			}
		}
	}
	if info, err := os.Stat(filepath.Join(common, "reftable")); err == nil && info.IsDir() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err := exec.CommandContext(ctx, "git", "-C", dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run()
		var exit *exec.ExitError
		return !(errors.As(err, &exit) && exit.ExitCode() == 1)
	}
	return false
}
