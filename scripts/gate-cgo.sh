#!/usr/bin/env bash
# The cgo gate: cgo programs and tests on the QNX target. Everything goes to
# evidence/$QNX_ARCH/cgo/. On a boot other than the one $QNX_ARCH results
# are published from, it goes outside the repository (qnx8go_gate_dir in
# lib.sh).
# Usage: scripts/gate-cgo.sh [--eintr-only]
#   --eintr-only  run only the last step and replace only eintr.txt. The
#                 other files of the gate are left as they are.
# Environment: QNX_ARCH, QNX_SDP, QNX8GO_WORK (see lib.sh)
#   QNX8GO_TEST_TIMEOUT  per test binary (default 10m, see qnx-test.sh)
#   CGOTP_TIMEOUT        seconds per testprogcgo entry (default 120 on
#                        x86_64, 1200 on aarch64le)
#   CGO_EINTR_ARGS       arguments of the eintr program. The default is
#                        "-d 30s -who 0 -cost 0" on x86_64 and
#                        "-d 100s -who 0 -cost 0 -hang 300s" on aarch64le.
#                        -cost 0 leaves out the program's cost loops.
#   CGO_EINTR_TIMEOUT    seconds the eintr run may take (default 1800 on
#                        x86_64, 5400 on aarch64le)
#
# The files of the gate:
#
#   programs.txt     scripts/cgo-check.sh. The cgo programs of
#                    qnx/tests/cgo/, in C and C++, built and run three
#                    times each on the target. Also the ELF facts of cgo
#                    executables, the same programs as position-independent
#                    executables, the refusal of the other build modes, and
#                    go build std cmd with cgo.
#   testprogcgo.txt  scripts/cgo-testprog.sh. The cgo test program of the
#                    runtime (runtime/testdata/testprogcgo) built on the
#                    host. Each entry point that the tests of the runtime
#                    use is run on the target and checked as the test
#                    checks it.
#   SUMMARY.txt, SKIPS.txt, full logs of the packages that did not pass
#                    go test -short -v of the packages below, with the test
#                    binaries built with cgo and linked by the C linker
#                    (scripts/qnx-test.sh -cgo -goroot). qnx-test.sh adds
#                    -ldflags=-linkmode=external. A binary without the
#                    x_cgo_init of runtime/cgo is not run, and its package
#                    fails. The packages are cmd/cgo/internal/test,
#                    cmd/cgo/internal/testtls, cmd/cgo/internal/testnocgo,
#                    runtime/cgo, runtime, runtime/pprof, runtime/trace,
#                    os, os/exec, os/signal, os/user, syscall, sync, time
#                    and net.
#   netcgo/          the same for net built with -tags netcgo, with a
#                    separate SUMMARY.txt and SKIPS.txt. Its log is
#                    netcgo/net.txt, kept if the package does not pass. Its
#                    result line is also appended to SUMMARY.txt as a
#                    comment.
#   eintr.txt        a reduced run of qnx/tests/cgo/eintr. It counts how
#                    often C calls made from Go fail with EINTR under each
#                    source of signals: none, preempt, preempt1, prof,
#                    prof1000, child, notify, all and all1. It also runs
#                    the remedies all:retry and all:mask. The counts are
#                    measurements. The step passes when the program ran to
#                    completion and printed its summary, with no call stuck
#                    and no operation lost. The step is not run, and the
#                    gate fails, when the target reports more than 2000
#                    open sockets before it.
#
# The tests run without a go command on the target (QNX8GO_GOTOOL=0). The
# tests that build programs at run time therefore skip
# (testenv.MustHaveGoBuild). Among them are the tests of the runtime that
# build testprogcgo. testprogcgo.txt covers those cgo programs of the
# runtime.
#
# The toolchain must be built first (scripts/build-go.sh). The old files of
# the gate are removed before the run, and other files are kept. With
# --eintr-only only eintr.txt is removed. The exit status is non-zero when
# a step of programs.txt failed, a row of testprogcgo.txt failed, a package
# did not pass, the eintr run did not complete, or evidence-slim.sh failed.
# The last line printed is "gate-cgo exit: N".
set -uo pipefail
only=""
case "${1:-}" in
	"") ;;
	--eintr-only) only=eintr ;;
	*) echo "usage: $0 [--eintr-only]" >&2; exit 2 ;;
esac
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
qnx_sdp_env
ev=$(qnx8go_gate_dir cgo)
pkgs="cmd/cgo/internal/test cmd/cgo/internal/testtls cmd/cgo/internal/testnocgo runtime/cgo runtime runtime/pprof runtime/trace os os/exec os/signal os/user syscall sync time net"

