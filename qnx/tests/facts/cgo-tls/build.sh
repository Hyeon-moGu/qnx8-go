#!/usr/bin/env bash
# Build cgo-tls (see main.c) twice. cgo-tls-nopie is position-dependent
# (-no-pie), like an externally linked Go program. cgo-tls-pie has the
# driver's default, PIE.
#
# Usage (from scripts/facts-check.sh): build.sh CC OUTDIR
set -eu
cc=$1 out=$2
cd "$(dirname "$0")"
"$cc" -O2 -Wall -no-pie -o "$out/cgo-tls-nopie" main.c b.c
"$cc" -O2 -Wall -o "$out/cgo-tls-pie" main.c b.c
printf '%s\n' ./cgo-tls-nopie ./cgo-tls-pie > "$out/run"
