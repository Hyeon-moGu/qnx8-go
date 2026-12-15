#!/usr/bin/env bash
# Programs from the Go ecosystem are built for QNX, run on the target and
# driven by the clients in qnx/showcase.
# Usage: scripts/showcase-check.sh > evidence/$QNX_ARCH/showcase.txt
# Environment: QNX_ARCH, QNX8GO_WORK, QNX8GO_TARGET_DIR, QNX8GO_SSH_PORT
#   (see lib.sh)
#   GOFLAGS, GOMODCACHE, GOCACHE  passed to the go command as they are set
#   SSL_CERT_FILE      CA bundle for the go install step, required. A file
#                      on the host is copied to the target. Any other value
#                      is a path on the target. When it is not set, the
#                      check fails before anything is built.
#   QNX8GO_GOTOOL_DIR  GOROOT on the target (default /data/qnx8go/goroot)
#
# The programs are the checkouts that scripts/showcase-fetch.sh prepared in
# $QNX8GO_WORK/showcase. They are pinned in qnx/showcase/VERSIONS and carry
# the patches of patches/showcase/<name>. Everything is built on the host
# for $QNX_ARCH with GOOS=qnx, CGO_ENABLED=0 and -trimpath. It is also
# built for the other architecture, to show that it builds. The clients are
# also built for linux/amd64. On the target the programs run from a scratch
# directory under /data/showcase, each under a time limit. For every step
# the script prints the command, its output and its exit status, which must
# be the expected one. A check that does not hold is reported as
# "# FAIL: ...".
#
# The steps:
#
#   nats-server  - with -DV and default settings, then with JetStream and
#                  its store under the scratch directory. Short traffic,
#                  then the warnings and errors of the log. A run of
#                  three or more log lines that differ at most in the
#                  attempt number is printed as its first line and a
#                  count line.
#                - natscheck core on the target, and from the host through
#                  an ssh forward. 100,000 messages of 16 B and 10,000 of
#                  64 KiB. 10,000 request and reply round trips. 200
#                  connections that receive 1,000 messages each.
#                - /varz against pidin under load
#                - JetStream. 50,000 messages published with acks and read
#                  with an ordered and a durable pull consumer. A key-value
#                  bucket. The server is stopped with SIGTERM and started
#                  again, and everything is read back.
#                - a cluster of three servers (natscheck cluster). The meta
#                  leader. An R3 file stream with 50,000 messages, read
#                  back through each server. SIGKILL of the stream leader
#                  while 20,000 more are published, and the restarted
#                  server catching up. A leader step-down. An R3 key-value
#                  bucket watched across a fail-over. SIGTERM of all three.
#                - signals. --signal reload with and without a pid, reopen,
#                  ldm and quit.
#   mochi-mqtt   examples/tcp as the broker. mqttcheck on the target and
#                from the host. 10,000 messages at each of QoS 0, 1 and 2.
#                A retained message, a will after SIGKILL of a client
#                process, and 500 clients connected at the same time.
#   grpc-go      the helloworld and route_guide servers of the examples.
#                route_guide runs twice, plain and with TLS, using the
#                certificates of examples/data/x509. The clients of the
#                examples, and grpccheck on the target and from the host.
#                10,000 unary calls with their latency. Unary, server,
#                client and bidirectional streaming calls of route_guide,
#                plain and with TLS.
#   bbolt        boltcheck writes 10,000 keys in 100 transactions, reopens
#                the file and reads them back. It updates half of them in
#                place and reads them back again. Then bbolt check and
#                bbolt stats (cmd/bbolt) on the file. Last, a control run
#                that must fail. It is boltcheck built against bbolt
#                without its last patch, the msync(MS_INVALIDATE) after
#                each write. Its mapping then does not show the pages
#                written with pwrite (qnx/tests/facts/mmapfile.c).
#   go install   golang.org/x/tools/cmd/stringer from https://proxy.golang.org
#                with the go command shipped to the target, then run on a
#                small package. Then a control run that must fail: go
#                install of nats-server without its patches. The step is
#                not run when the target lacks the CA bundle or the go
#                command, or cannot reach the proxy. The reason is then
#                printed, and the step counts as failed.
#
# A comment line before and after each control run says that it runs
# without the patch and that its failure is the expected result.
#
# Free memory on the target is sampled every 5 s (pidin info), and the
# lowest value is printed at the end. On exit, also after a failure, the
# programs started from the scratch directory are killed and the directory
# is removed. The script ends with "# result: PASS" or "# result: FAIL
# (<steps>)" and exits non-zero on failure.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"

