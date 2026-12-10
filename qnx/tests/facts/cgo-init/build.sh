#!/usr/bin/env bash
# Build cgo-init (see main.c) and its libraries.
#
# Usage (from scripts/facts-check.sh): build.sh CC OUTDIR
#
# The files built:
# - libcgoinit.so, which the executable links
# - libcgoinitien.so, which is tlsie.c with other names. The executable
#   links it too.
# - libcgoinitie.so and libcgoinitgd.so, which main.c loads with dlopen
# - the executable, with -no-pie and the SDP's start files
# The libraries are found on the target through LD_LIBRARY_PATH.
set -eu
cc=$1 out=$2
cd "$(dirname "$0")"
"$cc" -O2 -Wall -fPIC -shared -o "$out/libcgoinit.so" lib.c
"$cc" -O2 -Wall -fPIC -shared -o "$out/libcgoinitie.so" tlsie.c
"$cc" -O2 -Wall -fPIC -shared -o "$out/libcgoinitgd.so" tlsgd.c
"$cc" -O2 -Wall -fPIC -shared -Die_var=ien_var -Die_read=ien_read -o "$out/libcgoinitien.so" tlsie.c
"$cc" -O2 -Wall -no-pie -o "$out/cgo-init" main.c -L"$out" -lcgoinit -lcgoinitien
echo ./cgo-init > "$out/run"
