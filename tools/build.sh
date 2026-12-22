#!/bin/sh
# Cross-compile the repository's tooling for every platform, into the folders the launchers
# read from. Run from anywhere:
#
#   sh tools/build.sh
#
# Needs a Go toolchain only on the machine that builds; nothing on the machines that run the
# result. Builds are reproducible (-trimpath, -buildvcs=false, no build id, CGO off, the Go
# version pinned in tools/.go-version): same source, same bytes on any host, so the binaries
# only change when the source does. Git holds their SHA256SUMS, not the binaries: CI rebuilds and
# fails if a checksum differs, then publishes them as the release bin/RELEASE names.
#
# Outputs:
#   project-bootstrap/audit/bin/scaffold-audit-<os>-<arch>[.exe]                the scaffold audit, for both clients
#   bin/agent-skills-<os>-<arch>[.exe]                                          the installer
#   agent-kanban/bin/agent-kanban-<os>-<arch>[.exe]                             the agent-kanban skill
set -eu
tools=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo=$(dirname "$tools")
GO="${GO:-go}"
if ! command -v "$GO" >/dev/null 2>&1; then
  echo "build: no Go toolchain found (looked for '$GO'). Install Go $(cat "$tools/.go-version") or set GO=/path/to/go." >&2
  exit 2
fi
if [ ! -d "$tools/vendor" ]; then
  echo "build: tools/vendor is missing; run 'go mod vendor' in tools/ (the audits use vendored TOML and YAML parsers)." >&2
  exit 2
fi
want=$(cat "$tools/.go-version")
have=$("$GO" version | sed 's/^go version go\([0-9.]*\).*/\1/')
if [ "$have" != "$want" ]; then
  echo "build: Go $want is the pinned version (tools/.go-version); this is $have." >&2
  echo "build: the bytes would differ from the released binaries. Use the pinned version," >&2
  echo "build: or update tools/.go-version deliberately and rebuild everything." >&2
  exit 2
fi

targets="windows/amd64 windows/arm64 darwin/amd64 darwin/arm64 linux/amd64 linux/arm64"
build() { # name  source-dir  output-dir
  name=$1; src=$2; out=$3
  mkdir -p "$out"
  for target in $targets; do
    os="${target%/*}"; arch="${target#*/}"; ext=""
    [ "$os" = windows ] && ext=".exe"
    echo "building $name $os/$arch"
    # -buildvcs=false: without it Go stamps the git revision and dirty flag into every
    # binary, so no rebuild could ever match the committed bytes.
    (cd "$src" && CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" GOFLAGS=-mod=vendor GOTOOLCHAIN=local \
      "$GO" build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" -o "$out/$name-$os-$arch$ext" .)
    # Go marks every linked executable runnable on POSIX, including Windows .exe files.
    # Match the tracked modes as well as the bytes so a Linux rebuild stays clean.
    if [ "$os" = windows ]; then chmod 644 "$out/$name-$os-$arch$ext";
    else chmod 755 "$out/$name-$os-$arch$ext"; fi
  done
  # One fixed format ("<hash>  <name>", LF) whatever tool computes it, so the file is identical
  # from Git Bash, Linux, and macOS.
  (cd "$out" && : > SHA256SUMS && for f in "$name"-*; do
    if command -v sha256sum >/dev/null 2>&1; then h=$(sha256sum "$f" | cut -c1-64); else h=$(shasum -a 256 "$f" | cut -c1-64); fi
    printf '%s  %s\n' "$h" "$f" >> SHA256SUMS
  done)
}

build scaffold-audit "$tools/cmd/scaffold-audit" "$repo/project-bootstrap/audit/bin"
build agent-skills "$tools/cmd/agent-skills" "$repo/bin"
build agent-kanban "$tools/cmd/agent-kanban" "$repo/agent-kanban/bin"
echo "done"