if [ -z "${SSL_CERT_FILE:-}" ]; then
	msg="SSL_CERT_FILE is not set. The go install step needs a CA bundle for TLS to https://proxy.golang.org, as a file on the host or a path on the target."
	echo "showcase-check.sh: $msg" >&2
	echo "# FAIL: $msg"
	echo
	echo "# result: FAIL (SSL_CERT_FILE)"
	exit 1
fi

case "$QNX_ARCH" in
	x86_64)    goarch=amd64; other=arm64 ;;
	aarch64le) goarch=arm64; other=amd64 ;;
esac
go=$QNX8GO_GOROOT/bin/go
src=$QNX8GO_WORK/showcase
xsys=$QNX8GO_WORK/x-sys
mod=$QNX8GO_ROOT/qnx/showcase
rgoroot=${QNX8GO_GOTOOL_DIR:-/data/qnx8go/goroot}
tmp=$(mktemp -d)
rdir=/data/showcase/check.$$
progs="nats-server natscheck mqtt-server mqttcheck greeter_server greeter_client route_server route_client grpccheck boltcheck boltcheck-stale bbolt"
failed=""
fwd=""
export GOTOOLCHAIN=local CGO_ENABLED=0

cleanup() {
	[ -z "$fwd" ] || kill "$fwd" 2>/dev/null || true
	qnx_ssh "rm -f $rdir/.sampling; slay -f -Q -s KILL $progs >/dev/null 2>&1; rm -rf $rdir" || true
	rm -rf "$tmp"
}
trap cleanup EXIT

scrub() { sed "s#$HOME/#/home/user/#g"; }

fail() {
	echo "# FAIL: $1${2:+: $2}"
	failed+="${failed:+, }$1"
}

# step NAME WANT CMD: run CMD in the scratch directory on the target, print
# it, its output and its exit status, and record NAME as failed unless the
# status is WANT. The output is also left in $tmp/out.
step() {
	local name=$1 want=$2 cmd=$3 rc=0
	echo
	echo "\$ $cmd"
	qnx_ssh "cd $rdir && export TMPDIR=$rdir/tmp && $cmd" >"$tmp/out" 2>&1 || rc=$?
	scrub <"$tmp/out"
	echo "exit status: $rc"
	[ "$rc" -eq "$want" ] || fail "$name" "exit status $rc, want $want"
}

# hstep NAME WANT CMD: the same on the host, in $tmp/host.
hstep() {
	local name=$1 want=$2 cmd=$3 rc=0
	echo
	echo "(host) \$ $cmd" | sed "s#$tmp/#\$H/#g"
	(cd "$tmp/host" && eval "$cmd") >"$tmp/out" 2>&1 || rc=$?
	scrub <"$tmp/out"
	echo "exit status: $rc"
	[ "$rc" -eq "$want" ] || fail "$name" "exit status $rc, want $want"
}

# expect NAME PATTERN: the output of the last step must match PATTERN.
expect() {
	grep -Eq -- "$2" "$tmp/out" || fail "$1" "output does not match /$2/"
}

# background NAME SECONDS CMD: start CMD on the target, detached, with a
# time limit. The output goes to NAME.log and the exit status to NAME.exit.
background() {
	echo
	echo "\$ $3 > $1.log 2>&1 &    (time limit $2 s)"
	qnx_ssh "cd $rdir && (./run.sh $1 $2 $3 >/dev/null 2>&1 </dev/null &)"
}

# wait_for NAME SECONDS TEST WHAT: wait on the target until TEST succeeds.
wait_for() {
	if qnx_ssh "cd $rdir && i=0; while ! $3; do i=\$((i+1)); [ \$i -lt $(($2 * 10)) ] || exit 1; sleep 0.1; done"; then
		echo "# $4"
	else
		fail "$1" "timed out after $2 s waiting until $4"
	fi
}

