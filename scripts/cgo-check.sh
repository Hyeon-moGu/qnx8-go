#!/usr/bin/env bash
# The cgo programs on the target, the first part of the cgo gate.
# Usage: scripts/cgo-check.sh > FILE
#   scripts/gate-cgo.sh runs it into evidence/$QNX_ARCH/cgo/programs.txt.
# Environment: QNX_ARCH, QNX_SDP, QNX8GO_WORK (see lib.sh)
#   CGO_TARGET_DIR  where the scratch directory is made on the target
#                   (default /data/tmp)
#   CGO_RUNS        runs of each program (default 3)
#   CGO_RUN_TIMEOUT time limit of one run of a program in seconds (default
#                   300 on x86_64, 3000 on the emulated aarch64le). A run
#                   that reaches it is killed on the target with slay and
#                   counts as failed.
#
# The script builds each program of qnx/tests/cgo/ with cgo for $QNX_ARCH,
# except eintr, which gate-cgo.sh runs. The build uses GOOS=qnx,
# CGO_ENABLED=1, $QNX8GO_GOROOT/bin/go and the drivers of the SDP as CC and
# CXX. These are ntox86_64-gcc and ntox86_64-g++, or ntoaarch64-gcc and
# ntoaarch64-g++. netcgo is also built with -tags netcgo. The script copies
# the programs to a scratch directory on the target and runs each of them
# CGO_RUNS times. It prints each command with its output and exit status.
# A program passes when every run exited with status 0. The programs:
#
#   cgo-hello     Go calls C, C prints through stdio, C.CString, C.GoString,
#                 C.malloc, C.free
#   cgo-callback  C calls exported Go functions, with allocation and
#                 collections in the callbacks
#   cgo-errno     n, err := C.f() returns the errno of the thread
#   cgo-block     goroutines blocked in C while others run, and threads
#                 started for goroutines in C calls
#   cgo-ctor      the crt1.o start-up. C constructors run before the
#                 initialization of Go. Also argv, the environment and the
#                 auxiliary vector.
#   cgo-tlsvar    C __thread variables next to the runtime's TLS slot for g
#   cgo-netcgo    net (-tags netcgo) and os/user built with cgo
#   cgo-stackbound the stack bounds that runtime/cgo reports for the main
#                 thread, a runtime thread and C threads, from C and from Go
#                 callbacks. The C threads have the default stack, a 1 MB
#                 stack or a stack that the caller provides.
#   cgo-prof      CPU profiling of Go code called by generations of C
#                 threads that reuse the extra Ms. A C thread that holds a
#                 CPU-time timer for itself. No timer is left to exited
#                 threads.
#   cgo-sigthread signals on C threads. Signals that signal.Notify asks
#                 for are sent by pthread_kill and to the process, on
#                 threads in and out of Go. Forwarding to C handlers
#                 installed before and after the runtime started.
#                 Alternate signal stacks around callbacks. SIGSEGV in C
#                 code on Go and C threads.
#   cgo-cxx       a package with a C++ file, compiled and linked by the C++
#                 driver of the SDP. A static constructor, the C++ library,
#                 an exception caught in C++, and a std::mutex used from
#                 several goroutines.
#
# cgo-hello, cgo-callback, cgo-tlsvar, cgo-sigthread and cgo-cxx are also
# built with -buildmode=pie, as NAME-pie, and run the same way. The script
# checks that these files have the ELF type DYN.
#
# Then, on the host, the script checks:
#   - the ELF facts of the cgo executables. These are the ELF type, the
#     interpreter, the NEEDED libraries, BIND_NOW, PT_GNU_STACK and the
#     QNX stack note.
#   - where the C linker put the runtime's TLS slot for g. That is,
#     the relocations against it in go.o and the instructions that use it.
#   - that a cgo program cannot be linked by the internal linker of Go.
#   - that the build modes shared and plugin and -linkshared are refused
#     for qnx. The toolchain prints its "not supported on qnx/ARCH"
#     message and writes nothing. The build modes c-archive and c-shared
#     are checked by scripts/cbuildmode-check.sh.
#   - that "go env CGO_ENABLED" is 0 for a cross build that does not set
#     it.
#   - that "go build std cmd" succeeds with cgo, with GOOS=qnx,
#     CGO_ENABLED=1 and the GCC driver as CC. The commands are written to
#     a temporary directory and discarded.
#
# Every program checks itself and exits non-zero on any mismatch. The
# script ends with a count of passed and failed steps and exits non-zero
# if any step failed. On exit the scratch directory on the target is
# removed.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
qnx_sdp_env

