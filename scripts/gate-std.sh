#!/usr/bin/env bash
# Every package of go list std that has tests goes through go test -short -v
# on the QNX target, with the whole source tree shipped (-goroot). Logs go
# to evidence/$QNX_ARCH/NAME/, one per package, and the summary to
# evidence/$QNX_ARCH/NAME/SUMMARY.txt. NAME is std, or std-long, std-user or
# std-pie for the variants below. scripts/test-table.sh turns the summary
# into a table. On a boot other than the one NAME results are published
# from, the logs go outside the repository (qnx8go_gate_dir in lib.sh).
# Usage: scripts/gate-std.sh
# Environment: QNX_ARCH, QNX8GO_WORK (see lib.sh)
#   QNX8GO_TEST_TIMEOUT  default 10m, see qnx-test.sh.
#   QNX8GO_GOTOOL  1, the default, runs the tests with a go command on the
#     target, which scripts/gotool-pack.sh builds and ships first. The
#     tests that build and run programs then run too. With 0 there is no
#     go command on the target, and those tests skip.
#   QNX8GO_LONG  1 selects the long form, NAME std-long. The tests run
#     without -test.short, and the default time limit per package is 60m.
#     Several long tests need more than the 2 GB of the standard target, so
#     std-long is published from a target started with
#     QNX8GO_TARGET_RAM=6G. archive/zip needs QNX8GO_TARGET_RAM=18G
#     (evidence/x86_64/std-long/archive_zip-18G.txt). The crypto packages
#     download test vectors with the go command. That needs a CA bundle on
#     the target and a module proxy. The long form also needs
#     CGO_ENABLED=0, because the target has no C compiler. For example:
#     QNX8GO_TEST_ENV="CGO_ENABLED=0
#     SSL_CERT_FILE=/data/qnx8go/ca-certificates.crt
#     GOPROXY=https://proxy.golang.org,direct GOFLAGS=-modcacherw".
#   QNX8GO_STD_USER  uid:gid of a user other than root, for example
#     1000:1000, selects NAME std-user. The test binaries run as that user
#     and group (QNX8GO_TEST_USER of qnx-test.sh).
#   QNX8GO_STD_BUILDMODE  pie selects NAME std-pie. The test binaries are
#     built with -buildmode=pie, and their logs are named PACKAGE-pie.txt.
# The three variants cannot be combined: with more than one of them set,
# the gate stops with exit status 2. The gate also stops with exit status
# 2 when QNX8GO_TEST_USER is set, because it selects the user itself.
#
# The toolchain must be built first (scripts/build-go.sh). The old logs of
# the gate are removed before the run, and other files are kept. On the
# target, the gate also removes every /data/tmp/qnx8go-test.* directory and
# every core file in /data/var/dumper when it starts. After the run,
# scripts/evidence-slim.sh keeps SUMMARY.txt, SKIPS.txt and the full logs of
# the packages that did not pass.
#
# The exit status is non-zero when a package did not pass or when
# scripts/evidence-slim.sh failed. A failure of go list or of
# scripts/gotool-pack.sh stops the gate immediately with a non-zero status.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
name=std
deftimeout=10m
mode=()
suffix=""
n=0
[ "${QNX8GO_LONG:-}" = 1 ] && n=$((n + 1))
[ -n "${QNX8GO_STD_USER:-}" ] && n=$((n + 1))
[ -n "${QNX8GO_STD_BUILDMODE:-}" ] && n=$((n + 1))
if [ $n -gt 1 ]; then
	echo "gate-std.sh: QNX8GO_LONG=1, QNX8GO_STD_USER and QNX8GO_STD_BUILDMODE each select a variant of the gate. Set one of them at most." >&2
	exit 2
fi
if [ -n "${QNX8GO_TEST_USER:-}" ]; then
	echo "gate-std.sh: QNX8GO_TEST_USER is set. The gate selects the user itself. Unset it, and use QNX8GO_STD_USER for the variant std-user." >&2
	exit 2
fi
if [ "${QNX8GO_LONG:-}" = 1 ]; then
	name=std-long
	deftimeout=60m
	export QNX8GO_TEST_ARGS="${QNX8GO_TEST_ARGS:+$QNX8GO_TEST_ARGS }-test.short=false"
elif [ -n "${QNX8GO_STD_USER:-}" ]; then
	if ! [[ $QNX8GO_STD_USER =~ ^[0-9]+:[0-9]+$ ]] || [ $((10#${QNX8GO_STD_USER%%:*})) -eq 0 ]; then
		echo "gate-std.sh: QNX8GO_STD_USER must be uid:gid of a user other than root, for example 1000:1000" >&2
		exit 2
	fi
	name=std-user
	export QNX8GO_TEST_USER=$QNX8GO_STD_USER
elif [ -n "${QNX8GO_STD_BUILDMODE:-}" ]; then
	if [ "$QNX8GO_STD_BUILDMODE" != pie ]; then
		echo "gate-std.sh: QNX8GO_STD_BUILDMODE must be pie" >&2
		exit 2
	fi
	name=std-pie
	mode=(-buildmode pie)
	# qnx-test.sh adds the build mode to the name of each log.
	suffix=-pie
fi
ev=$(qnx8go_gate_dir $name)

case "$QNX_ARCH" in
	x86_64)    goarch=amd64 ;;
	aarch64le) goarch=arm64 ;;
esac
pkgs=$(cd "$QNX8GO_GOROOT/src" && GOOS=qnx GOARCH=$goarch "$QNX8GO_GOROOT/bin/go" list \
	-f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' std | grep -v '^cmd/' | grep -v '^$') || exit 1

mkdir -p "$ev"
for p in $pkgs; do rm -f "$ev/${p//\//_}$suffix.txt"; done
rm -f "$ev/SUMMARY.txt" "$ev/SKIPS.txt"
qnx_ssh 'rm -rf /data/tmp/qnx8go-test.* /data/var/dumper/*.core' || true
export QNX8GO_GOTOOL=${QNX8GO_GOTOOL:-1}
if [ "$QNX8GO_GOTOOL" = 1 ]; then
	"$here/gotool-pack.sh" --cmd-src --ship >&2 || exit 1
fi
QNX8GO_TEST_TIMEOUT=${QNX8GO_TEST_TIMEOUT:-$deftimeout} "$here/qnx-test.sh" -v -goroot "${mode[@]}" -out "$ev" $pkgs | tee "$ev/SUMMARY.txt"
rc=${PIPESTATUS[0]}
"$here/evidence-slim.sh" "$ev" || { echo "evidence-slim.sh failed with exit status $?"; rc=1; }
"$here/test-table.sh" "$ev/SUMMARY.txt"
exit $rc
