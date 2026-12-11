#!/usr/bin/env bash
# Go libraries with qnx support are built for QNX, and their own tests and
# the programs of qnx/libs run on the target.
# Usage: scripts/libs-check.sh [--build-only] > evidence/$QNX_ARCH/libs.txt
#   --build-only  only the steps "build" and "other systems", without a
#                 target (for a host check)
# Environment: QNX_ARCH, QNX8GO_WORK, QNX8GO_TARGET_DIR, QNX8GO_SSH_PORT
#   (see lib.sh)
#   GOFLAGS, GOMODCACHE, GOCACHE  passed to the go command as they are set.
#                      The build runs in workspace mode, so GOFLAGS must
#                      not hold -mod=mod.
#   QNX8GO_TEST_TIMEOUT  -test.timeout of each test binary (default 10m)
#
# The libraries are the checkouts that scripts/libs-fetch.sh prepared in
# $QNX8GO_WORK/libs. They are pinned in qnx/libs/VERSIONS and carry the
# patches of patches/libs/<name>. They are built on the host with
# CGO_ENABLED=0 and -trimpath, in a workspace that uses the checkouts and
# qnx/libs and replaces golang.org/x/sys by $QNX8GO_WORK/x-sys.
#
# The steps:
#
#   build          for qnx on both architectures: every package of each
#                  library (go build ./...), the test binaries of the
#                  packages that the patches change, and the programs of
#                  qnx/libs. go vet of the same packages and programs.
#   other systems  the library packages for linux, darwin, windows and
#                  freebsd. Once with this toolchain in the workspace, and
#                  once with the bootstrap Go release ($QNX8GO_BOOTSTRAP),
#                  which does not know GOOS qnx, with each library's own
#                  go.mod and the golang.org/x/sys it requires.
#   tests          each test binary of $QNX_ARCH on the target, with
#                  -test.v. The tests of go-isatty and x/term run twice:
#                  plainly, where standard input and output are pipes, and
#                  through ssh -tt, where they are a pseudo terminal. For
#                  each binary the script prints the result of every test
#                  and the reason of every skip. A failure, an exit status
#                  other than 0, or a skip that the list "skips" below
#                  does not explain fails the check.
#   programs       isattycheck (plainly and through ssh -tt), termcheck,
#                  ptycheck and netcheck on the target. Each must end with
#                  PASS.
#
# On exit, also after a failure, the scratch directory on the target is
# removed. The script ends with "# result: PASS" or "# result: FAIL
# (<steps>)" and exits non-zero on failure.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"

buildonly=0
case "${1:-}" in
	--build-only) buildonly=1 ;;
	"") ;;
	*) echo "usage: scripts/libs-check.sh [--build-only]" >&2; exit 2 ;;
esac
case "$QNX_ARCH" in
	x86_64)    goarch=amd64; other=arm64 ;;
	aarch64le) goarch=arm64; other=amd64 ;;
esac
go=$QNX8GO_GOROOT/bin/go
stock=$QNX8GO_BOOTSTRAP/bin/go
src=$QNX8GO_WORK/libs
xsys=$QNX8GO_WORK/x-sys
mod=$QNX8GO_ROOT/qnx/libs
tt=${QNX8GO_TEST_TIMEOUT:-10m}
tmp=$(mktemp -d)
rdir=/data/tmp/qnx8go-libs.$$
failed=""
export GOTOOLCHAIN=local CGO_ENABLED=0

# The test binaries: library, package, name of the binary.
tests='
go-isatty . isatty
term . term
pty . pty
net ./internal/socket socket
net ./ipv4 ipv4
net ./ipv6 ipv6
net ./icmp icmp
net ./nettest nettest
net ./route route
'
# The binaries that also run with a terminal.
ttytests="isatty term"
# The programs of qnx/libs.
progs="isattycheck termcheck ptycheck netcheck"
# The skips that are expected: binary, test, run (plain, tty or any), reason.
skips='
term|TestMakeRawState|plain|standard output is a pipe, not a terminal
term|TestIsTerminalTerm|any|the test knows the terminal device of linux only
socket|TestRace|any|the test runs only in a binary built with -race
ipv4|TestBPF|any|BPF socket filters are linux only
ipv4|TestICMPFilter|any|the ICMP filter of ipv4 is linux only
ipv4|TestSetICMPFilter|any|the ICMP filter of ipv4 is linux only
ipv6|TestBPF|any|BPF socket filters are linux only
icmp|TestDiag|any|the test needs the flag -diag and an external network
icmp|TestConcurrentNonPrivilegedListenPacket|any|non-privileged ICMP sockets are darwin and linux only
'
others="linux/amd64 linux/arm64 darwin/arm64 windows/amd64 freebsd/amd64"

