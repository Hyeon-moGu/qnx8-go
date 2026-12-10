#!/usr/bin/env bash
# Run the six steps of the sensor-hub tutorial (qnx/tutorial) on the QNX
# target, with the commands a reader types, and check what they print.
# Usage: scripts/tutorial-check.sh > evidence/$QNX_ARCH/tutorial.txt
# Environment: QNX_ARCH, QNX_SDP, QNX8GO_WORK (see lib.sh)
#   TUTORIAL_HOST_PORT  host end of the ssh tunnel (default 18380)
#   TUTORIAL_DIR        the directory on the target (default /data/tutorial)
#   QNX8GO_GOTOOL_DIR   GOROOT on the target (default /data/qnx8go/goroot)
#
# The steps:
#
#   step 1  hello, cross-compiled on the host and run on the target
#   step 2  the hub over HTTP, with hubctl on the target and curl on the
#           host through an ssh tunnel. SIGTERM shuts it down.
#   step 3  the hub in the path name space, one directory served on one
#           channel. ls -l, find, cat, echo and rm on /dev/hub. Entries
#           appear and disappear with the sensors.
#   step 4  the hub as a message-passing server. The C client and the C
#           load program (qcc), and Go tests of the message format and
#           server. A C client watches a sensor and is pulsed by the hub
#           for three changes made through HTTP, the files and messages.
#   step 5  /debug/vars and /debug/pprof. A 5 s CPU profile under load is
#           read on the host with go tool pprof. Then the goroutine dump of
#           SIGQUIT, and a restart.
#   step 6  the source of step 5, vendored, built on the target with the
#           go command there, run and queried once
#
# A value set through one interface is read back through the others:
#   - HTTP, then cat
#   - echo, then the C client
#   - the C client, then HTTP
# At the end of every step the program has exited and /dev/hub and
# /dev/name/local/sensorhub are gone.
#
# Host commands are shown as "host$ ..." and run in a copy of qnx/tutorial
# and qnx/neutrino, so that the repository gets no build output. "qnx" in
# them is an ssh host alias for the target. The go commands on the host run
# with GOFLAGS=-trimpath. So the commands stay those of the tutorial, and
# no host path is compiled into the programs. Target commands are shown as
# "qnx# ..." and run in /data/tutorial. Step 1 creates that directory. It
# is removed at the end, also after a failure, together with every process
# the run started. Commands shown with a trailing & are started over ssh
# with standard input from /dev/null. Waits that a reader does by looking
# are shown as "# waited until ...". Each command is followed by its exit
# status. The checks print "# ok: ..." or "# FAIL: ...". The host home
# directory is rewritten to /home/user. The script ends with "# result:
# PASS" or "# result: FAIL (<steps>)" and exits non-zero on failure.
#
# Needs root on the target for the resource managers, the SDP (qcc, for
# step 4) and the toolchain shipped by scripts/gotool-pack.sh --ship for
# step 6.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
qnx_sdp_env

case "$QNX_ARCH" in
	x86_64)    goarch=amd64; variant=gcc_ntox86_64 ;;
	aarch64le) goarch=arm64; variant=gcc_ntoaarch64le ;;
esac
port=8380 # the programs' default
hport=${TUTORIAL_HOST_PORT:-18380}
rgoroot=${QNX8GO_GOTOOL_DIR:-/data/qnx8go/goroot}
rdir=${TUTORIAL_DIR:-/data/tutorial}
progs="step1-hello step2-http step3-devfile step4-messages step5-observe step6-ontarget hubctl hubclient hubload hub.test hubmsg.test"
tmp=$(mktemp -d)
failed=""
step=0
tunnel=""
t0=$(date +%s)

cleanup() {
	[ -z "$tunnel" ] || kill "$tunnel" 2>/dev/null || true
	qnx_ssh "slay -f -Q -s KILL $progs >/dev/null 2>&1; rm -rf $rdir" >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT

scrub() { sed "s#$HOME/#/home/user/#g"; }

fail() {
	echo "# FAIL: $1"
	case ", $failed, " in
		*", step $step, "*) ;;
		*) failed+="${failed:+, }step $step" ;;
	esac
}

