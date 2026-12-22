# Prebuilt scaffold audit

One static binary per platform, built from `tools/cmd/scaffold-audit/` by `tools/build.sh`.
No runtime, no dependencies, nothing to install. The launchers one level up pick
`scaffold-audit-<os>-<arch>[.exe]` for the machine they run on. `SHA256SUMS` lists every
binary; builds are reproducible, so the sums only change when the source does.

When this folder is copied into a project as `.claude/scaffold-audit/`, keep only the
binaries that project needs: none if every developer has the skill installed (the launcher
finds the installed copy), or just CI's platform, usually `linux-amd64`, so CI can run it.
