#!/usr/bin/env bash
# Go code as a library of C programs on the target: -buildmode=c-archive
# and -buildmode=c-shared.
# Usage: scripts/cbuildmode-check.sh > FILE
# Environment: QNX_ARCH, QNX_SDP, QNX8GO_WORK (see lib.sh)
#   CBM_TARGET_DIR  where the scratch directory is made on the target
#                   (default /data/tmp)
#   CBM_RUNS        runs of each program (default 3)
#   CBM_RUN_TIMEOUT time limit of one run of a program in seconds (default
#                   300 on x86_64, 3000 on the emulated aarch64le). A run
#                   that reaches it is killed on the target with slay and
#                   counts as failed.
#
# The script builds the Go package qnx/tests/cgo/carchive/golib for
# $QNX_ARCH with -buildmode=c-archive. The build uses GOOS=qnx,
# CGO_ENABLED=1, $QNX8GO_GOROOT/bin/go, the GCC driver of the SDP as CC and
# its ar as AR. It writes libgolib.a and the header libgolib.h. The C
# programs of qnx/tests/cgo/carchive are then compiled and linked with the
# archive by the drivers of the SDP (ntox86_64-gcc and ntox86_64-g++, or
# ntoaarch64-gcc and ntoaarch64-g++), with -lsocket because the library
# uses package net. The script copies the programs to a scratch directory
# on the target and runs each of them CBM_RUNS times. It prints each
# command with its output and exit status. The programs:
#
#   carchive-main     calls with the usual C types, strings, a callback
#                     from Go into C, a TCP round trip inside the library,
#                     os.Args and the environment as Go sees them
#   carchive-main-nopie  the same program linked with -no-pie
#   carchive-threads  C threads that call Go at the same time while the
#                     Go side allocates and collects garbage
#   carchive-signals  signal handlers of C beside the Go runtime: handlers
#                     installed before and after the runtime started, a
#                     signal on a thread that runs Go code, faults in C
#                     and in Go code, SIGPROF and the preemption signal
#   carchive-panic    a panic in an exported Go function. The program must
#                     print the panic and end with SIGABRT, as a Go
#                     library does on other systems.
#   carchive-cxx      a C++ program, with threads and an exception
#
# Every program except carchive-panic checks itself and exits non-zero on
# any mismatch. A program passes when every run ended with the expected
# status.
#
# The same package is then built with -buildmode=c-shared into
# libgolib.so, and programs are linked with -L. -lgolib. They run on the
# target with LD_LIBRARY_PATH set to the scratch directory:
#
#   cshared-main, cshared-threads, cshared-panic, cshared-cxx
#                     the sources of the carchive programs
#   cshared-signals   qnx/tests/cgo/cshared/signals.c. The runtime of a
#                     shared library starts before any code of the
#                     program, so the program installs its handlers later
#                     and leaves the synchronous signals to Go.
#   cshared-dlopen    qnx/tests/cgo/cshared/dlopen.c loads the library
#                     with dlopen, which cannot work. On x86_64 the loader
#                     refuses the library and the program exits 0. On
#                     aarch64le the Go runtime prints a message and ends
#                     the program with status 2.
#
# Then, on the host, the script checks:
#   - the members of the archive and the init array of the Go object,
#     which holds the function that starts the runtime
#   - the ELF type and the NEEDED libraries of the programs
#   - the shared library: ELF type, NEEDED libraries, no text relocations,
#     the relocations for thread-local storage, the exported functions
#   - that the build modes shared and plugin are refused for qnx. The
#     toolchain prints its "not supported on qnx/ARCH" message.
#
# The script ends with a count of passed and failed steps and the line
# "# result: PASS" or "# result: FAIL". It exits non-zero if any step
# failed. On exit the scratch directory on the target is removed.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
qnx_sdp_env

case "$QNX_ARCH" in
	x86_64)    goarch=amd64; nto=ntox86_64; rlimit=300 ;;
	aarch64le) goarch=arm64; nto=ntoaarch64; rlimit=3000 ;;
