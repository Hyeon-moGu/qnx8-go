#!/usr/bin/env bash
# Regenerate patches/x-sys/ from the commits on branch "qnx" of the x/sys
# checkout after the pinned commit. Commit your work in the checkout first.
# Usage: scripts/xsys-export.sh
# Environment: QNX8GO_WORK (see lib.sh)
set -euo pipefail
. "$(dirname "$0")/lib.sh"

commit=$(upstream_get xsys_commit)
cd "$QNX8GO_WORK/x-sys"

if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
    echo "uncommitted changes in $QNX8GO_WORK/x-sys. Commit them first." >&2
    exit 1
fi

out=$QNX8GO_ROOT/patches/x-sys
mkdir -p "$out"
rm -f "$out"/*.patch
git format-patch --quiet --no-signature --zero-commit --no-stat \
    -o "$out" "$commit..$QNX8GO_BRANCH"
ls "$out"
