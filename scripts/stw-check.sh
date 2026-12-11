#!/usr/bin/env bash
# Stop-the-world check: build and run qnx/tests/stwsyscall with three
# toolchains and compare how long its runtime.GC calls take.
# Usage: scripts/stw-check.sh [--linux-only] > evidence/$QNX_ARCH/stwsyscall.txt
#   --linux-only  run 1a, 1b and 2 only, so no target is used. The result
#                 then covers 2 alone.
# Environment: QNX_ARCH, QNX8GO_WORK, QNX8GO_BOOTSTRAP (see lib.sh)
#   STW_RUNS             runs per build (default 3)
#   STW_DUR              length of each run (default 60s)
#   QNX8GO_STW_BASE_DIR  where the baseline trees live
#                        (default $QNX8GO_WORK/stw-base)
#   STW_RELEASE          1 also runs the bootstrap Go release, for reference
#
# qnx/tests/stwsyscall runs goroutines that block in read(2) on pipes.
# Partner goroutines of the same process write the pipes while runtime.GC
# is called in a loop. The program reports every runtime.GC call that takes
# longer than 100 ms, and its leading comment explains the output. A stop
# can wait for a goroutine that entered its system call while the world was
# being stopped. Such a stop lasts until sysmon wakes, which is 60 s, or
# about 1 s when a runtime timer is due. One patch of the series removes
# that wait. Its subject is "runtime: look again for Ps in system calls
# while stopping the world".
#
# The program is built and run four times, with three toolchains:
#   1a. on the Linux host, the pinned upstream commit (UPSTREAM), unmodified.
#   1b. on the Linux host, the patch series up to the patch before that
#       one. This is the parent of its commit, found in the patched
#       checkout by its subject. The patches after it change no Go code of
#       the runtime that a Linux build uses.
#   2.  on the Linux host, the patched toolchain ($QNX8GO_WORK/go).
#   3.  for qnx, the patched toolchain, on the target.
# 1a and 1b are baselines. Their stalls are a matter of chance, so they are
# reported, and a baseline run without a stall proves nothing. The result
# is PASS when 2 and 3 show no runtime.GC call of 900 ms or more. 900 ms is
# just below the shortest stall of the wait, about 1 s.
#
# The baselines are git worktrees of the repository of the patched
# checkout, detached at their commits, in $QNX8GO_STW_BASE_DIR/upstream and
# $QNX8GO_STW_BASE_DIR/series-before-stw. Each is created when missing. It
# is built for the host with make.bash and the bootstrap Go when it has not
# been built at its commit, the way build-go.sh builds the patched
# toolchain. The patched checkout is only read.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"

target=1
only=""
for a in "$@"; do
	case "$a" in
	--linux-only) target=""; only=" (Linux host only, the target part was not run)" ;;
	*) echo "usage: $0 [--linux-only]" >&2; exit 2 ;;
	esac
done

runs=${STW_RUNS:-3}
dur=${STW_DUR:-60s}
base=${QNX8GO_STW_BASE_DIR:-$QNX8GO_WORK/stw-base}
go=$QNX8GO_GOROOT/bin/go
boot=$QNX8GO_BOOTSTRAP/bin/go
src=$QNX8GO_ROOT/qnx/tests/stwsyscall
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
case "$QNX_ARCH" in
	x86_64)    goarch=amd64 ;;
	aarch64le) goarch=arm64 ;;
esac
# Several toolchains are used, and each one finds its GOROOT from the path
# of its go command.
unset GOROOT

upcommit=$(upstream_get commit)
tip=$(git -C "$QNX8GO_GOROOT" rev-parse HEAD)
# The stop-the-world patch is found by its subject among the commits of the
# series. The baseline 1b is its parent.
stwsubject="runtime: look again for Ps in system calls while stopping the world"
stwcommit=$(git -C "$QNX8GO_GOROOT" log --format='%H %s' "$upcommit..$tip" |
	awk -v s="$stwsubject" '{ h = $1; sub(/^[^ ]+ /, ""); if ($0 == s) print h }')