cleanup() {
	[ "$buildonly" = 1 ] || qnx_ssh "rm -rf $rdir" || true
	rm -rf "$tmp"
}
trap cleanup EXIT

scrub() { sed "s#$QNX8GO_ROOT/#\$QNX8GO_ROOT/#g; s#$HOME/#/home/user/#g"; }

fail() {
	echo "# FAIL: $1${2:+: $2}"
	failed+="${failed:+, }$1"
}

# qnx_ssh with a pseudo terminal, as scripts/tty-check.sh starts it.
qnx_ssh_tt() {
	ssh -tt -i "$QNX8GO_SSH_KEY" -p "$QNX8GO_SSH_PORT" \
		-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
		-o BatchMode=yes -o LogLevel=ERROR -o ConnectTimeout=5 \
		root@127.0.0.1 "$@"
}

# step NAME WANT MODE CMD: run CMD in the scratch directory on the target,
# plainly or through ssh -tt (MODE plain or tty). Print it, its output and
# its exit status, and record NAME as failed unless the status is WANT.
# The output is also left in $tmp/out.
step() {
	local name=$1 want=$2 mode=$3 cmd=$4 rc=0
	echo
	echo "\$ $cmd$( [ "$mode" = plain ] || echo "    (through ssh -tt)")"
	run "$mode" "$cmd" || rc=$?
	scrub <"$tmp/out"
	echo "exit status: $rc"
	[ "$rc" -eq "$want" ] || fail "$name" "exit status $rc, want $want"
}

# run MODE CMD: run CMD on the target, output in $tmp/out.
run() {
	local rc=0
	if [ "$1" = tty ]; then
		qnx_ssh_tt "cd $rdir && export TMPDIR=$rdir/tmp && $2" </dev/null 2>&1 | tr -d '\r' >"$tmp/out"
		rc=${PIPESTATUS[0]}
	else
		qnx_ssh "cd $rdir && export TMPDIR=$rdir/tmp && $2" >"$tmp/out" 2>&1 </dev/null || rc=$?
	fi
	return $rc
}

# expect NAME PATTERN: the output of the last step must match PATTERN.
expect() {
	grep -Eq -- "$2" "$tmp/out" || fail "$1" "output does not match /$2/"
}

# gocmd NAME DIR GOOS GOARCH GO ARGS...: run the go command GO with ARGS in
# DIR for GOOS/GOARCH. Print one line with the result, and the output on
# failure.
gocmd() {
	local name=$1 dir=$2 os=$3 arch=$4 g=$5
	shift 5
	if (cd "$dir" && GOOS=$os GOARCH=$arch "$g" "$@") >"$tmp/build.out" 2>&1; then
		printf '#   ok    %-14s %s\n' "$os/$arch" "$name"
		return 0
	fi
	printf '#   FAIL  %-14s %s\n' "$os/$arch" "$name"
	head -20 "$tmp/build.out" | scrub | sed 's/^/#         /'
	fail "$name for $os/$arch"
	return 1
}

# summary ID MODE: print the result line of every test in $tmp/out, the
# log lines before each skip and failure, and the counts. Check every
# skip against the list "skips".
summary() {
	local id=$1 mode=$2 t reason
	awk '
		/^=== (RUN|CONT|PAUSE|NAME)/ { buf = ""; next }
		/^ *--- (PASS|FAIL|SKIP): / {
			if ($0 !~ /--- PASS/) {
				printf "%s", buf
			} else {
				# Of a test that passed, only the lines that name qnx:
				# those of the tests that the patches adapt to qnx.
				n = split(buf, l, "\n")
				for (i = 1; i <= n; i++) if (l[i] ~ /qnx/) print l[i]
			}
			print
			buf = ""
			next
		}
		/^(PASS|FAIL)$/ { print; next }
		{ buf = buf $0 "\n" }
	' "$tmp/out" | scrub
	echo "# $(grep -Ec '^ *--- PASS: ' "$tmp/out") passed, $(grep -Ec '^ *--- FAIL: ' "$tmp/out") failed, $(grep -Ec '^ *--- SKIP: ' "$tmp/out") skipped (tests and subtests)"
	grep -Eq '^ *--- PASS: ' "$tmp/out" || fail "tests $id ($mode)" "no test passed"
	for t in $(sed -n 's/^ *--- SKIP: \([^ ]*\) .*/\1/p' "$tmp/out"); do
		reason=$(printf '%s\n' "$skips" | awk -F'|' -v id="$id" -v t="$t" -v m="$mode" '$1 == id && $2 == t && ($3 == "any" || $3 == m) { print $4; exit }')
		if [ -n "$reason" ]; then
			echo "# skip $t: $reason"
		else
			fail "tests $id ($mode)" "$t skipped, not an expected skip"
		fi
	done
}

