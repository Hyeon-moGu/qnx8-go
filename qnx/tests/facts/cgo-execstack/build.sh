#!/usr/bin/env bash
# Build cgo-execstack (see main.c) with -no-pie, as the external link of
# cmd/link does.
#
# Usage (from scripts/facts-check.sh): build.sh CC OUTDIR
#
# The variants:
#   default             the driver's defaults. No object has a
#                       .note.GNU-stack section, because the C compiler
#                       emits none.
#   noexecstack         -Wl,-z,noexecstack
#   execstack           -Wl,-z,execstack
#   gonote              the driver's defaults, with main.c assembled with
#                       --noexecstack so that its object carries a
#                       .note.GNU-stack section, as the go.o of Go does
#   gonote-noexecstack  gonote with -Wl,-z,noexecstack, which is the
#                       external link of cmd/link on qnx
#   execstack-noteoff   execstack with the flags of the QNX stack note set
#                       to 1 (not executable) after the link. PT_GNU_STACK
#                       stays RWE.
#   noexecstack-noteon  noexecstack with the note's flags set to 0
#                       (executable). PT_GNU_STACK stays RW.
# The linker's messages for each link go into cgo-execstack-link.txt, with
# directories stripped from the file names. The first run command prints
# that file. Each program gets the facts it checks on its command line.
set -eu
cc=$1 out=$2
cd "$(dirname "$0")"
log=$out/cgo-execstack-link.txt
: >"$log"

link() { # NAME FLAGS...
	local name=$1
	shift
	echo "\$ $cc -O2 -Wall -no-pie ${*//$out\//} -o $name" >>"$log"
	"$cc" -O2 -Wall -no-pie "$@" -o "$out/$name" 2>&1 | sed -E 's#(/[^/ :]+)+/##g' >>"$log"
	[ "${PIPESTATUS[0]}" -eq 0 ]
}

# patch_note NAME FLAGS sets the flags word of the QNX stack note in NAME.
# It finds the note by its header, which has name size 4, descriptor size
# 12, type 3 and name "QNX".
patch_note() {
	local f=$out/$1 off
	off=$(LC_ALL=C grep -obUaP '\x04\x00\x00\x00\x0c\x00\x00\x00\x03\x00\x00\x00QNX\x00' "$f" | cut -d: -f1)
	if [ -z "$off" ] || [ "$(wc -w <<<"$off")" != 1 ]; then
		echo "$1: no single QNX stack note" >&2
		return 1
	fi
	printf "\\x$2\\x00\\x00\\x00" | dd of="$f" bs=1 seek=$((off + 24)) conv=notrunc status=none
	echo "# $1: QNX stack note flags set to $2" >>"$log"
}

# Records which start files of the driver carry a .note.GNU-stack section.
# Their names come from the driver's link command, in which the SDP's spec
# leaves ${QNX_TARGET} for the shell.
with="" without=""
for f in $("$cc" -no-pie -### -o x main.c 2>&1 | grep collect2 | tr ' ' '\n' | tr -d '"\\' | grep '/crt[^/]*\.o$'); do
	f=${f//\$\{QNX_TARGET\}/$QNX_TARGET}
	if "${cc%-gcc}-readelf" -SW "$f" | grep -q '\.note\.GNU-stack'; then
		with+=" ${f##*/}"
	else
		without+=" ${f##*/}"
	fi
done
echo "# start files with a .note.GNU-stack section:${with:- none}; without:${without:- none}" >>"$log"

"$cc" -O2 -Wall -c -Wa,--noexecstack -o "$out/main-note.o" main.c
link cgo-execstack-default main.c
link cgo-execstack-noexecstack -Wl,-z,noexecstack main.c
link cgo-execstack-execstack -Wl,-z,execstack main.c
link cgo-execstack-gonote "$out/main-note.o"
link cgo-execstack-gonote-noexecstack -Wl,-z,noexecstack "$out/main-note.o"
rm "$out/main-note.o"
cp "$out/cgo-execstack-execstack" "$out/cgo-execstack-execstack-noteoff"
patch_note cgo-execstack-execstack-noteoff 01
cp "$out/cgo-execstack-noexecstack" "$out/cgo-execstack-noexecstack-noteon"
patch_note cgo-execstack-noexecstack-noteon 00

# The facts (see main.c).
case "$cc" in
*x86_64*) dflt=none gonote=RWE ;;
*) dflt=RW gonote=RW ;;
esac
{
	echo "cat cgo-execstack-link.txt"
	echo "./cgo-execstack-default gnustack=$dflt note=noexec main=noexec thread=noexec"
	echo "./cgo-execstack-noexecstack gnustack=RW note=noexec main=noexec thread=noexec"
	echo "./cgo-execstack-execstack gnustack=RWE note=exec main=exec thread=noexec"
	echo "./cgo-execstack-gonote gnustack=$gonote note=noexec main=noexec thread=noexec"
	echo "./cgo-execstack-gonote-noexecstack gnustack=RW note=noexec main=noexec thread=noexec"
	echo "./cgo-execstack-execstack-noteoff gnustack=RWE note=noexec main=noexec thread=noexec"
	echo "./cgo-execstack-noexecstack-noteon gnustack=RW note=exec main=exec thread=noexec"
} >"$out/run"