esac
rlimit=${CBM_RUN_TIMEOUT:-$rlimit}
case "$rlimit" in ''|*[!0-9]*|0) echo "CBM_RUN_TIMEOUT must be a positive integer" >&2; exit 2 ;; esac
cc=$nto-gcc
cxx=$nto-g++
ar=$nto-ar
readelf=$nto-readelf
go=$QNX8GO_GOROOT/bin/go
src=$QNX8GO_ROOT/qnx/tests/cgo/carchive
ssrc=$QNX8GO_ROOT/qnx/tests/cgo/cshared
tmp=$(mktemp -d)
rdir=${CBM_TARGET_DIR:-/data/tmp}/cbuildmode.$$
progs="carchive-main carchive-main-nopie carchive-threads carchive-signals carchive-panic carchive-cxx"
progs="$progs cshared-main cshared-threads cshared-signals cshared-panic cshared-cxx cshared-dlopen"
runs=${CBM_RUNS:-3}
case "$runs" in ''|*[!0-9]*|0) echo "CBM_RUNS must be a positive integer" >&2; exit 2 ;; esac
pass=0
fail=0

cleanup() {
	qnx_ssh "slay -f -Q -s KILL $progs >/dev/null 2>&1; rm -rf $rdir" || true
	rm -rf "$tmp"
}
trap cleanup EXIT

# The repository may be under the home directory of the host account or,
# on WSL, under the Windows one (/mnt/c/Users/NAME). Neither name goes into
# the output.
scrub() { sed "s#$QNX8GO_ROOT/#\$QNX8GO_ROOT/#g; s#$HOME/#/home/user/#g; s#$tmp/#\$tmp/#g; s#$tmp#\$tmp#g"; }

ok() {
	echo "# ok: $1"
	pass=$((pass + 1))
}

bad() {
	echo "# FAIL: $1"
	fail=$((fail + 1))
}

# step WANT CMD: run CMD in the scratch directory on the target $runs
# times, print it, its output and its exit status each time, and count it
# once. It passes if every run exited with status WANT. The output of run
# I is left in $tmp/out.I.
step() {
	local want=$1 i rc nfail=0 prog
	shift
	# The name of the program, for slay, is the word of the command that
	# starts with ./. The command may begin with environment assignments.
	prog=$(printf '%s\n' "$1" | tr ' ' '\n' | sed -n 's#^\./##p' | head -1)
	nruns=$runs
	for i in $(seq 1 "$runs"); do
		echo
		echo "\$ $1    # run $i of $runs"
		rc=0
		timeout -k 30 "$rlimit" bash -c '. "$1/lib.sh"; qnx_ssh "$2"' _ "$here" "cd $rdir && $1" \
			</dev/null >"$tmp/out.$i" 2>&1 || rc=$?
		scrub <"$tmp/out.$i"
		if [ "$rc" -eq 124 ] || [ "$rc" -eq 137 ]; then
			echo "(timed out after ${rlimit}s, $prog killed on the target)"
			qnx_ssh "slay -f -Q -s KILL $prog" </dev/null >/dev/null 2>&1 || true
		fi
		echo "exit status: $rc"
		[ "$rc" -eq "$want" ] || nfail=$((nfail + 1))
	done
	if [ "$nfail" -eq 0 ]; then
		ok "$1: $runs of $runs runs exited with status $want"
	else
		bad "$1: $nfail of $runs runs exited with a status other than $want"
	fi
}

# expect PATTERN WHAT: the output of every run of the last step matches
# PATTERN (grep -E).
expect() {
	local i n=0
	for i in $(seq 1 "$nruns"); do
		grep -Eq -- "$1" "$tmp/out.$i" || n=$((n + 1))
	done
	if [ "$n" -eq 0 ]; then ok "$2 (each of $nruns runs)"; else bad "$2: the output of $n of $nruns runs does not match /$1/"; fi
}

# absent PATTERN WHAT: the output of no run of the last step matches
# PATTERN (grep -E).
absent() {
	local i n=0
	for i in $(seq 1 "$nruns"); do
		! grep -Eq -- "$1" "$tmp/out.$i" || n=$((n + 1))
	done
	if [ "$n" -eq 0 ]; then ok "$2 (each of $nruns runs)"; else bad "$2: the output of $n of $nruns runs matches /$1/"; fi
}

