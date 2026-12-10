#!/usr/bin/env bash
# Build cgo-start (see main.c) and libcgostart.so.
#
# Usage (from scripts/facts-check.sh): build.sh CC OUTDIR
#
# main.c is linked -no-pie against the library twice. cgo-start-own has
# the _start of start.S and is linked with -nostartfiles. cgo-start-crt
# has the SDP's start files. The library is found on the target through
# LD_LIBRARY_PATH.
set -eu
cc=$1 out=$2
cd "$(dirname "$0")"
"$cc" -O2 -Wall -fPIC -shared -o "$out/libcgostart.so" lib.c
"$cc" -O2 -Wall -no-pie -nostartfiles -o "$out/cgo-start-own" start.S main.c -L"$out" -lcgostart
"$cc" -O2 -Wall -no-pie -o "$out/cgo-start-crt" main.c -L"$out" -lcgostart
printf '%s\n' "./cgo-start-own own" "./cgo-start-crt crt" > "$out/run"
