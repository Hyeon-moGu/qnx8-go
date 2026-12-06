#!/usr/bin/env bash
# M6 gate: cgo on the QNX target. Everything goes to evidence/$QNX_ARCH/m6/
# (m6-<tag>/ for a target started with other than the default options,
# see target-up.sh):
#
#   programs.txt     scripts/m6-check.sh: the cgo programs of
#                    qnx/tests/cgo/ built and run on the target, the ELF
#                    facts of cgo executables, go build std cmd with cgo;
#   testprogcgo.txt  scripts/m6-testprog.sh: the runtime's cgo test program
#                    (runtime/testdata/testprogcgo) built on the host, each
#                    entry point the runtime's tests use run on the target
#                    and checked as the test checks it;
#   SUMMARY.txt, SKIPS.txt, full logs of the packages that did not pass:
#                    go test -short -v, the test binaries built with cgo
#                    (scripts/qnx-test.sh -cgo -goroot), of
#                    cmd/cgo/internal/test, cmd/cgo/internal/testtls,
#                    cmd/cgo/internal/testnocgo, runtime/cgo, runtime, os,
#                    os/exec, os/signal, os/user, syscall, sync, time, net;
#   netcgo/          the same for net built with -tags netcgo (its own
#                    SUMMARY.txt and SKIPS.txt; its log, kept if it does
#                    not pass, is netcgo/net.txt); its result line is also
#                    appended to SUMMARY.txt as a comment;
#   eintr.txt        a reduced run of qnx/tests/cgo/eintr: how often C calls
#                    made from Go fail with EINTR under each source of
#                    signals (none, preempt, preempt1, prof, prof1000,
#                    child, notify, all, all1) and with the remedies
#                    all:retry and all:mask, and what masking signals around
#                    a C call costs. Its counts are measurements; the step
#                    passes when the program ran to completion (no call
#                    stuck, no operation lost) and printed its summary.
#                    It is not run, and the gate fails, when the target's
#                    network stack already holds more than 2000 open
#                    sockets.
#
# The tests run without a go command on the target (QNX8GO_GOTOOL=0): the
# tests that build programs at run time (testenv.MustHaveGoBuild, among
# them the runtime's tests that build testprogcgo) skip. The runtime's cgo
# programs are covered by testprogcgo.txt.
#
# Usage: scripts/gate-m6.sh
# Environment: QNX_ARCH, QNX_SDP, QNX8GO_WORK (see lib.sh);
#   QNX8GO_TEST_TIMEOUT  per test binary (default 10m, see qnx-test.sh)
#   M6TP_TIMEOUT         seconds per testprogcgo entry (default 120 on
#                        x86_64, 1200 on aarch64le)
#   M6_EINTR_ARGS        arguments of the eintr program (default
#                        "-d 30s -who 0 -cost 5 -costn 20000" on x86_64,
#                        "-d 100s -who 0 -cost 5 -costn 2000 -hang 300s" on aarch64le:
#                        about 7 and 25 minutes)
#   M6_EINTR_TIMEOUT     seconds the eintr run may take (default 1800 on
#                        x86_64, 5400 on aarch64le)
#
# The toolchain must be built first (scripts/build-go.sh). The gate's own
# old files are removed before the run (other files are kept). The exit
# status is non-zero when a step of programs.txt failed, a row of
# testprogcgo.txt failed, a package did not pass, or the eintr run did not
# complete. The last line printed is "gate-m6 exit: N".
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
qnx_sdp_env
ev=$QNX8GO_ROOT/evidence/$QNX_ARCH/m6
# a target started with other than the default options (target-up.sh)
tag=$(cat "$QNX8GO_IMAGE_DIR/output/target.tag" 2>/dev/null || true)
ev=$ev${tag:+-$tag}
pkgs="cmd/cgo/internal/test cmd/cgo/internal/testtls cmd/cgo/internal/testnocgo runtime/cgo runtime os os/exec os/signal os/user syscall sync time net"

