#!/usr/bin/env bash
# The neutrino check: QNX-native message passing for Go (qnx/neutrino) on
# the target.
# Usage: scripts/neutrino-check.sh > evidence/$QNX_ARCH/neutrino.txt
# Environment: QNX_ARCH, QNX_SDP, QNX8GO_WORK (see lib.sh)
#   NEUTRINO_FLOOD        duration of TestSignalFlood (default 30s on x86_64,
#                         10s on the emulated aarch64le). The minimum count
#                         of round trips (-floodmin) applies on x86_64 only.
#   NEUTRINO_STRESS       duration of the TestDirStress and TestPollStress
#                         steps and of the server-death stress test (default
#                         30s on x86_64, 10s on aarch64le)
#   NEUTRINO_TARGET_DIR   where the scratch directory is made on the target
#                         (default /data/tmp)
#   NEUTRINO_RESMGR_SKIP  a -test.skip pattern for the package resmgr step
#                         (default none)
#
# The script builds these programs for $QNX_ARCH:
#   - the Go examples qnx/neutrino/examples/{msgserver,gostats,memdir,prioserver,periodic}
#   - the test binaries of qnx/neutrino/{internal/nto,.,resmgr,sched,slog2,timer,memlock}
#   - the Go programs qnx/tests/serverdeath/{goclient,goserver}
#   - the C programs qnx/tests/neutrino/{facts,dirfacts,notifyfacts,
#     devctlfacts,pollclient,rmfacts,sizes,client,server}.c,
#     qnx/tests/serverdeath/cserver.c and qnx/tests/serverprio/prioclient.c
# The Go programs are built with GOOS=qnx, CGO_ENABLED=0 and -trimpath. The
# C programs are built with qcc -Wall -Wextra -Werror. The script copies
# them to a scratch directory on the target and runs the steps below. It
# prints each command with its output and exit status. On the target the
# name of each program starts with neutrino-, as in neutrino-facts for
# facts.
#
#   facts                            the QNX 8.0 behaviour the package relies on
#   dirfacts                         what the target's programs send to a
#                                    directory served with the C resource
#                                    manager framework, and what it answers
#   notifyfacts                      what poll(), select(), ionotify(),
#                                    fcntl() and the poller of the Go runtime
#                                    send to a C framework server with
#                                    notification, and what it stores
#   devctlfacts                      the behaviour of devctl() and devctlv()
#                                    that Devctl relies on
#   nto.test -sizes=./sizes          Go and C structure layouts agree
#   sched.test                       package sched as root, then as user
#                                    1000 (on -u): priorities, runmasks, and
#                                    the priorities of all threads while a
#                                    locked goroutine runs at a raised one
#   slog2.test                       package slog2 and its log/slog handler
#                                    as root, then as user 1000, read back
#                                    with slog2info
#   prioserver                       a receive loop at FIFO 30 on a locked
#                                    thread that logs to slog2, and its log
#                                    read back with slog2info
#   timer.test                       package timer as root, then as user
#                                    1000: kernel timers that deliver
#                                    pulses, tolerances and high-resolution
#                                    timers, the lateness of a periodic
#                                    timer, the cycle counter
#   memlock.test                     package memlock as root, then as user
#                                    1000: mlockall and munlockall, the
#                                    memory in use, and a data limit
#   periodic                         a periodic loop of 1 ms at FIFO 40 with
#                                    locked memory and a high-resolution
#                                    timer that logs to slog2, as root and as
#                                    user 1000, and its log read back with
#                                    slog2info
#   neutrino.test                    package neutrino with a SIGURG flood,
#     -devctlfacts=./devctlfacts     events and vectored messages. Devctl
#                                    under a SIGURG flood and garbage
#                                    collection, and against QNX's own
#                                    servers, compared with devctlfacts
#                                    calls.
#   neutrino.test                    C clients at priorities 6, 15 and 30
#     TestPriorityClients,           send to a Go server goroutine. The step
#     prioclient                     shows the priority its thread runs at
#                                    after each receive, on channels with
#                                    and without ChannelFixedPriority.
#   cserver, TestCServer,            the Go client against a C server, also
#     TestServerEvents, client       subscribed to its events. Then the C
#                                    client, without its latency step.
#   resmgr.test                      package resmgr. Files, directories,
#                                    several paths on one channel, ordering.
#                                    Permission checks, dup, devctl,
#                                    pathconf and priority inheritance
#                                    against a C server (rmfacts) and a
#                                    directory of the file system. Devctl
#                                    from this process and from another
#                                    one to a Go server with a Devctler.
#   resmgr.test TestDirStress        16 client processes for the stress
#                                    duration against a directory served by
#                                    4 goroutines, under a SIGURG flood
#   resmgr.test TestPollStress       8 C clients in poll() and 8 Go readers
#                                    with deadlines, 4 of them killed while
#                                    they wait. They run for the stress
#                                    duration on a path that gains data at
#                                    random intervals, under a SIGURG flood.
#   sdclient, sdcserver,             goroutines wait in the poller for
#     sdgoserver                     descriptors of a C and a Go server that
#                                    is killed. First the check, then the
#                                    stress test with pipe and TCP I/O
#                                    alongside.
#   msgserver, TestServerEvents,     a Go and a C client against the Go
#     client                         server, both subscribed to its events
#   memdir and dirfacts -serve       the same directory tree served in Go and
#                                    with the C framework. The target's
#                                    tools and raw directory reads give the
#                                    same output from both, also after
#                                    touch, chmod, chown and mv between
#                                    directories. Then what only the Go
#                                    server does (create, remove, mkdir),
#                                    and a second path on its channel.
#   gostats with ls, cat, cp, echo   the Go resource manager used by the
#                                    target's shell and tools. Then a
#                                    second gostats stopped with SIGTERM.
#
# Finally the script checks that every server exited and that nothing the
# run started or registered is left on the target. The slog2 buffer sets
# of the run are logs and stay until slogger2 removes them. On exit, also
# after a failure, every process started from the scratch directory is
# killed and the directory removed. The exit status is non-zero if any
# step failed.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
qnx_sdp_env