case "$QNX_ARCH" in
	x86_64)    goarch=amd64; nto=ntox86_64; gslot=runtime.tlsg; rlimit=300 ;;
	aarch64le) goarch=arm64; nto=ntoaarch64; gslot=runtime.tls_g; rlimit=3000 ;;
esac
rlimit=${CGO_RUN_TIMEOUT:-$rlimit}
case "$rlimit" in ''|*[!0-9]*|0) echo "CGO_RUN_TIMEOUT must be a positive integer" >&2; exit 2 ;; esac
cc=$nto-gcc
cxx=$nto-g++
readelf=$nto-readelf
objdump=$nto-objdump
go=$QNX8GO_GOROOT/bin/go
src=$QNX8GO_ROOT/qnx/tests/cgo
tmp=$(mktemp -d)
rdir=${CGO_TARGET_DIR:-/data/tmp}/cgocheck.$$
progs="cgo-hello cgo-callback cgo-errno cgo-block cgo-ctor cgo-tlsvar cgo-netcgo cgo-stackbound cgo-prof cgo-sigthread cgo-cxx"
pies="hello callback tlsvar sigthread cxx"
for p in $pies; do progs="$progs cgo-$p-pie"; done
runs=${CGO_RUNS:-3}
case "$runs" in ''|*[!0-9]*|0) echo "CGO_RUNS must be a positive integer" >&2; exit 2 ;; esac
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
scrub() { sed "s#$QNX8GO_ROOT/#\$QNX8GO_ROOT/#g; s#$HOME/#/home/user/#g; s#$tmp/#\$tmp/#g"; }

ok() {
	echo "# ok: $1"
	pass=$((pass + 1))
}

bad() {
	echo "# FAIL: $1"
	fail=$((fail + 1))
}