# On the host, "ssh qnx" and "scp ... qnx:" reach the target through this
# configuration. go is the toolchain under test.
cat >"$tmp/ssh_config" <<EOF
Host qnx
	HostName 127.0.0.1
	Port $QNX8GO_SSH_PORT
	User root
	IdentityFile $QNX8GO_SSH_KEY
	StrictHostKeyChecking no
	UserKnownHostsFile /dev/null
	BatchMode yes
	LogLevel ERROR
	ConnectTimeout 5
	ExitOnForwardFailure yes
EOF
mkdir -p "$tmp/bin" "$tmp/src"
printf '#!/bin/sh\nexec /usr/bin/ssh -F %s "$@"\n' "$tmp/ssh_config" >"$tmp/bin/ssh"
printf '#!/bin/sh\nexec /usr/bin/scp -F %s "$@"\n' "$tmp/ssh_config" >"$tmp/bin/scp"
chmod +x "$tmp/bin/ssh" "$tmp/bin/scp"
export PATH="$tmp/bin:$QNX8GO_GOROOT/bin:$PATH" GOPROXY=off GOTOOLCHAIN=local GOFLAGS=-trimpath
cp -r "$QNX8GO_ROOT/qnx/tutorial" "$QNX8GO_ROOT/qnx/neutrino" "$tmp/src/"
rm -rf "$tmp/src/tutorial/bin" "$tmp/src/tutorial/vendor"
cd "$tmp/src/tutorial"

# host CMD [WANT]: run CMD on the host and print it, its output and its
# exit status. The status must be WANT (default 0). CMD runs in this
# shell, so that variables it sets stay set. The output is also left in
# $tmp/out.
host() {
	local want=${2:-0} rc=0
	echo
	echo "host\$ $1"
	eval "$1" >"$tmp/out" 2>&1 || rc=$?
	scrub <"$tmp/out"
	echo "exit status: $rc"
	[ "$rc" -eq "$want" ] || fail "exit status $rc, want $want"
}

# qnx CMD [WANT]: the same on the target, in $rdir.
qnx() {
	local want=${2:-0} rc=0
	echo
	echo "qnx# $1"
	qnx_ssh "cd $rdir && $1" >"$tmp/out" 2>&1 || rc=$?
	scrub <"$tmp/out"
	echo "exit status: $rc"
	[ "$rc" -eq "$want" ] || fail "exit status $rc, want $want"
}

# qnx_bg CMD LOG: start CMD in the background on the target, output to LOG.
qnx_bg() {
	echo
	echo "qnx# $1 > $2 2>&1 &"
	qnx_ssh "cd $rdir && ($1 > $2 2>&1 < /dev/null &)"
}

# waitfor WHAT TEST: wait up to 30 s on the target until TEST succeeds.
waitfor() {
	if qnx_ssh "cd $rdir && i=0; while ! { $2; } >/dev/null 2>&1; do i=\$((i+1)); [ \$i -lt 300 ] || exit 1; sleep 0.1; done"; then
		echo "# waited until $1"
	else
		fail "timed out waiting until $1"
	fi
}

# exited NAME: wait until no process NAME runs.
exited() {
	waitfor "$1 has exited" "[ -z \"\$(slay -p $1 2>/dev/null)\" ]"
}

# expect PATTERN WHAT: the output of the last command matches PATTERN
# (grep -E).
expect() {
	if grep -Eq -- "$1" "$tmp/out"; then
		echo "# ok: $2"
	else
		fail "$2: output does not match /$1/"
	fi
}

# gone: the hub left nothing registered.
gone() {
	qnx "ls /dev/hub /dev/name/local/sensorhub" 1
	if [ "$(grep -c 'No such file' "$tmp/out")" = 2 ]; then
		echo "# ok: /dev/hub and /dev/name/local/sensorhub are gone"
	else
		fail "something is left registered"
	fi
}

begin() {
	step=$1
	tstep=$(date +%s)
	echo
	echo
	echo "## step $1: $2"
}

end() {
	echo
	echo "# step $step took $(($(date +%s) - tstep)) s"
}

build="GOOS=qnx GOARCH=$goarch CGO_ENABLED=0"

