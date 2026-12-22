- Work queue: agent-kanban (`.agent-kanban/agent-kanban`). Its summary is in context at session
  start: run no `list` (no hooks: `list --summary`); reconcile In flight. Spawn Ready cards top
  first with the label and one-line prompt it shows; never read or paste a brief. A card starts
  with its agent; merging lands it; `land <id> --commit <sha>` only after a squash or rebase.
  Else `requeue <id>` or `drop <id>`. Agents never touch `.agent-kanban/`; whoever lands work
  commits it by path with the next landing or at the next session start. Board commands are
  the orchestrator's own work; ask the user with `decide`.