case "$QNX_ARCH" in
	x86_64)
		goarch=amd64 cc=ntox86_64-gcc
		tpdef=120 eargs="-d 30s -who 0 -cost 5 -costn 20000" etdef=1800
		;;
	aarch64le)
		goarch=arm64 cc=ntoaarch64-gcc
		tpdef=1200 eargs="-d 100s -who 0 -cost 5 -costn 2000 -hang 300s" etdef=5400
		;;
esac
eargs=${M6_EINTR_ARGS:-$eargs}
elimit=${M6_EINTR_TIMEOUT:-$etdef}
export M6TP_TIMEOUT=${M6TP_TIMEOUT:-$tpdef}
export QNX8GO_GOTOOL=0
export QNX8GO_TEST_TIMEOUT=${QNX8GO_TEST_TIMEOUT:-10m}

# Remove only this gate's own files: other files in the directory (logs of
# single-test reruns, probes) are kept as evidence.
mkdir -p "$ev" "$ev/netcgo"
for p in $pkgs; do rm -f "$ev/${p//\//_}.txt"; done
rm -f "$ev/SUMMARY.txt" "$ev/SKIPS.txt" "$ev/programs.txt" "$ev/testprogcgo.txt" "$ev/eintr.txt"
rm -f "$ev/netcgo/SUMMARY.txt" "$ev/netcgo/SKIPS.txt" "$ev/netcgo/net.txt" "$ev/netcgo/net-netcgo.txt"
tmp=$(mktemp -d)
rdir=/data/tmp/m6eintr.$$
trap 'rm -rf "$tmp"; qnx_ssh "slay -f -Q -s KILL m6-eintr >/dev/null 2>&1; rm -rf $rdir" </dev/null >/dev/null 2>&1' EXIT
rc=0

# Paths of the host account and of the repository do not go into the
# evidence.
scrub() { sed -i "s#$QNX8GO_ROOT/#\$QNX8GO_ROOT/#g; s#$HOME/#/home/user/#g" "$@"; }

# The cgo build line of the logs' headers, added to a summary's header
# (scripts/evidence-slim.sh writes the header but does not carry it).
buildline() { # SUMMARY LOG...
	local s=$1 b
	shift
	b=$(grep -h -m1 '^# test binary build: ' "$@" 2>/dev/null | sort -u)
	[ -n "$b" ] || return 0
	awk -v b="$b" '{ print } /^# test binary args: / && !done { print b; done = 1 }' "$s" >"$tmp/sum"
	cat "$tmp/sum" >"$s"
}

# 1. The cgo programs.
echo "== programs.txt (scripts/m6-check.sh)"
"$here/m6-check.sh" >"$ev/programs.txt" 2>&1
r=$?
scrub "$ev/programs.txt"
grep '^# result: ' "$ev/programs.txt"
[ "$r" -eq 0 ] || { echo "programs: exit status $r"; rc=1; }

# 2. The runtime's cgo test program.
echo "== testprogcgo.txt (scripts/m6-testprog.sh, M6TP_TIMEOUT=$M6TP_TIMEOUT)"
"$here/m6-testprog.sh" >"$ev/testprogcgo.txt" 2>&1
r=$?
scrub "$ev/testprogcgo.txt"
grep '^# result: ' "$ev/testprogcgo.txt"
[ "$r" -eq 0 ] || { echo "testprogcgo: exit status $r"; rc=1; }

# 3. Test suites built with cgo.
echo "== SUMMARY.txt (scripts/qnx-test.sh -cgo -v -goroot)"
"$here/qnx-test.sh" -cgo -v -goroot -out "$ev" $pkgs | tee "$ev/SUMMARY.txt"
[ "${PIPESTATUS[0]}" -eq 0 ] || rc=1
mkdir -p "$tmp/logs"
for p in $pkgs; do [ ! -f "$ev/${p//\//_}.txt" ] || cp "$ev/${p//\//_}.txt" "$tmp/logs/"; done
"$here/evidence-slim.sh" "$ev" 2>&1 | sed "s#$QNX8GO_ROOT/##"
[ "${PIPESTATUS[0]}" -eq 0 ] || rc=1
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
[ "${PIPESTATUS[0]}" -eq 0 ] || rc=1
buildline "$ev/netcgo/SUMMARY.txt" "$tmp/net-netcgo.txt"
grep -E '^(ok|FAIL|no-tests|BUILD-FAIL) ' "$ev/netcgo/SUMMARY.txt" | sed 's/^/# netcgo\/SUMMARY.txt: /' >>"$ev/SUMMARY.txt"

