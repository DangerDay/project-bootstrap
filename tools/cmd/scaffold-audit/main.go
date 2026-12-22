package main

import (
	"os"

	"github.com/DangerDay/agent-skills/tools/internal/auditclient"
	"github.com/DangerDay/agent-skills/tools/internal/codexaudit"
	"github.com/DangerDay/agent-skills/tools/internal/scaffoldaudit"
)

func main() {
	if auditclient.Take() == auditclient.Codex {
		os.Exit(codexaudit.Main(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(scaffoldaudit.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
