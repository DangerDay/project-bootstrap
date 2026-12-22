#!/bin/sh
# Project launcher for agent-kanban, written by `agent-kanban init`. Finds the skill's binary
# for this platform and runs it. Arguments pass through. Commit this file; it is a few lines.
#
# Lookup, first hit wins:
#   1. $AGENT_KANBAN_BIN                                  an explicit binary
#   2. <project>/.claude/skills/agent-kanban/bin          skill installed into this project
#      <project>/.agents/skills/agent-kanban/bin
#   3. $CLAUDE_CONFIG_DIR or ~/.claude, ~/.agents, $CODEX_HOME or ~/.codex   personal installs
# On arm64 the amd64 binary is a fallback.
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
project=$(dirname "$here")

if [ -n "${AGENT_KANBAN_BIN:-}" ]; then
  if [ -f "$AGENT_KANBAN_BIN" ]; then
    [ -x "$AGENT_KANBAN_BIN" ] || chmod +x "$AGENT_KANBAN_BIN" 2>/dev/null || true
    exec "$AGENT_KANBAN_BIN" "$@"
  fi
  echo "agent-kanban: AGENT_KANBAN_BIN is set but is not a file: $AGENT_KANBAN_BIN" >&2
  exit 2
fi

os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m)
case "$os" in
  darwin*) os=darwin ;;
  linux*) os=linux ;;
  mingw*|msys*|cygwin*) os=windows ;;
esac
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
esac
ext=""
[ "$os" = windows ] && ext=".exe"
names="agent-kanban-$os-$arch$ext"
[ "$arch" = arm64 ] && names="$names agent-kanban-$os-amd64$ext"

claude_home="${CLAUDE_CONFIG_DIR:-$HOME/.claude}"
codex_home="${CODEX_HOME:-$HOME/.codex}"
roots="$project/.claude/skills/agent-kanban
$project/.agents/skills/agent-kanban
$claude_home/skills/agent-kanban
$HOME/.agents/skills/agent-kanban
$codex_home/skills/agent-kanban"

oldifs=$IFS
IFS='
'
for root in $roots; do
  for n in $names; do
    if [ -f "$root/bin/$n" ]; then
      IFS=$oldifs
      [ -x "$root/bin/$n" ] || chmod +x "$root/bin/$n" 2>/dev/null || true
      exec "$root/bin/$n" "$@"
    fi
  done
done
IFS=$oldifs

echo "agent-kanban: no binary for $os-$arch. Looked for $names in the bin/ folder of:" >&2
printf '  %s\n' "$project/.claude/skills/agent-kanban" "$project/.agents/skills/agent-kanban" \
  "$claude_home/skills/agent-kanban" "$HOME/.agents/skills/agent-kanban" \
  "$codex_home/skills/agent-kanban" >&2
echo "Install the agent-kanban skill (agent-skills install --agent claude|codex --user --skill agent-kanban)," >&2
echo "or set AGENT_KANBAN_BIN to a binary." >&2
exit 2