# floodmin is the least number of round trips TestSignalFlood must make, a
# floor against a stall and not a speed check. 0 means no minimum.
case "$QNX_ARCH" in
	x86_64)    goarch=amd64; variant=gcc_ntox86_64; flood=${NEUTRINO_FLOOD:-30s}; floodmin=300000; stress=${NEUTRINO_STRESS:-30s} ;;
	aarch64le) goarch=arm64; variant=gcc_ntoaarch64le; flood=${NEUTRINO_FLOOD:-10s}; floodmin=0; stress=${NEUTRINO_STRESS:-10s} ;;
esac
go=$QNX8GO_GOROOT/bin/go
mod=$QNX8GO_ROOT/qnx/neutrino
csrc=$QNX8GO_ROOT/qnx/tests/neutrino
sdsrc=$QNX8GO_ROOT/qnx/tests/serverdeath
tmp=$(mktemp -d)
rdir=${NEUTRINO_TARGET_DIR:-/data/tmp}/neutrinocheck.$$
progs="neutrino-msgserver neutrino-gostats neutrino-memdir neutrino-cserver neutrino-client neutrino-facts neutrino-dirfacts neutrino-notifyfacts neutrino-devctlfacts neutrino-pollclient neutrino-sizes neutrino-nto.test neutrino-neutrino.test neutrino-resmgr.test neutrino-rmfacts"
progs="$progs neutrino-sdclient neutrino-sdgoserver neutrino-sdcserver neutrino-prioclient"
progs="$progs neutrino-prioserver neutrino-sched.test neutrino-slog2.test"
progs="$progs neutrino-periodic neutrino-timer.test neutrino-memlock.test"
cdir=/dev/nto2-neutrino-cdir
godir=/dev/nto2-neutrino-godir
fail=0

# Kill every process this run started on the target and remove its files.
cleanup() {
	qnx_ssh "slay -f -Q -s KILL $progs >/dev/null 2>&1; rm -rf $rdir" || true
	rm -rf "$tmp"
}
trap cleanup EXIT

scrub() { sed "s#$HOME/#/home/user/#g"; }

# step CMD: run CMD in the scratch directory on the target. Print it, its
# output and its exit status, and remember a failure. The output is also
# left in $tmp/out.
step() {
	echo
	echo "\$ $1"
	local rc=0
	qnx_ssh "cd $rdir && $1" >"$tmp/out" 2>&1 || rc=$?
	scrub <"$tmp/out"
	echo "exit status: $rc"
	[ "$rc" -eq 0 ] || fail=1
}

