#!/usr/bin/env bash
# Regenerate patches/ from the commits on branch "qnx" after the pinned
# upstream commit. Commit your work in the checkout first.
# Usage: scripts/export-patches.sh
# Environment: QNX8GO_WORK (see lib.sh)
set -euo pipefail
. "$(dirname "$0")/lib.sh"

commit=$(upstream_get commit)
cd "$QNX8GO_GOROOT"

if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
    echo "uncommitted changes in $QNX8GO_GOROOT. Commit them first." >&2
    exit 1
fi

out=$QNX8GO_ROOT/patches
mkdir -p "$out"
rm -f "$out"/*.patch
git format-patch --quiet --no-signature --zero-commit --no-stat \
    -o "$out" "$commit..$QNX8GO_BRANCH"
ls "$out"