# step CMD: run CMD in the scratch directory on the target $runs times,
# print it, its output and its exit status each time, and count it once.
# It passes if every run exited with status 0. The output of run I is
# left in $tmp/out.I.
step() {
	local i rc nfail=0 prog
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
		[ "$rc" -eq 0 ] || nfail=$((nfail + 1))
	done
	if [ "$nfail" -eq 0 ]; then
		ok "$1: $runs of $runs runs exited with status 0"
	else
		bad "$1: $nfail of $runs runs exited with a status other than 0"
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

# build NAME [ARGS...]: build qnx/tests/cgo/NAME as $tmp/cgo-NAME with cgo.
# CXX, the SDP's C++ driver, compiles and links the programs with C++
# files.
build() {
	local name=$1
	shift
	echo "\$ cd qnx/tests/cgo/$name && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc CXX=$cxx go build -trimpath ${*:+$* }-o cgo-$name ." | scrub
	if (cd "$src/$name" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc CXX=$cxx GO111MODULE=off "$go" build -trimpath "$@" -o "$tmp/cgo-$name" .) >"$tmp/build.out" 2>&1; then
		scrub <"$tmp/build.out"
		pass=$((pass + 1))
	else
		scrub <"$tmp/build.out"
		bad "build of $name"
	fi
}

# buildpie NAME: build qnx/tests/cgo/NAME as $tmp/cgo-NAME-pie with cgo
# and -buildmode=pie.
buildpie() {
	echo "\$ cd qnx/tests/cgo/$1 && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc CXX=$cxx go build -trimpath -buildmode=pie -o cgo-$1-pie ."
	if (cd "$src/$1" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc CXX=$cxx GO111MODULE=off "$go" build -trimpath -buildmode=pie -o "$tmp/cgo-$1-pie" .) >"$tmp/build.out" 2>&1; then
		scrub <"$tmp/build.out"
		pass=$((pass + 1))
	else
		scrub <"$tmp/build.out"
		bad "build of $1 with -buildmode=pie"
	fi
}

echo "# cgo programs on QNX (qnx/$QNX_ARCH), generated by scripts/cgo-check.sh"
echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "# upstream: $(upstream_get tag) ($(upstream_get commit))"
echo "# toolchain: $("$go" version), checkout at $(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)$( [ -z "$(cd "$QNX8GO_GOROOT" && git status --porcelain --untracked-files=no)" ] || echo ' (dirty)')"
echo "# C compiler: $($cc --version | head -1)"
echo "# C++ compiler: $($cxx --version | head -1)"
echo "# target: $(qnx_ssh uname -a)"
qnx8go_target_header
echo "# source: qnx/tests/cgo"

echo
echo "# build (host)"
build hello
build callback
build errno
build block
build ctor
# go.o is kept for the look at the TLS relocations below.
mkdir -p "$tmp/link"
build tlsvar "-ldflags=-tmpdir=$tmp/link"
build netcgo -tags netcgo
build stackbound
build prof
build sigthread
build cxx
for p in $pies; do buildpie "$p"; done
for p in $progs; do
	[ -f "$tmp/$p" ] || continue
	echo "#   $p: $(file -b "$tmp/$p" | cut -d, -f1-2)"
done

qnx_ssh "mkdir -p $rdir"
for p in $progs; do
	[ -f "$tmp/$p" ] || continue
	qnx_ssh "cat > $rdir/$p && chmod +x $rdir/$p" <"$tmp/$p"
done

echo
echo "# on the target"
step "./cgo-hello"
expect "^C says: hello from Go$" "the line printed by C through stdio is in the output"
step "./cgo-callback"
step "./cgo-errno"
step "./cgo-block"
step "./cgo-ctor one 'two words' three"
step "./cgo-tlsvar"
cat "$tmp"/out.[0-9]* >"$tmp/tlsvar.out"
step "GODEBUG=netdns=2 ./cgo-netcgo"
expect "hostLookupOrder\(localhost\) = cgo" "net resolved localhost with the C library (GODEBUG=netdns=2)"
step "./cgo-stackbound"
step "./cgo-prof"
step "./cgo-sigthread"
step "./cgo-cxx"

echo
echo "# the programs built with -buildmode=pie"
for p in $pies; do
	[ -f "$tmp/cgo-$p-pie" ] || continue
	if $readelf -hW "$tmp/cgo-$p-pie" | grep -q 'Type:.*DYN'; then ok "cgo-$p-pie has the ELF type DYN"; else bad "cgo-$p-pie does not have the ELF type DYN"; fi
	step "./cgo-$p-pie"
done

echo
echo "# ELF facts of the cgo executables (host)"
cd "$tmp"
echo "\$ $readelf -hlW cgo-tlsvar | grep -E 'Type:|interpreter|GNU_STACK|TLS'"
$readelf -hlW cgo-tlsvar | grep -E 'Type:|interpreter|GNU_STACK|TLS' | sed 's/^ *//' || true
echo "\$ $readelf -dW cgo-tlsvar | grep -E 'NEEDED|BIND_NOW|FLAGS'"
$readelf -dW cgo-tlsvar | grep -E 'NEEDED|BIND_NOW|FLAGS' | sed 's/^ *//' || true
echo "\$ $readelf -nW cgo-tlsvar (QNX stack note)"
$readelf -nW cgo-tlsvar | grep -A3 'QNX stack' | sed 's/^ *//' || true
if $readelf -hW cgo-tlsvar | grep -q 'Type:.*EXEC'; then ok "ELF type EXEC: not position-independent, as -buildmode=exe without cgo"; else bad "ELF type is not EXEC"; fi
if $readelf -lW cgo-tlsvar | grep -q 'interpreter: /usr/lib/ldqnx-64.so.2'; then ok "interpreter /usr/lib/ldqnx-64.so.2"; else bad "interpreter"; fi
if $readelf -dW cgo-tlsvar | grep -q '(BIND_NOW)' && $readelf -dW cgo-tlsvar | grep -q 'Flags: NOW'; then ok "DT_BIND_NOW and DF_1_NOW: all symbols bound at load time"; else bad "BIND_NOW"; fi
if $readelf -lW cgo-tlsvar | grep 'GNU_STACK' | grep -q ' RW  '; then ok "PT_GNU_STACK is RW"; else bad "PT_GNU_STACK is not RW"; fi
if $readelf -nW cgo-tlsvar | grep -A3 'QNX stack' | grep -q 'Executable: no'; then ok "QNX stack note: stack not executable"; else bad "QNX stack note"; fi
for p in cgo-hello cgo-netcgo cgo-cxx; do
	echo "\$ $readelf -dW $p | grep NEEDED"
	$readelf -dW $p | grep NEEDED | sed 's/^ *//' || true
done
needed() { $readelf -dW "$1" | sed -n 's/.*Shared library: \[\(.*\)\]/\1/p' | tr '\n' ' '; }
if [ "$(needed cgo-hello)" = "libc.so.6 " ]; then ok "cgo-hello, which makes no socket calls, needs libc.so.6 only"; else bad "cgo-hello needs $(needed cgo-hello)"; fi
case "$(needed cgo-netcgo)" in
	*libsocket.so.4*) ok "cgo-netcgo needs libsocket.so.4" ;;
	*) bad "cgo-netcgo needs $(needed cgo-netcgo)" ;;
