#!/usr/bin/env bash
# Run the QNX fact reproducers on the target and save their output.
# Usage: scripts/facts-check.sh [NAME...]
#   NAME  a reproducer (default all of them)
# Environment: QNX_ARCH, QNX_SDP, QNX8GO_WORK (see lib.sh)
#
# Each qnx/tests/facts/NAME.c is a small C program that demonstrates one or
# more facts about QNX 8.0 that the port relies on. Its leading comment
# states them. It is built with qcc and run on the target with
# scripts/qnx-run.sh. Its output is saved to
# evidence/$QNX_ARCH/facts/NAME.txt. The script writes there on any boot of
# the target. It does not choose its directory by the boot as the gates do.
#
# The Go reproducers need the built toolchain and are run the same way:
#   - qnx/tests/spawnsem: the state of a posix_spawn child.
#   - qnx/tests/memreturn: heap memory returned to the system.
#   - qnx/tests/rootswap, NAME rootswap-go: os.Root while a directory
#     inside it is replaced, with a 30 s race.
#   - qnx/tests/eintrnet: no EINTR from net, time, syscall and
#     golang.org/x/sys/unix under signals. It runs 60 s without and 60 s
#     with -signals, and is built with the patched x/sys of
#     $QNX8GO_WORK/x-sys.
#   - qnx/tests/facts/spawn-eintr-go: os/exec under SIGUSR1, with the
#     signal mask of the children and the starts per second. Its C child
#     is child/child.c.
#   - qnx/tests/facts/nofile-go: the RLIMIT_NOFILE limits that children
#     get on the posix_spawn path and the fork path, with the child
#     nofile.c. It runs once as started and once after "ulimit -S -n 500".
#   - qnx/tests/firstcalls: the first C library calls of a process, made
#     by four threads at the same moment, 300 new processes for each kind
#     of call.
#   - qnx/tests/facts/cpucount-go: runtime.NumCPU() and GOMAXPROCS of a
#     program started with "on -C", with the helper readmask/readmask.c,
#     which reads the runmask the way the runtime does.
#   - qnx/tests/threadprio: the policy and priority of the threads that
#     the runtime creates while one of its threads runs at the priority of
#     a client started with "on -p 30". It is a module that uses
#     qnx/neutrino. cprio.c in its directory shows the same for C threads.
#   - qnx/tests/armrefuse: a Read that waits first on a descriptor whose
#     server refuses the arm while input is there. It is a module that
#     uses qnx/neutrino, built with cgo and the GCC driver of the SDP.
#   - qnx/tests/selfserve: os.NewFile with GOMAXPROCS=1 on a descriptor
#     that a goroutine of the same process serves. Built like armrefuse.
#
# A fact that needs several files is a directory qnx/tests/facts/NAME/
# with a build.sh. Such files are objects, shared libraries or custom start
# code. The script calls "build.sh CC OUTDIR", with CC the GCC driver of
# the SDP for $QNX_ARCH (ntox86_64-gcc, ntoaarch64-gcc). build.sh writes
# its programs and libraries into OUTDIR, without subdirectories, and the
# commands into OUTDIR/run, one per line. OUTDIR is copied to a scratch
# directory on the target. Each command runs there with LD_LIBRARY_PATH set
# to that directory, and the directory is then removed.
#
# A NAME fails when one of its runs exits with a status other than 0.
# A NAME whose build fails also fails, and its log then holds the header and
# the build output.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
qnx_sdp_env
src=$QNX8GO_ROOT/qnx/tests/facts
ev=$QNX8GO_ROOT/evidence/$QNX_ARCH/facts
mkdir -p "$ev"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

case "$QNX_ARCH" in
	x86_64)    variant=gcc_ntox86_64; goarch=amd64; cc=ntox86_64-gcc ;;
	aarch64le) variant=gcc_ntoaarch64le; goarch=arm64; cc=ntoaarch64-gcc ;;
esac