# link DRIVER NAME ARGS...: compile and link the program carchive-NAME in
# $tmp with the archive. -z noexecstack is given because the start files
# of the SDP for x86_64 have no .note.GNU-stack section
# (qnx/tests/facts/cgo-execstack).
link() {
	local driver=$1 name=$2
	shift 2
	echo "\$ $driver -O2 -Wall -Wl,-z,noexecstack -I. -o carchive-$name $* libgolib.a -lsocket"
	if (cd "$tmp" && for f in "$@"; do case "$f" in -*) ;; *) cp "$src/$f" . ;; esac; done &&
		"$driver" -O2 -Wall -Wl,-z,noexecstack -I. -o "carchive-$name" "$@" libgolib.a -lsocket) >"$tmp/build.out" 2>&1; then
		scrub <"$tmp/build.out"
		pass=$((pass + 1))
	else
		scrub <"$tmp/build.out"
		bad "build of carchive-$name"
	fi
}

# linkshared DRIVER NAME FILE [LIBS]: compile and link the program
# cshared-NAME in $tmp from FILE, a path under qnx/tests/cgo. LIBS is
# "-L. -lgolib" for the programs that link the shared library.
linkshared() {
	local driver=$1 name=$2 file=$3
	shift 3
	echo "\$ $driver -O2 -Wall -Wl,-z,noexecstack -I. -o cshared-$name $(basename "$file") $*"
	if (cd "$tmp" && cp "$QNX8GO_ROOT/qnx/tests/cgo/$file" . &&
		"$driver" -O2 -Wall -Wl,-z,noexecstack -I. -o "cshared-$name" "$(basename "$file")" "$@") >"$tmp/build.out" 2>&1; then
		scrub <"$tmp/build.out"
		pass=$((pass + 1))
	else
		scrub <"$tmp/build.out"
		bad "build of cshared-$name"
	fi
}

echo "# Go libraries in C programs on QNX (qnx/$QNX_ARCH), generated by scripts/cbuildmode-check.sh"
echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "# upstream: $(upstream_get tag) ($(upstream_get commit))"
echo "# toolchain: $("$go" version), checkout at $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)$( [ -z "$(cd "$QNX8GO_GOROOT" && git status --porcelain --untracked-files=no)" ] || echo ' (dirty)')"
echo "# C compiler: $($cc --version | head -1)"
echo "# C++ compiler: $($cxx --version | head -1)"
echo "# target: $(qnx_ssh uname -a)"
qnx8go_target_header
echo "# source: qnx/tests/cgo/carchive, qnx/tests/cgo/cshared"

echo
echo "# -buildmode=c-archive: build (host)"
echo "\$ cd qnx/tests/cgo/carchive && GO111MODULE=off GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc AR=$ar go build -trimpath -buildmode=c-archive -o libgolib.a ./golib"
mkdir -p "$tmp/link"
if (cd "$src" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc AR=$ar GO111MODULE=off GOFLAGS= \
	"$go" build -trimpath -buildmode=c-archive "-ldflags=-tmpdir=$tmp/link" -o "$tmp/libgolib.a" ./golib) >"$tmp/build.out" 2>&1; then
	scrub <"$tmp/build.out"
	pass=$((pass + 1))
else
	scrub <"$tmp/build.out"
	bad "build of libgolib.a"
fi
if [ -f "$tmp/libgolib.a" ] && [ -f "$tmp/libgolib.h" ]; then
	ok "the build wrote libgolib.a ($(stat -c %s "$tmp/libgolib.a") bytes) and libgolib.h, with $(grep -c '^extern .* Go[A-Za-z0-9]*(' "$tmp/libgolib.h") exported functions"
else
	bad "libgolib.a or libgolib.h is missing"
fi
link "$cc" main main.c
link "$cc" main-nopie -no-pie main.c
link "$cc" threads threads.c
link "$cc" signals signals.c
link "$cc" panic panic.c
link "$cxx" cxx cxx.cc