echo "# Sensor hub tutorial (qnx/$QNX_ARCH), generated by scripts/tutorial-check.sh"
echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "# upstream: $(upstream_get tag) ($(upstream_get commit))"
echo "# toolchain: $(go version), checkout at $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)$( [ -z "$(cd "$QNX8GO_GOROOT" && git status --porcelain --untracked-files=no)" ] || echo ' (dirty)')"
echo "# target: $(qnx_ssh uname -a)"
qnx8go_target_header
echo "# source: qnx/tutorial (module), copied with qnx/neutrino to $tmp/src"
echo "# host commands run in $tmp/src/tutorial, and qnx is ssh root@127.0.0.1 -p $QNX8GO_SSH_PORT"
echo "# go commands on the host run with GOFLAGS=-trimpath"
echo "# target commands run in $rdir. The hub listens on port $port, the tunnel on host port $hport."
if qnx_ssh "[ -e $rdir ]"; then
	echo "# note: removing $rdir and processes left by an earlier run"
	qnx_ssh "slay -f -Q -s KILL $progs >/dev/null 2>&1; rm -rf $rdir" || true
fi

begin 1 "hello: build on the host, run on QNX"
host "go version"
host "$build go build -o bin/ ./step1-hello"
host "file bin/step1-hello | cut -d, -f1-2"
expect "ELF 64-bit" "a 64-bit ELF executable"
host "ssh qnx mkdir -p $rdir"
host "scp bin/step1-hello qnx:$rdir/"
qnx "./step1-hello"
expect "^hello from qnx/$goarch, built with go" "GOOS/GOARCH qnx/$goarch"
node=$(qnx_ssh uname -n)
expect "^node $node, [1-9][0-9]* CPUs" "the node name is that of uname -n ($node)"
end

begin 2 "the hub as an HTTP service"
host "go vet ./hub ./cmd/hubctl ./step2-http"
host "go test ./hub"
expect "^ok" "hub tests pass on the host"
host "$build go build -o bin/ ./step2-http ./cmd/hubctl"
host "$build go test -c -o bin/hub.test ./hub"
host "scp bin/step2-http bin/hubctl bin/hub.test qnx:$rdir/"
qnx "./hub.test -test.v | grep -e '^---' -e '^ok' -e '^PASS' -e '^FAIL'"
expect "^PASS" "hub tests pass on QNX"
qnx_bg "./step2-http" step2.log
waitfor "the hub answers on port $port" "./hubctl list"
qnx "./hubctl list"
expect "^temp = " "the simulated sensors are there"
qnx "./hubctl set setpoint 21.5"
qnx "./hubctl get setpoint"
expect "^setpoint = 21\.5 \(updates: 1\)" "hubctl reads back 21.5"
host "ssh -N -L $hport:localhost:$port qnx & tunnel=\$!"
for i in $(seq 50); do curl -s -o /dev/null "localhost:$hport/sensors" && break; sleep 0.2; done
echo "# waited until the tunnel answers"
host "curl -s localhost:$hport/sensors/setpoint"
expect '"value": 21\.5,' "curl on the host reads 21.5"
host "curl -s -X PUT -d '{\"value\": 18.25}' localhost:$hport/sensors/setpoint"
qnx "./hubctl get setpoint"
expect "^setpoint = 18\.25 \(updates: 2\)" "set with curl, read with hubctl: 18.25"
host "curl -s -w '%{http_code}\n' localhost:$hport/sensors/nothing"
expect "^404$" "an unknown sensor is 404"
echo
echo "# slay's exit status is the number of processes it signalled: 1 below"
qnx "slay -s TERM step2-http" 1
exited step2-http
qnx "cat step2.log"
expect "http: stopped" "the HTTP server shut down"
expect "clean exit" "step2-http exited cleanly"
gone
end