if [ "$(printf '%s
' "$stwcommit" | grep -c .)" != 1 ]; then
	echo "stw-check: expected one commit \"$stwsubject\" in $upcommit..HEAD of $QNX8GO_GOROOT" >&2
	exit 2
fi
prev=$(git -C "$QNX8GO_GOROOT" rev-parse "$stwcommit~1")
stwshort=$(git -C "$QNX8GO_GOROOT" rev-parse --short=10 "$stwcommit")
stwfile=$(cd "$QNX8GO_ROOT/patches" && grep -l -E '^Subject: \[PATCH[^]]*\] runtime: look again for Ps in system calls' *.patch 2>/dev/null | head -n 1 || true)

# basetree <dir> <commit>: make <dir> a host toolchain built from <commit>.
# Progress goes to stderr, and one line for the log goes to stdout.
basetree() {
	local dir=$1 commit=$2 t0 name
	name=${dir#"$base"/}   # the log is published, so no home directory in it
	if [ ! -e "$dir/.git" ]; then
		if [ -e "$dir" ] && [ -n "$(ls -A "$dir")" ]; then
			echo "stw-check: $dir exists and is not a git worktree" >&2
			exit 2
		fi
		mkdir -p "$(dirname "$dir")"
		git -C "$QNX8GO_GOROOT" worktree add --detach "$dir" "$commit" >&2
	fi
	if [ -n "$(git -C "$dir" status --porcelain --untracked-files=no)" ]; then
		echo "stw-check: $dir has local changes. Remove it or clean it." >&2
		exit 2
	fi
	if [ "$(git -C "$dir" rev-parse HEAD)" != "$commit" ]; then
		git -C "$dir" checkout --quiet --detach "$commit" >&2
		rm -f "$dir/.stw-check-built"
	fi
	if [ -x "$dir/bin/go" ] && [ "$(cat "$dir/.stw-check-built" 2>/dev/null)" = "$commit" ]; then
		echo "#   $name: built earlier at $(git -C "$dir" rev-parse --short HEAD)"
		return
	fi
	t0=$(date +%s)
	echo "stw-check: building $dir ($(git -C "$dir" rev-parse --short HEAD))" >&2
	rm -f "$dir/.stw-check-built"
	(cd "$dir/src" && env -u GOOS -u GOARCH GOROOT_BOOTSTRAP="$QNX8GO_BOOTSTRAP" ./make.bash) >&2
	echo "$commit" > "$dir/.stw-check-built"
	echo "#   $name: built with make.bash in $(( $(date +%s) - t0 )) s"
}

# describe <dir>: the version and commit of the toolchain in <dir>.
describe() {
	echo "$("$1/bin/go" version), commit $(git -C "$1" rev-parse --short=10 HEAD) $(git -C "$1" log -1 --format=%s HEAD)"
}

echo "# Stop-the-world check (qnx/$QNX_ARCH), generated by scripts/stw-check.sh${*:+ $*}"
echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "# upstream: $(upstream_get tag) ($upcommit)"
echo "# patches: $(cd "$QNX8GO_ROOT/patches" && ls *.patch | wc -l) in patches/, the stop-the-world patch is ${stwfile:-commit $stwshort} ($stwsubject)"
echo "# patched checkout at $(git -C "$QNX8GO_GOROOT" rev-parse --short=10 HEAD)$( [ -z "$(git -C "$QNX8GO_GOROOT" status --porcelain --untracked-files=no)" ] || echo ' (dirty)')"
echo "# bootstrap Go (builds the baselines): $("$boot" version)"
echo "# host: $(uname -sr), $(nproc) CPUs"
[ -z "$target" ] || { echo "# target: $(qnx_ssh uname -a)"; qnx8go_target_header; }
echo "# each build: $runs runs of $dur, 8 readers, and the host runs with GOMAXPROCS=4"
echo
echo "# baseline trees in \$QNX8GO_STW_BASE_DIR:"
basetree "$base/upstream" "$upcommit"
basetree "$base/series-before-stw" "$prev"
echo "# toolchains:"
echo "#   1a. unmodified upstream: $(describe "$base/upstream")"
echo "#   1b. series before that patch: $(describe "$base/series-before-stw")"
echo "#   2.  patched:             $(describe "$QNX8GO_GOROOT")"

# longest prints the longest runtime.GC call of a run's summary line, in ms.
longest() {
	sed -n 's/^summary: .* longest_ms=\([0-9.]*\) .*/\1/p' "$1" | tail -n 1
}

# show prints a run's output without the progress lines.
show() {
	grep -v -e ' beat ' -e '^beat ' "$1" || true
}

load() {
	echo "# load average before the runs: $(cut -d' ' -f1-3 /proc/loadavg)"
}

rc=0
check() { # check <label> <output>: fail when a call took 900 ms or more (see the header)
	local ms
	ms=$(longest "$2")
	if [ -z "$ms" ]; then
		echo "# FAIL: $1: no summary line"
		rc=1
	elif awk -v ms="$ms" 'BEGIN { exit !(ms >= 900) }'; then
		echo "# FAIL: $1: a runtime.GC call took $ms ms"
		rc=1
	else
		echo "# ok: $1: longest runtime.GC call $ms ms"
	fi
}

baseline() { # baseline <name> <goroot> <label>: build, run and report
	local name=$1 bgo=$2/bin/go label=$3 ms
	echo "\$ go build -trimpath -o stw-$name . && GOMAXPROCS=4 ./stw-$name -runs $runs -dur $dur"
	load
	(cd "$src" && GO111MODULE=off GOTOOLCHAIN=local "$bgo" build -trimpath -o "$tmp/stw-$name" .)
	(cd "$tmp" && GOMAXPROCS=4 "./stw-$name" -runs "$runs" -dur "$dur" > "$name.out" 2>&1) || true
	show "$tmp/$name.out"
	ms=$(longest "$tmp/$name.out")
	if [ -n "$ms" ] && awk -v ms="$ms" 'BEGIN { exit !(ms >= 900) }'; then
		echo "# seen: $label stopped the world for $ms ms"
	else
		echo "# not seen in this run: $label did not stall (longest ${ms:-?} ms). The window is a matter of chance."
	fi
}

echo
echo "## 1a. Linux host, unmodified upstream $(upstream_get tag)"
baseline upstream "$base/upstream" "unmodified upstream $(upstream_get tag)"

echo
echo "## 1b. Linux host, patch series before the stop-the-world patch (parent of $stwshort)"
baseline before "$base/series-before-stw" "the series before the stop-the-world patch"

if [ "${STW_RELEASE:-}" = 1 ]; then
	echo
	echo "## 1c. Linux host, bootstrap Go release $("$boot" env GOVERSION), for reference"
	baseline release "$QNX8GO_BOOTSTRAP" "the bootstrap release"
fi

echo
echo "## 2. Linux host, patched toolchain"
echo "\$ go build -trimpath -o stw-patched . && GOMAXPROCS=4 ./stw-patched -runs $runs -dur $dur"
load
(cd "$src" && GO111MODULE=off GOTOOLCHAIN=local "$go" build -trimpath -o "$tmp/stw-patched" .)
(cd "$tmp" && GOMAXPROCS=4 ./stw-patched -runs "$runs" -dur "$dur" > patched.out 2>&1) || true
show "$tmp/patched.out"
check "Linux, patched toolchain" "$tmp/patched.out"

echo
echo "## 3. QNX target, patched toolchain"
if [ -n "$target" ]; then
	echo "\$ GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 go build -trimpath -o stw-qnx . && scripts/qnx-run.sh stw-qnx -runs $runs -dur $dur"
	(cd "$src" && GOOS=qnx GOARCH=$goarch CGO_ENABLED=0 GO111MODULE=off GOTOOLCHAIN=local "$go" build -trimpath -o "$tmp/stw-qnx" .)
	"$here/qnx-run.sh" "$tmp/stw-qnx" -runs "$runs" -dur "$dur" > "$tmp/qnx.out" 2>&1 || true
	show "$tmp/qnx.out"
	check "QNX, patched toolchain" "$tmp/qnx.out"
else
	echo "# not run (--linux-only)"
fi

echo
if [ $rc -eq 0 ]; then
	echo "# result: PASS$only"
else
	echo "# result: FAIL$only"
fi
exit $rc
