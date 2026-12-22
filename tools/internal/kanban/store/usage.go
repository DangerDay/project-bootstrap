package store

import "encoding/json"

// Plan usage limits the clients report (CONTRACT.md section 5.3, GET /api/activity usage): Codex in
// its rollouts' token_count events (read by the main session's hooks), Claude in the statusLine
// JSON (read by agent-kanban statusline). Never credentials: only what the clients already print.

const usageSchema = 1

// Usage is runtime/usage.json: the newest usage seen per client.
type Usage struct {
	Schema int          `json:"schema"`
	Claude *ClaudeUsage `json:"claude,omitempty"`
	Codex  *CodexUsage  `json:"codex,omitempty"`
	// CodexChecked is when the hooks last read a Codex rollout for it, found or not: the once a
	// minute throttle.
	CodexChecked string `json:"codex_checked,omitempty"`
}

// UsageWindow is one rate limit window. Claude's carry only used_percent and resets_at.
type UsageWindow struct {
	Label         string  `json:"label,omitempty"`
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes,omitempty"`
	ResetsAt      string  `json:"resets_at,omitempty"`
}

// ClaudeUsage is the statusLine's rate_limits: each window optional.
type ClaudeUsage struct {
	FiveHour *UsageWindow `json:"five_hour,omitempty"`
	SevenDay *UsageWindow `json:"seven_day,omitempty"`
	At       string       `json:"at"`
}

// CodexUsage is a rollout's rate_limits: its windows, labelled from their length.
type CodexUsage struct {
	Windows  []UsageWindow `json:"windows"`
	PlanType string        `json:"plan_type,omitempty"`
	At       string        `json:"at"`
}

// ReadUsage is runtime/usage.json, empty when missing or unreadable.
func (s *Store) ReadUsage() Usage {
	var u Usage
	if s.ReadRuntime("usage.json", &u) != nil || u.Schema != usageSchema {
		return Usage{Schema: usageSchema}
	}
	return u
}

// UpdateUsage changes runtime/usage.json under the board lock: fn edits it. When the usage a client
// reports changed (anything but the times), it emits usage.updated with the new usage, so the page
// updates its Status panel.
func (s *Store) UpdateUsage(a Actor, fn func(u *Usage)) error {
	_, err := s.update(a, func(t *tx) error {
		before := s.ReadUsage()
		after := before
		fn(&after)
		after.Schema = usageSchema
		if err := s.writeRuntimeJSON("usage.json", after); err != nil {
			return err
		}
		if usageKey(before) != usageKey(after) {
			t.emit("usage.updated", 0, map[string]any{"usage": PublicUsage(after)}, false)
		}
		return nil
	})
	return err
}

// PublicUsage is usage as the API shows it: the clients only, without bookkeeping.
func PublicUsage(u Usage) map[string]any {
	out := map[string]any{}
	if u.Claude != nil && (u.Claude.FiveHour != nil || u.Claude.SevenDay != nil) {
		out["claude"] = u.Claude
	}
	if u.Codex != nil && len(u.Codex.Windows) > 0 {
		out["codex"] = u.Codex
	}
	return out
}

// usageKey is the reported usage without its times, to tell a change from a re-read.
func usageKey(u Usage) string {
	pub := PublicUsage(u)
	if c, ok := pub["claude"].(*ClaudeUsage); ok {
		cc := *c
		cc.At = ""
		pub["claude"] = cc
	}
	if c, ok := pub["codex"].(*CodexUsage); ok {
		cc := *c
		cc.At = ""
		pub["codex"] = cc
	}
	b, _ := json.Marshal(pub)
	return string(b)
}
