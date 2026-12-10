#!/usr/bin/env bash
# Build stackinfo (see stackinfo.c), the C program probe.c and the Go
# program gostack/, and write the commands that compare them.
#
# Usage (from scripts/facts-check.sh): build.sh CC OUTDIR
#
# The probe variants:
#   probe-default        the driver's defaults
#   probe-execstack      -Wl,-z,execstack
#   probe-nonote         probe-default without the section that holds the
#                        QNX stack note and without PT_GNU_STACK
#   probe-nonote-gnurwe  probe-execstack without that section, so that
#                        PT_GNU_STACK RWE is the only stack marking left
# objcopy removes the section. It cannot remove a program header, so a
# PT_GNU_STACK header of probe-nonote becomes PT_NULL. The x86_64 links
# have no PT_GNU_STACK to begin with. objcopy also drops PT_GNU_RELRO,
# which has no bearing on the stack. gostack is built like a pure Go
# program, with the Go toolchain of $QNX8GO_GOROOT (default
# $QNX8GO_WORK/go, then ~/qnx8go-work/go). Its internal link writes
# neither the note nor PT_GNU_STACK. The commands of the build go into
# nostacknote-build.txt, which the first run command prints.
set -eu
cc=$1 out=$2
cd "$(dirname "$0")"
log=$out/nostacknote-build.txt
: >"$log"
readelf=${cc%-gcc}-readelf
objcopy=${cc%-gcc}-objcopy
# dflt is PT_GNU_STACK of a default link (cgo-execstack/build.sh).
case "$cc" in
*x86_64*) goarch=amd64 dflt=none ;;
*) goarch=arm64 dflt=RW ;;
esac
go=${QNX8GO_GOROOT:-${QNX8GO_WORK:-$HOME/qnx8go-work}/go}/bin/go

run() { # COMMAND...: run COMMAND and log it with directories stripped.
	echo "\$ $*" | sed -E 's#(/[^/ :]+)+/##g' >>"$log"
	"$@" 2>&1 | sed -E 's#(/[^/ :]+)+/##g' >>"$log"
	[ "${PIPESTATUS[0]}" -eq 0 ]
}

# nonote NAME FROM: copy FROM to NAME without the section that holds the
# QNX stack note.
nonote() {
	local sec
	sec=$("$readelf" -nW "$out/$2" | awk '/^Displaying notes found in:/ { s = $NF } /QNX stack/ { print s }')
	if [ -z "$sec" ]; then
		echo "$2: no QNX stack note" >&2
		return 1
	fi
	run "$objcopy" --remove-section "$sec" "$out/$2" "$out/$1"
}

# nognustack NAME: turn a PT_GNU_STACK program header of NAME into
# PT_NULL. The header table offset is at 32, the entry size at 54 and the
# count at 56 of the ELF64 file header.
nognustack() {
	local f=$out/$1 phoff phentsize phnum i off
	phoff=$(od -An -t u8 -j 32 -N 8 "$f" | tr -d ' ')
	phentsize=$(od -An -t u2 -j 54 -N 2 "$f" | tr -d ' ')
	phnum=$(od -An -t u2 -j 56 -N 2 "$f" | tr -d ' ')
	for ((i = 0; i < phnum; i++)); do
		off=$((phoff + i * phentsize))
		if [ "$(od -An -t x4 -j "$off" -N 4 "$f" | tr -d ' ')" = 6474e551 ]; then
			printf '\0\0\0\0' | dd of="$f" bs=1 seek="$off" conv=notrunc status=none
			echo "# $1: PT_GNU_STACK program header $i set to PT_NULL" >>"$log"
		fi
	done
}

run "$cc" -O2 -Wall -o "$out/stackinfo" stackinfo.c
run "$cc" -O2 -Wall -o "$out/probe-default" probe.c
run "$cc" -O2 -Wall -Wl,-z,execstack -o "$out/probe-execstack" probe.c
nonote probe-nonote probe-default
nognustack probe-nonote
nonote probe-nonote-gnurwe probe-execstack
(cd gostack && run env GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 GO111MODULE=off GOTOOLCHAIN=local \
	"$go" build -trimpath -o "$out/gostack" .)

# The facts (see stackinfo.c).
{
	echo "cat nostacknote-build.txt"
	echo "./stackinfo gnustack=$dflt note=noexec prot=RW size=512 exec=no ./probe-default"
	echo "./stackinfo gnustack=RWE note=exec prot=RWX size=512 exec=yes ./probe-execstack"
	echo "./stackinfo gnustack=none note=none prot=RW size=512 exec=no ./probe-nonote"
	echo "./stackinfo gnustack=RWE note=none prot=RW size=512 exec=no ./probe-nonote-gnurwe"
	echo "./stackinfo gnustack=none note=none prot=RW size=512 exec=no ./gostack"
} >"$out/run"
