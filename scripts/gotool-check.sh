#!/usr/bin/env bash
# Check the Go toolchain on the QNX target: go build, go run, go vet, gofmt
# and go test run there, with the GOROOT that scripts/gotool-pack.sh
# assembled and shipped (scripts/gotool-pack.sh --ship).
#
# Small Go programs are written to a scratch directory on the target,
# which also holds GOPATH, GOCACHE and HOME, and each command is run there
# with $QNX8GO_GOTOOL_DIR/bin first in PATH. Printed for each: the command,
# its output and its exit status, which must be the expected one:
#
#   go version; go env GOOS GOARCH GOROOT CGO_ENABLED GOHOSTOS
#   go build of a hello program, and the program run
#   go run of the same program
#   go vet of a program with a wrong Printf verb: exit 1, the finding
#   gofmt -l of a badly formatted and a formatted file: only the first
#   go test of a package whose test passes: exit 0, "ok"
#   go test of a package whose test fails: exit 1, "--- FAIL"
#   go test -short strings sort
#   go build -o /dev/null std, timed
#   a second go build of hello, timed, with -x: the compiler must not run
#   again (the package comes from the build cache)
#
# QNX does not overcommit memory, so free memory is sampled every 2 s
# (pidin info) from a second ssh session while each command runs, and the
# lowest value seen is printed after it.
#
# The scratch directory (under /data/qnx8go) is removed at the end; the
# shipped GOROOT stays. Ends with "# result: PASS" or
# "# result: FAIL (<steps>)" and exits non-zero on failure.
#
# Usage: scripts/gotool-check.sh > evidence/$QNX_ARCH/gotool.txt
# Environment: QNX_ARCH (see lib.sh);
#   QNX8GO_GOTOOL_DIR  GOROOT on the target (default /data/qnx8go/goroot)
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"

case "$QNX_ARCH" in
	x86_64)    goarch=amd64 ;;
	aarch64le) goarch=arm64 ;;
esac
rgoroot=${QNX8GO_GOTOOL_DIR:-/data/qnx8go/goroot}
rdir=/data/qnx8go/check.$$
tmp=$(mktemp -d)
failed=""

