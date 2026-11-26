#!/usr/bin/env bash
# M4 gate: run go test -short -v for every std package that has tests (cmd/
# excluded) on the QNX target, with the whole source tree shipped
# (-goroot). Logs go to evidence/m4/, one per package, and the summary to
# evidence/m4/SUMMARY.txt (scripts/test-table.sh turns it into a table).
#
# The toolchain must be built first (scripts/build-go.sh). The gate's own
# old logs are removed before the run (other files are kept).
# Usage: scripts/gate-m4.sh
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
# x86_64 logs go to evidence/m4, other architectures to evidence/m4-$QNX_ARCH.
ev=$QNX8GO_ROOT/evidence/m4
[ "$QNX_ARCH" = x86_64 ] || ev=$ev-$QNX_ARCH

case "$QNX_ARCH" in
	x86_64)    goarch=amd64 ;;
	aarch64le) goarch=arm64 ;;
esac
pkgs=$(cd "$QNX8GO_GOROOT/src" && GOOS=qnx GOARCH=$goarch "$QNX8GO_GOROOT/bin/go" list \
	-f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' std | grep -v '^cmd/' | grep -v '^$') || exit 1

# Remove only this gate's own logs: other files in the directory (logs of
# single-test reruns) are evidence cited by the docs.
mkdir -p "$ev"
for p in $pkgs; do rm -f "$ev/${p//\//_}.txt"; done
rm -f "$ev/SUMMARY.txt"
qnx_ssh 'rm -rf /data/tmp/qnx8go-test.* /data/var/dumper/*.core' || true
QNX8GO_TEST_TIMEOUT=${QNX8GO_TEST_TIMEOUT:-10m} "$here/qnx-test.sh" -v -goroot -out "$ev" $pkgs | tee "$ev/SUMMARY.txt"
rc=${PIPESTATUS[0]}
"$here/test-table.sh" "$ev/SUMMARY.txt"
exit $rc
