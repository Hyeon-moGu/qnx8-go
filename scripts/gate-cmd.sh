#!/usr/bin/env bash
# Every package of go list cmd that has tests goes through go test -short -v
# on the QNX target, with the go command on the target. Logs go to
# evidence/$QNX_ARCH/cmd/, one per package, and the summary to
# evidence/$QNX_ARCH/cmd/SUMMARY.txt. scripts/test-table.sh turns the
# summary into a table. cmd results are published from a target started
# with QNX8GO_TARGET_RAM=6G, because cmd/cover and cmd/internal/testdir run
# out of memory with 2 GB. On any other boot, or with another memory size,
# the logs go outside the repository (qnx8go_gate_dir in lib.sh).
# Usage: scripts/gate-cmd.sh
# Environment: QNX_ARCH, QNX8GO_WORK (see lib.sh)
#   QNX8GO_GOTOOL      1 or unset. The tests of cmd build and run programs
#                      with the go command, so the gate always builds the
#                      toolchain and ships it with scripts/gotool-pack.sh
#                      --cmd-src --ship. With 0 the gate stops with exit
#                      status 2.
#   QNX8GO_GOTOOL_DIR  the GOROOT on the target (default
#                      /data/qnx8go/goroot). GOROOT/test is copied into it
#                      too, because cmd/internal/testdir and TestStdKen of
#                      cmd/compile/internal/types2 read it.
#   QNX8GO_TEST_TIMEOUT  unset, each package has its own limit, made for
#                      the x86_64 target:
#                        90m  cmd/go, cmd/internal/testdir
#                        40m  cmd/compile, cmd/compile/internal/test,
#                             cmd/link, cmd/api, cmd/dist
#                        20m  cmd/compile/internal/ssa,
#                             cmd/compile/internal/types2,
#                             cmd/go/internal/*, cmd/internal/moddeps,
#                             cmd/vet, cmd/cover, cmd/objdump, cmd/nm,
#                             cmd/pack, cmd/addr2line, cmd/trace,
#                             cmd/pprof, cmd/covdata
#                        10m  every other package
#                      Set, it is the limit of every package.
#   QNX8GO_CMD_PKGS    a grep -E expression on import paths, for trying
#                      the gate. Only the packages that match run, and a
#                      "#" line of the summary says so.
# The tests run as root. The gate stops with exit status 2 when
# QNX8GO_TEST_USER is set.
#
# cmd/go/internal/verylongtest is left out. With -test.short its TestMain
# returns before any test runs, without a PASS line, which qnx-test.sh
# counts as a failure. A "#" line of the summary says so.
#
# scripts/qnx-test.sh runs once per package, with -v -gotool and the limit
# of the package. The gate appends "[timeout LIMIT]" to its result line.
# When qnx-test.sh ends without a result line for the package (for example
# when ssh fails while it checks the GOROOT on the target), the gate writes
# what qnx-test.sh printed to the log of the package, and the result line
# is "FAIL ... (no result from qnx-test.sh, ...)".
#
# The toolchain must be built first (scripts/build-go.sh). The old logs of
# the gate are removed before the run, and other files are kept. On the
# target, the gate also removes every /data/tmp/qnx8go-test.* directory and
# every core file in /data/var/dumper when it starts. After the run,
# scripts/evidence-slim.sh keeps SUMMARY.txt, SKIPS.txt and the full logs of
# the packages that did not pass.
#
# The exit status is non-zero when a package did not pass or when
# scripts/evidence-slim.sh failed. A failure of go list, of
# scripts/gotool-pack.sh or of the copy of GOROOT/test stops the gate
# immediately with a non-zero status.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"

if [ "${QNX8GO_GOTOOL:-1}" != 1 ]; then
	echo "gate-cmd.sh: the tests of cmd need the go command on the target. Unset QNX8GO_GOTOOL or set it to 1." >&2
	exit 2
fi
export QNX8GO_GOTOOL=1
if [ -n "${QNX8GO_TEST_USER:-}" ]; then
	echo "gate-cmd.sh: QNX8GO_TEST_USER is set. The cmd tests run as root. Unset it." >&2
	exit 2
fi
if [ -n "${QNX8GO_TEST_TIMEOUT:-}" ] && ! [[ $QNX8GO_TEST_TIMEOUT =~ ^[0-9]+[hms]$ ]]; then
	echo "gate-cmd.sh: QNX8GO_TEST_TIMEOUT must be an integer with h, m or s" >&2
	exit 2
fi