# background CMD LOG: start CMD detached on the target, output to LOG.
background() {
	echo
	echo "\$ $1 > $2 2>&1 &"
	qnx_ssh "cd $rdir && ($1 > $2 2>&1 < /dev/null &)"
}

# wait_for TEST WHAT: wait up to 20 s on the target until TEST succeeds.
wait_for() {
	if qnx_ssh "i=0; while ! $1; do i=\$((i+1)); [ \$i -lt 200 ] || exit 1; sleep 0.1; done"; then
		echo "# $2"
	else
		echo "# FAIL: timed out waiting until $2"
		fail=1
	fi
}

# exited NAME: wait until no process NAME runs, report it.
exited() {
	wait_for "[ -z \"\$(slay -p $1 2>/dev/null)\" ]" "$1 has exited"
}

# expect PATTERN WHAT: the output of the last step matches PATTERN
# (grep -E).
expect() {
	if grep -Eq -- "$1" "$tmp/out"; then
		echo "# ok: $2"
	else
		echo "# FAIL: $2: output does not match /$1/"
		fail=1
	fi
}

echo "# qnx/neutrino on QNX (qnx/$QNX_ARCH), generated by scripts/neutrino-check.sh"
echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "# upstream: $(upstream_get tag) ($(upstream_get commit))"
echo "# toolchain: $("$go" version), checkout at $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)$( [ -z "$(cd "$QNX8GO_GOROOT" && git status --porcelain --untracked-files=no)" ] || echo ' (dirty)')"
echo "# target: $(qnx_ssh uname -a)"
qnx8go_target_header
echo "# source: qnx/neutrino (module), qnx/tests/neutrino/*.c, qnx/tests/serverdeath, qnx/tests/serverprio/prioclient.c"

echo
echo "# build (host)"
(
	cd "$mod"
	export GOOS=qnx GOARCH=$goarch CGO_ENABLED=0
	"$go" build -trimpath -o "$tmp/neutrino-msgserver" ./examples/msgserver
	"$go" build -trimpath -o "$tmp/neutrino-gostats" ./examples/gostats
	"$go" build -trimpath -o "$tmp/neutrino-memdir" ./examples/memdir
	"$go" build -trimpath -o "$tmp/neutrino-prioserver" ./examples/prioserver
	"$go" build -trimpath -o "$tmp/neutrino-periodic" ./examples/periodic
	"$go" test -c -trimpath -o "$tmp/neutrino-nto.test" ./internal/nto
	"$go" test -c -trimpath -o "$tmp/neutrino-neutrino.test" .
	"$go" test -c -trimpath -o "$tmp/neutrino-resmgr.test" ./resmgr
	"$go" test -c -trimpath -o "$tmp/neutrino-sched.test" ./sched
	"$go" test -c -trimpath -o "$tmp/neutrino-slog2.test" ./slog2
	"$go" test -c -trimpath -o "$tmp/neutrino-timer.test" ./timer
	"$go" test -c -trimpath -o "$tmp/neutrino-memlock.test" ./memlock
)
(
	cd "$sdsrc"
	export GOOS=qnx GOARCH=$goarch CGO_ENABLED=0
	"$go" build -trimpath -o "$tmp/neutrino-sdclient" ./goclient
	"$go" build -trimpath -o "$tmp/neutrino-sdgoserver" ./goserver
)
for c in facts dirfacts notifyfacts devctlfacts pollclient rmfacts sizes client server; do
	out=$c
	[ "$c" = server ] && out=cserver
	qcc -V"$variant" -Wall -Wextra -Werror -o "$tmp/neutrino-$out" "$csrc/$c.c"
done
qcc -V"$variant" -Wall -Wextra -Werror -o "$tmp/neutrino-sdcserver" "$sdsrc/cserver.c"
qcc -V"$variant" -Wall -Wextra -Werror -o "$tmp/neutrino-prioclient" "$QNX8GO_ROOT/qnx/tests/serverprio/prioclient.c"
for p in $progs; do
	echo "#   $p: $(file -b "$tmp/$p" | cut -d, -f1-2)"
