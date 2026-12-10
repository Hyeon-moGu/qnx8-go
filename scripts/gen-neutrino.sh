#!/usr/bin/env bash
# Regenerate the machine-generated files of the qnx/neutrino module from the
# QNX SDP 8.0 headers, and check its C-library imports against the SDP
# libraries.
# Usage: scripts/gen-neutrino.sh
# Environment: QNX_SDP, QNX8GO_WORK (see lib.sh)
#
# The generated files:
#
#   qnx/neutrino/internal/nto/ztypes_qnx_amd64.go   cgo -godefs types_qnx.go (ntox86_64-gcc)
#   qnx/neutrino/internal/nto/ztypes_qnx_arm64.go   cgo -godefs types_qnx.go (ntoaarch64-gcc)
#
# Both architectures are generated on every run. The only edits made to the
# cgo output are the build constraint and the type of the dispatch pointer
# of name_attach_t. The package never follows that pointer, so it becomes
# uintptr. char is unsigned on aarch64. As for package syscall
# (gen-syscall.sh), the arm64 file is generated with -fsigned-char so that
# both files agree.
#
# Every //go:cgo_import_dynamic symbol of the module must be exported by
# the libc.so.6 of the SDP for both architectures (nm -D). The script fails
# if one is missing.
#
# The layouts are then checked for both architectures without a target.
# The qcc of each architecture compiles qnx/tests/neutrino/sizes.c with
# -DLAYOUT_ASM -S, which puts every size and offset it knows into the
# assembly output. TestCrossLayout (internal/nto, run on the build host)
# compares them with the generated Go types, which go/types lays out as gc
# does for that GOARCH. TestLayout compares the same lines when sizes.c
# prints them on a target.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
qnx_sdp_env

export PATH=$QNX8GO_GOROOT/bin:$PATH
dir=$QNX8GO_ROOT/qnx/neutrino/internal/nto
cd "$dir"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp" "$dir/_obj"' EXIT

for goarch in amd64 arm64; do
	case $goarch in
		amd64) cc=ntox86_64-gcc; cflags=() ;;
		arm64) cc=ntoaarch64-gcc; cflags=(-- -fsigned-char) ;;
	esac
	GOOS=qnx GOARCH=$goarch CC=$cc go tool cgo -godefs "${cflags[@]}" types_qnx.go >"$tmp/z.go"
	awk -v tag="//go:build qnx && $goarch" 'NR==3{print ""; print tag} {print}' "$tmp/z.go" |
		sed 's/\*_Ctype_struct__dispatch/uintptr/' >"ztypes_qnx_$goarch.go"
	if grep -n '_Ctype_' "ztypes_qnx_$goarch.go"; then
		echo "untranslated C type in ztypes_qnx_$goarch.go" >&2
		exit 1
	fi
	gofmt -w "ztypes_qnx_$goarch.go"
	echo "wrote qnx/neutrino/internal/nto/ztypes_qnx_$goarch.go"
done

grep -rhoE '^//go:cgo_import_dynamic [A-Za-z0-9_]+ [A-Za-z0-9_]+ "libc.so.6"' "$QNX8GO_ROOT/qnx/neutrino" |
	awk '{print $3}' | sort -u >"$tmp/want"
for arch in x86_64 aarch64le; do
	nm -D --defined-only "$QNX_TARGET/$arch/lib/libc.so.6" | awk '{print $3}' | sed 's/@.*//' | sort -u >"$tmp/have"
	missing=$(comm -23 "$tmp/want" "$tmp/have")
	if [ -n "$missing" ]; then
		echo "symbols missing from $arch libc.so.6:" $missing >&2
		exit 1
	fi
done
echo "all $(wc -l <"$tmp/want") imported symbols present in libc.so.6 (x86_64, aarch64le)"

mkdir "$tmp/layout"
for arch in x86_64 aarch64le; do
	case $arch in
		x86_64) variant=gcc_ntox86_64 ;;
		aarch64le) variant=gcc_ntoaarch64le ;;
	esac
	qcc -V$variant -Wall -Wextra -Werror -DLAYOUT_ASM -S -o - "$QNX8GO_ROOT/qnx/tests/neutrino/sizes.c" |
		sed -n 's#.*/\* layout: \(.*\) \*/.*#\1#p' >"$tmp/layout/$arch.txt"
done
GOOS= GOARCH= CGO_ENABLED=0 go test -count=1 -run '^TestCrossLayout$' -v . -clayout="$tmp/layout" | grep -e 'agree' -e '^--- '