# 4. EINTR from C calls, reduced run.
echo "== eintr.txt (qnx/tests/cgo/eintr $eargs)"
{
	echo "# qnx/tests/cgo/eintr on QNX ($QNX_ARCH), generated by scripts/gate-m6.sh"
	echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo "# upstream: $(upstream_get tag), checkout $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)"
	echo "# target: $(qnx_ssh uname -a)"
	[ ! -s "$QNX8GO_IMAGE_DIR/output/target.opts" ] || echo "# target started with: $(cat "$QNX8GO_IMAGE_DIR/output/target.opts")"
	echo "# build: GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc go build -o m6-eintr ."
} >"$ev/eintr.txt"
socks=$(qnx_ssh "sysctl -n kern.ipc.numopensockets" 2>/dev/null | tr -d '\r')
if ! [[ $socks =~ ^[0-9]+$ ]] || [ "$socks" -gt 2000 ]; then
	msg="eintr not run: the target's network stack holds ${socks:-an unknown number of} open sockets (sysctl kern.ipc.numopensockets; more than 2000, or unreadable). Sockets left behind by earlier runs stay until the network stack restarts: reboot the target and run the gate again."
	echo "# $msg" >>"$ev/eintr.txt"
	echo "$msg"
	rc=1
elif ! (cd "$QNX8GO_ROOT/qnx/tests/cgo/eintr" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc GO111MODULE=off GOFLAGS= \
	"$QNX8GO_GOROOT/bin/go" build -o "$tmp/m6-eintr" .) >"$tmp/build.out" 2>&1; then
	cat "$tmp/build.out" >>"$ev/eintr.txt"
	echo "# build failed" >>"$ev/eintr.txt"
	echo "eintr: build failed"
	rc=1
else
	qnx_ssh "mkdir -p $rdir && cat > $rdir/m6-eintr && chmod +x $rdir/m6-eintr" <"$tmp/m6-eintr"
	{
		echo "# open sockets in the target's network stack before the run: $socks"
		echo "# time limit: ${elimit}s"
		echo "\$ ./m6-eintr $eargs"
	} >>"$ev/eintr.txt"
	t0=$SECONDS
	timeout -k 30 "$elimit" bash -c '. "$1/lib.sh"; qnx_ssh "$2"' _ "$here" "cd $rdir && ./m6-eintr $eargs" </dev/null >>"$ev/eintr.txt" 2>&1
	r=$?
	if [ "$r" -eq 124 ] || [ "$r" -eq 137 ]; then
		echo "(timed out after ${elimit}s)" >>"$ev/eintr.txt"
		qnx_ssh "slay -f -Q -s KILL m6-eintr" >/dev/null 2>&1
	fi
	echo "exit status: $r ($((SECONDS - t0)) s)" >>"$ev/eintr.txt"
	echo "# open sockets in the target's network stack after the run: $(qnx_ssh "sysctl -n kern.ipc.numopensockets" 2>/dev/null)" >>"$ev/eintr.txt"
	qnx_ssh "rm -rf $rdir" >/dev/null 2>&1
	if [ "$r" -ne 0 ] || ! grep -q '^# result: ran to completion$' "$ev/eintr.txt"; then
		echo "eintr: did not complete (exit status $r)"
		rc=1
	fi
fi
scrub "$ev/eintr.txt"
grep -E '^# (unexpected errors|result)' "$ev/eintr.txt"
tail -2 "$ev/eintr.txt"

echo "gate-m6 exit: $rc"
exit $rc
