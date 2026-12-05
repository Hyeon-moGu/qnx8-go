#!/usr/bin/env bash
# M7 check: QNX-native message passing for Go (qnx/neutrino) on the target.
#
# Builds for $QNX_ARCH the Go examples qnx/neutrino/examples/{msgserver,
# gostats,memdir}, the test binaries of qnx/neutrino/{internal/nto,.,resmgr},
# the Go programs qnx/tests/serverdeath/{goclient,goserver} (GOOS=qnx,
# CGO_ENABLED=0) and the C programs qnx/tests/neutrino/{facts,dirfacts,
# notifyfacts,pollclient,sizes,client,server}.c, qnx/tests/serverdeath/
# cserver.c and qnx/tests/serverprio/prioclient.c (qcc -Wall -Wextra
# -Werror), copies them to a scratch directory on the target and runs,
# printing each command with its output and exit status:
#
#   m7-facts                         the QNX 8.0 behaviour the package relies on
#   m7-dirfacts                      what the target's programs send to a
#                                    directory served with the C resource-
#                                    manager framework, and what it answers
#   m7-notifyfacts                   what poll(), select(), ionotify(),
#                                    fcntl() and the Go runtime's poller send
#                                    to a C framework server with
#                                    notification, and what it stores
#   m7-nto.test -sizes=./m7-sizes    Go and C structure layouts agree
#   m7-neutrino.test                 package neutrino, with a SIGURG flood;
#                                    events and vectored messages
#   m7-neutrino.test                 C clients at priorities 6, 15 and 30
#     TestPriorityClients,           sending to a Go server goroutine: the
#     m7-prioclient                  priority its thread runs at after each
#                                    receive, on channels with and without
#                                    ChannelFixedPriority
#   m7-cserver + TestCServer,        the Go client against a C server, also
#     TestServerEvents, m7-client    subscribed to its events; the C client
#   m7-resmgr.test                   package resmgr: files, directories,
#                                    several paths on one channel, ordering
#   m7-resmgr.test TestDirStress     16 client processes for 30 s against a
#                                    directory served by 4 goroutines, under
#                                    a SIGURG flood
#   m7-resmgr.test TestPollStress    8 C clients in poll() and 8 Go readers
#                                    with deadlines (and 4 killed while they
#                                    wait) for 30 s on a path that gains data
#                                    at random intervals, under a SIGURG flood
#   m7-sdclient m7-sdcserver         goroutines waiting in the poller for
#     m7-sdgoserver                  descriptors of a C and a Go server that
#                                    is killed: the check, then the stress
#                                    test with pipe and TCP I/O alongside
#   m7-msgserver + TestServerEvents, a Go and a C client against the Go
#     m7-client                      server, both subscribed to its events
#   m7-memdir and m7-dirfacts -serve the same directory tree served in Go and
#                                    with the C framework: the target's tools
#                                    and raw directory reads give the same
#                                    output from both, also after touch,
#                                    chmod, chown and mv between directories;
#                                    then what only the Go one does (create,
#                                    remove, mkdir), and a second path on its
#                                    channel
#   m7-gostats + ls/cat/cp/echo      the Go resource manager used by the
#                                    target's own shell and tools; then a
#                                    second gostats stopped with SIGTERM
#
# and finally checks that every server exited and that nothing the run
# started or registered is left on the target. On exit, also after a
# failure, every process started from the scratch directory is killed and
# the directory removed. The exit status is non-zero if any step failed.
#
# Usage: scripts/m7-check.sh > evidence/$QNX_ARCH/m7.txt
# Environment: QNX_ARCH, QNX_SDP, QNX8GO_WORK (see lib.sh);
#   M7_FLOOD        duration of TestSignalFlood (default 30s on x86_64, 10s
#                   on aarch64le, which is emulated; the 1,000,000
#                   round-trip minimum applies on x86_64 only)
#   M7_STRESS       duration of the TestDirStress and TestPollStress steps
#                   and of the server-death stress test (default 30s on
#                   x86_64, 10s on aarch64le)
#   M7_TARGET_DIR   where the scratch directory is made on the target
#                   (default /data/tmp)
#   M7_RESMGR_SKIP  a -test.skip pattern for the package resmgr step
#                   (default: none), for tests that need a newer toolchain
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
qnx_sdp_env

