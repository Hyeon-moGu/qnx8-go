#!/usr/bin/env bash
# Build cgo-tlslib (see main.c). libcgotlslib.so is built with -fPIC.
# The executable that links it is built twice, with -no-pie like an
# externally linked Go program, and with the driver's default, PIE. The
# library is found on the target through LD_LIBRARY_PATH.
#
# Usage (from scripts/facts-check.sh): build.sh CC OUTDIR
set -eu
cc=$1 out=$2
cd "$(dirname "$0")"
"$cc" -O2 -Wall -fPIC -shared -o "$out/libcgotlslib.so" lib.c
"$cc" -O2 -Wall -no-pie -o "$out/cgo-tlslib-nopie" main.c -L"$out" -lcgotlslib
"$cc" -O2 -Wall -o "$out/cgo-tlslib-pie" main.c -L"$out" -lcgotlslib
printf '%s\n' ./cgo-tlslib-nopie ./cgo-tlslib-pie > "$out/run"