done
# The Go linker records libslog2.so.1 as needed only by programs that use
# package slog2. Packages timer and memlock need libc.so.6 only.
needed() { readelf -d "$tmp/$1" | sed -n 's/.*(NEEDED).*\[\(.*\)\]/\1/p' | tr '\n' ' '; }
for p in neutrino-prioserver neutrino-slog2.test neutrino-msgserver neutrino-sched.test neutrino-timer.test neutrino-memlock.test neutrino-periodic; do
	echo "#   $p needs: $(needed "$p")"
done
case "$(needed neutrino-prioserver)/$(needed neutrino-msgserver)" in
*libslog2.so.1*/*libslog2.so.1*) ok=0 ;;
*libslog2.so.1*/*) ok=1 ;;
*) ok=0 ;;
esac
if [ "$ok" = 1 ]; then
	echo "# ok: libslog2.so.1 is needed by the program that uses package slog2, not by msgserver"
else
	echo "# FAIL: libslog2.so.1 is not needed by prioserver, or needed by msgserver"
	fail=1
fi
if [ "$(needed neutrino-timer.test)/$(needed neutrino-memlock.test)" = "libc.so.6 /libc.so.6 " ]; then
	echo "# ok: the tests of packages timer and memlock need libc.so.6 only"
else
	echo "# FAIL: the tests of packages timer and memlock need more than libc.so.6"
	fail=1
fi
# The commands run on both directory servers, whose outputs are compared.
cat >"$tmp/neutrino-dircmds" <<'EOF'
d=$1
for c in "ls $d" "ls -a $d" "ls -l $d" "ls -ld $d/sub" "ls -l $d/sub" "find $d" "cat $d/x $d/sub/y" \
	"cd $d/sub && pwd && ls" "cd $d/x" "cat $d/nothing" "./neutrino-dirfacts -raw $d" "./neutrino-dirfacts -raw $d/sub" \
	"touch $d/x" "chmod 600 $d/x" "chown 1000:1001 $d/x" "chmod 700 $d/sub" "ls -ln $d" "ls -ld $d/sub" \
	"mv $d/x $d/sub/x" "ls $d $d/sub" "cat $d/sub/x" "ls -ln $d/sub" "mv $d/sub/x $d/x" "chmod 755 $d/sub" "ls -ln $d"; do
	echo "> $c"
	sh -c "$c" 2>&1
	echo "> exit status $?"
done
EOF
progs="$progs neutrino-dircmds"
qnx_ssh "mkdir -p $rdir"
for p in $progs; do
	qnx_ssh "cat > $rdir/$p && chmod +x $rdir/$p" <"$tmp/$p"
done

step "./neutrino-facts"
step "./neutrino-dirfacts"
step "./neutrino-notifyfacts ./neutrino-resmgr.test"
step "./neutrino-devctlfacts"
step "./neutrino-nto.test -test.v -sizes=./neutrino-sizes"
expect "^--- PASS: TestDevctlConstants" "the devctl commands built in Go equal those the macros of devctl.h made when the constants were generated"

echo
echo "# thread scheduling (package sched): as root, then as user 1000 through on -u"
step "./neutrino-sched.test -test.v"
expect "uid 0: PriorityRange\(FIFO\) = 1, 253" "root: priorities 1 to 253"
expect "uid 1000: PriorityRange\(FIFO\) = 1, 63" "user 1000: priorities 1 to 63"
expect "uid 1000: Set\(FIFO, 64\): SchedSet: operation not permitted" "user 1000: priority 64 fails with EPERM"
expect "^--- PASS: TestRunMask" "single CPUs and all CPUs are accepted as runmask, others fail with EINVAL and change nothing"
expect "^--- PASS: TestRuntimeThreads" "only the locked thread runs at the raised priority and on one CPU, every other thread and every thread created meanwhile at the start values"
expect "^--- PASS: TestStopTheWorld" "garbage collections complete while a locked goroutine at a raised FIFO priority loops"
expect "^--- PASS: TestUnprivileged" "the tests pass as user 1000"

echo
echo "# slog2 (package slog2) and its log/slog handler, read back with slog2info: as root, then as user 1000"
step "./neutrino-slog2.test -test.v"
expect "^--- PASS: TestReadBack" "each severity, two buffers, codes and verbosity as slog2info shows them"
expect "^--- PASS: TestSlogtest" "the handler passes testing/slogtest, and slog2info shows the text of each record"
expect "^--- PASS: TestConcurrent" "8 goroutines wrote 200 messages each through one handler, every message arrived once"
expect "^--- PASS: TestUnprivileged" "the tests pass as user 1000"