# exited NAME SECONDS WANT: wait until the program started as NAME has
# exited, print and check its exit status.
exited() {
	local rc
	if ! qnx_ssh "cd $rdir && i=0; while [ ! -e $1.exit ]; do i=\$((i+1)); [ \$i -lt $(($2 * 10)) ] || exit 1; sleep 0.1; done"; then
		fail "$1" "still running after $2 s"
		return
	fi
	rc=$(qnx_ssh "cat $rdir/$1.exit")
	echo "# $1 exited with status $rc"
	[ "$rc" = "$3" ] || fail "$1 exit status" "$rc, want $3"
}

# collapse: copy standard input, but print a run of three or more lines
# that differ at most in "(attempt N)" as its first line and a count line.
# The count line names the attempt numbers of the run when they differ.
collapse() {
	awk '
	function key(l) { sub(/\(attempt [0-9]+\)/, "(attempt N)", l); return l }
	function num(l) { return match(l, /\(attempt [0-9]+\)/) ? substr(l, RSTART + 9, RLENGTH - 10) + 0 : -1 }
	function flush(i) {
		if (n >= 3) {
			print run[1]
			printf "# the line above repeated %d more times%s\n", n - 1, (lo != hi ? " (attempts " lo " to " hi ")" : "")
		} else {
			for (i = 1; i <= n; i++) print run[i]
		}
		n = 0
	}
	{
		a = num($0)
		if (n > 0 && key($0) == k) {
			run[++n] = $0
			if (a < lo) lo = a
			if (a > hi) hi = a
			next
		}
		flush()
		k = key($0); run[n = 1] = $0; lo = hi = a
	}
	END { flush() }'
}

# natslog NAME: summarise the log of a nats-server run. It prints the
# lines per level, and every warning and error, with runs collapsed.
natslog() {
	qnx_ssh "cat $rdir/$1.log" >"$tmp/log" 2>/dev/null || true
	echo "# $1.log: $(grep -c . "$tmp/log") lines, INF $(grep -c '\[INF\]' "$tmp/log"), DBG $(grep -c '\[DBG\]' "$tmp/log"), TRC $(grep -c '\[TRC\]' "$tmp/log"), WRN $(grep -c '\[WRN\]' "$tmp/log"), ERR $(grep -c '\[ERR\]' "$tmp/log"), FTL $(grep -c '\[FTL\]' "$tmp/log")"
	grep -E '\[(WRN|ERR|FTL)\]' "$tmp/log" | sed 's/^\[[0-9]*\] [0-9/]* [0-9:.]* /# log: /' | collapse | scrub || true
}

# control_start WHAT and control_end FAILED: the comment lines around a
# control run. FAILED is the value of $failed before the run. The run must
# fail, and the step and expect calls of the run record no failure then.
control_start() {
	echo "# control run without the patch: $1. A failure is the expected result."
}
control_end() {
	if [ "$failed" = "$1" ]; then
		echo "# end of the control run without the patch: it failed, the expected result"
	else
		echo "# end of the control run without the patch: it did not fail as expected (see the FAIL line above)"
	fi
}

# forward PORT...: ssh local forwards from 127.0.0.1 on the host, at PORT
# plus 10000, to 127.0.0.1:PORT on the target. They last until unforward.
forward() {
	local a=() p
	for p; do a+=(-L "$((p + 10000)):127.0.0.1:$p"); done
	ssh -i "$QNX8GO_SSH_KEY" -p "$QNX8GO_SSH_PORT" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
		-o BatchMode=yes -o LogLevel=ERROR -o ExitOnForwardFailure=yes -N "${a[@]}" root@127.0.0.1 &
	fwd=$!
	sleep 2
	echo "# ssh forwards from the host ports $(for p; do printf '%s ' $((p + 10000)); done)to the target ports $*"
}
unforward() {
	kill "$fwd" 2>/dev/null || true
	wait "$fwd" 2>/dev/null || true
	fwd=""
}