begin 3 "the hub in the path name space"
host "$build go build -o bin/ ./step3-devfile"
host "scp bin/step3-devfile qnx:$rdir/"
qnx_bg "./step3-devfile" step3.log
waitfor "/dev/hub/temp exists" "[ -e /dev/hub/temp ]"
qnx "ls -ld /dev/hub"
expect "^d" "/dev/hub is a directory"
qnx "ls -l /dev/hub"
expect " sensors$" "ls -l shows /dev/hub/sensors"
expect " temp$" "ls -l shows /dev/hub/temp"
qnx "find /dev/hub"
expect "^/dev/hub$" "find lists the directory"
expect "^/dev/hub/humidity$" "and the sensors in it"
qnx "cat /dev/hub/sensors"
expect "^temp +[0-9.]+ +[0-9]+  20[0-9-]+T" "the list has temp"
qnx "cat /dev/hub/temp"
expect "^[0-9]+(\.[0-9]+)?$" "cat prints a number"
qnx "./hubctl set setpoint 21.5"
waitfor "/dev/hub/setpoint exists" "[ -e /dev/hub/setpoint ]"
qnx "cat /dev/hub/setpoint"
expect "^21\.5$" "set over HTTP, read with cat: 21.5"
qnx "echo 19.75 > /dev/hub/setpoint"
qnx "./hubctl get setpoint"
expect "^setpoint = 19\.75 \(updates: 2\)" "set with echo, read over HTTP: 19.75"
host "curl -s localhost:$hport/sensors/setpoint"
expect '"value": 19\.75,' "curl on the host reads 19.75"
qnx "echo outside=4.5 > /dev/hub/sensors"
waitfor "/dev/hub/outside exists" "[ -e /dev/hub/outside ]"
qnx "ls /dev/hub"
expect "^outside$" "a sensor created through /dev/hub/sensors has a file"
qnx "cat /dev/hub/outside"
expect "^4\.5$" "cat reads 4.5"
qnx "echo 7 > /dev/hub/inside && ./hubctl get inside"
expect "^inside = 7 \(updates: 1\)" "a sensor created by writing to a new file, read over HTTP"
qnx "rm /dev/hub/outside /dev/hub/inside && ls /dev/hub"
qnx "ls /dev/hub | grep -c -e outside -e inside || true"
expect "^0$" "rm removed both: their entries are gone"
qnx "./hubctl get outside" 1
expect "404" "and the sensor is gone from HTTP too"
qnx "echo high > /dev/hub/setpoint" 1
qnx "cat /dev/hub/setpoint"
expect "^19\.75$" "a bad write changed nothing"
qnx "cat /dev/hub/nothing" 1
qnx "slay -s TERM step3-devfile" 1
exited step3-devfile
qnx "cat step3.log"
expect "devfile: removed /dev/hub" "the path was removed"
expect "clean exit" "step3-devfile exited cleanly"
gone
end

