#!/usr/bin/env bash
# Build lib-args (see main.c) and its libraries.
#
# Usage (from scripts/facts-check.sh): build.sh CC OUTDIR
#
# The files built:
# - libargsdep.so, which the executable links
# - libargsdl.so, which main.c loads with dlopen
# - the executable, with the SDP's start files. lib.c is also compiled
#   into it.
# The libraries are found on the target through LD_LIBRARY_PATH.
set -eu
cc=$1 out=$2
cd "$(dirname "$0")"
"$cc" -O2 -Wall -fPIC -shared -DNAME=dep_rec -o "$out/libargsdep.so" lib.c
"$cc" -O2 -Wall -fPIC -shared -DNAME=dl_rec -o "$out/libargsdl.so" lib.c
"$cc" -O2 -Wall -c -DNAME=exe_rec -o "$out/lib-args-exe.o" lib.c
"$cc" -O2 -Wall -o "$out/lib-args" main.c "$out/lib-args-exe.o" -L"$out" -largsdep
rm -f "$out/lib-args-exe.o"
echo "./lib-args one two" > "$out/run"
