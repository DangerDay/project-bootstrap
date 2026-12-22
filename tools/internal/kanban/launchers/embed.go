// Package launchers holds the project launcher scripts that `agent-kanban init` writes into
// .agent-kanban/. The store owns writing them; this package only embeds their contents.
package launchers

import _ "embed"

// Sh is the POSIX launcher, written as .agent-kanban/agent-kanban with mode 0755.
//
//go:embed agent-kanban.sh
var Sh string

// Cmd is the Windows launcher, written as .agent-kanban/agent-kanban.cmd.
//
//go:embed agent-kanban.cmd
var Cmd string