echo
echo "# examples/prioserver: the receive loop at FIFO 30 on a locked thread, logging through log/slog to slog2"
step "./neutrino-prioserver -prio 30 -clients 4 -n 25 -v"
expect "served 100 messages from 4 clients at FIFO priority 30 to 30" "the server thread received every message at priority 30"
pid=$(sed -n 's/^prioserver: pid \([0-9]*\) .*/\1/p' "$tmp/out")
step "slog2info -b prioserver -s > prioserver.slog; grep -c ' prioserver\.$pid .* message client_tid=' prioserver.slog; grep ' prioserver\.$pid ' prioserver.slog | sed -n '1,3p;\$p'"
expect "^100$" "slog2info shows the 100 messages of the process"
expect " prioserver\.$pid .* 0  6  message client_tid=[0-9]+ client_priority=[0-9]+ server_priority=30 cpu=[0-9]+$" "each logged with severity DEBUG1"
expect " prioserver\.$pid .* 0  5  served messages=100 clients=4 server_policy=FIFO server_priority_lowest=30 server_priority_highest=30$" "and the summary with severity INFO"

echo
echo "# kernel timers that deliver pulses (package timer): as root, then as user 1000 through on -u"
step "./neutrino-timer.test -test.v -duration 2s -tolerances none,10us,2ms"
expect "^--- PASS: TestClock" "TickPeriod, the system page and clock_getres agree on the tick"
expect "^--- PASS: TestCycles" "Cycles counts CyclesPerSecond per second of CLOCK_MONOTONIC"
expect "^--- PASS: TestEvents" "timers on both clocks deliver their pulses, with registered and unregistered events"
expect "uid 0: SetTolerance\(10µs\): <nil>; Status: tolerance 10µs, high resolution true" "root: a tolerance below the tick makes a high-resolution timer"
expect "uid 1000: SetTolerance\(10µs\): timer_settime: operation not permitted" "user 1000: a high-resolution tolerance fails with EPERM"
expect "^--- PASS: TestTolerance" "an armed timer refuses with EBUSY to become or stop being a high-resolution timer"
expect "^--- PASS: TestHighResolution" "an interval of a quarter tick gives at most one pulse per tick, and more with a high-resolution tolerance"
expect "uid 0, FIFO [0-9]+, tolerance 10us \(high resolution true\), interval 1ms for 2s: 2000 pulses" "the lateness of a periodic timer of 1 ms, logged for each tolerance"
expect "^--- PASS: TestPastStart" "a periodic timer started in the past: one pulse, then one interval after the call, no overruns"
expect "^--- PASS: TestPulsePriority" "the receiving thread runs at the priority of the pulse"
expect "^--- PASS: TestUnprivileged" "the tests pass as user 1000"

echo
echo "# memory locking (package memlock): as root, then as user 1000 through on -u"
step "./neutrino-memlock.test -test.v"
expect "uid 0: LockAll\(MCL_CURRENT\|MCL_FUTURE\): <nil>" "root: mlockall succeeds"
expect "^--- PASS: TestLockAll" "the memory in use does not change, the program allocates, starts threads and collects garbage"
expect "^--- PASS: TestDataLimit" "under ulimit -d a locked program runs out of memory near the limit, as one that is not locked"
expect "uid 1000: LockAll\(MCL_CURRENT\|MCL_FUTURE\): mlockall: operation not permitted" "user 1000: mlockall fails with EPERM"
expect "^--- PASS: TestUnprivileged" "the tests pass as user 1000"