# cmdtimeout PACKAGE prints the time limit of the package.
cmdtimeout() {
	case "$1" in
	cmd/go | cmd/internal/testdir)
		echo 90m ;;
	cmd/compile | cmd/compile/internal/test | cmd/link | cmd/api | cmd/dist)
		echo 40m ;;
	cmd/compile/internal/ssa | cmd/compile/internal/types2 | cmd/go/internal/* | \
	cmd/internal/moddeps | cmd/vet | cmd/cover | cmd/objdump | cmd/nm | cmd/pack | \
	cmd/addr2line | cmd/trace | cmd/pprof | cmd/covdata)
		echo 20m ;;
	*)
		echo 10m ;;
	esac
}

case "$QNX_ARCH" in
	x86_64)    goarch=amd64 ;;
	aarch64le) goarch=arm64 ;;
esac
all=$(cd "$QNX8GO_GOROOT/src" && GOOS=qnx GOARCH=$goarch "$QNX8GO_GOROOT/bin/go" list \
	-f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' cmd | grep -v '^$') || exit 1
notes=("# cmd/go/internal/verylongtest is left out: with -test.short its TestMain returns before any test runs, without a PASS line.")
pkgs=$(grep -vx 'cmd/go/internal/verylongtest' <<<"$all")
if [ -n "${QNX8GO_CMD_PKGS:-}" ]; then
	pkgs=$(grep -E -- "$QNX8GO_CMD_PKGS" <<<"$pkgs") || {
		echo "gate-cmd.sh: QNX8GO_CMD_PKGS='$QNX8GO_CMD_PKGS' matches no package" >&2
		exit 2
	}
	notes+=("# only the $(wc -l <<<"$pkgs") packages that match QNX8GO_CMD_PKGS='$QNX8GO_CMD_PKGS' ran, of the $(wc -l <<<"$all") under cmd with tests.")
fi
ev=$(qnx8go_gate_dir cmd)

mkdir -p "$ev"
for p in $all; do rm -f "$ev/${p//\//_}.txt"; done
rm -f "$ev/SUMMARY.txt" "$ev/SKIPS.txt"
qnx_ssh 'rm -rf /data/tmp/qnx8go-test.* /data/var/dumper/*.core' || true
"$here/gotool-pack.sh" --cmd-src --ship >&2 || exit 1
gt=${QNX8GO_GOTOOL_DIR:-/data/qnx8go/goroot}
echo "\$ ship GOROOT/test to the target: $gt/test" >&2
tar -C "$QNX8GO_GOROOT" --exclude=.git -czf - test | qnx_ssh "rm -rf $gt/test && gzip -dc | tar -C $gt -xf -" || {
	echo "gate-cmd.sh: the copy of GOROOT/test to $gt/test failed" >&2
	exit 1
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
checkout=$(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)
dirty=$(cd "$QNX8GO_GOROOT" && [ -n "$(git status --porcelain --untracked-files=no)" ] && echo " (dirty)")
rc=0
for pkg in $pkgs; do
	to=${QNX8GO_TEST_TIMEOUT:-$(cmdtimeout "$pkg")}
	QNX8GO_TEST_TIMEOUT=$to "$here/qnx-test.sh" -v -gotool -out "$ev" "$pkg" >"$tmp/out" 2>"$tmp/err"
	r=$?
	cat "$tmp/err" >&2
	line=$(awk -v p="$pkg" '($1 == "ok" || $1 == "FAIL" || $1 == "BUILD-FAIL" || $1 == "no-tests") && $2 == p' "$tmp/out")
	if [ -z "$line" ]; then
		log=$ev/${pkg//\//_}.txt
		if [ ! -f "$log" ]; then
			{
				echo "# go test $pkg on QNX ($QNX_ARCH), generated by scripts/gate-cmd.sh"
				echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
				echo "# upstream: $(upstream_get tag), checkout $checkout$dirty"
				echo
			} >"$log"
		fi
		{
			echo "scripts/qnx-test.sh ended with exit status $r and without a result line for $pkg. It printed:"
			cat "$tmp/out" "$tmp/err"
		} >>"$log"
		qnx8go_scrub "$log"
		line="FAIL       $pkg (no result from qnx-test.sh, exit $r, see ${log#"$QNX8GO_ROOT/"})"
		r=1
	fi
	echo "$line [timeout $to]" | tee -a "$ev/SUMMARY.txt"
	[ "$r" -eq 0 ] || rc=1
done

"$here/evidence-slim.sh" "$ev" || { echo "evidence-slim.sh failed with exit status $?"; rc=1; }
# The notes go to the end of the header that evidence-slim.sh wrote, or to
# the end of the summary when there is no header. A "#" first line would
# keep evidence-slim.sh from writing its header.
if head -1 "$ev/SUMMARY.txt" | grep -q '^#'; then
	NOTES=$(printf '%s\n' "${notes[@]}") awk '
		!done && !/^#/ { print ENVIRON["NOTES"]; done = 1 }
		{ print }
		END { if (!done) print ENVIRON["NOTES"] }
	' "$ev/SUMMARY.txt" >"$tmp/sum"
else
	{ cat "$ev/SUMMARY.txt"; printf '%s\n' "${notes[@]}"; } >"$tmp/sum"
fi
cat "$tmp/sum" >"$ev/SUMMARY.txt"
"$here/test-table.sh" "$ev/SUMMARY.txt"
exit $rc
