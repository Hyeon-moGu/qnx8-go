#!/usr/bin/env bash
# Fetch the pinned upstream Go into $QNX8GO_WORK/go and a bootstrap Go
# release into $QNX8GO_WORK/bootstrap. Idempotent.
# Usage: scripts/fetch-upstream.sh
# Environment: QNX8GO_WORK, QNX8GO_BOOTSTRAP (see lib.sh)
set -euo pipefail
. "$(dirname "$0")/lib.sh"

repo=$(upstream_get repo)
tag=$(upstream_get tag)
commit=$(upstream_get commit)
bootstrap=$(upstream_get bootstrap)

mkdir -p "$QNX8GO_WORK"

# The bootstrap toolchain is the official binary release, checked against
# the checksum that go.dev publishes.
if [ ! -x "$QNX8GO_BOOTSTRAP/bin/go" ] || \
   [ "$("$QNX8GO_BOOTSTRAP/bin/go" env GOVERSION)" != "$bootstrap" ]; then
    f=$bootstrap.linux-amd64.tar.gz
    sum=$(curl -fsS 'https://go.dev/dl/?mode=json&include=all' |
          python3 -c '
import json, sys
name = sys.argv[1]
for r in json.load(sys.stdin):
    for x in r["files"]:
        if x["filename"] == name:
            print(x["sha256"]); sys.exit(0)
sys.exit("checksum not found for " + name)' "$f")
    tmp=$(mktemp -d)
    curl -fsSLo "$tmp/$f" "https://go.dev/dl/$f"
    (cd "$tmp" && echo "$sum  $f" | sha256sum -c -)
    rm -rf "$QNX8GO_BOOTSTRAP"
    mkdir -p "$QNX8GO_BOOTSTRAP"
    tar -C "$QNX8GO_BOOTSTRAP" --strip-components=1 -xzf "$tmp/$f"
    rm -rf "$tmp"
fi
echo "bootstrap: $("$QNX8GO_BOOTSTRAP/bin/go" version)"

# Upstream source at the pinned tag.
if [ ! -d "$QNX8GO_GOROOT/.git" ]; then
    git -c advice.detachedHead=false clone --quiet --branch "$tag" --depth 1 "$repo" "$QNX8GO_GOROOT"
fi
cd "$QNX8GO_GOROOT"
if ! git cat-file -e "$commit^{commit}" 2>/dev/null; then
    git fetch --quiet --depth 1 origin "refs/tags/$tag:refs/tags/$tag"
fi
got=$(git rev-parse "$tag^{commit}")
if [ "$got" != "$commit" ]; then
    echo "tag $tag is $got, UPSTREAM says $commit" >&2
    exit 1
fi
echo "upstream: $tag ($commit) in $QNX8GO_GOROOT"