echo
echo "# examples/periodic: a periodic loop of 1 ms at FIFO 40 with locked memory and a high-resolution timer, logging to slog2"
step "./neutrino-periodic -period 1ms -n 2000 -prio 40 -tolerance 10us"
expect "^periodic: pid [0-9]+, 2000 ticks of 1ms at FIFO 40, tick period 1ms, tolerance 10µs \(high resolution true\), memory locked: yes; lateness min " "2000 ticks with locked memory on a high-resolution timer"
pid=$(sed -n 's/^periodic: pid \([0-9]*\),.*/\1/p' "$tmp/out")
step "slog2info -b periodic -s | grep ' periodic\.$pid '"
expect " periodic\.$pid .* 0  5  started pid=$pid period=1ms tick=1ms tolerance=10µs high_resolution=true locked=yes$" "slog2info shows the start"
expect " periodic\.$pid .* 0  5  done ticks=2000 late_min=" "and the lateness statistics"
step "on -u 1000:1000 ./neutrino-periodic -period 1ms -n 2000 -prio 40"
expect "^periodic: pid [0-9]+, 2000 ticks of 1ms at FIFO 40, tick period 1ms, tolerance 0s \(high resolution false\), memory locked: mlockall: operation not permitted; lateness min " "user 1000: the loop runs without the lock and without a tolerance"

step "./neutrino-neutrino.test -test.v -flood=$flood -floodmin=$floodmin -devctlfacts=./neutrino-devctlfacts"
expect "^--- PASS: TestDevctlWire" "Devctl and DevctlV: the data of each direction, dev_info, the server's errors and reply status reach the caller"
expect "devctlfacts calls prints the same [0-9]+ lines from C" "Devctl on a file, /dev/null and /proc/self/as gives the flags and errors that devctl gives from C"
expect "^--- PASS: TestDevctlTimeout" "DevctlTimeout: ETIMEDOUT without delivery, or the server's answer after its unblock pulse"
expect "^--- PASS: TestDevctlAllocs" "a Devctl round trip does not allocate"
expect "Devctl round trips in .*: 0 duplicated, 0 lost, 0 corrupted" "8 goroutines call Devctl under a SIGURG flood and garbage collection: no command lost, duplicated or corrupted"