echo "# Go libraries with qnx support on QNX (qnx/$QNX_ARCH), generated by scripts/libs-check.sh"
echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "# upstream: $(upstream_get tag) ($(upstream_get commit))"
echo "# toolchain: $("$go" version), checkout at $(git --no-optional-locks -C "$QNX8GO_GOROOT" rev-parse --short HEAD)$( [ -z "$(git --no-optional-locks -C "$QNX8GO_GOROOT" status --porcelain --untracked-files=no)" ] || echo ' (dirty)')"
echo "# golang.org/x/sys: $(git -C "$xsys" describe --tags --always) at $(git -C "$xsys" rev-parse --short HEAD)"
echo "# bootstrap Go for the other systems: $("$stock" version 2>/dev/null || echo "none at $QNX8GO_BOOTSTRAP")"
if [ "$buildonly" = 1 ]; then
	echo "# target: none, --build-only"
else
	echo "# target: $(qnx_ssh uname -a), ssh port $QNX8GO_SSH_PORT, $(qnx_ssh 'pidin info | head -1' | sed -n 's/.*FreeMem:\([0-9]*MB\)\/\([0-9]*MB\).*/\2 RAM, \1 free/p')"
	qnx8go_target_header
fi
echo "# host load average at the start: $(cut -d' ' -f1-3 /proc/loadavg), $(nproc) CPUs"
echo "# libraries (qnx/libs/VERSIONS, patches/libs):"
while read -r name url tag commit; do
	case $name in '#'* | '') continue ;; esac
	d=$src/$name
	if [ ! -d "$d" ]; then
		echo "#   $name $tag: no checkout (scripts/libs-fetch.sh)"
		fail "checkout $name"
		continue
	fi
	echo "#   $name $tag ($commit), $url: module $(sed -n 's/^module //p' "$d/go.mod"), checkout at $(git -C "$d" rev-parse --short HEAD), $(git -C "$d" rev-list --count "$commit"..HEAD) patches$( [ -z "$(git -C "$d" status --porcelain)" ] || echo ' (dirty)')"
done <"$mod/VERSIONS"
if [ -n "$failed" ]; then
	echo
	echo "# result: FAIL ($failed)"
	exit 1
fi

echo
echo "# build (host)"
mkdir -p "$tmp/bin" "$tmp/other"
{
	echo "go $("$go" env GOVERSION | sed 's/^go//')"
	echo
	echo "use ("
	echo "	$mod"
	while read -r name url tag commit; do
		case $name in '#'* | '') continue ;; esac
		echo "	$src/$name"
	done <"$mod/VERSIONS"
	echo ")"
	echo
	echo "replace golang.org/x/sys => $xsys"
} >"$tmp/go.work"
export GOWORK=$tmp/go.work
echo "# workspace: qnx/libs and the checkouts, golang.org/x/sys replaced by \$QNX8GO_WORK/x-sys"
for a in $goarch $other; do
	o=$tmp/bin
	[ "$a" = "$goarch" ] || o=$tmp/other
	for name in go-isatty term pty net; do
		gocmd "go build ./... ($name)" "$src/$name" qnx "$a" "$go" build -trimpath ./... || true
	done
	while read -r lib pkg id; do
		[ -n "$lib" ] || continue
		gocmd "go test -c $pkg ($lib) -o $id.test" "$src/$lib" qnx "$a" "$go" test -c -trimpath -o "$o/$id.test" "$pkg" || true
		gocmd "go vet $pkg ($lib)" "$src/$lib" qnx "$a" "$go" vet "$pkg" || true
	done <<<"$tests"
	for c in $progs; do
		gocmd "go build ./$c (qnx/libs)" "$mod" qnx "$a" "$go" build -trimpath -o "$o/$c" "./$c" || true
	done
	gocmd "go vet ./... (qnx/libs)" "$mod" qnx "$a" "$go" vet ./... || true
done
for f in "$tmp"/bin/* "$tmp"/other/*; do
	echo "#   $(basename "$(dirname "$f")")/$(basename "$f"): $(file -b "$f" | cut -d, -f1-2)"
done

# netpkgs SYSTEM: the packages of golang.org/x/net that the patches change
# and that SYSTEM builds. Package route is for the BSDs and darwin.
netpkgs() {
	case $1 in
		darwin/* | freebsd/*) echo "./internal/socket ./ipv4 ./ipv6 ./icmp ./nettest ./route" ;;
		*) echo "./internal/socket ./ipv4 ./ipv6 ./icmp ./nettest" ;;
	esac
}
echo
echo "# other systems: the library packages, with this toolchain in the workspace"
for p in $others; do
	for name in go-isatty term pty; do
		gocmd "go build . ($name)" "$src/$name" "${p%/*}" "${p#*/}" "$go" build . || true
	done
	# shellcheck disable=SC2046
	gocmd "go build $(netpkgs "$p") (net)" "$src/net" "${p%/*}" "${p#*/}" "$go" build $(netpkgs "$p") || true