case "$QNX_ARCH" in
	x86_64)    goarch=amd64; variant=gcc_ntox86_64; flood=${M7_FLOOD:-30s}; floodmin=300000; stress=${M7_STRESS:-30s} ;;
	aarch64le) goarch=arm64; variant=gcc_ntoaarch64le; flood=${M7_FLOOD:-10s}; floodmin=0; stress=${M7_STRESS:-10s} ;;
esac
go=$QNX8GO_GOROOT/bin/go
mod=$QNX8GO_ROOT/qnx/neutrino
csrc=$QNX8GO_ROOT/qnx/tests/neutrino
sdsrc=$QNX8GO_ROOT/qnx/tests/serverdeath
tmp=$(mktemp -d)
rdir=${M7_TARGET_DIR:-/data/tmp}/m7check.$$
progs="m7-msgserver m7-gostats m7-memdir m7-cserver m7-client m7-facts m7-dirfacts m7-notifyfacts m7-pollclient m7-sizes m7-nto.test m7-neutrino.test m7-resmgr.test"
progs="$progs m7-sdclient m7-sdgoserver m7-sdcserver m7-prioclient"
cdir=/dev/nto2-m7-cdir
godir=/dev/nto2-m7-godir
fail=0

# Kill whatever this run started on the target and remove its files.
cleanup() {
	qnx_ssh "slay -f -Q -s KILL $progs >/dev/null 2>&1; rm -rf $rdir" || true
	rm -rf "$tmp"
}
trap cleanup EXIT

scrub() { sed "s#$HOME/#/home/user/#g"; }

# step CMD: run CMD in the scratch directory on the target, print it, its
# output and its exit status; remember a failure. The output is also left
# in $tmp/out.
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

echo "# M7 check evidence (qnx/$QNX_ARCH), generated by scripts/m7-check.sh"
echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "# upstream: $(upstream_get tag) ($(upstream_get commit))"
echo "# toolchain: $("$go" version), checkout at $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)$( [ -z "$(cd "$QNX8GO_GOROOT" && git status --porcelain --untracked-files=no)" ] || echo ' (dirty)')"
echo "# target: $(qnx_ssh uname -a)"
echo "# source: qnx/neutrino (module), qnx/tests/neutrino/*.c, qnx/tests/serverdeath, qnx/tests/serverprio/prioclient.c"

echo
echo "# build (host)"
(
	cd "$mod"
	export GOOS=qnx GOARCH=$goarch CGO_ENABLED=0
	"$go" build -o "$tmp/m7-msgserver" ./examples/msgserver
	"$go" build -o "$tmp/m7-gostats" ./examples/gostats
	"$go" build -o "$tmp/m7-memdir" ./examples/memdir
	"$go" test -c -o "$tmp/m7-nto.test" ./internal/nto
	"$go" test -c -o "$tmp/m7-neutrino.test" .
	"$go" test -c -o "$tmp/m7-resmgr.test" ./resmgr
)
(
	cd "$sdsrc"
	export GOOS=qnx GOARCH=$goarch CGO_ENABLED=0
	"$go" build -o "$tmp/m7-sdclient" ./goclient
	"$go" build -o "$tmp/m7-sdgoserver" ./goserver
)
for c in facts dirfacts notifyfacts pollclient sizes client server; do
	out=$c
	[ "$c" = server ] && out=cserver
	qcc -V"$variant" -Wall -Wextra -Werror -o "$tmp/m7-$out" "$csrc/$c.c"
