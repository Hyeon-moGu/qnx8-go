#!/usr/bin/env bash
# Run Go package tests on the QNX target.
# Usage: scripts/qnx-test.sh [-out DIR] [-run REGEXP] [-v] [-goroot]
#          [-gotool] [-cgo] [-ldflags FLAGS] [-tags LIST] [-buildmode MODE]
#          PACKAGE...
#   -out DIR     where logs go (default evidence/$QNX_ARCH/tests/YYYY-MM-DD)
#   -run REGEXP  passed as -test.run
#   -v           passed as -test.v. The summary line then also counts the
#                top-level tests and examples that passed, skipped and
#                failed.
#   -goroot      ship the whole GOROOT/src tree to the target first. Tests
#                that read files of other packages need it, as many std
#                tests do. std-wide runs use it.
#   -gotool      run the tests with a go command on the target. The GOROOT
#                that scripts/gotool-pack.sh --cmd-src --ship put on the
#                target must be made from the same checkout. It becomes the
#                tree the tests run in, with its bin in PATH, and with
#                GOCACHE, GOPATH and HOME in the scratch directory. Nothing
#                else is shipped, and -goroot is implied because the tree
#                has the whole source. Tests that build and run programs
#                (testenv.MustHaveGoBuild) then run instead of skipping.
#                Off by default.
#   -cgo         build the test binaries with cgo: CGO_ENABLED=1, the GCC
#                driver of the SDP as CC (nto<arch>-gcc) and
#                -ldflags=-linkmode=external, so that every binary starts
#                through runtime/cgo, also for a package without C code. A
#                binary without the x_cgo_init of runtime/cgo (go tool nm)
#                is not run, and its package fails. Needs the SDP (QNX_SDP).
#                Without -cgo the binaries are pure Go (CGO_ENABLED=0).
#   -ldflags FLAGS  passed in -ldflags to go test -c, after
#                -linkmode=external with -cgo. -s removes the symbol table
#                that the x_cgo_init check reads, so -s fails with -cgo. Use
#                this option instead of -ldflags in GOFLAGS, which -ldflags
#                on the command line replaces.
#   -tags LIST   passed as -tags to go test -c, for example netcgo. The log
#                is then named PACKAGE-LIST.txt.
#   -buildmode MODE  passed as -buildmode to go test -c, for example pie.
#                The log is then named PACKAGE-MODE.txt.
# Environment:
#   QNX_ARCH, QNX8GO_WORK  see lib.sh
#   QNX8GO_TEST_TIMEOUT  -test.timeout value (default 10m)
#   QNX8GO_TEST_ARGS     extra arguments for the test binary
#   QNX8GO_TEST_ENV      extra environment for the test binary, as NAME=value
#                        words. They are set after the variables of the
#                        harness, so they can replace them, for example
#                        GOPROXY for tests that download test vectors.
#   QNX8GO_TMPDIR        TMPDIR for the tests (default the real path behind
#                        /tmp, see below)
#   QNX8GO_GOTOOL        1 acts as -gotool, so that the gates can pass it on
#   QNX8GO_GOTOOL_DIR    the shipped GOROOT (default /data/qnx8go/goroot)
#   QNX8GO_CGO           1 acts as -cgo
#   QNX8GO_TEST_USER     uid:gid, for example 1000:1000. The test binaries
#                        then run as that user and group, started with
#                        on -u, and each log has a "# test user:" line
#                        with what id prints for them. The user owns HOME
#                        in the scratch directory, and with -gotool also
#                        GOCACHE and GOPATH there. Everything that is
#                        shipped stays owned by root, as in a GOROOT that
#                        root installed. Unset, the tests run as root, the
#                        user that ssh logs in as.
#
# For each package, the script cross-compiles the test binary with the
# patched toolchain (go test -c, GOOS=qnx). It copies the binary and the
# testdata directory of the package to a scratch directory on the target,
# runs the binary there with -test.short, and saves the full output to a
# log file. The copy of the binary is checked by its size on the target. A
# failed copy is tried once more after 5 s. When that fails too, the log
# says so and the package fails without a run.
#
# The script prints one summary line per package: ok, FAIL (exit N), FAIL
# (not a cgo binary, -cgo only), FAIL (test binary not copied to the
# target), BUILD-FAIL or no-tests. It exits non-zero if any package did
# not pass. A package is ok only if the binary exited 0 and printed its
# final PASS line. The tests run with -test.paniconexit0,
# so a test that calls os.Exit(0) fails. no-tests means that the package
# has no test files, or that its binary ran no test, example or benchmark.
# The second case counts only without -run. The host kills a run that
# outlives the test timeout by more than two minutes (exit 124).
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"