echo
echo "# -buildmode=c-shared: build (host)"
echo "\$ cd qnx/tests/cgo/carchive && GO111MODULE=off GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc go build -trimpath -buildmode=c-shared -o libgolib.so ./golib"
mkdir -p "$tmp/shared"
if (cd "$src" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc AR=$ar GO111MODULE=off GOFLAGS= \
	"$go" build -trimpath -buildmode=c-shared -o "$tmp/shared/libgolib.so" ./golib) >"$tmp/build.out" 2>&1; then
	scrub <"$tmp/build.out"
	pass=$((pass + 1))
else
	scrub <"$tmp/build.out"
	bad "build of libgolib.so"
fi
if [ -f "$tmp/shared/libgolib.so" ] && [ -f "$tmp/shared/libgolib.h" ]; then
	cp "$tmp/shared/libgolib.so" "$tmp/libgolib.so"
	if cmp -s "$tmp/shared/libgolib.h" "$tmp/libgolib.h"; then same="the same header as for the archive"; else same="A HEADER THAT DIFFERS from the one of the archive"; fi
	ok "the build wrote libgolib.so ($(stat -c %s "$tmp/libgolib.so") bytes) and libgolib.h, $same"
else
	bad "libgolib.so or libgolib.h is missing"
fi
linkshared "$cc" main carchive/main.c -L. -lgolib
linkshared "$cc" threads carchive/threads.c -L. -lgolib
linkshared "$cc" signals cshared/signals.c -L. -lgolib
linkshared "$cc" panic carchive/panic.c -L. -lgolib
linkshared "$cxx" cxx carchive/cxx.cc -L. -lgolib
linkshared "$cc" dlopen cshared/dlopen.c
for p in $progs; do
	[ -f "$tmp/$p" ] || continue
	echo "#   $p: $(file -b "$tmp/$p" | cut -d, -f1-2)"
done

qnx_ssh "mkdir -p $rdir"
for p in $progs libgolib.so; do
	[ -f "$tmp/$p" ] || continue
	qnx_ssh "cat > $rdir/$p && chmod +x $rdir/$p" <"$tmp/$p"
done

echo
echo "# -buildmode=c-archive: on the target"
step 0 "QNX8GO_CBM='set at the start' ./carchive-main one 'two words' three"
expect "^os.Args as Go sees it: \[./carchive-main\] \[one\] \[two words\] \[three\]$" "Go sees the arguments of the program"
expect "^QNX8GO_CBM as C sees it: set at the start, as Go sees it: set at the start$" "Go sees the environment variable"
step 0 "QNX8GO_CBM=again ./carchive-main-nopie"
step 0 "./carchive-threads"
step 0 "./carchive-signals"
# A library does not exit with status 2 on a panic as a Go program does.
# It ends with SIGABRT, as on other systems, and the shell reports that as
# status 134. "ulimit -c 0" keeps the dumper from writing a core file.
step 134 "ulimit -c 0; ./carchive-panic"
expect "^panic: panic in an exported Go function$" "the panic is printed"
expect "^main\.GoPanic\(" "the stack of the goroutine is printed"
absent "FAIL" "GoPanic did not return"
step 0 "./carchive-cxx"

echo
echo "# -buildmode=c-shared: on the target"
step 0 "LD_LIBRARY_PATH=. QNX8GO_CBM='set at the start' ./cshared-main one 'two words' three"
expect "^os.Args as Go sees it: \[./cshared-main\] \[one\] \[two words\] \[three\]$" "Go sees the arguments of the program"
expect "^QNX8GO_CBM as C sees it: set at the start, as Go sees it: set at the start$" "Go sees the environment variable"
step 0 "LD_LIBRARY_PATH=. ./cshared-threads"
step 0 "LD_LIBRARY_PATH=. ./cshared-signals"
step 134 "ulimit -c 0; LD_LIBRARY_PATH=. ./cshared-panic"
expect "^panic: panic in an exported Go function$" "the panic is printed"
expect "^main\.GoPanic\(" "the stack of the goroutine is printed"
absent "FAIL" "GoPanic did not return"
step 0 "LD_LIBRARY_PATH=. ./cshared-cxx"
# A Go shared library cannot be loaded with dlopen (see dlopen.c).
case "$QNX_ARCH" in
	x86_64)
		step 0 "./cshared-dlopen ./libgolib.so"
		expect "^dlopen returned NULL: " "the loader refuses the library in dlopen"
		;;
	aarch64le)
		step 2 "./cshared-dlopen ./libgolib.so"
		expect "^runtime: a Go library on qnx must be linked to the program, it cannot be loaded with dlopen$" "the Go runtime says that the library cannot be loaded with dlopen"
		;;