echo "# Showcase programs on QNX (qnx/$QNX_ARCH), generated by scripts/showcase-check.sh"
echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "# upstream: $(upstream_get tag) ($(upstream_get commit))"
echo "# toolchain: $("$go" version), checkout at $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)$( [ -z "$(cd "$QNX8GO_GOROOT" && git status --porcelain --untracked-files=no)" ] || echo ' (dirty)')"
echo "# golang.org/x/sys: $(cd "$xsys" && git describe --tags --always) at $(cd "$xsys" && git rev-parse --short HEAD)"
echo "# target: $(qnx_ssh uname -a), ssh port $QNX8GO_SSH_PORT, $(qnx_ssh 'pidin info | head -1' | sed -n 's/.*FreeMem:\([0-9]*MB\)\/\([0-9]*MB\).*/\2 RAM, \1 free/p')"
qnx8go_target_header
echo "# host load average at the start (the times below depend on it): $(cut -d' ' -f1-3 /proc/loadavg), $(nproc) CPUs"
echo "# programs (qnx/showcase/VERSIONS, patches/showcase):"
while read -r name url tag commit; do
	case $name in '#'* | '') continue ;; esac
	d=$src/$name
	[ -d "$d" ] || { echo "#   $name $tag: no checkout"; continue; }
	echo "#   $name $tag ($commit), $url: checkout at $(cd "$d" && git rev-parse --short HEAD), $(cd "$d" && git rev-list --count "$commit"..HEAD) patches"
done <"$mod/VERSIONS"

echo
echo "# build (host)"
mkdir -p "$tmp/bin" "$tmp/other" "$tmp/host"
# The clients are built in a workspace that replaces golang.org/x/sys by
# the qnx-capable checkout and the programs' modules by their checkouts.
cat >"$tmp/go.work" <<EOF
go $("$go" env GOVERSION | sed 's/^go//')

use $mod

replace golang.org/x/sys => $xsys

replace go.etcd.io/bbolt => $src/bbolt

replace google.golang.org/grpc => $src/grpc-go

replace google.golang.org/grpc/examples => $src/grpc-go/examples
EOF
build() { # build DIR OUT PKG GOOS GOARCH
	if ! (cd "$1" && GOOS=$4 GOARCH=$5 "$go" build -trimpath -o "$2" "$3") >"$tmp/build.out" 2>&1; then
		scrub <"$tmp/build.out"
		fail "build $3 in $1 for $4/$5" | scrub
		echo
		echo "# result: FAIL (build)"
		exit 1
	fi
}
ex=$src/grpc-go/examples
for a in $goarch $other; do
	o=$tmp/bin
	[ "$a" = "$goarch" ] || o=$tmp/other
	build "$src/nats-server" "$o/nats-server" . qnx "$a"
	build "$src/mochi-mqtt" "$o/mqtt-server" ./examples/tcp qnx "$a"
	build "$ex" "$o/greeter_server" ./helloworld/greeter_server qnx "$a"
	build "$ex" "$o/greeter_client" ./helloworld/greeter_client qnx "$a"
	build "$ex" "$o/route_server" ./route_guide/server qnx "$a"
	build "$ex" "$o/route_client" ./route_guide/client qnx "$a"
	build "$src/bbolt" "$o/bbolt" ./cmd/bbolt qnx "$a"
	for c in natscheck mqttcheck grpccheck boltcheck; do
		GOWORK=$tmp/go.work build "$mod" "$o/$c" ./$c qnx "$a"
	done
done
for c in natscheck mqttcheck grpccheck; do
	GOWORK=$tmp/go.work build "$mod" "$tmp/host/$c" ./$c linux amd64
done
# The control build of boltcheck: bbolt without its last patch.
mkdir -p "$tmp/bbolt-stale"
git -C "$src/bbolt" archive HEAD~1 | tar -C "$tmp/bbolt-stale" -xf -
sed "s#^replace go.etcd.io/bbolt => .*#replace go.etcd.io/bbolt => $tmp/bbolt-stale#" "$tmp/go.work" >"$tmp/stale.work"
GOWORK=$tmp/stale.work build "$mod" "$tmp/bin/boltcheck-stale" ./boltcheck qnx "$goarch"
echo "#   bin/boltcheck-stale: boltcheck with bbolt at $(git -C "$src/bbolt" log --format='%h (%s)' -1 HEAD~1)"
build "$ex" "$tmp/host/greeter_client" ./helloworld/greeter_client linux amd64
for f in server_cert.pem server_key.pem ca_cert.pem; do
	cp "$ex/data/x509/$f" "$tmp/bin/"