out=$QNX8GO_ROOT/evidence/$QNX_ARCH/tests/$(date -u +%Y-%m-%d)
run=""
verbose=""
fullsrc=""
gotool=""
[ "${QNX8GO_GOTOOL:-}" = 1 ] && gotool=1
cgo=""
[ "${QNX8GO_CGO:-}" = 1 ] && cgo=1
tags=""
ldflags=""
buildmode=""
while [ $# -gt 0 ]; do
	case "$1" in
	-out) out=$2; shift 2 ;;
	-run) run=$2; shift 2 ;;
	-v) verbose=1; shift ;;
	-goroot) fullsrc=1; shift ;;
	-gotool) gotool=1; shift ;;
	-cgo) cgo=1; shift ;;
	-ldflags) ldflags=$2; shift 2 ;;
	-tags) tags=$2; shift 2 ;;
	-buildmode) buildmode=$2; shift 2 ;;
	-*) echo "unknown flag $1" >&2; exit 2 ;;
	*) break ;;
	esac
done
if [ $# -eq 0 ]; then
	echo "usage: $0 [-out DIR] [-run REGEXP] [-v] [-goroot] [-gotool] [-cgo] [-ldflags FLAGS] [-tags LIST] [-buildmode MODE] PACKAGE..." >&2
	exit 2
fi
mkdir -p "$out"

case "$QNX_ARCH" in
	x86_64)    goarch=amd64 ;;
	aarch64le) goarch=arm64 ;;
esac
go=$QNX8GO_GOROOT/bin/go
# The build environment of the test binaries: pure Go unless -cgo.
buildenv="CGO_ENABLED=0"
if [ -n "$cgo" ]; then
	qnx_sdp_env
	case "$QNX_ARCH" in
		x86_64)    cc=ntox86_64-gcc ;;
		aarch64le) cc=ntoaarch64-gcc ;;
	esac
	buildenv="CGO_ENABLED=1 CC=$cc"
	# A test binary of a package without C code is linked internally,
	# without runtime/cgo, unless external linking is asked for.
	ldflags="-linkmode=external${ldflags:+ $ldflags}"
fi
# The build flags as printed in the log header.
case "$ldflags" in
	"") buildflags="" ;;
	*" "*) buildflags=" -ldflags='$ldflags'" ;;
	*) buildflags=" -ldflags=$ldflags" ;;
esac
buildflags+="${tags:+ -tags $tags}"
buildflags+="${buildmode:+ -buildmode=$buildmode}"
timeout=${QNX8GO_TEST_TIMEOUT:-10m}
# The host-side limit in seconds is the test timeout plus two minutes, so
# that the timeout panic of the test binary can be printed.
case "$timeout" in
	*h) hostlimit=$(( ${timeout%h} * 3600 )) ;;
	*m) hostlimit=$(( ${timeout%m} * 60 )) ;;
	*s) hostlimit=${timeout%s} ;;
	*) echo "QNX8GO_TEST_TIMEOUT must be an integer with h, m or s" >&2; exit 2 ;;
esac
hostlimit=$((hostlimit + 120))
tuser=${QNX8GO_TEST_USER:-}
if [ -n "$tuser" ] && ! [[ $tuser =~ ^[0-9]+:[0-9]+$ ]]; then
	echo "QNX8GO_TEST_USER must be uid:gid, for example 1000:1000" >&2
	exit 2
fi
rbase=/data/tmp/qnx8go-test.$$
tmp=$(mktemp -d)

checkout=$(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)
dirty=$(cd "$QNX8GO_GOROOT" && [ -n "$(git status --porcelain --untracked-files=no)" ] && echo " (dirty)")

