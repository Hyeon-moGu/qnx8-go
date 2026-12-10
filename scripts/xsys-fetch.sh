#!/usr/bin/env bash
# Fetch the pinned golang.org/x/sys into $QNX8GO_WORK/x-sys. The pin is
# xsys_repo, xsys_tag and xsys_commit in UPSTREAM, the version that the
# pinned Go tree vendors. The script is idempotent. It fails if the tag does
# not resolve to the pinned commit.
# Usage: scripts/xsys-fetch.sh
# Environment: QNX8GO_WORK (see lib.sh)
set -euo pipefail
. "$(dirname "$0")/lib.sh"

repo=$(upstream_get xsys_repo)
tag=$(upstream_get xsys_tag)
commit=$(upstream_get xsys_commit)
dir=$QNX8GO_WORK/x-sys

mkdir -p "$QNX8GO_WORK"
if [ ! -d "$dir/.git" ]; then
    git -c advice.detachedHead=false clone --quiet --branch "$tag" --depth 1 "$repo" "$dir"
fi
cd "$dir"
if ! git cat-file -e "$commit^{commit}" 2>/dev/null; then
    git fetch --quiet --depth 1 origin "refs/tags/$tag:refs/tags/$tag"
fi
got=$(git rev-parse "$tag^{commit}")
if [ "$got" != "$commit" ]; then
    echo "tag $tag is $got, UPSTREAM says $commit" >&2
    exit 1
fi
echo "x/sys: $tag ($commit) in $dir"