done
qcc -V"$variant" -Wall -Wextra -Werror -o "$tmp/m7-sdcserver" "$sdsrc/cserver.c"
qcc -V"$variant" -Wall -Wextra -Werror -o "$tmp/m7-prioclient" "$QNX8GO_ROOT/qnx/tests/serverprio/prioclient.c"
for p in $progs; do
	echo "#   $p: $(file -b "$tmp/$p" | cut -d, -f1-2)"
done
# The commands run on both directory servers, whose outputs are compared.
cat >"$tmp/m7-dircmds" <<'EOF'
d=$1
for c in "ls $d" "ls -a $d" "ls -l $d" "ls -ld $d/sub" "ls -l $d/sub" "find $d" "cat $d/x $d/sub/y" \
	"cd $d/sub && pwd && ls" "cd $d/x" "cat $d/nothing" "./m7-dirfacts -raw $d" "./m7-dirfacts -raw $d/sub" \
	"touch $d/x" "chmod 600 $d/x" "chown 1000:1001 $d/x" "chmod 700 $d/sub" "ls -ln $d" "ls -ld $d/sub" \
	"mv $d/x $d/sub/x" "ls $d $d/sub" "cat $d/sub/x" "ls -ln $d/sub" "mv $d/sub/x $d/x" "chmod 755 $d/sub" "ls -ln $d"; do
	echo "> $c"
	sh -c "$c" 2>&1
	echo "> exit status $?"
done
EOF
progs="$progs m7-dircmds"
qnx_ssh "mkdir -p $rdir"
for p in $progs; do
	qnx_ssh "cat > $rdir/$p && chmod +x $rdir/$p" <"$tmp/$p"
done

step "./m7-facts"
step "./m7-dirfacts"
step "./m7-notifyfacts ./m7-resmgr.test"
step "./m7-nto.test -test.v -sizes=./m7-sizes"
step "./m7-neutrino.test -test.v -flood=$flood -floodmin=$floodmin"

echo
echo "# C clients at different priorities sending to a Go server goroutine (qnx/tests/serverprio)"
step "./m7-neutrino.test -test.v -test.run '^TestPriorityClients\$' -prioclient=./m7-prioclient"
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
		printf "#   %s: server thread at %s before its first receive; clients at%s; after each receive it runs at%s\n", order[i], before[order[i]], clients[order[i]], after[order[i]]
	k = "NewChannel(ServerFlags)"
	if (clients[k] != "" && after[k] == same[k])
		printf "# ok: a channel with ServerFlags keeps the server thread at its own priority, %s\n", before[k]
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
echo "# the Go client against a C server, with events (Go to C); then the C client (C to C)"
background "./m7-cserver c-msg-demo" cserver.log
wait_for "[ -e /dev/name/local/c-msg-demo ]" "c-msg-demo is attached"
step "./m7-neutrino.test -test.v -test.run '^TestCServer\$' -cserver=c-msg-demo"
step "./m7-neutrino.test -test.v -test.run '^TestServerEvents\$' -eventserver=c-msg-demo"
step "./m7-client c-msg-demo"
exited m7-cserver
step "cat cserver.log"

skip=""
[ -z "${M7_RESMGR_SKIP:-}" ] || skip=" -test.skip '$M7_RESMGR_SKIP'"
step "./m7-resmgr.test -test.v -pollclient=./m7-pollclient$skip"
step "./m7-resmgr.test -test.v -test.run '^TestDirStress\$' -stress=$stress -stressclients=16"
expect "badreads 0, .*badlists 0, .*errors 0; .*, 0 did not" "16 client processes for $stress: no wrong content, no error"
expect "^--- PASS: TestDirStress" "every client ended in time and every open was closed"
step "./m7-resmgr.test -test.v -test.run '^TestPollStress\$' -pollclient=./m7-pollclient -pollstress=$stress"
expect "surviving readers .* read [0-9]+ records, every one in order" "every surviving reader read every record, in order"
expect "^--- PASS: TestPollStress" "no reader waited more than 1 s past its timeout or deadline unless readers of the other kind were held as long, every open was closed"
echo
echo "# servers killed while goroutines wait in the poller for their descriptors (qnx/tests/serverdeath)"
step "./m7-sdclient ./m7-sdcserver ./m7-sdgoserver"
step "./m7-sdclient -stress=$stress ./m7-sdcserver ./m7-sdgoserver"
expect "^stress: .*: ok$" "for $stress, every reader returned EBADF or ESRCH within 2 s of the kill of its server, the pipe and TCP I/O alongside saw no error and kept making progress, no goroutine or descriptor was left"

