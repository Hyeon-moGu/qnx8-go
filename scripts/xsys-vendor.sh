#!/usr/bin/env bash
# Copy the qnx support of golang.org/x/sys into the vendor trees of the Go
# checkout ($QNX8GO_WORK/go), then verify.
# Usage: scripts/xsys-vendor.sh [--check]
#   --check  verify only
# Environment: QNX8GO_WORK (see lib.sh)
#
# The source is the x/sys checkout $QNX8GO_WORK/x-sys, branch qnx, which is
# the pinned version with patches/x-sys applied. The go command and the
# tools import the vendored copy, so the Go series carries it in a separate
# patch. This script keeps that copy equal to the x/sys series.
#
# A file is copied if "git diff --name-only <pinned>..qnx" lists it and it
# is in a package directory that the vendor tree contains. In addition,
# either the vendor tree already has the file, or the file is a new
# non-test .go or .s file without a "//go:build ignore" line. go mod vendor
# leaves the others out.
#
# The verification runs for every package directory touched. Every file in
# the vendor directory must be byte-identical to the file in the checkout.
# Every file of the package in the checkout that go mod vendor would copy
# must be in the vendor tree. That excludes _test.go files, build-ignored
# .go files and directories. The other vendored x/sys packages must equal
# the checkout too.
#
# The x/sys checkout must be clean and at the tip of branch qnx
# (scripts/xsys-apply.sh). Nothing is committed in the Go checkout.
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
	echo "# $v/$pkg: $n vendored files, all identical to x-sys qnx, and $m files that go mod vendor would copy"
done
# Packages of x/sys in the vendor trees that the qnx series does not touch
# must still equal the checkout. They equal the pinned version, which the
# series leaves unchanged there.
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
