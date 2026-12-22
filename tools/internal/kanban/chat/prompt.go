package chat

import _ "embed"

//go:embed card-agent.md
var cardAgentPrompt string

//go:embed card-agent-review.md
var reviewAgentPrompt string

// Modes a card agent turn runs in (CONTRACT section 10). ModeShape shapes a card; ModeReview helps
// the user review work that landed for a Review card.
const (
	ModeShape  = ""
	ModeReview = "review"
)

// Prompt returns the card agent system prompt. The runner writes it to
// .agent-kanban/runtime/card-agent.md before every spawn.
func Prompt() string { return cardAgentPrompt }

// promptFor is the card agent prompt for a mode.
func promptFor(mode string) string {
	if mode == ModeReview {
		return reviewAgentPrompt
	}
	return cardAgentPrompt
}

// claudePreamble replaces Claude Code's own default system prompt (about 26k
// tokens per turn) with just what a read-only card agent needs.
const claudePreamble = `You are an assistant inside a kanban board. Your working directory is the project root. You can only use the Read, Grep and Glob tools; use them to read project files (paths relative to the working directory). You cannot write files or run commands.

`