esac
absent "dlopen returned a handle" "dlopen gave no handle"

echo
echo "# the archive and the programs (host)"
cd "$tmp"
echo "\$ $ar t libgolib.a"
$ar t libgolib.a | tr '\n' ' '
echo
if $ar t libgolib.a | grep -qx 'go.o'; then ok "the archive holds go.o, the Go code as one object, beside the objects of the C code"; else bad "no go.o in the archive"; fi
echo "\$ $readelf -rW go.o (relocations of .init_array)"
$readelf -rW link/go.o | awk '/^Relocation section/ {p = ($3 ~ /init_array/)} p && NF' | sed 's/^ *//'
if $readelf -rW link/go.o | awk '/^Relocation section/ {p = ($3 ~ /init_array/)} p' | grep -q "_rt0_${goarch}_qnx_lib"; then
	ok "the init array of go.o holds _rt0_${goarch}_qnx_lib, which starts the Go runtime before main"
else
	bad "the init array of go.o does not hold _rt0_${goarch}_qnx_lib"
fi
if $readelf -hW carchive-main | grep -q 'Type:.*DYN'; then ok "carchive-main has the ELF type DYN: the driver links a position-independent executable by default"; else bad "carchive-main does not have the ELF type DYN"; fi
if $readelf -hW carchive-main-nopie | grep -q 'Type:.*EXEC'; then ok "carchive-main-nopie has the ELF type EXEC"; else bad "carchive-main-nopie does not have the ELF type EXEC"; fi
for p in carchive-main carchive-cxx; do
	echo "\$ $readelf -dW $p | grep NEEDED"
	$readelf -dW $p | grep NEEDED | sed 's/^ *//' || true
done
needed() { $readelf -dW "$1" | sed -n 's/.*Shared library: \[\(.*\)\]/\1/p' | tr '\n' ' '; }
case "$(needed carchive-main)" in
	*libsocket.so.4*libc.so.6*|*libc.so.6*libsocket.so.4*) ok "carchive-main needs libsocket.so.4 and libc.so.6" ;;
	*) bad "carchive-main needs $(needed carchive-main)" ;;
esac
if $readelf -lW carchive-main | grep 'GNU_STACK' | grep -q ' RW  '; then ok "PT_GNU_STACK of carchive-main is RW"; else bad "PT_GNU_STACK of carchive-main is not RW"; fi

echo
echo "# the shared library and its programs (host)"
if $readelf -hW libgolib.so | grep -q 'Type:.*DYN'; then ok "libgolib.so has the ELF type DYN"; else bad "libgolib.so does not have the ELF type DYN"; fi
echo "\$ $readelf -dW libgolib.so | grep -E 'NEEDED|FLAGS|TEXTREL|INIT_ARRAY'"
$readelf -dW libgolib.so | grep -E 'NEEDED|FLAGS|TEXTREL|INIT_ARRAY' | sed 's/^ *//' || true
case "$(needed libgolib.so)" in
	*libsocket.so.4*libc.so.6*|*libc.so.6*libsocket.so.4*) ok "libgolib.so needs libsocket.so.4 and libc.so.6" ;;
	*) bad "libgolib.so needs $(needed libgolib.so)" ;;