done
cp "$ex/route_guide/testdata/route_guide_db.json" "$tmp/bin/"
cp "$tmp/bin/ca_cert.pem" "$tmp/bin/route_guide_db.json" "$tmp/host/"
cat >"$tmp/bin/run.sh" <<'EOF'
#!/bin/sh
# run.sh NAME SECONDS CMD...: CMD under a time limit, output to NAME.log,
# exit status to NAME.exit.
name=$1
secs=$2
shift 2
rm -f "$name.exit"
TMPDIR=$PWD/tmp timeout "$secs" "$@" >"$name.log" 2>&1 </dev/null
echo $? >"$name.exit"
EOF
for f in "$tmp"/bin/* "$tmp"/other/* "$tmp"/host/*; do
	case $f in *.pem | *.json) continue ;; esac
	echo "#   $(basename "$(dirname "$f")")/$(basename "$f"): $(file -b "$f" | cut -d, -f1-2)"
done
echo "#   with bin/ and host/: grpc-go's examples/data/x509/{server_cert,server_key,ca_cert}.pem and"
echo "#   examples/route_guide/testdata/route_guide_db.json"
qnx_ssh "mkdir -p $rdir/tmp"
tar -C "$tmp/bin" -cf - . | qnx_ssh "tar -C $rdir -xf - && chmod +x $rdir/*"
echo "# copied to the target: $rdir (shown as \$W below)"

# Free memory, every 5 s until the end.
qnx_ssh "touch $rdir/.sampling"
qnx_ssh "while [ -e $rdir/.sampling ]; do pidin info | head -1; sleep 5; done" >"$tmp/mem" 2>&1 &
sampler=$!

######## nats-server
echo
echo "######## nats-server"
ready() { echo "grep -q 'Server is ready' $1 2>/dev/null"; }

echo
echo "# -DV, default settings: startup, a little traffic, SIGTERM"
background nats-dv 120 "./nats-server -DV -m 8222"
wait_for nats-dv 20 "$(ready nats-dv.log)" "nats-server is ready"
step "nats -DV traffic" 0 "timeout 900 ./natscheck -small 1000 -large 20 -rr 100 -conns 10 -fan 20 core"
step "nats -DV stop" 0 "kill -TERM \$(slay -p nats-server)"
exited nats-dv 20 0
natslog nats-dv

echo
echo "# -DV with JetStream, store in \$W/js-dv: startup, a little traffic, SIGTERM"
background nats-dvjs 120 "./nats-server -DV -m 8222 -js -sd $rdir/js-dv"
wait_for nats-dvjs 20 "$(ready nats-dvjs.log)" "nats-server is ready"
step "nats -DV js" 0 "timeout 900 ./natscheck -js 100 -kv 10 -state dv.state js-write"
step "nats -DV js stop" 0 "kill -TERM \$(slay -p nats-server)"
exited nats-dvjs 20 0
natslog nats-dvjs

echo
echo "# core NATS under load (default log level)"
background nats-core 1800 "./nats-server -m 8222"
wait_for nats-core 20 "$(ready nats-core.log)" "nats-server is ready"
step "natscheck core (target)" 0 "timeout 900 ./natscheck core"
forward 4222 8222
hstep "natscheck core (host)" 0 "timeout 900 ./natscheck -url nats://127.0.0.1:14222 -prefix h8 core"
unforward
echo
echo "# /varz under load against pidin: CPU seconds (%u user, %v system) and"
echo "# code and data size (%c %d) before and after 10 s of load, and the"
echo "# address space counters in /proc/<pid>/vmstat"
step "nats varz/pidin" 0 "P=\$(slay -p nats-server); pidin -p \$P -F '%a %N %u %v %c %d'; timeout 60 ./natscheck load 10s; pidin -p \$P -F '%a %N %u %v %c %d'; cat /proc/\$P/vmstat; pidin info | head -1; echo \"processors in pidin info: \$(pidin info | grep -c '^Processor')\""
step "nats core stop" 0 "kill -TERM \$(slay -p nats-server)"
exited nats-core 30 0
natslog nats-core

echo
echo "# JetStream with its store in \$W/js, a restart in between"
background nats-js1 1800 "./nats-server -m 8222 -js -sd $rdir/js"
wait_for nats-js1 20 "$(ready nats-js1.log)" "nats-server is ready"
step "natscheck js-write (target)" 0 "timeout 900 ./natscheck js-write"
forward 4222
hstep "natscheck js-write (host)" 0 "timeout 900 ./natscheck -url nats://127.0.0.1:14222 -prefix h8 -state h8.state js-write"
unforward
step "nats varz js" 0 "timeout 900 ./natscheck varz"
step "nats js stop" 0 "du -sk js; kill -TERM \$(slay -p nats-server)"
exited nats-js1 30 0
background nats-js2 1800 "./nats-server -m 8222 -js -sd $rdir/js"
wait_for nats-js2 60 "$(ready nats-js2.log)" "nats-server is ready again"
step "natscheck js-verify (target)" 0 "timeout 900 ./natscheck js-verify"
forward 4222
hstep "natscheck js-verify (host)" 0 "timeout 900 ./natscheck -url nats://127.0.0.1:14222 -prefix h8 -state h8.state js-verify"
unforward
step "nats js stop again" 0 "kill -TERM \$(slay -p nats-server)"
exited nats-js2 30 0
natslog nats-js1
natslog nats-js2

echo
echo "# a JetStream cluster of three servers. natscheck starts them with client ports"
echo "# 4251-4253, routes 6251-6253, and stores and logs in \$W/cluster. It checks an R3"
echo "# stream and key-value bucket through a SIGKILL of their leader, then stops them."
echo "# Publishing that makes no progress for 15 s fails as a stall."
step "natscheck cluster" 0 "timeout 1200 ./natscheck -server ./nats-server -dir $rdir/cluster cluster; rc=\$?; echo free memory after: \$(pidin info | sed -n 's/.*FreeMem:\([0-9]*MB\).*/\1/p'); exit \$rc"
step "cluster processes left" 0 "pidin -f an | grep -c 'nats-server' || true"
[ "$(tr -d '\r ' <"$tmp/out")" = 0 ] || fail "cluster processes left" "$(cat "$tmp/out")"
for s in s1 s2 s3; do
	natslog "cluster/$s"
