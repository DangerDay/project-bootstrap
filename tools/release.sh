#!/bin/sh
# Package the built binaries as the assets of the release bin/RELEASE names:
#
#   sh tools/build.sh && sh tools/release.sh <empty output folder>
#
# The installer's own binaries go up as they are, since the launcher that downloads them can only
# count on curl; every other binary is gzipped. A changed binary needs a new version in
# bin/RELEASE: CI publishes a release once and never replaces its assets.
set -eu
repo=$(dirname "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)")
out=${1:?usage: tools/release.sh <empty output folder>}
mkdir -p "$out"
out=$(CDPATH= cd -- "$out" && pwd)
: > "$out/SHA256SUMS"
for dir in bin agent-kanban/bin project-bootstrap/audit/bin; do
  cat "$repo/$dir/SHA256SUMS" >> "$out/SHA256SUMS"
  tr -d '\r' < "$repo/$dir/SHA256SUMS" | while read -r hash name; do
    if command -v sha256sum >/dev/null 2>&1; then have=$(sha256sum < "$repo/$dir/$name" | cut -c1-64)
    else have=$(shasum -a 256 < "$repo/$dir/$name" | cut -c1-64); fi
    [ "$have" = "$hash" ] || { echo "release: $dir/$name is not the binary SHA256SUMS lists" >&2; exit 1; }
    if [ "$dir" = bin ]; then cp "$repo/$dir/$name" "$out/$name"
    else gzip -9 -n -c "$repo/$dir/$name" > "$out/$name.gz"; fi
  done
done