esac
if $readelf -dW libgolib.so | grep -q TEXTREL; then bad "libgolib.so has text relocations"; else ok "libgolib.so has no text relocations"; fi
if $readelf -dW libgolib.so | grep -q 'INIT_ARRAY'; then ok "libgolib.so has an init array, which holds the function that starts the Go runtime"; else bad "libgolib.so has no init array"; fi
echo "\$ $readelf -rW libgolib.so | grep -E 'TPOFF|TLS'"
tlsrels=$($readelf -rW libgolib.so | grep -E 'TPOFF|TLS' | sed 's/^ *//' || true)
echo "$tlsrels"
# The Go code reaches g with the initial-exec access, which is one
# relocation with an offset in the static storage of the thread. On arm64
# runtime/cgo has a second one, for the variable that tells a library
# loaded with dlopen. The thread-local variable of the C code of golib is
# reached through the dynamic access.
case "$goarch" in amd64) tlsrel=R_X86_64_TPOFF64; nwant=1 ;; arm64) tlsrel=R_AARCH64_TLS_TPREL64; nwant=2 ;; esac
n=$(printf '%s\n' "$tlsrels" | grep -c "$tlsrel" || true)
if [ "$n" -eq "$nwant" ]; then
	ok "libgolib.so has $n $tlsrel relocation(s): offsets in the static storage of the thread, as the access to g needs"
else
	bad "libgolib.so has $n $tlsrel relocations, want $nwant"
fi
n=$($nto-nm -D --defined-only libgolib.so | grep -c ' T Go[A-Za-z0-9]*$' || true)
want=$(grep -c '^extern .* Go[A-Za-z0-9]*(' libgolib.h)
if [ "$n" -eq "$want" ]; then ok "libgolib.so exports the $n functions of libgolib.h"; else bad "libgolib.so exports $n Go functions, libgolib.h declares $want"; fi
echo "\$ $readelf -dW cshared-main | grep NEEDED"
$readelf -dW cshared-main | grep NEEDED | sed 's/^ *//' || true
case "$(needed cshared-main)" in
	*libgolib.so*) ok "cshared-main needs libgolib.so" ;;
	*) bad "cshared-main needs $(needed cshared-main)" ;;
esac
case "$(needed cshared-dlopen)" in
	*libgolib.so*) bad "cshared-dlopen needs libgolib.so" ;;
	*) ok "cshared-dlopen does not link libgolib.so" ;;
esac

echo
echo "# the build modes plugin and shared are refused for qnx with a message"
# refused NAME WANT DIR CMD...: run CMD in DIR on the host. It must fail,
# print exactly the line WANT and write nothing into $tmp/mode.
refused() {
	local name=$1 want=$2 dir=$3 rc=0
	shift 3
	rm -rf "$tmp/mode"
	mkdir -p "$tmp/mode"
	(cd "$dir" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc GO111MODULE=off GOFLAGS= "$@") >"$tmp/out" 2>&1 || rc=$?
	scrub <"$tmp/out"
	echo "exit status: $rc"
	if [ "$rc" -ne 0 ] && grep -qxF -- "$want" "$tmp/out" && [ -z "$(ls -A "$tmp/mode")" ]; then
		ok "$name: refused with \"$want\", nothing written"
	else
		bad "$name: not refused with \"$want\" (exit status $rc)"
	fi
}
for mode in plugin; do
	echo "\$ cd qnx/tests/cgo/carchive/golib && GO111MODULE=off GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc go build -buildmode=$mode -o \$tmp/mode/golib-$mode ."
	refused "-buildmode=$mode" "-buildmode=$mode not supported on qnx/$goarch" "$src/golib" "$go" build -buildmode=$mode -o "$tmp/mode/golib-$mode" .
done
echo "\$ GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc go install -buildmode=shared -pkgdir \$tmp/mode std"
refused "-buildmode=shared" "-buildmode=shared not supported on qnx/$goarch" "$QNX8GO_GOROOT/src" "$go" install -buildmode=shared -pkgdir "$tmp/mode" std

echo
echo "# $pass passed, $fail failed"
if [ "$fail" -eq 0 ]; then
	echo "# result: PASS"
else
	echo "# result: FAIL"
	exit 1
fi