case "$QNX_ARCH" in
	x86_64)
		goarch=amd64 cc=ntox86_64-gcc
		tpdef=120 eargs="-d 30s -who 0 -cost 0" etdef=1800
		;;
	aarch64le)
		goarch=arm64 cc=ntoaarch64-gcc
		tpdef=1200 eargs="-d 100s -who 0 -cost 0 -hang 300s" etdef=5400
		;;
esac
eargs=${CGO_EINTR_ARGS:-$eargs}
elimit=${CGO_EINTR_TIMEOUT:-$etdef}
export CGOTP_TIMEOUT=${CGOTP_TIMEOUT:-$tpdef}
export QNX8GO_GOTOOL=0
export QNX8GO_TEST_TIMEOUT=${QNX8GO_TEST_TIMEOUT:-10m}

mkdir -p "$ev" "$ev/netcgo"
rm -f "$ev/eintr.txt"
if [ -z "$only" ]; then
	for p in $pkgs; do rm -f "$ev/${p//\//_}.txt"; done
	rm -f "$ev/SUMMARY.txt" "$ev/SKIPS.txt" "$ev/programs.txt" "$ev/testprogcgo.txt"
	rm -f "$ev/netcgo/SUMMARY.txt" "$ev/netcgo/SKIPS.txt" "$ev/netcgo/net.txt" "$ev/netcgo/net-netcgo.txt"
fi
tmp=$(mktemp -d)
rdir=/data/tmp/cgoeintr.$$
trap 'rm -rf "$tmp"; qnx_ssh "slay -f -Q -s KILL cgo-eintr >/dev/null 2>&1; rm -rf $rdir" </dev/null >/dev/null 2>&1' EXIT
rc=0

# buildline adds the result of the cgo check of the logs to the header of
# a summary, after the cgo build line. scripts/evidence-slim.sh writes the
# header with the build line ("# test binary build:") but does not carry
# the cgo check lines.
buildline() { # SUMMARY LOG...
	local s=$1 c at
	shift
	c=$(grep -h -m1 '^# cgo check: ' "$@" 2>/dev/null | sort | uniq -c | sed -E 's/^ *([0-9]+) # cgo check: (.*)/# cgo check, \1 test binaries: \2/')
	[ -n "$c" ] || return 0
	at='^# test binary args: '
	! grep -q '^# test binary build: ' "$s" || at='^# test binary build: '
	C=$c AT=$at awk '{ print } $0 ~ ENVIRON["AT"] && !done { print ENVIRON["C"]; done = 1 }' "$s" >"$tmp/sum"
	cat "$tmp/sum" >"$s"
}