done

echo
echo "# signals through nats-server --signal, with a configuration file"
conf() { # conf MAXPAYLOAD: the configuration file
	printf 'listen: 127.0.0.1:4222\nhttp: 127.0.0.1:8222\nlog_file: "%s/nats-sig.log"\nmax_payload: %s\nlame_duck_duration: "30s"\nlame_duck_grace_period: "1s"\n' "$rdir" "$1"
}
conf 1048576 | qnx_ssh "cat > $rdir/nats.conf"
step "nats conf" 0 "cat nats.conf"
background sig1 300 "./nats-server -c nats.conf"
wait_for sig1 20 "$(ready nats-sig.log)" "nats-server is ready"
step "nats varz before reload" 0 "timeout 900 ./natscheck varz"
expect "nats varz before reload" "max_payload 1048576"
step "nats --signal reload without pid" 1 "timeout 900 ./nats-server --signal reload"
conf 524288 | qnx_ssh "cat > $rdir/nats.conf"
step "nats --signal reload" 0 "timeout 900 ./nats-server --signal reload=\$(slay -p nats-server) && sleep 1 && grep -E 'Trapped|Reloaded' nats-sig.log"
expect "nats --signal reload" "Reloaded server configuration"
step "nats varz after reload" 0 "timeout 900 ./natscheck varz"
expect "nats varz after reload" "max_payload 524288"
step "nats --signal reopen" 0 "mv nats-sig.log nats-sig.log.1 && ./nats-server --signal reopen=\$(slay -p nats-server) && sleep 1 && ls nats-sig.log* && cat nats-sig.log"
expect "nats --signal reopen" "File log re-opened"
step "nats --signal ldm" 0 "timeout 900 ./nats-server --signal ldm=\$(slay -p nats-server)"
exited sig1 60 0
step "nats ldm log" 0 "grep -E 'Trapped|lame duck|Exiting' nats-sig.log"
expect "nats ldm log" "Entering lame duck mode"
step "nats log aside" 0 "mv nats-sig.log nats-sig.log.2"
background sig2 300 "./nats-server -c nats.conf"
wait_for sig2 20 "$(ready nats-sig.log)" "nats-server is ready"
step "nats --signal quit" 0 "timeout 900 ./nats-server --signal quit=\$(slay -p nats-server)"
exited sig2 30 0
step "nats quit log" 0 "grep -E 'Trapped|Exiting' nats-sig.log | tail -2"
expect "nats quit log" "interrupt"

