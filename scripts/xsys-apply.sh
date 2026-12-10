#!/usr/bin/env bash
# Reset branch "qnx" in the x/sys checkout ($QNX8GO_WORK/x-sys) to the
# pinned commit and apply patches/x-sys/*.patch with git am. This is done
# the same way apply-patches.sh does it for Go, so that the commit hashes
# are reproduced. Uncommitted work in the checkout is refused, not
# discarded.
# Usage: scripts/xsys-apply.sh
# Environment: QNX8GO_WORK (see lib.sh)
set -euo pipefail
. "$(dirname "$0")/lib.sh"

commit=$(upstream_get xsys_commit)
cd "$QNX8GO_WORK/x-sys"

if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
    echo "uncommitted changes in $QNX8GO_WORK/x-sys. Commit or stash them first." >&2
    exit 1
fi
git am --abort >/dev/null 2>&1 || true
# Keep the previous branch tip reachable in case it held unexported commits.
if git rev-parse --verify --quiet "refs/heads/$QNX8GO_BRANCH" >/dev/null; then
    git branch --force "$QNX8GO_BRANCH-prev" "$QNX8GO_BRANCH"
fi
git checkout --quiet -B "$QNX8GO_BRANCH" "$commit"

shopt -s nullglob
patches=("$QNX8GO_ROOT"/patches/x-sys/*.patch)
if [ ${#patches[@]} -eq 0 ]; then
    echo "no patches, $QNX8GO_BRANCH is at $commit"
    exit 0
fi
git -c user.name=qnx8go -c user.email=qnx8go@invalid \
    am --quiet --committer-date-is-author-date "${patches[@]}"
echo "applied ${#patches[@]} patches on $QNX8GO_BRANCH: $(git rev-parse HEAD)"