esac
case "$(needed cgo-cxx)" in
	*libc++.so.*) ok "cgo-cxx, linked by $cxx, needs the C++ library: $(needed cgo-cxx | sed 's/ $//')" ;;
	*) bad "cgo-cxx needs $(needed cgo-cxx)" ;;
esac

echo
echo "# the runtime's TLS slot for g ($gslot) in cgo-tlsvar, which has C __thread variables, one aligned to 64 bytes"
echo "\$ $readelf -rW go.o | grep $gslot (relocation types, count)"
$readelf -rW link/go.o | awk -v s="$gslot" '$5 == s {print $3}' | sort | uniq -c | sed 's/^ *//'
nrel=$($readelf -rW link/go.o | awk -v s="$gslot" '$5 == s' | wc -l)
echo "\$ $readelf -sW cgo-tlsvar | grep ' TLS '"
$readelf -sW cgo-tlsvar | awk '$4 == "TLS" && $8 !~ /^\$/ {print $2, $3, $5, $8}'
read -r memsz align < <($readelf -lW cgo-tlsvar | awk '$1 == "TLS" {print $6, $8}')
value=$($readelf -sW cgo-tlsvar | awk -v s="$gslot" '$8 == s {print $2}')
memsz=$((memsz)); align=$((align)); value=$((16#$value))
if [ "$goarch" = amd64 ]; then
	# TLS variant II: the block ends at the thread pointer.
	goff=$((value - (memsz + align - 1) / align * align))
else
	# TLS variant I: a 16-byte TCB, then the block, aligned.
	goff=$(((16 + align - 1) / align * align + value))
fi
echo "# $gslot: offset $value in a TLS segment of $memsz bytes aligned to $align, so $goff from the thread pointer"
$objdump -d --no-show-raw-insn cgo-tlsvar >dis.txt
if [ "$goarch" = amd64 ]; then
	hex=$(printf '0x%x' $((goff & 0xffffffffffffffff)))
	nuse=$(grep -c "%fs:$hex" dis.txt || true)
	echo "# instructions that address %fs:$hex: $nuse. Other %fs-relative operands, by function:"
	awk '/^[0-9a-f]+ <.*>:$/ {f = $2} /%fs:/ && $0 !~ /%fs:'"$hex"'/ {sub(/.*%fs:/, "%fs:"); sub(/,.*/, ""); print f, $0}' dis.txt | sort | uniq -c | sed 's/^ */#   /'
	if [ "$nrel" -gt 0 ] && [ "$nuse" -eq "$nrel" ]; then ok "all $nrel R_X86_64_TPOFF32 relocations against $gslot resolve to %fs:$goff"; else bad "$nrel relocations, $nuse uses of %fs:$goff"; fi
else
	for f in runtime.load_g runtime.save_g; do
		echo "\$ $objdump -d cgo-tlsvar: $f"
		awk -v f="<$f.abi0>:" '$2 == f {p = 1} p && /^$/ {p = 0} p' dis.txt
	done
	nuse=$(awk '/<runtime\.(load|save)_g\.abi0>:/ {p = 1} p && /^$/ {p = 0} p && /mov\tx27, #/' dis.txt | grep -c "#$goff\$" || true)
	if [ "$nrel" -gt 0 ] && [ "$nuse" -eq "$nrel" ]; then ok "both R_AARCH64_TLSLE_MOVW_TPREL_G0 relocations against $gslot resolve to $goff (not the 16 of a Go-linked program)"; else bad "$nrel relocations, $nuse uses of $goff"; fi
fi
n=$(grep -c "^ok: g's slot overlaps no C variable: $gslot at $goff from the thread pointer\$" "$tmp/tlsvar.out" || true)
if [ "$n" -eq "$runs" ]; then
	ok "cgo-tlsvar read its ELF file on the target and found $gslot at the same offset (each of $runs runs)"
else
	bad "cgo-tlsvar reported $gslot at $goff in $n of $runs runs"
fi

echo
echo "# a cgo program cannot be linked by Go's internal linker"
echo "\$ cd qnx/tests/cgo/hello && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc go build -trimpath -ldflags=-linkmode=internal -o cgo-internal ."
rc=0
(cd "$src/hello" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc GO111MODULE=off "$go" build -trimpath -ldflags=-linkmode=internal -o "$tmp/cgo-internal" .) >"$tmp/out" 2>&1 || rc=$?
scrub <"$tmp/out"
echo "exit status: $rc"
if [ "$rc" -ne 0 ] && [ ! -e "$tmp/cgo-internal" ] && grep -q 'external linking required' "$tmp/out"; then ok "refused, no binary written"; else bad "internal linking of a cgo program"; fi

echo
echo "# the build modes plugin and shared, and -linkshared, are refused for qnx with a message"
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
	echo "\$ cd qnx/tests/cgo/hello && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc go build -buildmode=$mode -o \$tmp/mode/cgo-$mode ."
	refused "-buildmode=$mode" "-buildmode=$mode not supported on qnx/$goarch" "$src/hello" "$go" build -buildmode=$mode -o "$tmp/mode/cgo-$mode" .
done
# -buildmode=shared makes libraries of packages and takes no -o.
echo "\$ GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc go install -buildmode=shared -pkgdir \$tmp/mode std"
refused "-buildmode=shared" "-buildmode=shared not supported on qnx/$goarch" "$QNX8GO_GOROOT/src" "$go" install -buildmode=shared -pkgdir "$tmp/mode" std
echo "\$ cd qnx/tests/cgo/hello && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc go build -linkshared -o \$tmp/mode/cgo-linkshared ."
refused "-linkshared" "-linkshared not supported on qnx/$goarch" "$src/hello" "$go" build -linkshared -o "$tmp/mode/cgo-linkshared" .

echo
echo "# cgo stays off for a cross build that does not ask for it"
echo "\$ env -u CGO_ENABLED -u CC GOOS=qnx GOARCH=$goarch go env CGO_ENABLED"
v=$(env -u CGO_ENABLED -u CC GOOS=qnx GOARCH=$goarch "$go" env CGO_ENABLED)
echo "$v"
if [ "$v" = 0 ]; then ok "CGO_ENABLED=0 by default"; else bad "CGO_ENABLED=$v by default"; fi

echo
echo "# the standard library and the commands build with cgo"
echo "\$ GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc go build -o \$tmp/stdcmd/ std cmd"
rc=0
mkdir -p "$tmp/stdcmd"
(cd "$QNX8GO_GOROOT/src" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc GOFLAGS= GOTOOLCHAIN=local \
	"$go" build -o "$tmp/stdcmd/" std cmd) >"$tmp/out" 2>&1 || rc=$?
scrub <"$tmp/out"
echo "exit status: $rc"
if [ "$rc" -eq 0 ]; then ok "go build std cmd with cgo ($(find "$tmp/stdcmd" -type f | wc -l) commands written and discarded)"; else bad "go build std cmd with cgo"; fi
rm -rf "$tmp/stdcmd"

echo
echo "# result: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
