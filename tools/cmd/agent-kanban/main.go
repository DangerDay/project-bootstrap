// agent-kanban - a local kanban board for agent work, as one dependency-free binary.
//
//	agent-kanban <command> [args] [--json] [--dir D] [--no-server]
//
// Built for every platform into agent-kanban/bin/; the project launchers that `init` writes
// (.agent-kanban/agent-kanban and agent-kanban.cmd) pick the right one. `agent-kanban --help` is
// the reference. tools/internal/kanban/CONTRACT.md is the specification.
package main

import (
	"context"
	"os"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/cli"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/server"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

func serve(ctx context.Context, st *store.Store, o cli.ServeOptions) error {
	opts := server.Options{Port: o.Port, AnyPort: o.PortSet && o.Port == 0, Open: o.Open, Version: o.Version}
	if o.Ready != nil {
		opts.Ready = func(info server.Info) { o.Ready(info.URL) }
	}
	return server.Serve(ctx, st, opts)
}

func main() {
	os.Exit(cli.Main(os.Args[1:], cli.Env{Serve: serve}))
}