cleanup() {
	qnx_ssh "rm -rf $rdir" >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT

scrub() { sed "s#$HOME/#/home/user/#g"; }

# Environment of every command on the target. GOPROXY=off: nothing is
# downloaded; GOTOOLCHAIN=local: no toolchain switch is attempted.
renv="PATH=$rgoroot/bin:\$PATH HOME=$rdir/home GOPATH=$rdir/gopath GOCACHE=$rdir/gocache GOENV=off GOPROXY=off GOTOOLCHAIN=local GOFLAGS= TMPDIR=$rdir/tmp"

# step NAME WANT DIR CMD: run CMD in $rdir/DIR on the target, print it,
# its output and its exit status, and record NAME as failed unless the
# status is WANT. The output is also left in $tmp/out.
step() {
	local name=$1 want=$2 dir=$3 cmd=$4 rc=0 sampler
	echo
	echo "\$ cd $dir && $cmd"
	# The sampler stops by itself once the marker file is gone.
	qnx_ssh "touch $rdir/.sampling"
	qnx_ssh "while [ -e $rdir/.sampling ]; do pidin info | head -1; sleep 2; done" >"$tmp/mem" 2>&1 &
	sampler=$!
	qnx_ssh "cd $rdir/$dir && export $renv && $cmd" >"$tmp/out" 2>&1 || rc=$?
	qnx_ssh "rm -f $rdir/.sampling" || true
	wait "$sampler" || true
	# go build -x prints the linker's import configuration, one line per
	# package, and the module information; the log keeps a count instead.
	scrub <"$tmp/out" | awk '
		/^packagefile / { n++; next }
		n { print "# (" n " packagefile lines not shown)"; n = 0 }
		/^modinfo / { print "# (modinfo line not shown)"; next }
		{ print }
		END { if (n) print "# (" n " packagefile lines not shown)" }'
	echo "exit status: $rc"
	echo "# free memory during the command: lowest $(sed -n 's/.*FreeMem:\([0-9]*\)MB.*/\1/p' "$tmp/mem" | sort -n | head -1) MB of $(sed -n 's/.*FreeMem:[0-9]*MB\/\([0-9]*\)MB.*/\1/p' "$tmp/mem" | head -1) MB ($(grep -c FreeMem "$tmp/mem") samples)"
	if [ "$rc" -ne "$want" ]; then
		echo "# FAIL: $name: exit status $rc, want $want"
		failed+="${failed:+, }$name"
	fi
}

# expect NAME PATTERN: the output of the last step must match PATTERN
# (grep -E).
expect() {
	if ! grep -Eq "$2" "$tmp/out"; then
		echo "# FAIL: $1: output does not match /$2/"
		failed+="${failed:+, }$1"
	fi
}

# The programs, written on the host and copied as one archive.
mkdir -p "$tmp/w/hello" "$tmp/w/vetbad" "$tmp/w/fmt" "$tmp/w/tpass" "$tmp/w/tfail"
for d in hello vetbad tpass tfail; do
	printf 'module example.com/%s\n\ngo 1.27\n' "$d" >"$tmp/w/$d/go.mod"
done
cat >"$tmp/w/hello/main.go" <<'EOF'
package main

import (
	"fmt"
	"runtime"
)

func main() {
	fmt.Printf("hello from %s/%s, %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
}
EOF
cat >"$tmp/w/vetbad/main.go" <<'EOF'
package main

import "fmt"

func main() {
	fmt.Printf("%d\n", "not a number")
}
EOF
printf 'package fmt\n\nfunc  bad( ) { }\n' >"$tmp/w/fmt/bad.go"
printf 'package fmt\n\nfunc good() {}\n' >"$tmp/w/fmt/good.go"
cat >"$tmp/w/tpass/add.go" <<'EOF'
package tpass

func Add(a, b int) int { return a + b }
EOF
cat >"$tmp/w/tpass/add_test.go" <<'EOF'
package tpass

import "testing"

func TestAdd(t *testing.T) {
	if got := Add(2, 3); got != 5 {
		t.Fatalf("Add(2, 3) = %d, want 5", got)
	}
}
EOF
cat >"$tmp/w/tfail/fail_test.go" <<'EOF'
package tfail

import "testing"

func TestFails(t *testing.T) {
	t.Fatal("this test fails on purpose")
}
EOF

echo "# Go toolchain on QNX ($QNX_ARCH), generated by scripts/gotool-check.sh"
echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "# upstream: $(upstream_get tag) ($(upstream_get commit))"
echo "# target: $(qnx_ssh uname -a)"
echo "# GOROOT on the target: $rgoroot (scripts/gotool-pack.sh --ship)"
echo "# environment: $renv" | sed "s#$rdir#\$W#g"
echo "# \$W is the scratch directory $rdir"

if ! qnx_ssh "[ -x $rgoroot/bin/go ]"; then
	echo "# no go command at $rgoroot/bin/go: run scripts/gotool-pack.sh --ship"
	echo
	echo "# result: FAIL (no toolchain on the target)"
	exit 1
fi
echo "# shipped from checkout: $(qnx_ssh "cat $rgoroot/.qnx8go-checkout 2>/dev/null" || echo unknown)"
echo "# size of that GOROOT: $(qnx_ssh "du -sk $rgoroot" | awk '{printf "%d MB", $1/1024}'), $(qnx_ssh "find $rgoroot -type f | wc -l" | tr -d ' ') files"
echo "# GOROOT is not set; go env GOROOT must name the directory above bin/go, which"
echo "# cmd/go derives from os.Executable (/proc/self/exefile on QNX): the GOROOT"
echo "# compiled into the binary is a host path"
qnx_ssh "mkdir -p $rdir/home $rdir/gopath $rdir/gocache $rdir/tmp"
tar -C "$tmp/w" -cf - . | qnx_ssh "tar -C $rdir -xf -"

step "go version" 0 . "go version"
expect "go version" "go version go[0-9.]+ qnx/$goarch"
step "go env" 0 . "go env GOOS GOARCH GOROOT CGO_ENABLED GOHOSTOS"
expect "go env" "^qnx$"
if [ "$(sed -n 3p "$tmp/out")" != "$rgoroot" ] || [ "$(sed -n 4p "$tmp/out")" != 0 ] ||
	[ "$(sed -n 2p "$tmp/out")" != "$goarch" ] || [ "$(sed -n 5p "$tmp/out")" != qnx ]; then
	echo "# FAIL: go env: want qnx, $goarch, $rgoroot, 0, qnx"
	failed+="${failed:+, }go env values"
fi

step "go build" 0 hello "go build -o hello . && ./hello"
expect "go build" "^hello from qnx/$goarch"
step "go run" 0 hello "go run ."
expect "go run" "^hello from qnx/$goarch"

step "go vet" 1 vetbad "go vet ."
expect "go vet" "Printf format %d has arg \"not a number\" of wrong type string"

step "gofmt -l" 0 fmt "gofmt -l ."
if [ "$(tr -d '\r' <"$tmp/out")" != bad.go ]; then
	echo "# FAIL: gofmt -l: want exactly bad.go"
	failed+="${failed:+, }gofmt -l output"
fi

step "go test (passing)" 0 tpass "go test ."
expect "go test (passing)" "^ok[[:space:]]+example.com/tpass"
step "go test (failing)" 1 tfail "go test ."
expect "go test (failing)" "^--- FAIL: TestFails"
expect "go test (failing)" "^FAIL"

step "go test -short strings sort" 0 . "go test -short strings sort"
expect "go test -short strings sort" "^ok[[:space:]]+strings"
expect "go test -short strings sort" "^ok[[:space:]]+sort"

step "go build std" 0 . "time go build -o /dev/null std"
# -x lists the tools run; with the package in the build cache the
# compiler is not among them.
step "go build (cached)" 0 hello "time go build -x -o hello2 . && ./hello2"
expect "go build (cached)" "^hello from qnx/$goarch"
if grep -q "pkg/tool/qnx_$goarch/compile " "$tmp/out"; then
	echo "# FAIL: go build (cached): the compiler ran again"
	failed+="${failed:+, }go build (cached) compiled"
fi

echo
if [ -z "$failed" ]; then
	echo "# result: PASS"
else
	echo "# result: FAIL ($failed)"
	exit 1
fi