begin 4 "the hub as a QNX message-passing server, with C clients"
host "go vet ./hub/hubmsg && $build go vet ./hub/... ./step4-messages"
host "go test ./hub/hubmsg"
expect "^ok" "message format tests pass on the host"
host "$build go build -o bin/ ./step4-messages"
host "$build go test -c -o bin/hubmsg.test ./hub/hubmsg"
host "qcc -V$variant -Wall -Wextra -o bin/hubclient step4-messages/client.c"
host "qcc -V$variant -Wall -Wextra -o bin/hubload step4-messages/load.c"
host "scp bin/step4-messages bin/hubmsg.test bin/hubclient bin/hubload qnx:$rdir/"
qnx "./hubmsg.test -test.v | grep -e '^---' -e '^ok' -e '^PASS' -e '^FAIL'"
expect "^--- PASS: TestServe" "the Go server answers a Go client on QNX"
expect "^PASS" "hubmsg tests pass on QNX"
qnx_bg "./step4-messages" step4.log
waitfor "/dev/name/local/sensorhub and /dev/hub/temp exist" "[ -e /dev/name/local/sensorhub ] && [ -e /dev/hub/temp ]"
qnx "ls /dev/name/local"
expect "^sensorhub$" "the name is attached"
qnx "./hubclient set setpoint 21.5"
expect "^setpoint = 21\.5 \(updates: 1\)" "the C client sets 21.5"
host "curl -s localhost:$hport/sensors/setpoint"
expect '"value": 21\.5,' "set by the C client, read over HTTP: 21.5"
waitfor "/dev/hub/setpoint exists" "[ -e /dev/hub/setpoint ]"
qnx "echo 23.125 > /dev/hub/setpoint"
qnx "./hubclient get setpoint"
expect "^setpoint = 23\.125 \(updates: 2\)" "set with echo, read by the C client: 23.125"
qnx "./hubclient get nothing" 1
expect "No such file or directory" "an unknown sensor is ENOENT"
echo
echo "# a C client watches setpoint while it is changed through HTTP, the files and messages"
qnx_bg "./hubclient watch setpoint 3" watch.log
waitfor "the watch is in place" "grep -q '^watching setpoint' watch.log"
qnx "./hubctl set setpoint 30"
waitfor "the watcher saw the change" "[ \$(grep -c '^setpoint = ' watch.log) -ge 1 ]"
qnx "echo 31.5 > /dev/hub/setpoint"
waitfor "the watcher saw the change" "[ \$(grep -c '^setpoint = ' watch.log) -ge 2 ]"
qnx "./hubclient set setpoint 32.25"
exited hubclient
qnx "cat watch.log"
expect "^watching setpoint \(updates: 2\)" "the watch started at update 2"
expect "^setpoint = 30 \(updates: 3\)" "pulsed for the change over HTTP"
expect "^setpoint = 31\.5 \(updates: 4\)" "pulsed for the change through /dev/hub"
expect "^setpoint = 32\.25 \(updates: 5\)" "pulsed for the change by a message"
qnx "./hubclient event 5 && ./hubclient event 2"
waitfor "the pulses have been handled" "./hubctl get events | grep -q '= 7 '"
qnx "cat /dev/hub/events"
expect "^7$" "two pulses added 5 and 2"
qnx "./hubload"
expect "^100000 round trips in [0-9.]+ s: [0-9]+ per second" "100,000 round trips"
qnx "cat /dev/hub/load"
expect "^99999$" "the last value the load program sent"
qnx "slay -s TERM step4-messages" 1
exited step4-messages
qnx "cat step4.log"
expect "messages: detached sensorhub" "the name was detached"
expect "clean exit" "step4-messages exited cleanly"
gone
end

begin 5 "observing the hub: expvar, pprof, SIGQUIT"
host "$build go vet ./step5-observe"
host "$build go build -o bin/ ./step5-observe"
host "scp bin/step5-observe qnx:$rdir/"
qnx_bg "./step5-observe" step5.log
waitfor "/dev/name/local/sensorhub and /dev/hub/temp exist" "[ -e /dev/name/local/sensorhub ] && [ -e /dev/hub/temp ]"
qnx "./hubclient set setpoint 21.5"
waitfor "/dev/hub/setpoint exists" "[ -e /dev/hub/setpoint ]"
qnx "cat /dev/hub/setpoint"
expect "^21\.5$" "set by the C client, read with cat: 21.5"
host "curl -s localhost:$hport/sensors/setpoint"
expect '"value": 21\.5,' "and over HTTP"
qnx_bg "./hubload -t 8" load.log
host "curl -s -o cpu.prof 'localhost:$hport/debug/pprof/profile?seconds=5'"
host "go tool pprof -top -nodecount=10 bin/step5-observe cpu.prof"
expect "Total samples = [1-9]" "the profile has samples"
# The ten nodes above are the ten with the most flat samples. The frames
# of the receive loop have almost no flat samples, so whether one of them
# makes that list varies from run to run. Sorted by the cumulative
# samples, the loop comes first.
host "go tool pprof -top -cum -nodecount=10 bin/step5-observe cpu.prof"
expect "neutrino\.\(\*Channel\)\.Receive" "the message server's receive loop is in the profile"
exited hubload
qnx "cat load.log"
expect "^[0-9]+ round trips in [0-9.]+ s" "the load program ran"
sent=$(sed -n 's/^\([0-9]*\) round trips.*/\1/p' "$tmp/out")
host "curl -s localhost:$hport/debug/vars | grep -E '\"(updates|queries)\"'"
msgs=$(sed -n 's/.*"updates": {.*"messages": \([0-9]*\).*/\1/p' "$tmp/out")
if [ -n "$sent" ] && [ -n "$msgs" ] && [ "$msgs" -eq $((sent + 1)) ]; then
	echo "# ok: updates over messages: $msgs, that is $sent from hubload and 1 from hubclient"
