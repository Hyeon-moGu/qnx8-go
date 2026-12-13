#!/usr/bin/env bash
# Exec wrapper for tests that run on the host and start programs built for
# qnx. A test of the Go tree that is built for another system starts its
# programs through go_GOOS_GOARCH_exec, which it finds in PATH.
# scripts/cbuildmode-suites.sh puts links with the names go_qnx_amd64_exec
# and go_qnx_arm64_exec to this file there.
# Usage: go_qnx_ARCH_exec PROGRAM [ARGS...]
# Environment:
#   QNX8GO_SSH_PORT, QNX8GO_SSH_KEY  the target, as lib.sh sets them
#   GO_QNX_EXEC_RUNWAIT  qnx/tests/cgo/runwait.c built for the target
#   GO_QNX_EXEC_ENV      names of more variables that go to the program
#
# It copies PROGRAM, and every lib*.so of the current directory and of the
# directory of PROGRAM, to a scratch directory on the target, runs it there
# and ends the way the program ended: with its exit status, or killed by
# the signal that killed it. A signal sent to the wrapper is sent on to the
# program. The variables GODEBUG, GOTRACEBACK, GOMAXPROCS, GOGC and those
# named in GO_QNX_EXEC_ENV go to the program. LD_LIBRARY_PATH is the
# scratch directory.
set -u
port=${QNX8GO_SSH_PORT:?QNX8GO_SSH_PORT is not set}
rw=${GO_QNX_EXEC_RUNWAIT:?GO_QNX_EXEC_RUNWAIT is not set}
key=${QNX8GO_SSH_KEY:-$HOME/.ssh/qnx8go_ed25519}
rssh() {
	ssh -i "$key" -p "$port" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
		-o BatchMode=yes -o LogLevel=ERROR -o ConnectTimeout=10 root@127.0.0.1 "$@"
}

prog=$1
shift
name=$(basename "$prog")
rdir=/data/tmp/cbm-exec.$$.$RANDOM

q() { printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"; }

args=""
for a in "$@"; do args+=" $(q "$a")"; done
envs="LD_LIBRARY_PATH=$rdir"
for v in GODEBUG GOTRACEBACK GOMAXPROCS GOGC ${GO_QNX_EXEC_ENV:-}; do
	if [ -n "${!v+x}" ]; then envs+=" $v=$(q "${!v}")"; fi
done

# One tar stream carries the program, runwait and the libraries.
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
cp "$prog" "$stage/$name"
cp "$rw" "$stage/runwait"
# A shared library is a file named lib* that is an ELF file of type DYN,
# whatever its suffix: cmd/cgo/internal/testcshared names its libraries
# libgo.a. An argument that names such a file is copied too.
isdyn() {
	[ -f "$1" ] && [ "$(head -c 4 "$1" | od -An -tx1 | tr -d ' \n')" = 7f454c46 ] &&
		[ "$(head -c 18 "$1" | tail -c 2 | od -An -tx1 | tr -d ' \n')" = 0300 ]
}
for f in ./lib* "$(dirname "$prog")"/lib* "$@"; do
	if isdyn "$f"; then cp "$f" "$stage/" 2>/dev/null; fi
done
chmod +x "$stage/$name" "$stage/runwait"
if ! tar -C "$stage" -cf - . | rssh "mkdir -p $rdir && cd $rdir && tar -xf -"; then
	echo "$0: cannot copy to the target" >&2
	exit 125
fi

# A library that the program needs by its path on the host, /tmp/DIR/FILE,
# goes to the same path on the target (TestGo2C2Go of testcshared links a
# Go program with -L and -l to a library without a soname). The file and
# its directory are removed after the run.
abslibs=()
while read -r lib; do
	if [[ "$lib" =~ ^/tmp/[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ ]] && [ -f "$lib" ]; then
		if rssh "mkdir -p $(dirname "$lib") && cat > $lib" <"$lib"; then abslibs+=("$lib"); fi
	fi
done < <(readelf -dW "$prog" 2>/dev/null | sed -n 's/.*(NEEDED).*\[\(.*\)\]/\1/p')
rmabs() {
	local lib
	for lib in "${abslibs[@]}"; do
		rssh "rm -f $lib; rmdir $(dirname "$lib")" </dev/null >/dev/null 2>&1
	done
}

# QNX signal numbers by name.
declare -A qnum=([HUP]=1 [INT]=2 [QUIT]=3 [ILL]=4 [TRAP]=5 [ABRT]=6 [FPE]=8 [KILL]=9 [BUS]=10 [SEGV]=11
	[SYS]=12 [PIPE]=13 [ALRM]=14 [TERM]=15 [USR1]=16 [USR2]=17 [CHLD]=18 [WINCH]=20 [URG]=21 [IO]=22
	[VTALRM]=28 [PROF]=29 [XCPU]=30 [XFSZ]=31)
forward() {
	rssh "kill -${qnum[$1]} \$(cat $rdir/status.pid)" </dev/null >/dev/null 2>&1
}
for s in HUP INT QUIT ILL TRAP ABRT FPE BUS SEGV SYS PIPE ALRM TERM USR1 USR2 WINCH URG IO VTALRM PROF XCPU XFSZ; do
	trap "forward $s" "$s"
done

rssh "ulimit -c 0; cd $rdir && $envs ./runwait $rdir/status ./$name$args" &
sshpid=$!
while :; do
	wait "$sshpid"
	rc=$?
	kill -0 "$sshpid" 2>/dev/null || break
done

status=$(rssh "cat $rdir/status 2>/dev/null; rm -rf $rdir" </dev/null)
rmabs
for s in HUP INT QUIT ILL TRAP ABRT FPE BUS SEGV SYS PIPE ALRM TERM USR1 USR2 WINCH URG IO VTALRM PROF XCPU XFSZ; do
	trap - "$s"
done
rm -rf "$stage"
trap - EXIT
case "$status" in
	"exit "*) exit "${status#exit }" ;;
	"signal "*)
		n=${status#signal }
		for s in "${!qnum[@]}"; do
			if [ "${qnum[$s]}" = "$n" ]; then
				# The shell cannot give a signal that was ignored
				# when it started its default action. perl can.
				ulimit -c 0
				exec perl -e '$SIG{$ARGV[0]} = "DEFAULT"; kill $ARGV[0], $$; sleep 1; exit 128 + $ARGV[1]' "$s" "$n"
			fi
		done
		exit $((128 + n))
		;;
	*)
		echo "$0: no status from the target (ssh exit $rc)" >&2
		exit 125
		;;
esac
