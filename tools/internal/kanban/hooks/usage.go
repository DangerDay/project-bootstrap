package hooks

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

const (
	// usageEvery throttles reading Codex's rate limits.
	usageEvery = time.Minute
	// rolloutTail is how much of the main session's rollout the read looks at.
	rolloutTail = 512 << 10
)

// codexUsage keeps the newest plan rate limits from the main Codex session's rollout, whose
// token_count events carry them (CONTRACT.md section 8), at most once a minute: on its tool calls
// and turn ends. It reads a file Codex already writes; it never reads credentials or calls an API.
func (h *hook) codexUsage() {
	if h.client != "codex" || h.agentID() != "" {
		return
	}
	path := h.str("transcript_path")
	if path == "" {
		return
	}
	if t, err := time.Parse(time.RFC3339Nano, h.st.ReadUsage().CodexChecked); err == nil && h.now.Sub(t) < usageEvery && !t.After(h.now) {
		return
	}
	cu, ok := codexRateLimits(path)
	now := stamp(h.now)
	err := h.st.UpdateUsage(h.actor(), func(u *store.Usage) {
		u.CodexChecked = now
		if ok {
			cu.At = now
			u.Codex = &cu
		}
	})
	if err != nil {
		h.logError(err)
	}
}

// codexRateLimits is the newest rate_limits in the last part of a Codex rollout, read field by field
// because the shape is undocumented: every field optional, numbers or numeric strings.
func codexRateLimits(path string) (store.CodexUsage, bool) {
	f, err := os.Open(path)
	if err != nil {
		return store.CodexUsage{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return store.CodexUsage{}, false
	}
	start := info.Size() - rolloutTail
	if start < 0 {
		start = 0
	}
	buf := make([]byte, info.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
		return store.CodexUsage{}, false
	}
	lines := bytes.Split(buf, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], []byte(`"rate_limits"`)) {
			continue
		}
		var l struct {
			Timestamp string `json:"timestamp"`
			Payload   struct {
				RateLimits map[string]any `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal(lines[i], &l) != nil || l.Payload.RateLimits == nil {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
		var cu store.CodexUsage
		for _, key := range []string{"primary", "secondary"} {
			if w, ok := codexWindow(l.Payload.RateLimits[key], at); ok {
				cu.Windows = append(cu.Windows, w)
			}
		}
		if p, ok := l.Payload.RateLimits["plan_type"].(string); ok {
			cu.PlanType = p
		}
		if len(cu.Windows) > 0 {
			return cu, true
		}
	}
	return store.CodexUsage{}, false
}

// codexWindow reads one rate limit window: used_percent, window_minutes, and resets_at (epoch
// seconds), or resets_in_seconds counted from the event's time.
func codexWindow(v any, at time.Time) (store.UsageWindow, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return store.UsageWindow{}, false
	}
	used, ok := number(m["used_percent"])
	if !ok {
		return store.UsageWindow{}, false
	}
	w := store.UsageWindow{UsedPercent: used}
	if mins, ok := number(m["window_minutes"]); ok && mins > 0 {
		w.WindowMinutes = int(mins)
		w.Label = windowLabel(w.WindowMinutes)
	}
	if r, ok := number(m["resets_at"]); ok && r > 0 {
		w.ResetsAt = time.Unix(int64(r), 0).UTC().Format(time.RFC3339)
	} else if r, ok := number(m["resets_in_seconds"]); ok && r >= 0 && !at.IsZero() {
		w.ResetsAt = at.Add(time.Duration(r) * time.Second).UTC().Format(time.RFC3339)
	}
	return w, true
}

// windowLabel names a window by its length: 300 minutes is "5h", a week "Weekly", else "<n>m".
func windowLabel(minutes int) string {
	switch minutes {
	case 300:
		return "5h"
	case 10080:
		return "Weekly"
	}
	return strconv.Itoa(minutes) + "m"
}

// number is a JSON number, or a string holding one.
func number(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}
