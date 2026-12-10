#!/usr/bin/env bash
# Fetch the third-party programs of the showcase check and prepare them for
# qnx.
# Usage: scripts/showcase-fetch.sh [NAME...]
#   NAME  a program of qnx/showcase/VERSIONS (default every program)
# Environment: QNX8GO_WORK (see lib.sh)
#
# Each line of qnx/showcase/VERSIONS has the form "name repository-URL tag
# commit". For each line the script:
#   - checks out the commit into $QNX8GO_WORK/showcase/<name> with a
#     shallow fetch, verified against the tag.
#   - recreates branch "qnx" there from the commit and applies the patches
#     of patches/showcase/<name> with git am.
#   - points golang.org/x/sys at $QNX8GO_WORK/x-sys in every go.mod of the
#     checkout that requires it. The replace is left as an uncommitted
#     change.
#
# Running the script again starts each checkout over from the pinned
# commit, so local changes in those checkouts are lost.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"

go=$QNX8GO_GOROOT/bin/go
dst=$QNX8GO_WORK/showcase
xsys=$QNX8GO_WORK/x-sys
if [ ! -f "$xsys/go.mod" ]; then
	echo "no golang.org/x/sys checkout at $xsys (scripts/xsys-fetch.sh)" >&2
	exit 2
fi
if [ ! -x "$go" ]; then
	echo "no go command at $go (scripts/build-go.sh)" >&2
	exit 2
fi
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
	git -C "$d" checkout -q -f -B qnx "$commit"
	git -C "$d" clean -q -fdx
	n=0
	p=$QNX8GO_ROOT/patches/showcase/$name
	if ls "$p"/*.patch >/dev/null 2>&1; then
		git -C "$d" -c user.name=qnx8go -c user.email=qnx8go@invalid am -q "$p"/*.patch
		n=$(ls "$p"/*.patch | wc -l)
	fi
	echo "   $n patches applied, branch qnx at $(git -C "$d" rev-parse --short HEAD)"
	git -C "$d" ls-files '*go.mod' | while read -r m; do
		case $m in *testdata/*) continue ;; esac
		if grep -q '^[[:space:]]*golang.org/x/sys ' "$d/$m" || grep -q 'require golang.org/x/sys ' "$d/$m"; then
			(cd "$d/$(dirname "$m")" && "$go" mod edit -replace "golang.org/x/sys=$xsys")
			echo "   $m: golang.org/x/sys => $xsys"
		fi
	done
done <"$QNX8GO_ROOT/qnx/showcase/VERSIONS"
if [ "$found" -eq 0 ]; then
	echo "no such program in qnx/showcase/VERSIONS: $*" >&2
	exit 2
fi
