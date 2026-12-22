# Prebuilt agent-kanban

One static binary per platform, built from `tools/cmd/agent-kanban/` by `tools/build.sh`.
No runtime, no dependencies, nothing to install. The launchers one level up pick
`agent-kanban-<os>-<arch>[.exe]` for the machine they run on. `SHA256SUMS` lists every
binary; builds are reproducible, so the sums only change when the source does.

Running the board needs nothing else. Rebuilding these needs Go, the exact version in
`tools/.go-version`, and only on the machine that builds: `sh tools/build.sh` (or
`tools\build.ps1`) from the repository, with `GO=/path/to/go` when that Go is not on PATH. The
repository README's build section has the details. Do not rebuild a single binary by hand:
the sums, and every other platform, would no longer match the source.
