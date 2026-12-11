#!/usr/bin/env bash
# Fetch the Go libraries with qnx support and apply their patches.
# Usage: scripts/libs-fetch.sh [NAME...]
#   NAME  a library of qnx/libs/VERSIONS (default every library)
# Environment: QNX8GO_WORK (see lib.sh)
#
# Each line of qnx/libs/VERSIONS has the form "name repository-URL tag
# commit". For each line the script:
#   - checks out the commit into $QNX8GO_WORK/libs/<name> with a shallow
#     fetch, verified against the tag.
#   - recreates branch "qnx" there from the commit and applies the patches
#     of patches/libs/<name> with git am.
#
# The go.mod files of the checkouts are left as the patches make them.
# scripts/libs-check.sh builds in a workspace that replaces
# golang.org/x/sys by $QNX8GO_WORK/x-sys.
#
# Running the script again starts each checkout over from the pinned
# commit, so local changes in those checkouts are lost.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"

dst=$QNX8GO_WORK/libs
mkdir -p "$dst"

found=0
while read -r name url tag commit; do
	case $name in '#'* | '') continue ;; esac
	if [ $# -gt 0 ] && ! printf '%s\n' "$@" | grep -qx "$name"; then
		continue
	fi
	found=$((found + 1))
	d=$dst/$name
	echo "== $name $tag ($commit)"
	if [ ! -d "$d/.git" ]; then
		git init -q "$d"
		git -C "$d" remote add origin "$url"
	fi
	# The tag must name the pinned commit (directly or as an annotated tag).
	tagged=$(git ls-remote "$url" "refs/tags/$tag" "refs/tags/$tag^{}" | awk '{print $1}')
	if ! printf '%s\n' "$tagged" | grep -qx "$commit"; then
		echo "$name: tag $tag of $url is not commit $commit" >&2
		exit 1
	fi
	if ! git -C "$d" cat-file -e "$commit^{commit}" 2>/dev/null; then
		git -C "$d" fetch -q --depth 1 origin "$commit"
	fi
	# A git am that stopped halfway leaves its state behind.
	git -C "$d" am --abort >/dev/null 2>&1 || true
	git -C "$d" checkout -q -f -B qnx "$commit"
	git -C "$d" clean -q -fdx
	n=0
	p=$QNX8GO_ROOT/patches/libs/$name
	if ls "$p"/*.patch >/dev/null 2>&1; then
		git -C "$d" -c user.name=qnx8go -c user.email=qnx8go@invalid am -q "$p"/*.patch
		n=$(ls "$p"/*.patch | wc -l)
	fi
	echo "   $n patches applied, branch qnx at $(git -C "$d" rev-parse --short HEAD)"
done <"$QNX8GO_ROOT/qnx/libs/VERSIONS"
if [ "$found" -eq 0 ]; then
	echo "no such library in qnx/libs/VERSIONS: $*" >&2
	exit 2
fi