# Steps 1 to 3 are left out with --eintr-only.
if [ -z "$only" ]; then
	# 1. The cgo programs.
	echo "== programs.txt (scripts/cgo-check.sh)"
	"$here/cgo-check.sh" >"$ev/programs.txt" 2>&1
	r=$?
	qnx8go_scrub "$ev/programs.txt"
	grep '^# result: ' "$ev/programs.txt"
	[ "$r" -eq 0 ] || { echo "programs: exit status $r"; rc=1; }

	# 2. The runtime's cgo test program.
	echo "== testprogcgo.txt (scripts/cgo-testprog.sh, CGOTP_TIMEOUT=$CGOTP_TIMEOUT)"
	"$here/cgo-testprog.sh" >"$ev/testprogcgo.txt" 2>&1
	r=$?
	qnx8go_scrub "$ev/testprogcgo.txt"
	grep '^# result: ' "$ev/testprogcgo.txt"
	[ "$r" -eq 0 ] || { echo "testprogcgo: exit status $r"; rc=1; }

	# 3. Test suites built with cgo.
	echo "== SUMMARY.txt (scripts/qnx-test.sh -cgo -v -goroot)"
	"$here/qnx-test.sh" -cgo -v -goroot -out "$ev" $pkgs | tee "$ev/SUMMARY.txt"
	[ "${PIPESTATUS[0]}" -eq 0 ] || rc=1
	mkdir -p "$tmp/logs"
	for p in $pkgs; do [ ! -f "$ev/${p//\//_}.txt" ] || cp "$ev/${p//\//_}.txt" "$tmp/logs/"; done
	"$here/evidence-slim.sh" "$ev" 2>&1 | sed "s#$QNX8GO_ROOT/##"
	r=${PIPESTATUS[0]}
	[ "$r" -eq 0 ] || { echo "evidence-slim.sh failed with exit status $r"; rc=1; }
	buildline "$ev/SUMMARY.txt" "$tmp/logs"/*.txt

	echo "== netcgo/SUMMARY.txt (scripts/qnx-test.sh -cgo -v -goroot -tags netcgo)"
	"$here/qnx-test.sh" -cgo -v -goroot -tags netcgo -out "$ev/netcgo" net >"$tmp/netcgo.sum"
	[ $? -eq 0 ] || rc=1
	# The log is named for the package, as scripts/evidence-slim.sh expects.
	[ ! -f "$ev/netcgo/net-netcgo.txt" ] || mv "$ev/netcgo/net-netcgo.txt" "$ev/netcgo/net.txt"
	sed -E -e 's#netcgo/net-netcgo\.txt#netcgo/net.txt#' -e 's/^((ok|FAIL|no-tests|BUILD-FAIL) +net) /\1 -tags netcgo /' \
		"$tmp/netcgo.sum" | tee "$ev/netcgo/SUMMARY.txt"
	[ ! -f "$ev/netcgo/net.txt" ] || cp "$ev/netcgo/net.txt" "$tmp/net-netcgo.txt"
	"$here/evidence-slim.sh" "$ev/netcgo" 2>&1 | sed "s#$QNX8GO_ROOT/##"
	r=${PIPESTATUS[0]}
	[ "$r" -eq 0 ] || { echo "evidence-slim.sh failed on netcgo/ with exit status $r"; rc=1; }
	buildline "$ev/netcgo/SUMMARY.txt" "$tmp/net-netcgo.txt"
	grep -E '^(ok|FAIL|no-tests|BUILD-FAIL) ' "$ev/netcgo/SUMMARY.txt" | sed 's/^/# netcgo\/SUMMARY.txt: /' >>"$ev/SUMMARY.txt"
fi

# 4. EINTR from C calls, reduced run.
echo "== eintr.txt (qnx/tests/cgo/eintr $eargs)"
{
	echo "# qnx/tests/cgo/eintr on QNX ($QNX_ARCH), generated by scripts/gate-cgo.sh"
	echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo "# upstream: $(upstream_get tag), checkout $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)"
	echo "# target: $(qnx_ssh uname -a)"
	qnx8go_target_header
	echo "# build: GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc go build -trimpath -o cgo-eintr ."
} >"$ev/eintr.txt"
# Sockets left from earlier runs are counted here. The run is made only on
# a target with few of them, as after a reboot.
socks=$(qnx_ssh "sysctl -n kern.ipc.numopensockets" 2>/dev/null | tr -d '\r')
if ! [[ $socks =~ ^[0-9]+$ ]] || [ "$socks" -gt 2000 ]; then
	msg="eintr not run: the target reports ${socks:-no count of} open sockets (sysctl kern.ipc.numopensockets) and the run needs a count of 2000 or less. Reboot the target and run the gate again."
	echo "# $msg" >>"$ev/eintr.txt"
	echo "$msg"
	rc=1
elif ! (cd "$QNX8GO_ROOT/qnx/tests/cgo/eintr" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc GO111MODULE=off GOFLAGS= \
	"$QNX8GO_GOROOT/bin/go" build -trimpath -o "$tmp/cgo-eintr" .) >"$tmp/build.out" 2>&1; then
	cat "$tmp/build.out" >>"$ev/eintr.txt"
	echo "# build failed" >>"$ev/eintr.txt"
	echo "eintr: build failed"
	rc=1
else
	qnx_ssh "mkdir -p $rdir && cat > $rdir/cgo-eintr && chmod +x $rdir/cgo-eintr" <"$tmp/cgo-eintr"
	{
		echo "# time limit: ${elimit}s"
		echo "\$ ./cgo-eintr $eargs"
	} >>"$ev/eintr.txt"
	t0=$SECONDS
	timeout -k 30 "$elimit" bash -c '. "$1/lib.sh"; qnx_ssh "$2"' _ "$here" "cd $rdir && ./cgo-eintr $eargs" </dev/null >>"$ev/eintr.txt" 2>&1
	r=$?
	if [ "$r" -eq 124 ] || [ "$r" -eq 137 ]; then
		echo "(timed out after ${elimit}s)" >>"$ev/eintr.txt"
		qnx_ssh "slay -f -Q -s KILL cgo-eintr" >/dev/null 2>&1
	fi
	echo "exit status: $r ($((SECONDS - t0)) s)" >>"$ev/eintr.txt"
	echo "eintr: open sockets on the target before the run $socks, after it $(qnx_ssh "sysctl -n kern.ipc.numopensockets" 2>/dev/null | tr -d '\r')"
	qnx_ssh "rm -rf $rdir" >/dev/null 2>&1
	if [ "$r" -ne 0 ] || ! grep -q '^# result: ran to completion$' "$ev/eintr.txt"; then
		echo "eintr: did not complete (exit status $r)"
		rc=1
	fi
fi
qnx8go_scrub "$ev/eintr.txt"
grep -E '^# (unexpected errors|result)' "$ev/eintr.txt"
tail -2 "$ev/eintr.txt"

echo "gate-cgo exit: $rc"
exit $rc
