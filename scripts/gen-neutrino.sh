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
# the library it names, libc.so.6 or libslog2.so.1, of the SDP for both
# architectures (nm -D). The script fails if one is missing or if a
# symbol names another library.
#
# The layouts are then checked for both architectures without a target.
# go vet of internal/nto for qnx/amd64 and qnx/arm64 type-checks the
# compile-time comparisons in layout_timer_qnx_test.go: the timer, clock
# and system page structures (timer_t, struct timespec, struct itimerspec,
# struct _itimer, struct _timer_info, struct _clockperiod,
# syspage_entry_info, struct qtime_entry) against the sizes and offsets
# the C compiler gave when the ztypes files were generated. It does the same
# for layout_devctl_qnx_test.go: the devctl commands that the macros of
# devctl.h made in types_qnx.go must equal those built in Go from the
# generated classes, sizes and direction bits. TestDevctlConstants makes
# these comparisons again on the target.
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

other=$(grep -rhE '^//go:cgo_import_dynamic ' "$QNX8GO_ROOT/qnx/neutrino" | grep -vE '"(libc\.so\.6|libslog2\.so\.1)"$' || true)
if [ -n "$other" ]; then
	echo "imports from another library:" >&2
	echo "$other" >&2
	exit 1
fi
for lib in libc.so.6 libslog2.so.1; do
	grep -rhoE "^//go:cgo_import_dynamic [A-Za-z0-9_]+ [A-Za-z0-9_]+ \"$lib\"" "$QNX8GO_ROOT/qnx/neutrino" |
		awk '{print $3}' | sort -u >"$tmp/want"
	for arch in x86_64 aarch64le; do
		nm -D --defined-only "$QNX_TARGET/$arch/lib/$lib" | awk '{print $3}' | sed 's/@.*//' | sort -u >"$tmp/have"
		missing=$(comm -23 "$tmp/want" "$tmp/have")
		if [ -n "$missing" ]; then
			echo "symbols missing from $arch $lib:" $missing >&2
			exit 1
		fi
	done
	echo "all $(wc -l <"$tmp/want") imported symbols present in $lib (x86_64, aarch64le)"
done

for goarch in amd64 arm64; do
	GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 go vet .
done
echo "timer, clock and system page layouts and devctl commands agree (go vet, qnx/amd64 and qnx/arm64)"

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
