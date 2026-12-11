#!/usr/bin/env bash
# Build pieseg (see pieseg.c), the C program probe.c with several segment
# layouts and the Go program gopie/ as a position-independent executable,
# and write the commands that start them.
#
# Usage (from scripts/facts-check.sh): build.sh CC OUTDIR
#
# The probe variants:
#   probe-default      the driver's defaults: position-independent, two
#                      load segments
#   probe-norelro      -Wl,-z,norelro
#   probe-sepcode      -Wl,-z,separate-code: four load segments
#   probe-rosegment    -Wl,-z,separate-code -Wl,--rosegment: three
#   probe-nopie        -no-pie
#   probe-nopie-sepcode  -no-pie -Wl,-z,separate-code
# gopie is built with -buildmode=pie by the Go toolchain of
# $QNX8GO_GOROOT (default $QNX8GO_WORK/go, then ~/qnx8go-work/go), and
# gonopie is the same program with the default build mode. The commands
# of the build go into pieseg-build.txt, which the first run command
# prints.
set -eu
cc=$1 out=$2
cd "$(dirname "$0")"
log=$out/pieseg-build.txt
: >"$log"
case "$cc" in
*x86_64*) goarch=amd64 ;;
*) goarch=arm64 ;;
esac
go=${QNX8GO_GOROOT:-${QNX8GO_WORK:-$HOME/qnx8go-work}/go}/bin/go

run() { # COMMAND...: run COMMAND and log it with directories stripped.
	echo "\$ $*" | sed -E 's#(/[^/ :]+)+/##g' >>"$log"
	"$@" 2>&1 | sed -E 's#(/[^/ :]+)+/##g' >>"$log"
	[ "${PIPESTATUS[0]}" -eq 0 ]
}

run "$cc" -O2 -Wall -o "$out/pieseg" pieseg.c
run "$cc" -O2 -Wall -o "$out/probe-default" probe.c
run "$cc" -O2 -Wall -Wl,-z,norelro -o "$out/probe-norelro" probe.c
run "$cc" -O2 -Wall -Wl,-z,separate-code -o "$out/probe-sepcode" probe.c
run "$cc" -O2 -Wall -Wl,-z,separate-code -Wl,--rosegment -o "$out/probe-rosegment" probe.c
run "$cc" -O2 -Wall -no-pie -o "$out/probe-nopie" probe.c
run "$cc" -O2 -Wall -no-pie -Wl,-z,separate-code -o "$out/probe-nopie-sepcode" probe.c
(cd gopie && run env GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 GO111MODULE=off GOTOOLCHAIN=local \
	"$go" build -trimpath -buildmode=pie -o "$out/gopie" .)
(cd gopie && run env GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 GO111MODULE=off GOTOOLCHAIN=local \
	"$go" build -trimpath -o "$out/gonopie" .)

# The facts (see pieseg.c).
{
	echo "cat pieseg-build.txt"
	echo "./pieseg start ./probe-default"
	echo "./pieseg start ./probe-norelro"
	echo "./pieseg refuse ./probe-sepcode"
	echo "./pieseg refuse ./probe-rosegment"
	echo "./pieseg start ./probe-nopie"
	echo "./pieseg refuse ./probe-nopie-sepcode"
	echo "./pieseg start ./gopie"
	echo "./pieseg start ./gonopie"
} >"$out/run"
