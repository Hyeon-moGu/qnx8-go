#!/usr/bin/env bash
# Regenerate the machine-generated files of the qnx port of
# golang.org/x/sys/unix from the QNX SDP 8.0 headers, for $QNX_ARCH.
# Usage: scripts/xsys-gen.sh [types|errors|syscall|all]   (default all)
# Environment: QNX_ARCH, QNX_SDP, QNX8GO_WORK (see lib.sh)
#
# The files are written in the x/sys checkout ($QNX8GO_WORK/x-sys):
#
#   unix/ztypes_qnx_$GOARCH.go    cgo -godefs types_qnx.go | mkpost.go
#   unix/zerrors_qnx_$GOARCH.go   mkerrors.sh (runs a program on the target)
#   unix/zsyscall_qnx_$GOARCH.go  mksyscall.go -qnx -libc
#   unix/zsyscall_qnx_$GOARCH.s   mkasm.go
#
# The commands are the ones that unix/mkall.sh -n prints for GOOS=qnx. They
# run with the SDP compiler as CC and scripts/qnx-run.sh as GORUN.
# Afterwards every libc function the generated code binds is checked
# against the dynamic symbols (nm -D) of the SDP library it is bound to.
#
# The script needs the SDP environment and the patched toolchain. The
# errors step also needs a running target.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
qnx_sdp_env

case "$QNX_ARCH" in
	x86_64)    goarch=amd64; cc=ntox86_64-gcc ;;
	aarch64le) goarch=arm64; cc=ntoaarch64-gcc ;;
esac
what=${1:-all}
case "$what" in
	types)   pat="ztypes_qnx_$goarch\.go" ;;
	errors)  pat="zerrors_qnx_$goarch\.go" ;;
	syscall) pat="zsyscall_qnx_$goarch\.go|mkasm\.go" ;;
	all)     pat="." ;;
	*) echo "usage: $0 [types|errors|syscall|all]" >&2; exit 2 ;;
esac

export GOOS=qnx GOARCH=$goarch CC=$cc GORUN="bash $here/qnx-run.sh"
export PATH=$QNX8GO_GOROOT/bin:$PATH
cd "$QNX8GO_WORK/x-sys/unix"
# mkerrors.sh and cgo leave these behind when they fail.
trap 'rm -rf _obj _const.go _errors _errors.c _error.grep _error.out _signal.grep _cgo_*.o' EXIT

mapfile -t cmds < <(./mkall.sh -n | grep -E "$pat")
[ ${#cmds[@]} -gt 0 ] || { echo "mkall.sh -n printed no command for $what" >&2; exit 1; }
for c in "${cmds[@]}"; do
	echo "+ $c"
	bash -o pipefail -c "$c"
done

# mkerrors.sh exits 0 even when cgo rejects a constant. The file then has
# no Errno constants, though it still ends with the signal table. A
# complete file has both.
if [ "$what" = errors ] || [ "$what" = all ]; then
	for want in '= syscall.Errno(' '^var signalList = '; do
		grep -q "$want" "zerrors_qnx_$goarch.go" ||
			{ echo "zerrors_qnx_$goarch.go is incomplete: no line matches '$want'" >&2; exit 1; }
	done
fi

# Every imported symbol must exist in the SDP library it is bound to.
lib=$QNX_TARGET/$QNX_ARCH/lib
tmp=$(mktemp -d)
trap 'rm -rf "$tmp" _obj _const.go _errors _errors.c _error.grep _error.out _signal.grep _cgo_*.o' EXIT
for so in libc.so.6 libsocket.so.4; do
	nm -D --defined-only "$lib/$so" | awk '{print $3}' | sed 's/@.*//' | sort -u >"$tmp/have"
	grep -ho "cgo_import_dynamic libc_[A-Za-z0-9_]* [A-Za-z0-9_]* \"$so\"" ./*_qnx*.go |
		awk '{print $3}' | sort -u >"$tmp/want"
	missing=$(comm -23 "$tmp/want" "$tmp/have")
	if [ -n "$missing" ]; then
		echo "symbols missing from $so:" $missing >&2
		exit 1
	fi
	echo "$(wc -l <"$tmp/want") functions bound to $so, all present"
done