# Tests run from a GOROOT-shaped tree on the target. Some tests locate
# files relative to it, for example the time tests load
# ../../lib/time/zoneinfo.zip. Others open their sources by the absolute
# path compiled into the binary (TestTracebackSystem of runtime). So the
# tree lives in $rbase/goroot and is made visible at the GOROOT path of the
# host with a QNX path-manager link (ln -sP). Such a link needs no writable
# root file system, and it is removed afterwards. The zoneinfo.zip of Go is
# also exported as ZONEINFO, so that the tests do not depend on zone files
# of the target.
rroot=$QNX8GO_GOROOT
trap 'rm -rf "$tmp"; qnx_ssh "rm -f $rroot; rm -rf $rbase" >/dev/null 2>&1' EXIT
gtenv=""
if [ -n "$gotool" ]; then
	# The shipped GOROOT must come from this checkout, so that the test
	# binaries and the go command on the target see the same sources.
	gt=${QNX8GO_GOTOOL_DIR:-/data/qnx8go/goroot}
	want="$(cd "$QNX8GO_GOROOT" && git rev-parse HEAD)$( [ -z "$dirty" ] || echo ' dirty')"
	have=$(qnx_ssh "cat $gt/.qnx8go-checkout 2>/dev/null")
	if [ "$have" != "$want" ] || ! qnx_ssh "[ -x $gt/bin/go ] && [ -d $gt/src/cmd ]"; then
		echo "-gotool: $gt on the target is from '${have:-nothing}', not '$want', or lacks bin/go or src/cmd. Run scripts/gotool-pack.sh --cmd-src --ship." >&2
		exit 1
	fi
	fullsrc=1
	gtenv=" PATH=$rroot/bin:\$PATH GOCACHE=$rbase/gocache GOPATH=$rbase/gopath HOME=$rbase/home GOTOOLCHAIN=local GOPROXY=off"
	qnx_ssh "mkdir -p $rbase/gocache $rbase/gopath $rbase/home && rm -f $rroot && ln -sP $gt $rroot" || exit 1
else
qnx_ssh "mkdir -p $rbase/goroot/lib/time && rm -f $rroot && ln -sP $rbase/goroot $rroot" || exit 1
qnx_ssh "cat > $rroot/lib/time/zoneinfo.zip" < "$QNX8GO_GOROOT/lib/time/zoneinfo.zip"
if [ -n "$fullsrc" ]; then
	# The whole source tree (no binaries or build output).
	tar -C "$QNX8GO_GOROOT" --exclude=.git -czf - src |
		qnx_ssh "gzip -dc | tar -C $rroot -xf -"
else
	# Shared test data used by several packages (net reads ../testdata).
	tar -C "$QNX8GO_GOROOT/src" -cf - testdata | qnx_ssh "mkdir -p $rroot/src && tar -C $rroot/src -xf -"
fi
fi

# A test user owns its HOME, GOCACHE and GOPATH in the scratch directory.
# With -gotool, gtenv already points the tests there. Without it, only HOME
# is set, so that the tests do not see the one of root. The id line is
# taken once, and a user that on -u cannot start stops the script here.
userenv=""
asuser=""
tuserid=""
if [ -n "$tuser" ]; then
	if ! tuserid=$(qnx_ssh "mkdir -p $rbase/gocache $rbase/gopath $rbase/home && chown $tuser $rbase/gocache $rbase/gopath $rbase/home && on -u $tuser id") || [ -z "$tuserid" ]; then
		echo "QNX8GO_TEST_USER=$tuser: making the directories of the user or on -u $tuser id failed on the target" >&2
		exit 1
	fi
	[ -n "$gotool" ] || userenv=" HOME=$rbase/home"
	asuser="on -u $tuser "
fi

# Temporary files go to the real path behind /tmp (pwd -P). getsockname
# reports an AF_UNIX socket name with symbolic links resolved
# (qnx/tests/facts/sockfacts.c, step 3). Net tests that compare the name
# of a bound socket with the path they bound would otherwise fail.
tmpdir=${QNX8GO_TMPDIR:-$(qnx_ssh "cd /tmp && pwd -P")}