######## mochi-mqtt
echo
echo "######## mochi-mqtt (examples/tcp, listening on :1883)"
background mqtt 1800 "./mqtt-server"
wait_for mqtt 20 "grep -q 'server started' mqtt.log 2>/dev/null" "the broker has started"
step "mqttcheck (target)" 0 "timeout 900 ./mqttcheck all"
forward 1883
hstep "mqttcheck (host)" 0 "timeout 900 ./mqttcheck -broker tcp://127.0.0.1:11883 -prefix h8 all"
unforward
step "mqtt stop" 0 "kill -TERM \$(slay -p mqtt-server)"
exited mqtt 30 0
step "mqtt log" 0 "grep -c . mqtt.log; grep -v -E 'level=(INFO|DEBUG)' mqtt.log | head -20"

######## grpc-go examples
echo
echo "######## grpc-go examples: helloworld on :50051, route_guide on :50052 and with TLS on :50053"
background greeter 1800 "./greeter_server -port 50051"
background route 1800 "./route_server -port 50052 -json_db_file route_guide_db.json"
background routetls 1800 "./route_server -port 50053 -json_db_file route_guide_db.json -tls -cert_file server_cert.pem -key_file server_key.pem"
wait_for greeter 20 "grep -q 'server listening' greeter.log 2>/dev/null" "greeter_server is listening"
step "greeter_client (target)" 0 "timeout 900 ./greeter_client -addr 127.0.0.1:50051 -name qnx"
expect "greeter_client (target)" "Greeting: Hello qnx"
step "route_client (target)" 0 "timeout 900 ./route_client -addr 127.0.0.1:50052 2>&1 | tail -4"
step "route_client TLS (target)" 0 "timeout 900 ./route_client -addr 127.0.0.1:50053 -tls -ca_file ca_cert.pem 2>&1 | tail -4"
step "grpccheck (target)" 0 "timeout 900 ./grpccheck -hello 127.0.0.1:50051 -route 127.0.0.1:50052 -db route_guide_db.json all"
step "grpccheck TLS (target)" 0 "timeout 900 ./grpccheck -route 127.0.0.1:50053 -tls -ca ca_cert.pem -db route_guide_db.json all"
forward 50051 50052 50053
hstep "greeter_client (host)" 0 "timeout 900 ./greeter_client -addr 127.0.0.1:60051 -name linux"
expect "greeter_client (host)" "Greeting: Hello linux"
hstep "grpccheck (host)" 0 "timeout 900 ./grpccheck -hello 127.0.0.1:60051 -route 127.0.0.1:60052 -db route_guide_db.json all"
hstep "grpccheck TLS (host)" 0 "timeout 900 ./grpccheck -route 127.0.0.1:60053 -tls -ca ca_cert.pem -db route_guide_db.json all"
unforward
step "grpc stop" 0 "kill -TERM \$(slay -p greeter_server) \$(slay -p route_server)"
# The servers of the examples do not handle SIGTERM, so the signal ends
# them.
exited greeter 20 143
exited route 20 143
exited routetls 20 143
step "greeter log" 0 "grep -c Received greeter.log; grep -v Received greeter.log"

######## bbolt
echo
echo "######## bbolt"
step "boltcheck" 0 "timeout 900 ./boltcheck -db $rdir/bolt.db"
step "bbolt check" 0 "timeout 900 ./bbolt check bolt.db"
step "bbolt stats" 0 "timeout 900 ./bbolt stats bolt.db"
echo
control_start "boltcheck built against bbolt without its last patch"
echo "# That patch adds msync(MS_INVALIDATE) after each write. Without it the mapping on"
echo "# QNX does not show the pages written with pwrite (qnx/tests/facts/mmapfile.c)."
f0=$failed
step "boltcheck without the last bbolt patch" 1 "timeout 900 ./boltcheck-stale -db $rdir/stale.db"
expect "boltcheck without the last bbolt patch" "^read in the same process: .*FAIL$"
control_end "$f0"