if [ $# -eq 0 ]; then
	set -- $(cd "$src" && ls *.c */build.sh | sed 's/\.c$//; s#/build\.sh$##') spawnsem memreturn rootswap-go eintrnet spawn-eintr-go nofile-go firstcalls threadprio armrefuse selfserve cpucount-go
fi

# gofact NAME CFILE...: build the Go program qnx/tests/facts/NAME as
# $tmp/NAME/NAME, and each C file into $tmp/NAME/ under its name without
# .c. Copy them to a scratch directory on the target, run there each
# command of $cmds, one per line, and write the log of NAME. If a build
# fails, it writes the log with build_failed and returns 1.
gofact() {
	local name=$1 out=$tmp/$1 f cmd rdir
	shift
	mkdir -p "$out"
	for f in "$@"; do
		qcc -V"$variant" -o "$out/$(basename "$f" .c)" "$src/$f" 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/facts/$name/, $*"; return 1; }
	done
	(cd "$src/$name" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 GO111MODULE=off \
		"$QNX8GO_GOROOT/bin/go" build -trimpath -o "$out/$name" .) 2>&1 | tee -a "$tmp/build.out" >&2 ||
		{ build_failed "$name" "qnx/tests/facts/$name/, $*"; return 1; }
	rdir=/data/tmp/qnx8go-facts.$name.$$
	qnx_ssh "mkdir -p $rdir" || return 1
	for f in "$out"/*; do
		qnx_ssh "cat > $rdir/$(basename "$f") && chmod +x $rdir/$(basename "$f")" < "$f"
	done
	{
		header "$name" "qnx/tests/facts/$name/, $*"
		echo "# checkout: $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)"
		while read -r cmd; do
			echo "\$ $cmd"
			qnx_ssh "cd $rdir && $cmd" < /dev/null 2>&1
			echo "exit status: $?"
		done <<<"$cmds"
	} > "$log"
	qnx_ssh "rm -rf $rdir" || true
}

header() {
	echo "# $1 on QNX ($QNX_ARCH), generated by scripts/facts-check.sh"
	echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo "# target: $(qnx_ssh uname -a)"
	qnx8go_target_header
	echo "# source: $2"
}

# build_failed NAME SOURCE: the build of NAME failed. Replace its log with
# the header and the build output that $tmp/build.out holds, so that no log
# of an earlier run is left. NAME counts as failed.
build_failed() {
	{
		header "$1" "$2"
		cat "$tmp/build.out"
		echo "# build failed"
	} > "$log"
	qnx8go_scrub "$log"
	rc=1
	echo "== $1 (build failed)"
}

# Each build command sends its output to stderr and also appends it to
# $tmp/build.out, which build_failed reads.
rc=0
for name in "$@"; do
	log=$ev/$name.txt
	: > "$tmp/build.out"
	if [ "$name" = spawnsem ]; then
		d=$QNX8GO_ROOT/qnx/tests/spawnsem
		qcc -V"$variant" -o "$tmp/report" "$d/report.c" 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/spawnsem/{main.go,report.c}"; continue; }
		(cd "$d" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 GO111MODULE=off \
			"$QNX8GO_GOROOT/bin/go" build -trimpath -o "$tmp/spawnsem" main.go) 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/spawnsem/{main.go,report.c}"; continue; }
		rdir=/data/var/tmp/facts.$$
		for f in report spawnsem; do
			qnx_ssh "mkdir -p $rdir && cat > $rdir/$f && chmod +x $rdir/$f" < "$tmp/$f"
		done
		{
			header "$name" "qnx/tests/spawnsem/{main.go,report.c}"
			echo "# checkout: $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)"
			echo "\$ ./report block ./spawnsem ./report"
			qnx_ssh "cd $rdir && ./report block ./spawnsem ./report" 2>&1
			echo "exit status: $?"
		} > "$log"
		qnx_ssh "rm -rf $rdir" || true
	elif [ "$name" = memreturn ]; then
		d=$QNX8GO_ROOT/qnx/tests/memreturn
		(cd "$d" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 GO111MODULE=off \
			"$QNX8GO_GOROOT/bin/go" build -trimpath -o "$tmp/memreturn" main.go) 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/memreturn/main.go"; continue; }
		{
			header "$name" "qnx/tests/memreturn/main.go"
			echo "# checkout: $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)"
			echo "\$ ./memreturn"
			"$here/qnx-run.sh" "$tmp/memreturn" 2>&1
			echo "exit status: $?"
		} > "$log"
	elif [ "$name" = firstcalls ]; then
		d=$QNX8GO_ROOT/qnx/tests/firstcalls
		(cd "$d" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 GO111MODULE=off \
			"$QNX8GO_GOROOT/bin/go" build -trimpath -o "$tmp/firstcalls" main.go) 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/firstcalls/main.go"; continue; }
		{
			header "$name" "qnx/tests/firstcalls/main.go"
			echo "# checkout: $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)"
			echo "\$ ./firstcalls loop 300 4"
			"$here/qnx-run.sh" "$tmp/firstcalls" loop 300 4 2>&1
			echo "exit status: $?"
		} > "$log"
	elif [ "$name" = rootswap-go ]; then
		d=$QNX8GO_ROOT/qnx/tests/rootswap
		(cd "$d" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 GO111MODULE=off \
			"$QNX8GO_GOROOT/bin/go" build -trimpath -o "$tmp/rootswap-go" main.go) 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/rootswap/main.go"; continue; }
		{
			header "$name" "qnx/tests/rootswap/main.go"
			echo "# checkout: $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)"
			echo "\$ ./rootswap-go 30"
			"$here/qnx-run.sh" "$tmp/rootswap-go" 30 2>&1
			echo "exit status: $?"
		} > "$log"
	elif [ "$name" = eintrnet ]; then
		# golang.org/x/sys has no qnx support upstream, so build in a
		# workspace that replaces it with the patched checkout.
		d=$QNX8GO_ROOT/qnx/tests/eintrnet
		xsys=$QNX8GO_WORK/x-sys
		cat >"$tmp/go.work" <<EOF
go $("$QNX8GO_GOROOT/bin/go" env GOVERSION | sed 's/^go//')

use $d

replace golang.org/x/sys => $xsys
EOF
		(cd "$d" && GOWORK=$tmp/go.work GOTOOLCHAIN=local GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 \
			"$QNX8GO_GOROOT/bin/go" build -trimpath -o "$tmp/eintrnet" .) 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/eintrnet/main.go"; continue; }
		{
			header "$name" "qnx/tests/eintrnet/main.go"
			echo "# checkout: $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)"
			echo "# golang.org/x/sys: $(cd "$xsys" && git describe --tags --always) at $(cd "$xsys" && git rev-parse --short HEAD)"
			for args in 60 "-signals 60"; do
				echo "\$ ./eintrnet $args"
				# shellcheck disable=SC2086 # the arguments are split on purpose
				"$here/qnx-run.sh" "$tmp/eintrnet" $args 2>&1
				echo "exit status: $?"
			done
		} > "$log"
	elif [ "$name" = spawn-eintr-go ]; then
		# The mask that a child of os/exec starts with must be the one
		# the program started with. The reference is what the child
		# itself reports when it is started the same way. SIGTERM is a
		# signal the runtime unblocks, so the children of a program
		# started with SIGTERM blocked must start without it.
		cmds='./spawn-eintr-go mask ./child $(./child mask)
./child exec-blocked ./spawn-eintr-go mask ./child $(./child exec-blocked ./child mask)
./child exec-blocked-term ./spawn-eintr-go mask ./child $(./child mask)
./spawn-eintr-go stall ./child 20 -1 1000 1000@1'
		gofact "$name" spawn-eintr-go/child/child.c || { rc=1; continue; }
	elif [ "$name" = threadprio ]; then
		d=$QNX8GO_ROOT/qnx/tests/threadprio
		qcc -V"$variant" -Wall -Wextra -Werror -o "$tmp/cprio" "$d/cprio.c" 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/threadprio/{main.go,cprio.c}"; continue; }
		(cd "$d" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS= \
			"$QNX8GO_GOROOT/bin/go" build -trimpath -o "$tmp/threadprio" .) 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/threadprio/{main.go,cprio.c}"; continue; }
		rdir=/data/tmp/qnx8go-facts.$name.$$
		qnx_ssh "mkdir -p $rdir" || { rc=1; continue; }
		for f in cprio threadprio; do
			qnx_ssh "cat > $rdir/$f && chmod +x $rdir/$f" < "$tmp/$f"
		done
		{
			header "$name" "qnx/tests/threadprio/{main.go,cprio.c}"
			echo "# checkout: $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)"
			for f in cprio threadprio; do
				echo "\$ ./$f 30"
				qnx_ssh "cd $rdir && ./$f 30" < /dev/null 2>&1
				echo "exit status: $?"
			done
		} > "$log"
		qnx_ssh "rm -rf $rdir" || true
	elif [ "$name" = armrefuse ] || [ "$name" = selfserve ]; then
		d=$QNX8GO_ROOT/qnx/tests/$name
		(cd "$d" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc GOTOOLCHAIN=local GOFLAGS= \
			"$QNX8GO_GOROOT/bin/go" build -trimpath -o "$tmp/$name" .) 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/$name/main.go"; continue; }
		{
			header "$name" "qnx/tests/$name/main.go"
			echo "# checkout: $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)"
			echo "\$ ./$name"
			"$here/qnx-run.sh" "$tmp/$name" 2>&1
			echo "exit status: $?"
		} > "$log"
	elif [ "$name" = cpucount-go ]; then
		cmds='./readmask
on -C 0 ./readmask
./cpucount-go
on -C 0 ./cpucount-go 1
on -C 1 ./cpucount-go 1'
		gofact "$name" cpucount-go/readmask/readmask.c || { rc=1; continue; }
	elif [ "$name" = nofile-go ]; then
		cmds='./nofile-go ./nofile 50
ulimit -S -n 500 && ./nofile-go -soft 500 ./nofile 50'
		gofact "$name" nofile.c || { rc=1; continue; }
	elif [ -d "$src/$name" ]; then
		out=$tmp/$name
		mkdir -p "$out"
		bash "$src/$name/build.sh" "$cc" "$out" 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/facts/$name/"; continue; }
		rdir=/data/tmp/qnx8go-facts.$name.$$
		qnx_ssh "mkdir -p $rdir" || { rc=1; continue; }
		for f in "$out"/*; do
			[ "$(basename "$f")" = run ] && continue
			qnx_ssh "cat > $rdir/$(basename "$f") && chmod +x $rdir/$(basename "$f")" < "$f"
		done
		{
			header "$name" "qnx/tests/facts/$name/"
			echo "# each command runs in the directory it was copied to, with LD_LIBRARY_PATH set to that directory"
			while read -r cmd; do
				echo "\$ $cmd"
				qnx_ssh "cd $rdir && LD_LIBRARY_PATH=$rdir $cmd" < /dev/null 2>&1
				echo "exit status: $?"
			done < "$out/run"
		} > "$log"
		qnx_ssh "rm -rf $rdir" || true
	else
		qcc -V"$variant" -o "$tmp/$name" "$src/$name.c" -lsocket 2>&1 | tee -a "$tmp/build.out" >&2 ||
			{ build_failed "$name" "qnx/tests/facts/$name.c"; continue; }
		# dnsintr takes a name server that does not answer and a name. The
		# address is from the documentation range 192.0.2.0/24.
		args=""
		[ "$name" != dnsintr ] || args="-s 192.0.2.1 qnx8go-dnsintr.example.com"
		{
			header "$name" "qnx/tests/facts/$name.c"
			echo "\$ ./$name${args:+ $args}"
			"$here/qnx-run.sh" "$tmp/$name" $args 2>&1
			echo "exit status: $?"
		} > "$log"
	fi
	qnx8go_scrub "$log"
	# Every run of NAME must have exited with status 0.
	if ! grep -q '^exit status: 0$' "$log" || grep -q '^exit status: [^0]' "$log"; then
		rc=1
	fi
	echo "== $name ($(grep '^exit status: ' "$log" | paste -sd ';' - | sed 's/;/; /g'))"
	grep -v '^#' "$log" | grep -v '^exit status' | sed 's/^/   /'
done
exit $rc
