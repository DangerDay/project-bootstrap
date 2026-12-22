package cli

import (
	"os"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/hooks"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// cmdHookRaw runs `hook <event> [--client C]`. It reads its arguments tolerantly because a hook
// must stay silent and exit 0 whatever a config passes it.
func cmdHookRaw(r *runner, args []string) {
	event, client := "", ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--client" && i+1 < len(args):
			i++
			client = args[i]
		case strings.HasPrefix(a, "--client="):
			client = strings.TrimPrefix(a, "--client=")
		case a == "--dir" && i+1 < len(args):
			i++
			r.dir = args[i]
		case strings.HasPrefix(a, "-"):
		case event == "":
			event = a
		}
	}
	noServer := hasFlag(args, "--no-server") || envTrue(os.Getenv("AGENT_KANBAN_NO_SERVER"))
	var up func(st *store.Store)
	if !noServer {
		up = r.hookUp
	}
	cwd := ""
	if r.env.Cwd != "" || r.dir != "" {
		cwd = r.cwd()
	}
	hooks.Run(hooks.Options{Event: event, Client: client, Stdin: r.env.Stdin, Stdout: r.out, Cwd: cwd, Now: r.now, Up: up,
		Summary: r.hookSummary,
		Pending: func(st *store.Store, a store.Actor) (string, error) { return pendingLine(st, a.Session) },
		Brief:   agentText,
		Label: func(c *store.Card, model, client string) string {
			return briefLabel(c.ID, c.Title, model, client)
		},
		Address: boardAddress})
}

func cmdHook(r *runner, p *parsed) error { return nil } // unreachable: Main routes hook to cmdHookRaw
