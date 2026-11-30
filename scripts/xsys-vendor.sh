#!/usr/bin/env bash
# Copy the qnx support of golang.org/x/sys (the checkout
# $QNX8GO_WORK/x-sys, branch qnx: the pinned version plus patches/x-sys)
# into the vendor trees of the Go checkout ($QNX8GO_WORK/go), then verify.
# The go command and the tools import the vendored copy, so the Go series
# carries it as its own patch; this script keeps that copy equal to the
# x/sys series.
#
# Copied: every file that "git diff --name-only <pinned>..qnx" lists, if it
# is in a package directory that the vendor tree contains and either the
# vendor tree already has the file or it is a new non-test .go or .s file
# without a "//go:build ignore" line (go mod vendor leaves those out).
#
# Verified afterwards, for every package directory touched: every file in
# the vendor directory is byte-identical to the checkout's file, and every
# file of the checkout's package that go mod vendor would copy (not
# _test.go, not build-ignored .go, not a directory) is in the vendor tree.
# The other vendored x/sys packages must equal the checkout too.
#
# The x/sys checkout must be at the tip of branch qnx and clean
# (scripts/xsys-apply.sh). Nothing is committed in the Go checkout.
#
# Usage: scripts/xsys-vendor.sh [--check]   (--check: verify only)
# Environment: QNX8GO_WORK (see lib.sh)
set -euo pipefail
. "$(dirname "$0")/lib.sh"
xsys=$QNX8GO_WORK/x-sys
go=$QNX8GO_GOROOT
base=$(upstream_get xsys_commit)
tip=$(git -C "$xsys" rev-parse qnx)
echo "# x-sys base $base ($(git -C "$xsys" describe --tags "$base")), qnx tip $tip"
tag=$(upstream_get xsys_tag)
[ "$(git -C "$xsys" rev-parse "$tag^{commit}")" = "$base" ] || { echo "$tag is not $base" >&2; exit 1; }
# The checkout's work tree must be the qnx tip, unmodified.
[ "$(git -C "$xsys" rev-parse HEAD)" = "$tip" ] || { echo "x-sys HEAD is not qnx" >&2; exit 1; }
[ -z "$(git -C "$xsys" status --porcelain --untracked-files=no)" ] || { echo "x-sys is dirty" >&2; exit 1; }

ignored() { grep -Eq "^//go:build ignore( &&.*)?$" "$1"; }

vendors="src/cmd/vendor/golang.org/x/sys src/vendor/golang.org/x/sys"
fail=0
pkgs=""
for v in $vendors; do
	for f in $(git -C "$xsys" diff --name-only "$base" qnx); do
		pkg=$(dirname "$f")
		dst=$go/$v/$f
		[ -d "$go/$v/$pkg" ] || continue
		case " $pkgs " in *" $v/$pkg "*) ;; *) pkgs="$pkgs $v/$pkg" ;; esac
		[ "${1:-}" = --check ] && continue
		if [ -e "$dst" ]; then
			cp "$xsys/$f" "$dst"
			echo "updated $v/$f"
		else
			case "$f" in
			*_test.go) continue ;;
			*.go) ignored "$xsys/$f" && continue ;;
			*.s) ;;
			*) continue ;;
			esac
			cp "$xsys/$f" "$dst"
			echo "added   $v/$f"
		fi
	done
done
echo "# packages touched:$pkgs"

# Verify.
for vp in $pkgs; do
	v=${vp%/*}
	pkg=${vp##*/}
	n=0
	for dst in "$go/$v/$pkg"/*; do
		[ -f "$dst" ] || continue
		n=$((n + 1))
		src=$xsys/$pkg/$(basename "$dst")
		if ! cmp -s "$dst" "$src"; then
			echo "DIFFERS: $v/$pkg/$(basename "$dst")"
			fail=1
		fi
	done
	m=0
	for src in "$xsys/$pkg"/*; do
		[ -f "$src" ] || continue
		case "$src" in *_test.go) continue ;; esac
		case "$src" in *.go) ignored "$src" && continue ;; esac
		m=$((m + 1))
		if [ ! -e "$go/$v/$pkg/$(basename "$src")" ]; then
			echo "MISSING: $v/$pkg/$(basename "$src")"
			fail=1
		fi
	done
	echo "# $v/$pkg: $n vendored files, all identical to x-sys qnx; $m files go mod vendor would copy"
done
# Packages of x/sys in the vendor trees that the qnx series does not touch
# must still equal the checkout (they equal the pinned version, which the series
# leaves unchanged there).
for v in $vendors; do
	for d in "$go/$v"/*/; do
		pkg=$(basename "$d")
		for dst in "$d"*; do
			[ -f "$dst" ] || continue
			cmp -s "$dst" "$xsys/$pkg/$(basename "$dst")" || { echo "DIFFERS: $v/$pkg/$(basename "$dst")"; fail=1; }
		done
		echo "# $v/$pkg: $(ls -p "$d" | grep -vc /) files compared"
	done
done
[ $fail -eq 0 ] && echo "# verify: OK" || echo "# verify: FAILED"
exit $fail