echo
echo "# a Go client (Go to Go) and a C client (C to Go) against the Go server, with events"
background "./m7-msgserver" msgserver.log
wait_for "[ -e /dev/name/local/go-msg-demo ]" "go-msg-demo is attached"
step "./m7-neutrino.test -test.v -test.run '^TestServerEvents\$' -eventserver=go-msg-demo"
step "./m7-client go-msg-demo"
exited m7-msgserver
step "cat msgserver.log"
step "ls /dev/name/local/go-msg-demo 2>&1; [ ! -e /dev/name/local/go-msg-demo ]"

echo
echo "# one directory tree, served with the C framework (m7-dirfacts -serve -rw: the defaults, and create, write and unlink of its own) and in Go (m7-memdir)"
background "./m7-dirfacts -serve $cdir -rw" cdir.log
background "./m7-memdir -path $godir -link $godir-sub -serve 2 -trace" godir.log
wait_for "[ -e $cdir/x ] && [ -e $godir/x ]" "both are registered"
step "./m7-dircmds $cdir"
cp "$tmp/out" "$tmp/c.out"
step "./m7-dircmds $godir"
cp "$tmp/out" "$tmp/go.out"
# The same output, once the paths, times and the fields after "|" (block
# sizes, device and inode numbers, which differ by design) are set aside.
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
step "kill -TERM \$(slay -p m7-memdir) \$(slay -p m7-dirfacts)"
exited m7-memdir
exited m7-dirfacts
step "cat godir.log"
step "ls $cdir $godir $godir-sub 2>&1; [ ! -e $cdir ] && [ ! -e $godir ] && [ ! -e $godir-sub ]"

echo
echo "# the Go resource manager, used through the target's shell"
background "./m7-gostats -trace" gostats.log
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
	echo "# FAIL: gc cycles did not increase ($gc1 -> $gc2)"
	fail=1
fi
step "cat < /dev/gostats | grep -c :"
step "cp /dev/gostats /dev/null"
step "echo nonsense > /dev/gostats; [ \$? -ne 0 ]"
step "echo quit > /dev/gostats"
exited m7-gostats
# The trace shows which messages each command sent.
step "cat gostats.log"
step "ls -l /dev/gostats 2>&1; [ ! -e /dev/gostats ]"

echo
echo "# gostats stopped by SIGTERM"
background "./m7-gostats" gostats2.log
wait_for "[ -e /dev/gostats ]" "/dev/gostats is registered"
step "kill -TERM \$(slay -p m7-gostats)"
exited m7-gostats
step "cat gostats2.log"
step "ls -l /dev/gostats 2>&1; [ ! -e /dev/gostats ]"

echo
echo "# nothing left behind: processes of this run, and names and paths it registered"
step "pidin -f n | grep -c m7- || true"
[ "$(cat "$tmp/out")" = 0 ] || { echo "# FAIL: processes left"; fail=1; }
step "ls /dev /dev/name/local 2>/dev/null | grep -c -e gostats -e msg-demo -e '^m7-' -e '^nto2-' || true"
[ "$(cat "$tmp/out")" = 0 ] || { echo "# FAIL: registrations left"; fail=1; }

echo
if [ "$fail" -eq 0 ]; then
	echo "# result: PASS"
else
	echo "# result: FAIL"
fi
exit $fail