######## go install on the target, from the module proxy
echo
echo "######## go install on QNX from https://proxy.golang.org, with the go command shipped to $rgoroot"
# SSL_CERT_FILE is set here, because the check refuses to start without it.
qnx_ssh "mkdir -p $rdir/gi/home $rdir/gi/gopath $rdir/gi/gocache $rdir/gi/color"
if [ -r "$SSL_CERT_FILE" ]; then
	qnx_ssh "cat > $rdir/gi/ca.crt" <"$SSL_CERT_FILE"
	tcert=$rdir/gi/ca.crt
	echo "# CA bundle: the host's $SSL_CERT_FILE, copied to \$W/gi/ca.crt"
else
	tcert=$SSL_CERT_FILE
	echo "# CA bundle: $SSL_CERT_FILE on the target"
fi
if ! qnx_ssh "[ -x $rgoroot/bin/go ] && [ -r $tcert ]"; then
	echo "# not run: the target has no $rgoroot/bin/go or no $tcert"
	fail "go install" "not run"
else
	genv="PATH=$rgoroot/bin:\$PATH SSL_CERT_FILE=$tcert GOPROXY=https://proxy.golang.org,direct GOFLAGS=-modcacherw GOTOOLCHAIN=local HOME=$rdir/gi/home GOPATH=$rdir/gi/gopath GOCACHE=$rdir/gi/gocache"
	echo "# environment: $genv" | sed "s#$rdir#\$W#g"
	if ! qnx_ssh "cd $rdir/gi && export $genv && timeout 120 go list -m golang.org/x/tools@v0.53.0" >"$tmp/out" 2>&1; then
		echo "# not run: the target cannot reach the proxy: $(head -1 "$tmp/out" | scrub)"
		fail "go install" "not run"
	else
		# stringer builds from the proxy unmodified and runs. nats-server
		# does not build without patches/showcase/nats-server.
		step "go install stringer" 0 "export $genv && cd gi && time go install golang.org/x/tools/cmd/stringer@v0.53.0 > install.log 2>&1; rc=\$?; grep -c '^go: downloading' install.log; grep -v '^go: downloading' install.log; exit \$rc"
		printf 'module example.com/color\n\ngo 1.27\n' | qnx_ssh "cat > $rdir/gi/color/go.mod"
		printf 'package main\n\nimport "fmt"\n\ntype Color int\n\nconst (\n\tRed Color = iota\n\tGreen\n\tBlue\n)\n\nfunc main() { fmt.Println(Red, Green, Blue, Color(7)) }\n' | qnx_ssh "cat > $rdir/gi/color/main.go"
		step "stringer" 0 "export $genv && cd gi/color && timeout 300 $rdir/gi/gopath/bin/stringer -type=Color && grep -c func color_string.go && timeout 300 go run ."
		expect "stringer" "^Red Green Blue Color\\(7\\)"
		echo
		control_start "go install of nats-server from the proxy, without patches/showcase/nats-server"
		f0=$failed
		step "go install nats-server unpatched" 1 "export $genv && cd gi && time go install github.com/nats-io/nats-server/v2@v2.15.3 > install2.log 2>&1; rc=\$?; grep -c '^go: downloading' install2.log; grep -v '^go: downloading' install2.log; exit \$rc"
		expect "go install nats-server unpatched" "server/sysmem: build constraints exclude all Go files"
		control_end "$f0"
	fi
fi

######## end
echo
echo "# nothing left behind"
step "processes left" 0 "pidin -f n | grep -c -e $rdir -e nats-server -e natscheck -e mqtt -e greeter_ -e route_ -e grpccheck -e bolt || true"
[ "$(tr -d '\r ' <"$tmp/out")" = 0 ] || fail "processes left" "$(cat "$tmp/out")"
qnx_ssh "rm -f $rdir/.sampling" || true
wait "$sampler" || true
echo "# free memory during the run: lowest $(sed -n 's/.*FreeMem:\([0-9]*\)MB.*/\1/p' "$tmp/mem" | sort -n | head -1) MB of $(sed -n 's/.*FreeMem:[0-9]*MB\/\([0-9]*\)MB.*/\1/p' "$tmp/mem" | head -1) MB ($(grep -c FreeMem "$tmp/mem") samples)"
qnx_ssh "rm -rf $rdir"
echo
echo "\$ df -k /data; ls /data/var/dumper"
qnx_ssh "df -k /data; ls /data/var/dumper" 2>&1 | scrub

echo
if [ -z "$failed" ]; then
	echo "# result: PASS"
else
	echo "# result: FAIL ($failed)"
	exit 1
fi
