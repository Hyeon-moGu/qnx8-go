#!/usr/bin/env bash
# M4 gate: run go test -short -v for every std package that has tests (cmd/
# excluded) on the QNX target, with the whole source tree shipped
# (-goroot). Logs go to evidence/$QNX_ARCH/m4/, one per package, and the
# summary to evidence/$QNX_ARCH/m4/SUMMARY.txt (scripts/test-table.sh turns
# it into a table).
# Usage: scripts/gate-m4.sh
# Environment: QNX_ARCH, QNX8GO_WORK (see lib.sh); QNX8GO_TEST_TIMEOUT
#   (default 10m, see qnx-test.sh); QNX8GO_GOTOOL (default 1): the tests
#   run with a go command on the target, which scripts/gotool-pack.sh
#   builds and ships first, so that the tests that build and run programs
#   run too; 0: no go command on the target, those tests skip.
#   QNX8GO_LONG=1: the long form. The tests run without -test.short, the
#   results go to evidence/$QNX_ARCH/m4-long/, and the default time limit
#   per package is 60m. Several long tests need more than the 2 GB of the
#   standard target (start it with QNX8GO_TARGET_RAM=6G), and the crypto
#   packages download test vectors with the go command, which needs a CA
#   bundle on the target and a module proxy, for example
#   QNX8GO_TEST_ENV="SSL_CERT_FILE=/data/qnx8go/ca-certificates.crt
#   GOPROXY=https://proxy.golang.org,direct GOFLAGS=-modcacherw".
#
# The toolchain must be built first (scripts/build-go.sh). The gate's own
# old logs are removed before the run (other files are kept). After the run
# scripts/evidence-slim.sh keeps SUMMARY.txt, SKIPS.txt and the full logs of
# the packages that did not pass.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
ev=$QNX8GO_ROOT/evidence/$QNX_ARCH/m4
deftimeout=10m
if [ "${QNX8GO_LONG:-}" = 1 ]; then
	ev=$QNX8GO_ROOT/evidence/$QNX_ARCH/m4-long
	deftimeout=60m
	export QNX8GO_TEST_ARGS="${QNX8GO_TEST_ARGS:+$QNX8GO_TEST_ARGS }-test.short=false"
fi
# a target started with other than the default options (target-up.sh)
tag=$(cat "$QNX8GO_IMAGE_DIR/output/target.tag" 2>/dev/null || true)
ev=$ev${tag:+-$tag}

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
export QNX8GO_GOTOOL=${QNX8GO_GOTOOL:-1}
if [ "$QNX8GO_GOTOOL" = 1 ]; then
	"$here/gotool-pack.sh" --cmd-src --ship >&2 || exit 1
fi
QNX8GO_TEST_TIMEOUT=${QNX8GO_TEST_TIMEOUT:-$deftimeout} "$here/qnx-test.sh" -v -goroot -out "$ev" $pkgs | tee "$ev/SUMMARY.txt"
rc=${PIPESTATUS[0]}
"$here/evidence-slim.sh" "$ev"
"$here/test-table.sh" "$ev/SUMMARY.txt"
exit $rc