failed=0
for pkg in "$@"; do
	name=${pkg//\//_}
	[ -z "$tags" ] || name+="-${tags//,/+}"
	[ -z "$buildmode" ] || name+="-$buildmode"
	log=$out/$name.txt
	shown=${log#"$QNX8GO_ROOT/"}
	bin=$tmp/$name.test
	start=$SECONDS

	args="-test.short -test.timeout=$timeout -test.paniconexit0"
	[ -n "$run" ] && args+=" -test.run=$(printf '%q' "$run")"
	[ -n "$verbose" ] && args+=" -test.v"
	[ -n "${QNX8GO_TEST_ARGS:-}" ] && args+=" $QNX8GO_TEST_ARGS"

	{
		echo "# go test $pkg on QNX ($QNX_ARCH), generated by scripts/qnx-test.sh"
		echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
		echo "# upstream: $(upstream_get tag), checkout $checkout$dirty"
		echo "# target: $(qnx_ssh uname -a)"
		echo "# test binary args: $args"
		[ -z "$tuser" ] || echo "# test user: $tuserid (on -u $tuser)"
		[ -z "$cgo$tags$ldflags$buildmode" ] || echo "# test binary build: $buildenv$buildflags"
		[ -z "${QNX8GO_TEST_ENV:-}" ] || echo "# extra environment: $QNX8GO_TEST_ENV"
		echo "# target memory: $(qnx_ssh "pidin info | head -1" | grep -o 'FreeMem:[0-9]*[MG]B/[0-9]*[MG]B' | cut -d/ -f2)"
		qnx8go_target_header
		if [ -n "$gotool" ]; then
			echo "# go command on the target: yes (GOROOT shipped by scripts/gotool-pack.sh)"
		else
			echo "# go command on the target: no (tests that need it skip)"
		fi
		echo
	} > "$log"

	# shellcheck disable=SC2086 # buildenv is split into its words on purpose
	if ! (cd "$QNX8GO_GOROOT/src" && env GOOS=qnx GOARCH=$goarch $buildenv \
		"$go" test -c ${tags:+-tags "$tags"} ${ldflags:+-ldflags="$ldflags"} ${buildmode:+-buildmode="$buildmode"} -o "$bin" "$pkg") >> "$log" 2>&1; then
		qnx8go_scrub "$log"
		echo "BUILD-FAIL $pkg (see $shown)"
		failed=1
		continue
	fi
	if [ ! -f "$bin" ]; then
		echo "no test files" >> "$log"
		echo "no-tests   $pkg"
		continue
	fi
	# With -cgo the binary must be a cgo binary, with runtime/cgo linked
	# in. runtime/cgo brings x_cgo_init.
	if [ -n "$cgo" ]; then
		# Not grep -q, because with pipefail an nm killed by SIGPIPE would
		# fail.
		if "$go" tool nm "$bin" 2>>"$log" | grep ' x_cgo_init$' >/dev/null; then
			echo "# cgo check: go tool nm finds x_cgo_init (runtime/cgo) in the test binary" >> "$log"
		else
			echo "# cgo check: go tool nm finds no x_cgo_init (runtime/cgo) in the test binary. Not a cgo binary, not run." >> "$log"
			qnx8go_scrub "$log"
			echo "FAIL       $pkg (not a cgo binary: no x_cgo_init in the test binary, not run; see $shown)"
			failed=1
			continue
		fi
	fi

	rdir=$rroot/src/$pkg
	# The copy counts only when the file on the target has the size of the
	# binary. Without that check a lost copy looked like a failing test, in
	# which the shell or on did not find ./test.
	size=$(stat -c %s "$bin")
	copied=""
	for try in 1 2; do
		qnx_ssh "mkdir -p $rdir && cat > $rdir/test && chmod +x $rdir/test && [ \$(wc -c < $rdir/test) -eq $size ]" < "$bin"
		crc=$?
		if [ $crc -eq 0 ]; then
			copied=1
			break
		fi
		echo "# copy $try of the test binary ($size bytes) to the target failed, exit status $crc" >> "$log"
		[ $try -eq 2 ] || sleep 5
	done
	if [ -z "$copied" ]; then
		echo "the test binary is not on the target after two copies. The test did not run." >> "$log"
		if [ -n "$fullsrc" ]; then
			qnx_ssh "rm -f $rdir/test" >/dev/null 2>&1 || true
		else
			qnx_ssh "rm -rf $rdir" >/dev/null 2>&1 || true
		fi
		qnx8go_scrub "$log"
		echo "FAIL       $pkg (test binary not copied to the target, not run, see $shown)"
		failed=1
		continue
	fi
	# Ship the files of the package and its testdata directory. Some tests
	# and examples read their source files. Other subdirectories are
	# created empty, because some tests list the package directory.
	# TestReadDir of os expects to see "exec".
	src=$QNX8GO_GOROOT/src/$pkg
	[ -n "$fullsrc" ] || (cd "$src" && find . -maxdepth 1 -type f -print0 | xargs -0 tar -cf - $( [ -d testdata ] && echo testdata )) |
		qnx_ssh "tar -C $rdir -xf -"
	subdirs=$(cd "$src" && find . -mindepth 1 -maxdepth 1 -type d ! -name testdata -printf '%f ')
	[ -n "$subdirs" ] && [ -z "$fullsrc" ] && qnx_ssh "cd $rdir && mkdir -p $subdirs"

	# With -gotool the programs that tests build and crash on purpose
	# leave core files. Those written during the run are removed after it.
	[ -n "$gotool" ] && qnx_ssh "ls /data/var/dumper 2>/dev/null" | sort > "$tmp/dump0"
	runstart=$(wc -l < "$log")
	timeout -k 30 "$hostlimit" \
		bash -c '. "$1/lib.sh"; qnx_ssh "$2"' _ "$here" \
		"cd $rdir && TMPDIR=$tmpdir GOROOT=$rroot ZONEINFO=$rroot/lib/time/zoneinfo.zip$gtenv$userenv ${QNX8GO_TEST_ENV:-} ${asuser}./test $args" >> "$log" 2>&1
	rc=$?
	[ $rc -eq 124 ] && echo "host timeout after ${hostlimit}s" >> "$log"
	# NUL bytes in the output (the tests of cmd/go and
	# cmd/internal/test2json print some) are dropped here, so that bash
	# does not warn about them.
	output=$(tail -n +$((runstart + 1)) "$log" | tr -d '\000')
	# Remove the test binary, and without -goroot also the package files.
	if [ -n "$fullsrc" ]; then
		qnx_ssh "rm -f $rdir/test /data/var/dumper/test.core" >/dev/null 2>&1 || true
	else
		qnx_ssh "rm -rf $rdir; rm -f /data/var/dumper/test.core" >/dev/null 2>&1 || true
	fi
	if [ -n "$gotool" ]; then
		qnx_ssh "ls /data/var/dumper 2>/dev/null" | sort > "$tmp/dump1"
		cores=$(comm -13 "$tmp/dump0" "$tmp/dump1" | tr '\n' ' ')
		[ -n "$cores" ] && qnx_ssh "cd /data/var/dumper && rm -f $cores" >/dev/null 2>&1
	fi
	echo "exit status: $rc" >> "$log"
	qnx8go_scrub "$log"

	dur=$((SECONDS - start))
	counts=""
	if [ -n "$verbose" ]; then
		# Top-level results only (subtests are indented).
		np=$(grep -c '^--- PASS' <<<"$output")
		ns=$(grep -c '^--- SKIP' <<<"$output")
		nf=$(grep -c '^--- FAIL' <<<"$output")
		counts=" [pass $np skip $ns fail $nf]"
	fi
	if [ $rc -eq 0 ] && ! grep -qx PASS <<<"$output"; then
		echo "FAIL       $pkg (exit 0 without a PASS line, ${dur}s, see $shown)"
		failed=1
	elif [ $rc -eq 0 ] && [ -z "$run" ] && grep -q '^testing: warning: no tests to run' <<<"$output"; then
		echo "no-tests   $pkg (${dur}s, binary ran no tests)"
	elif [ $rc -eq 0 ]; then
		echo "ok         $pkg (${dur}s)$counts"
	else
		echo "FAIL       $pkg (exit $rc, ${dur}s, see $shown)$counts"
		failed=1
	fi
done
exit $failed