else
	fail "updates over messages: ${msgs:-none}, want ${sent:-?} + 1"
fi
expect '"queries": \{"devfile": [1-9][0-9]*, "http": [1-9][0-9]*' "queries counted for devfile and http"
qnx "slay -s QUIT step5-observe" 1
exited step5-observe
qnx "grep -e '^SIGQUIT' -e '^goroutine ' step5.log"
expect "^SIGQUIT: quit" "the runtime reports SIGQUIT"
expect "^goroutine 1 " "and dumps the goroutines"
qnx "grep -A1 'hubmsg.Serve(' step5.log"
expect "hubmsg\.Serve\(" "the dump shows the message server's goroutine"
echo "# two goroutines receive on the channel of /dev/hub. They are counted outside \"goroutine 0\","
echo "# because when the signal lands on a thread in a receive, that entry repeats the stack of the goroutine it runs."
qnx "awk '/^goroutine /{g=\$2} /resmgr[.][(][*]Server[)][.]Serve[(]/ && g != \"0\" {n++} END{print n+0}' step5.log"
expect "^2$" "the resource manager's two receiving goroutines are in the dump"
gone
echo "# the process is gone, and with it its paths and name. Start it again."
qnx_bg "./step5-observe" step5-again.log
waitfor "/dev/name/local/sensorhub and /dev/hub/temp exist" "[ -e /dev/name/local/sensorhub ] && [ -e /dev/hub/temp ]"
qnx "./hubclient set setpoint 22 && ./hubctl get setpoint"
expect "^setpoint = 22 \(updates: 1\)" "the restarted hub serves"
qnx "slay -s TERM step5-observe" 1
exited step5-observe
qnx "cat step5-again.log"
expect "clean exit" "step5-observe exited cleanly"
gone
end

begin 6 "building on QNX"
host "go mod vendor"
host "tar cf hubsrc.tar go.mod hub step5-observe vendor"
host "scp hubsrc.tar qnx:$rdir/"
qnx "mkdir src && cd src && tar xf ../hubsrc.tar && ls . vendor/github.com/Hyeon-moGu/qnx8-go/qnx/neutrino"
goenv="export PATH=$rgoroot/bin:\$PATH GOCACHE=$rdir/gocache GOTMPDIR=$rdir/tmp"
qnx "mkdir tmp && cd src && $goenv && go version && go env GOOS GOARCH GOROOT"
expect "go version go[0-9.]+ qnx/$goarch" "the go command runs on QNX"
qnx "cd src && $goenv && time go build -o ../step6-ontarget ./step5-observe"
qnx "cd src && $goenv && go vet ./step5-observe && gofmt -l hub step5-observe | wc -l"
expect "^ *0$" "go vet and gofmt find nothing"
qnx_bg "./step6-ontarget" step6.log
waitfor "/dev/name/local/sensorhub and /dev/hub/temp exist" "[ -e /dev/name/local/sensorhub ] && [ -e /dev/hub/temp ]"
qnx "./hubclient set setpoint 42.5"
host "curl -s localhost:$hport/sensors/setpoint"
expect '"value": 42\.5,' "the hub built on QNX serves: set by the C client, read over HTTP"
host "kill \$tunnel && tunnel="
qnx "slay -s TERM step6-ontarget" 1
exited step6-ontarget
qnx "cat step6.log"
expect "clean exit" "step6-ontarget exited cleanly"
gone
end

echo
echo
echo "## the target after the run"
step=end
qnx "pidin -f n | grep -c -e 'step[1-6]-' -e hubctl -e hubclient -e hubload -e 'hub.*[.]test' || true"
[ "$(tr -d ' ' <"$tmp/out")" = 0 ] || fail "processes left"
host "ssh qnx rm -rf $rdir"
qnx_ssh "[ ! -e $rdir ]" || fail "$rdir is still there"
echo "# removed $rdir"
echo
echo "# total time $(($(date +%s) - t0)) s"
echo
if [ -z "$failed" ]; then
	echo "# result: PASS"
else
	echo "# result: FAIL ($failed)"
	exit 1
fi
