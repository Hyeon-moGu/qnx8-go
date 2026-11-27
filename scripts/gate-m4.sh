#!/usr/bin/env bash
# M4 gate: run go test -short -v for every std package that has tests (cmd/
# excluded) on the QNX target, with the whole source tree shipped
# (-goroot). Logs go to evidence/$QNX_ARCH/m4/, one per package, and the
# summary to evidence/$QNX_ARCH/m4/SUMMARY.txt (scripts/test-table.sh turns
# it into a table).
# Usage: scripts/gate-m4.sh
# Environment: QNX_ARCH, QNX8GO_WORK (see lib.sh); QNX8GO_TEST_TIMEOUT
#   (default 10m, see qnx-test.sh).
#
# The toolchain must be built first (scripts/build-go.sh). The gate's own
# old logs are removed before the run (other files are kept). After the run
# scripts/evidence-slim.sh keeps SUMMARY.txt, SKIPS.txt and the full logs of
# the packages that did not pass.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
ev=$QNX8GO_ROOT/evidence/$QNX_ARCH/m4

case "$QNX_ARCH" in
	x86_64)    goarch=amd64 ;;
	aarch64le) goarch=arm64 ;;
esac
pkgs=$(cd "$QNX8GO_GOROOT/src" && GOOS=qnx GOARCH=$goarch "$QNX8GO_GOROOT/bin/go" list \
	-f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' std | grep -v '^cmd/' | grep -v '^$') || exit 1

# Remove only this gate's own logs: other files in the directory (logs of
# single-test reruns) are kept as evidence.
mkdir -p "$ev"
for p in $pkgs; do rm -f "$ev/${p//\//_}.txt"; done
rm -f "$ev/SUMMARY.txt" "$ev/SKIPS.txt"
qnx_ssh 'rm -rf /data/tmp/qnx8go-test.* /data/var/dumper/*.core' || true
QNX8GO_TEST_TIMEOUT=${QNX8GO_TEST_TIMEOUT:-10m} "$here/qnx-test.sh" -v -goroot -out "$ev" $pkgs | tee "$ev/SUMMARY.txt"
rc=${PIPESTATUS[0]}
"$here/evidence-slim.sh" "$ev"
"$here/test-table.sh" "$ev/SUMMARY.txt"
exit $rc
