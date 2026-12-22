package chat

import (
	"encoding/json"
	"io"
)

// parseClaude reads `claude -p --output-format stream-json --verbose
// --include-partial-messages`. Text arrives as stream_event text deltas; the
// result line carries the final message, usage and cost. Without partial
// events (older clients), whole assistant messages are used instead.
func parseClaude(r io.Reader, s *sink) error {
	streamed := false
	return eachLine(r, func(line []byte) {
		var m struct {
			Type      string  `json:"type"`
			Subtype   string  `json:"subtype"`
			SessionID string  `json:"session_id"`
			Parent    *string `json:"parent_tool_use_id"`
			Event     struct {
				Type         string `json:"type"`
				ContentBlock struct {
					Type string `json:"type"`
				} `json:"content_block"`
				Delta struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"delta"`
			} `json:"event"`
			Message struct {
				Model   string `json:"model"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
			IsError   bool     `json:"is_error"`
			Result    string   `json:"result"`
			Errors    []string `json:"errors"`
			TotalCost *float64 `json:"total_cost_usd"`
			Usage     struct {
				In     int64 `json:"input_tokens"`
				Out    int64 `json:"output_tokens"`
				Read   int64 `json:"cache_read_input_tokens"`
				Create int64 `json:"cache_creation_input_tokens"`
				Think  struct {
					N int64 `json:"thinking_tokens"`
				} `json:"output_tokens_details"`
			} `json:"usage"`
			ModelUsage map[string]struct {
				In     int64 `json:"inputTokens"`
				Out    int64 `json:"outputTokens"`
				Read   int64 `json:"cacheReadInputTokens"`
				Create int64 `json:"cacheCreationInputTokens"`
				Think  int64 `json:"thinkingTokens"`
			} `json:"modelUsage"`
		}
		if json.Unmarshal(line, &m) != nil {
			return
		}
		if m.SessionID != "" {
			s.sessionID = m.SessionID
		}
		switch m.Type {
		case "stream_event":
			if m.Parent != nil { // subagent text is not the reply
				return
			}
			streamed = true
			switch m.Event.Type {
			case "content_block_start":
				if m.Event.ContentBlock.Type == "text" {
					s.paragraph()
				}
			case "content_block_delta":
				if m.Event.Delta.Type == "text_delta" {
					s.emit(m.Event.Delta.Text)
				}
			}
		case "assistant":
			if m.Message.Model != "" {
				s.model = m.Message.Model
			}
			if streamed || m.Parent != nil {
				return
			}
			for _, c := range m.Message.Content {
				if c.Type == "text" && c.Text != "" {
					s.paragraph()
					s.emit(c.Text)
				}
			}
		case "result":
			s.final = m.Result
			s.usd = m.TotalCost
			if len(m.ModelUsage) > 0 {
				// Whole-tree totals, subagents included.
				var u Usage
				for _, mu := range m.ModelUsage {
					u.InputTokens += mu.In
					u.OutputTokens += mu.Out
					u.CachedInputTokens += mu.Read
					u.CacheCreationTokens += mu.Create
					u.ReasoningTokens += mu.Think
				}
				s.usage = u
			} else {
				s.usage = Usage{
					InputTokens: m.Usage.In, OutputTokens: m.Usage.Out,
					CachedInputTokens: m.Usage.Read, CacheCreationTokens: m.Usage.Create,
					ReasoningTokens: m.Usage.Think.N,
				}
			}
			if m.IsError || (m.Subtype != "" && m.Subtype != "success") {
				s.failed = true
				s.maxTurns = m.Subtype == "error_max_turns"
				s.errMsg = m.Result
				if s.errMsg == "" && len(m.Errors) > 0 {
					s.errMsg = m.Errors[0]
				}
				if s.errMsg == "" {
					s.errMsg = "claude reported " + m.Subtype
				}
				s.final = ""
				return
			}
			s.done = true
		}
	})
}

// parseCodex reads `codex exec --json`. Agent messages arrive as items; the
// last one is the reply. item.error entries are configuration warnings, not
// failures. A turn ends with turn.completed (usage) or turn.failed.
func parseCodex(r io.Reader, s *sink) error {
	shown := map[string]int{} // item id -> bytes already emitted
	return eachLine(r, func(line []byte) {
		var m struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
			Message  string `json:"message"`
			Error    struct {
				Message string `json:"message"`
			} `json:"error"`
			Item struct {
				ID   string `json:"id"`
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
			Usage struct {
				In        int64 `json:"input_tokens"`
				Cached    int64 `json:"cached_input_tokens"`
				Out       int64 `json:"output_tokens"`
				Reasoning int64 `json:"reasoning_output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(line, &m) != nil {
			return
		}
		switch m.Type {
		case "thread.started":
			if m.ThreadID != "" {
				s.sessionID = m.ThreadID
			}
		case "item.started", "item.updated", "item.completed":
			if m.Item.Type != "agent_message" {
				return
			}
			prev, seen := shown[m.Item.ID]
			if !seen {
				s.paragraph()
			}
			text := m.Item.Text
			if prev <= len(text) {
				s.emit(text[prev:])
				shown[m.Item.ID] = len(text)
			}
			s.final = text
		case "turn.completed":
			s.usage = Usage{
				InputTokens: m.Usage.In, CachedInputTokens: m.Usage.Cached,
				OutputTokens: m.Usage.Out, ReasoningTokens: m.Usage.Reasoning,
			}
			s.done = true
		case "turn.failed":
			s.failed = true
			s.errMsg = m.Error.Message
			if s.errMsg == "" {
				s.errMsg = m.Message
			}
			if s.errMsg == "" {
				s.errMsg = "codex turn failed"
			}
		case "error":
			// Transient notices (reconnecting) also use this type, so it only
			// matters if the turn never completes.
			if !s.done && m.Message != "" {
				s.errMsg = m.Message
			}
		}
	})
}