echo
echo "# C clients at different priorities sending to a Go server goroutine (qnx/tests/serverprio)"
step "./neutrino-neutrino.test -test.v -test.run '^TestPriorityClients\$' -prioclient=./neutrino-prioclient"
# Per channel: the priority of the server's thread before its first
# receive, those of the clients, and the one it runs at after each receive.
awk '
/priority_qnx_test\.go:[0-9]+: .* \(ServerFlags = / {
	c = $0; sub(/.*priority_qnx_test\.go:[0-9]+: /, "", c); sub(/ \(ServerFlags = .*/, "", c)
	order[++n] = c; next
}
/server goroutine before its first receive:/ { before[c] = $NF; next }
/client pid [0-9]+ at priority [0-9]+:/ { p = $NF; sub(/:$/, "", p); clients[c] = clients[c] " " p; same[c] = same[c] " " before[c]; next }
/server goroutine after the receive:/ { p = $0; sub(/.*running at /, "", p); sub(/ .*/, "", p); after[c] = after[c] " " p }
END {
	for (i = 1; i <= n; i++)
		printf "#   %s: server thread at %s before its first receive, clients at%s, after each receive it runs at%s\n", order[i], before[order[i]], clients[order[i]], after[order[i]]
	k = "NewChannel(ServerFlags)"
	if (clients[k] != "" && after[k] == same[k])
		printf "# ok: a channel with ServerFlags keeps the server thread at its starting priority, %s\n", before[k]
	else
		printf "# FAIL: a channel with ServerFlags: the server thread at %s ran at%s for clients at%s\n", before[k], after[k], clients[k]
	k = "NewChannel(ChannelUnblock|ChannelDisconnect)"
	if (clients[k] != "" && after[k] == clients[k])
		printf "# ok: a channel without ChannelFixedPriority runs the server thread at each client\047s priority\n"
	else
		printf "# FAIL: a channel without ChannelFixedPriority: the server thread ran at%s for clients at%s\n", after[k], clients[k]
}' "$tmp/out" >"$tmp/prio"
cat "$tmp/prio"
if grep -q '^# FAIL' "$tmp/prio"; then fail=1; fi

echo
echo "# the Go client against a C server, with events (Go to C), then the C client (C to C) without its latency step"
background "./neutrino-cserver c-msg-demo" cserver.log
wait_for "[ -e /dev/name/local/c-msg-demo ]" "c-msg-demo is attached"
step "./neutrino-neutrino.test -test.v -test.run '^TestCServer\$' -cserver=c-msg-demo"
step "./neutrino-neutrino.test -test.v -test.run '^TestServerEvents\$' -eventserver=c-msg-demo"
step "./neutrino-client -nolatency c-msg-demo"
exited neutrino-cserver
step "cat cserver.log"

skip=""
[ -z "${NEUTRINO_RESMGR_SKIP:-}" ] || skip=" -test.skip '$NEUTRINO_RESMGR_SKIP'"
step "./neutrino-resmgr.test -test.v -pollclient=./neutrino-pollclient -dirfacts=./neutrino-dirfacts -rmfacts=./neutrino-rmfacts$skip"
expect "the C framework server gives the same answers, except" "permission checks: the Go server answers as a C framework server, except chown(x, -1, 1000) by a user who does not own x"
expect "a directory of the file system .* gives the same answers" "create, mkdir, rename, unlink and rmdir: the Go server answers as a directory of the file system"
expect "^--- PASS: TestDupVerify" "_IO_DUP: forged messages refused, a dupfd handle used once, fork, posix_spawn and the shell pass descriptors"
expect "^--- PASS: TestCalls" "devctl, isatty, fsync, fpathconf and pathconf answer as a C framework server"
expect "^--- PASS: TestInheritPriority" "with InheritPriority each read is served at the client's priority, as rmfacts serve does"
expect "a client process got the same [0-9]+ answers" "neutrino.Devctl to a Devctler: the same answers in this process and in another one"
expect "rmfacts calls prints the same [0-9]+ devctl lines from C" "neutrino.Devctl gets the answers that devctl gets from C"
expect "^--- PASS: TestDevctlClientTimeout" "DevctlTimeout cancels the context of a Devctler that waits, and the client gets EINTR"
step "./neutrino-resmgr.test -test.v -test.run '^TestDirStress\$' -stress=$stress -stressclients=16"
expect "badreads 0, .*badlists 0, .*errors 0; .*, 0 did not" "16 client processes for $stress: no wrong content, no error"
expect "^--- PASS: TestDirStress" "every client ended in time and every open was closed"
step "./neutrino-resmgr.test -test.v -test.run '^TestPollStress\$' -pollclient=./neutrino-pollclient -pollstress=$stress"
expect "surviving readers .* read [0-9]+ records, every one in order" "every surviving reader read every record, in order"
expect "^--- PASS: TestPollStress" "no reader waited more than 1 s past its timeout or deadline unless readers of the other kind were held as long, every open was closed"
echo
echo "# servers killed while goroutines wait in the poller for their descriptors (qnx/tests/serverdeath)"
step "./neutrino-sdclient ./neutrino-sdcserver ./neutrino-sdgoserver"
step "./neutrino-sdclient -stress=$stress ./neutrino-sdcserver ./neutrino-sdgoserver"
expect "^stress: .*: ok$" "for $stress, every reader returned EBADF or ESRCH within 2 s of the kill of its server, the pipe and TCP I/O alongside saw no error and kept making progress, no goroutine or descriptor was left"

echo
echo "# a Go client (Go to Go) and a C client (C to Go) against the Go server, with events"
background "./neutrino-msgserver" msgserver.log
wait_for "[ -e /dev/name/local/go-msg-demo ]" "go-msg-demo is attached"
step "./neutrino-neutrino.test -test.v -test.run '^TestServerEvents\$' -eventserver=go-msg-demo"
step "./neutrino-client go-msg-demo"
exited neutrino-msgserver
step "cat msgserver.log"
step "ls /dev/name/local/go-msg-demo 2>&1; [ ! -e /dev/name/local/go-msg-demo ]"

echo
echo "# one directory tree, served with the C framework (neutrino-dirfacts -serve -rw) and in Go (neutrino-memdir). The C server adds create, write and unlink to the framework defaults."
background "./neutrino-dirfacts -serve $cdir -rw" cdir.log
background "./neutrino-memdir -path $godir -link $godir-sub -serve 2 -trace" godir.log
wait_for "[ -e $cdir/x ] && [ -e $godir/x ]" "both are registered"
step "./neutrino-dircmds $cdir"
cp "$tmp/out" "$tmp/c.out"
step "./neutrino-dircmds $godir"
cp "$tmp/out" "$tmp/go.out"
# The two outputs must be the same once paths, times and the fields after
# "|" are set aside. Those fields hold block sizes, device numbers and
# inode numbers, which differ by design.
norm() { sed -e "s#$cdir#DIR#g; s#$godir#DIR#g; s#[0-9]\{4\}-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]#DATE#g; s# | .*##" "$1"; }
if diff <(norm "$tmp/c.out") <(norm "$tmp/go.out") >"$tmp/diff"; then
	echo "# ok: the C and the Go server give the same output, $(grep -c '^> exit' "$tmp/c.out") commands, the directory records byte for byte"
else
	echo "# FAIL: the C and the Go server differ:"
	cat "$tmp/diff"
	fail=1
fi
echo
echo "# what the Go server does beyond the C one, whose framework defaults answer ENOSYS"
step "echo new > $godir/n1 && cat $godir/n1 && mkdir $godir/s2 && echo in > $godir/s2/z && ls $godir && find $godir/s2"
expect "^n1$" "a file created with echo appears"
expect "^$godir/s2/z$" "and a nested one"
step "mv $godir/n1 $godir/n2 && ls $godir && rm $godir/n2 $godir/s2/z && rmdir $godir/s2 && ls -a $godir"
expect "^n2$" "mv renames"
step "ls $godir | grep -c -e n1 -e n2 -e s2 || true"
expect "^0$" "rm and rmdir remove them"
step "for d in $cdir $godir; do rm \$d/sub; rmdir \$d/x; mkdir \$d/x; mkdir \$d/y; done 2>&1; true"
step "cat $godir-sub/y && ls $godir-sub"
expect "^nested$" "a second path on the Go server's channel serves the directory sub"
step "kill -TERM \$(slay -p neutrino-memdir) \$(slay -p neutrino-dirfacts)"
exited neutrino-memdir
exited neutrino-dirfacts
step "cat godir.log"
step "ls $cdir $godir $godir-sub 2>&1; [ ! -e $cdir ] && [ ! -e $godir ] && [ ! -e $godir-sub ]"

echo
echo "# the Go resource manager, used through the target's shell"
background "./neutrino-gostats -trace" gostats.log
wait_for "[ -e /dev/gostats ]" "/dev/gostats is registered"
step "ls -l /dev/gostats"
step "cat /dev/gostats"
gc1=$(sed -n 's/^gc cycles: //p' "$tmp/out")
step "echo gc > /dev/gostats"
step "cat /dev/gostats"
gc2=$(sed -n 's/^gc cycles: //p' "$tmp/out")
if [ -n "$gc1" ] && [ -n "$gc2" ] && [ "$gc2" -gt "$gc1" ]; then
	echo "# gc cycles went from $gc1 to $gc2"
else
	echo "# FAIL: gc cycles did not increase (from $gc1 to $gc2)"
	fail=1
fi
step "cat < /dev/gostats | grep -c :"
step "cp /dev/gostats /dev/null"
step "echo nonsense > /dev/gostats; [ \$? -ne 0 ]"
step "echo quit > /dev/gostats"
exited neutrino-gostats
# The trace shows which messages each command sent.
step "cat gostats.log"
step "ls -l /dev/gostats 2>&1; [ ! -e /dev/gostats ]"

echo
echo "# gostats stopped by SIGTERM"
background "./neutrino-gostats" gostats2.log
wait_for "[ -e /dev/gostats ]" "/dev/gostats is registered"
step "kill -TERM \$(slay -p neutrino-gostats)"
exited neutrino-gostats
step "cat gostats2.log"
step "ls -l /dev/gostats 2>&1; [ ! -e /dev/gostats ]"

echo
echo "# nothing left behind: processes of this run, and names and paths it registered"
step "pidin -f n | grep -c neutrino- || true"
[ "$(cat "$tmp/out")" = 0 ] || { echo "# FAIL: processes left"; fail=1; }
# The tests of qnx/neutrino and the facts programs of qnx/tests/neutrino
# register names and paths that start with qnx8go- (for example
# /dev/qnx8go-rmtest-PID). That prefix is part of their sources.
step "ls /dev /dev/name/local 2>/dev/null | grep -c -e gostats -e msg-demo -e '^qnx8go-' -e '^neutrino-' -e '^nto2-' || true"
[ "$(cat "$tmp/out")" = 0 ] || { echo "# FAIL: registrations left"; fail=1; }

echo
if [ "$fail" -eq 0 ]; then
	echo "# result: PASS"
else
	echo "# result: FAIL"
fi
exit $fail
