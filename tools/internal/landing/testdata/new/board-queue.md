- Work queue: agent-kanban (`.agent-kanban/agent-kanban`). Its summary is in context at session
  start: run no `list` (no hooks: `list --summary`); reconcile In flight. Spawn Ready cards top
  first with the label and one-line prompt it shows; never read or paste a brief. Landing a
  branch lands its card; otherwise `requeue <id>` or `drop <id>`. Agents never touch
  `.agent-kanban/`. Board commands are the orchestrator's own work. Every choice the user makes
  goes on the board with options: `decide`, or `wait-on-me <id> --reason Q --option A --option B`
  for a card blocked on it (a bare `--reason` only when no set of options fits).