done
echo
if [ -x "$stock" ]; then
	echo "# other systems: the same with $("$stock" version | cut -d' ' -f3), which does not know GOOS qnx,"
	echo "# outside the workspace, with each library's own go.mod"
	for p in $others; do
		for name in go-isatty term pty; do
			gocmd "go build . ($name)" "$src/$name" "${p%/*}" "${p#*/}" env -u GOROOT GOWORK=off GOFLAGS=-mod=readonly "$stock" build . || true
		done
		# shellcheck disable=SC2046
		gocmd "go build $(netpkgs "$p") (net)" "$src/net" "${p%/*}" "${p#*/}" env -u GOROOT GOWORK=off GOFLAGS=-mod=readonly "$stock" build $(netpkgs "$p") || true
	done
else
	echo "# other systems with the bootstrap Go release: not run, no go command at $QNX8GO_BOOTSTRAP"
	fail "bootstrap build" "not run"
fi

# Stop here when a test binary or a program for $QNX_ARCH is missing.
missing=""
for f in $(awk 'NF { print $3 ".test" }' <<<"$tests") $progs; do
	[ -x "$tmp/bin/$f" ] || missing+=" $f"
done
if [ -n "$missing" ]; then
	fail "build" "not built for qnx/$goarch:$missing"
fi
if [ -n "$missing" ] || [ "$buildonly" = 1 ]; then
	echo
	if [ -z "$failed" ]; then
		echo "# result: PASS (build only)"
		exit 0
	fi
	echo "# result: FAIL ($failed)"
	exit 1
fi

qnx_ssh "mkdir -p $rdir/tmp"
tar -C "$tmp/bin" -cf - . | qnx_ssh "tar -C $rdir -xf - && chmod +x $rdir/*.test $rdir/*check"
echo
echo "# copied to the target: $rdir"

echo
echo "######## tests of the libraries"
awk 'NF { print $3 }' <<<"$tests" >"$tmp/ids"
while read -r id; do
	for mode in plain tty; do
		if [ "$mode" = tty ] && ! printf '%s\n' $ttytests | grep -qx "$id"; then
			continue
		fi
		cmd="./$id.test -test.v -test.count=1 -test.timeout=$tt"
		rc=0
		echo
		echo "\$ $cmd$( [ "$mode" = plain ] || echo "    (through ssh -tt)")"
		run "$mode" "$cmd" || rc=$?
		summary "$id" "$mode"
		echo "exit status: $rc"
		if [ "$rc" -ne 0 ]; then
			fail "tests $id ($mode)" "exit status $rc"
			if grep -q '^panic: ' "$tmp/out"; then
				# A panic, a test timeout among them: the message and the
				# stack of the test goroutines.
				echo "# the panic, and the stacks that run tests:"
				sed -n '/^panic: /,/^$/p' "$tmp/out" | scrub
				awk '/^goroutine /{ g = $0; s = ""; keep = 0; next } /_test\.go:/{ keep = 1 } /^$/{ if (keep) print g "\n" s; g = ""; s = ""; keep = 0; next } g != ""{ s = s $0 "\n" }' "$tmp/out" | scrub | head -60
			else
				echo "# the last 60 lines of the output:"
				tail -60 "$tmp/out" | scrub
			fi
		fi
	done
done <"$tmp/ids"

echo
echo "######## programs of qnx/libs"
step "isattycheck" 0 plain "./isattycheck -stdout other"
expect "isattycheck" "^PASS$"
step "isattycheck (tty)" 0 tty "./isattycheck -stdout terminal"
expect "isattycheck (tty)" "^PASS$"
step "termcheck" 0 plain "./termcheck"
expect "termcheck" "^PASS$"
step "ptycheck" 0 plain "./ptycheck"
expect "ptycheck" "^PASS$"
step "netcheck" 0 plain "./netcheck"
expect "netcheck" "^PASS$"

echo
echo "# nothing left behind"
step "processes left" 0 plain "pidin -f n | grep -c -e '$rdir' -e '\.test\$' -e isattycheck -e termcheck -e ptycheck -e netcheck || true"
[ "$(tr -d '\r ' <"$tmp/out")" = 0 ] || fail "processes left" "$(cat "$tmp/out")"

echo
if [ -z "$failed" ]; then
	echo "# result: PASS"
else
	echo "# result: FAIL ($failed)"
	exit 1
fi
