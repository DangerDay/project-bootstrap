// agent-skills - the repository's installer as one dependency-free binary.
//
//	agent-skills install --agent claude|codex (--project DIR | --user | --dest DIR) [--skill NAME]... [--dry-run] [--overwrite]
//	agent-skills install --agent claude|codex --verify [--skill NAME]...
//
// Built for every platform into bin/ at the repository root; the launchers agent-skills.cmd
// and agent-skills pick the right one. Nothing needs installing to run it.
package main

import (
	"fmt"
	"os"

	"github.com/DangerDay/agent-skills/tools/internal/install"
)

func usage() {
	fmt.Fprintln(os.Stderr, "usage: agent-skills install [options]")
	fmt.Fprintln(os.Stderr, "  install   install a Claude or Codex skill profile without overwriting local work")
	fmt.Fprintln(os.Stderr, "            (run `agent-skills install --help` for its options)")
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "install":
		os.Exit(install.Main(os.Args[2:], os.Stdout, os.Stderr))
	case "-h", "--help", "help":
		usage()
		os.Exit(0)
	default:
		fmt.Fprintf(os.Stderr, "agent-skills: unknown command %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}
