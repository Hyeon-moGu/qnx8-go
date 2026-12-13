#!/usr/bin/env bash
# Build lib-start (see main.c) and its libraries.
#
# Usage (from scripts/facts-check.sh): build.sh CC OUTDIR
#
# The files built:
# - libstartdep.so, which the executable links. Its init-array function
#   waits for the thread it creates.
# - libstartdl.so, which main.c loads with dlopen. On x86_64 it is built
#   with -DNO_IE, without the variable that is reached with the
#   initial-exec access, because the loader refuses a library that has
#   one.
# - the executable, with the SDP's start files.
# The libraries are found on the target through LD_LIBRARY_PATH.
set -eu
cc=$1 out=$2
cd "$(dirname "$0")"
noie=
case "$("$cc" -dumpmachine)" in x86_64*) noie=-DNO_IE ;; esac
"$cc" -O2 -Wall -fPIC -shared -DREC=dep_rec -DIEVAR=dep_ie -DGDVAR=dep_gd -DGDREAD=dep_gd_read -DWAIT=1 \
	-o "$out/libstartdep.so" lib.c probe.c
"$cc" -O2 -Wall -fPIC -shared -DREC=dl_rec -DIEVAR=dl_ie -DGDVAR=dl_gd -DGDREAD=dl_gd_read -DWAIT=0 $noie \
	-o "$out/libstartdl.so" lib.c probe.c
"$cc" -O2 -Wall -o "$out/lib-start" main.c -L"$out" -lstartdep
echo "./lib-start" > "$out/run"
