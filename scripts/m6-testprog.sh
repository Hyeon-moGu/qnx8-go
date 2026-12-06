#!/usr/bin/env bash
# Adapted run of the runtime's cgo test program on the target:
# runtime/testdata/testprogcgo built on the host for qnx, each entry point
# that the runtime's tests use run on the target, and its output checked
# against what the test expects.
#
# The runtime's tests (crash_cgo_test.go, coro_test.go, metrics_cgo_test.go,
# trace_cgo_test.go, crash_test.go) build testprogcgo with the go command
# and a C compiler on the machine where they run, run one entry point and
# check its output. The target has no C compiler, so there they skip. This
# script splits the work: the build on the host, the runs on the target,
# the checks on the host. qnx/tests/cgo/testprogcgo.tsv has one row per use
# of testprogcgo: the test, the entry point, the environment the test sets,
# what the test checks, and whether the row is run (its header explains the
# columns, the checks and the reasons for rows that are not run).
#
# Before anything runs, the table is checked against the Go tree: the
# script finds every function of src/runtime/*_test.go that names
# "testprogcgo", the testprogcgo entry points it (or a helper it calls on
# that line, or for a helper that receives the entry point, its callers)
# names, and requires a row for each (function, entry point) pair; a row
# for a pair the tree no longer has, for a test function that does not
# exist or for an entry point testprogcgo does not register is an error.
#
# Build: in $QNX8GO_GOROOT/src/runtime/testdata/testprogcgo with
# $QNX8GO_GOROOT/bin/go, GOOS=qnx, CGO_ENABLED=1 and the SDP's GCC driver
# (ntox86_64-gcc, ntoaarch64-gcc), and with an -overlay that leaves the Go
# tree unchanged and adapts two sources to the QNX 8.0 C library:
#   eintr.go        SA_RESTART defined as 0 after <signal.h> when that header
#                   does not define it: QNX 8.0's <signal.h> has no
#                   SA_RESTART, so the entry point's "clear SA_RESTART" is a
#                   no-op there
#   stackswitch.go, stackswitch.c
#                   left out: they need getcontext, makecontext and
#                   swapcontext, which the QNX 8.0 C library does not
#                   provide (their entry point is not run)
# TestSecretCgo's build (GOEXPERIMENT=runtimesecret) is made the same way.
#
# Runs: in a scratch directory on the target, with TMPDIR set to it, the
# environment of the row, and RUNTIME_TEST_SHORT=1 for the rows that the
# test runs through runTestProg (as go test -short does). Standard output
# and standard error go to one file, as with CombinedOutput. An entry that
# outlives the timeout is sent SIGQUIT (its goroutine dump lands in the
# output), SIGKILL 5 s later, and fails. CPU profiles and execution traces
# that entries write are fetched and examined on the host with go tool
# pprof and go tool trace.
#
# Prints for each row the test, the command and PASS, FAIL (with the output
# and what was expected) or NOT-RUN (with the reason), then
# "pass N, fail N, not run N", and exits non-zero if a row failed, a build
# failed or the table is not complete. On exit the scratch directory on the
# target is removed, and so are, by name, the core files that the entries
# left in /data/var/dumper.
#
# Usage: scripts/m6-testprog.sh [-run REGEXP] > FILE
#   -run REGEXP  only the rows whose test column matches REGEXP (grep -E);
#                the table is still checked as a whole
# Environment: QNX_ARCH, QNX_SDP, QNX8GO_WORK (see lib.sh);
#   M6TP_TIMEOUT     seconds an entry may run (default 120; the emulated
#                    aarch64le target needs 10 to 30 times more)
#   M6TP_LONG=1      as go test without -short: no RUNTIME_TEST_SHORT, and
#                    the rows not run for "short" run
#   M6TP_ALL=1       also run the rows not run for os-only:... (the test
#                    skips on qnx): their result is printed and counted
#                    like any other; an entry point that is not in the qnx
#                    build is reported as not run
#   M6TP_TARGET_DIR  where the scratch directory is made on the target
#                    (default /data/tmp)
#   M6TP_OUTPUT_LINES  lines of a failing entry's output printed (default 200)
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
qnx_sdp_env
# The ssh runs under timeout(1) start a new shell that sources lib.sh.
export QNX_ARCH QNX8GO_SSH_PORT QNX8GO_SSH_KEY

filter=""
while [ $# -gt 0 ]; do
	case "$1" in
	-run) filter=$2; shift 2 ;;
	*) echo "usage: $0 [-run REGEXP]" >&2; exit 2 ;;
	esac
done

case "$QNX_ARCH" in
	x86_64)    goarch=amd64; cc=ntox86_64-gcc ;;
	aarch64le) goarch=arm64; cc=ntoaarch64-gcc ;;
esac
go=$QNX8GO_GOROOT/bin/go
table=$QNX8GO_ROOT/qnx/tests/cgo/testprogcgo.tsv
rt=$QNX8GO_GOROOT/src/runtime
src=$rt/testdata/testprogcgo
limit=${M6TP_TIMEOUT:-120}
long=${M6TP_LONG:-0}
all=${M6TP_ALL:-0}
maxlines=${M6TP_OUTPUT_LINES:-200}
tmp=$(mktemp -d)
rdir=${M6TP_TARGET_DIR:-/data/tmp}/m6tp.$$
# Names of the binaries on the target (all start with m6tp-: the core files
# and processes of this script are found by that prefix).
declare -A binname=([default]=m6tp-testprogcgo [secret]=m6tp-testprogcgo-secret)
bins="${binname[default]} ${binname[secret]}"

# Nothing printed names the host account: the Go tree, the repository and
# the home directory are rewritten (paths compiled into the binaries show
# up in tracebacks and trace stacks).
scrub() {
	sed -e "s#$QNX8GO_GOROOT/#\$GOROOT/#g" -e "s#$QNX8GO_ROOT/#\$QNX8GO_ROOT/#g" \
		-e "s#$HOME/#/home/user/#g" -e "s#$HOME\$#/home/user#g" -e "s#$tmp/#\$tmp/#g"
}

# The awk program that derives the uses of testprogcgo from the runtime's
# test sources; prints "FUNCTION<TAB>ENTRY" (ENTRY "?" when none is named).
read -r -d '' uses_awk <<'EOF'
BEGIN { while ((getline l < regfile) > 0) reg[l] = 1 }
FNR == 1 { fn = "" }
/^func [A-Za-z_][A-Za-z0-9_]*\(/ { fn = $2; sub(/\(.*/, "", fn); defined[fn] = 1 }
/^func \(/ { fn = "" }
{
	line = $0
	sub(/(^|[ \t])\/\/.*/, "", line)
	if (fn == "") next
	body[fn] = body[fn] "\n" line
	if (line ~ /testprogcgo"/) { site[fn] = 1; sline[fn] = sline[fn] "\n" line }
}
function regnames(s,   out, m) {
	out = ""
	while (match(s, /"[A-Za-z0-9_]+"/)) {
		m = substr(s, RSTART + 1, RLENGTH - 2)
		if ((m in reg) && index(out " ", " " m " ") == 0) out = out " " m
		s = substr(s, RSTART + RLENGTH)
	}
	return out
}
function callees(s,   out, m) {
	out = ""
	while (match(s, /[A-Za-z_][A-Za-z0-9_]*\(/)) {
		m = substr(s, RSTART, RLENGTH - 1)
		if ((m in defined) && m !~ /^(runTestProg|runBuiltTestProg|runBuiltTestProgErr|buildTestProg)$/) out = out " " m
		s = substr(s, RSTART + RLENGTH)
	}
	return out
}
function emit(f, e,   n, a, i) { n = split(e, a, " "); for (i = 1; i <= n; i++) print f "\t" a[i] }
END {
	for (f in site) {
		e = regnames(body[f])
		n = split(callees(sline[f]), cs, " ")
		for (i = 1; i <= n; i++) e = e regnames(body[cs[i]])
		if (e != "") { emit(f, e); continue }
		if (f ~ /^Test/) { print f "\t?"; continue }
		# A helper that gets the entry point from its callers.
		for (c in body) {
			if (c == f) continue
			nl = split(body[c], L, "\n")
			for (j = 1; j <= nl; j++) {
				if (index(L[j], f "(") == 0) continue
				ce = regnames(L[j])
				if (ce != "") emit(c, ce); else print c "\t?"
			}
		}
	}
}
EOF

# findTrace of crash_cgo_test.go on "go tool pprof -traces" output: prints
# the last function of the first trace that starts with TOP.
read -r -d '' findtrace_awk <<'EOF'
/^---/ {
	if (state == 0) { state = 1; n = 0; next }
	if (n > 0 && !found && t[1] == top) { found = 1; last = t[n] }
	n = 0
	next
}
state == 1 { nf = split($0, f, " "); if (nf > 0) t[++n] = f[nf] }
END { if (found) print last; else exit 1 }
EOF

# The stacks of the log events of category CAT in "go tool trace
# -d=parsed" output, as function and file:line lines (no PCs), each
# event's lines prefixed with its number; ends with "events N".
read -r -d '' tracelog_awk <<'EOF'
/ Log Time=/ && index($0, "Category=\"" cat "\"") { n++; want = 1; instack = 0; next }
want && /^Stack=/ { instack = 1; next }
instack && /^\t/ { l = $0; sub(/ @ 0x[0-9a-f]+$/, "", l); print n ":" l; next }
{ want = 0; instack = 0 }
END { print "events " n + 0 }
EOF

main() {
	local pass=0 fail=0 notrun=0 tablebad=0 buildbad=0

	cleanup() {
		qnx_ssh "slay -f -Q -s KILL $bins >/dev/null 2>&1; rm -rf $rdir" </dev/null >/dev/null 2>&1 || true
		if [ -f "$tmp/dump0" ]; then
			sleep 2
			qnx_ssh "ls -l /data/var/dumper 2>/dev/null" </dev/null | sort >"$tmp/dump1"
			local cores
			cores=$(comm -13 "$tmp/dump0" "$tmp/dump1" | awk '{print $NF}' | grep '^m6tp-' | sort -u | tr '\n' ' ')
			if [ -n "$cores" ]; then
				echo "# core files written by the entries, removed: $cores"
				qnx_ssh "cd /data/var/dumper && rm -f $cores" </dev/null >/dev/null 2>&1 || true
			fi
		fi
		rm -rf "$tmp"
	}
	trap cleanup EXIT

	local checkout dirty
	checkout=$(cd "$QNX8GO_GOROOT" && git rev-parse --short HEAD)
	dirty=$(cd "$QNX8GO_GOROOT" && [ -n "$(git status --porcelain --untracked-files=no)" ] && echo " (dirty)")
	echo "# testprogcgo entry points on QNX ($QNX_ARCH), generated by scripts/m6-testprog.sh"
	echo "# date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo "# upstream: $(upstream_get tag) ($(upstream_get commit))"
	echo "# toolchain: $("$go" version), checkout at $checkout$dirty"
	echo "# C compiler: $($cc --version | head -1)"
	echo "# target: $(qnx_ssh uname -a </dev/null)"
	[ ! -s "$QNX8GO_IMAGE_DIR/output/target.opts" ] || echo "# target started with: $(cat "$QNX8GO_IMAGE_DIR/output/target.opts")"
	echo "# table: qnx/tests/cgo/testprogcgo.tsv"
	echo "# mode: $([ "$long" = 1 ] && echo "long (no RUNTIME_TEST_SHORT)" || echo "short (RUNTIME_TEST_SHORT=1, as go test -short)")$([ "$all" = 1 ] && echo ", rows for other OSes run too (M6TP_ALL=1)"), timeout ${limit}s per entry${filter:+, rows matching /$filter/}"

	# --- The table against the tree.
	echo
	echo "# table check"
	grep -ho 'register\(Init\)\{0,1\}("[A-Za-z0-9_]*"' "$src"/*.go | sed 's/.*("//; s/"$//' | sort -u >"$tmp/registered"
	awk -v regfile="$tmp/registered" "$uses_awk" "$rt"/*_test.go | sort -u >"$tmp/uses"
	if awk -F'\t' '!/^#/ && NF != 10 { bad = 1; print "TABLE: line " NR " has " NF " fields, not 10" } END { exit bad }' "$table"; then :; else tablebad=$((tablebad + 1)); fi
	awk -F'\t' '!/^#/ && $1 != "test" && NF == 10' "$table" >"$tmp/rows"
	cut -f2,5 "$tmp/rows" | sort -u >"$tmp/rowkeys"
	local site entry t
	while IFS=$'\t' read -r site entry; do
		if [ "$entry" = "?" ]; then
			cut -f1 "$tmp/rowkeys" | grep -qx -- "$site" || { echo "TABLE: no row for $site, which uses testprogcgo (entry point not found in its source)"; tablebad=$((tablebad + 1)); }
		elif ! grep -qxF -- "$site"$'\t'"$entry" "$tmp/rowkeys"; then
			echo "TABLE: no row for $site running $entry"
			tablebad=$((tablebad + 1))
		fi
	done <"$tmp/uses"
	while IFS=$'\t' read -r site entry; do
		grep -qxF -- "$site"$'\t'"$entry" "$tmp/uses" || grep -qxF -- "$site"$'\t?' "$tmp/uses" || {
			echo "TABLE: stale row: the tree has no use of $entry in $site"
			tablebad=$((tablebad + 1))
		}
		grep -qxF -- "$entry" "$tmp/registered" || { echo "TABLE: $entry is not an entry point of testprogcgo"; tablebad=$((tablebad + 1)); }
	done <"$tmp/rowkeys"
	while read -r t; do
		grep -q "^func ${t%%/*}(" "$rt"/*_test.go || { echo "TABLE: no test function ${t%%/*} in src/runtime"; tablebad=$((tablebad + 1)); }
	done < <(cut -f1 "$tmp/rows" | sort -u)
	echo "# $(wc -l <"$tmp/rows") rows; $(wc -l <"$tmp/uses") uses (function, entry point) found in src/runtime/*_test.go, $(cut -f1 "$tmp/uses" | sort -u | wc -l) functions"
	if [ "$tablebad" -eq 0 ]; then echo "# table complete: every use has a row, every row a use"; fi

	# --- Which rows run, and so which builds are needed.
	local test harness build env check arch verdict reason why
	: >"$tmp/plan"
	while IFS=$'\t' read -r test site harness build entry env check arch verdict reason; do
		[ -z "$filter" ] || grep -Eq -- "$filter" <<<"$test" || continue
		why=""
		if [ "$verdict" = run ]; then
			[ "$arch" = any ] || [ "$arch" = "$goarch" ] || why="arch-only:$arch (the test runs the entry point on $arch only)"
		else
			case "$reason" in
				short) [ "$long" = 1 ] || why="short (the test skips in -short mode; M6TP_LONG=1 runs it)" ;;
				os-only:*) [ "$all" = 1 ] || why="$reason (the test skips on every OS but ${reason#os-only:})" ;;
				needs-race) why="needs-race (the test runs only when the runtime tests are built with -race)" ;;
				no-pie) why="no-pie (needs -buildmode=pie, which the go command does not support for qnx)" ;;
				no-ucontext) why="no-ucontext (needs getcontext, makecontext and swapcontext, absent from the QNX 8.0 C library)" ;;
				linux-only-source) why="linux-only-source (the entry point is defined in a _linux.go file; the test runs it on linux only)" ;;
				*) echo "TABLE: unknown reason '$reason' for $test"; tablebad=$((tablebad + 1)); why="$reason" ;;
			esac
		fi
		printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$test" "$harness" "$build" "$entry" "$env" "$check" "$verdict" "$reason" "${why:-RUN}" >>"$tmp/plan"
	done <"$tmp/rows"

	# --- Build.
	echo
	echo "# build (host)"
	mkdir -p "$tmp/overlay"
	sed '/^#include <signal.h>$/a #ifndef SA_RESTART\n#define SA_RESTART 0\n#endif' "$src/eintr.go" >"$tmp/overlay/eintr.go"
	if [ "$(grep -c '^#define SA_RESTART 0$' "$tmp/overlay/eintr.go")" != 1 ] || ! grep -q SA_RESTART "$src/eintr.go"; then
		echo "BUILD: eintr.go no longer matches the overlay (one '#include <signal.h>' line, a use of SA_RESTART); review the overlay"
		buildbad=1
	fi
	local f json="\"$src/eintr.go\": \"$tmp/overlay/eintr.go\""
	for f in stackswitch.go stackswitch.c; do
		if [ -f "$src/$f" ]; then json+=", \"$src/$f\": \"\""; else echo "BUILD: $f no longer exists; review the overlay"; buildbad=1; fi
	done
	echo "{\"Replace\": {$json}}" >"$tmp/overlay.json"
	echo "# overlay: eintr.go with SA_RESTART defined as 0 after <signal.h>; stackswitch.go and stackswitch.c left out"
	echo "\$ diff testprogcgo/eintr.go overlay/eintr.go"
	diff "$src/eintr.go" "$tmp/overlay/eintr.go"
	local b need
	for b in default secret; do
		need=$( [ "$b" = default ] && echo 1 || awk -F'\t' -v b="$b" '$3 == b && $9 == "RUN" {print 1; exit}' "$tmp/plan")
		[ -n "$need" ] || continue
		local envb=""
		[ "$b" = secret ] && envb="GOEXPERIMENT=runtimesecret "
		echo "\$ cd \$GOROOT/src/runtime/testdata/testprogcgo && ${envb}GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc go build -overlay overlay.json -o ${binname[$b]} ."
		if (cd "$src" && env $envb GOOS=qnx GOARCH=$goarch CGO_ENABLED=1 CC=$cc GOFLAGS= GOTOOLCHAIN=local \
			"$go" build -overlay "$tmp/overlay.json" -o "$tmp/${binname[$b]}" .) 2>&1; then
			echo "#   ${binname[$b]}: $(file -b "$tmp/${binname[$b]}" | cut -d, -f1-2)"
		else
			echo "BUILD: ${binname[$b]} failed"
			buildbad=1
		fi
	done

	qnx_ssh "mkdir -p $rdir" </dev/null || { echo "cannot make $rdir on the target"; return 1; }
	for b in default secret; do
		[ -f "$tmp/${binname[$b]}" ] || continue
		qnx_ssh "cat > $rdir/${binname[$b]} && chmod +x $rdir/${binname[$b]}" <"$tmp/${binname[$b]}"
	done
	qnx_ssh "ls -l /data/var/dumper 2>/dev/null" </dev/null | sort >"$tmp/dump0"

	# --- Runs.
	echo
	echo "# on the target: each command runs in a scratch directory with TMPDIR set to it"
	local bin out msg result st dur
	# run_entry BIN ENV ARGS: run on the target; output in $tmp/out, exit
	# status in st ("none" when the shell did not report one), seconds in dur.
	run_entry() {
		local t0 rc
		t0=$(date +%s%N)
		qnx_ssh "rm -f $rdir/o $rdir/s" </dev/null
		timeout -k 10 "$limit" bash -c '. "$1/lib.sh"; qnx_ssh "$2"' _ "$here" \
			"cd $rdir && TMPDIR=$rdir $2 ./$1 $3 > o 2>&1; echo \$? > s" </dev/null
		rc=$?
		if [ "$rc" -eq 124 ] || [ "$rc" -eq 137 ]; then
			qnx_ssh "slay -f -Q -s QUIT $bins >/dev/null 2>&1" </dev/null
			sleep 5
			qnx_ssh "slay -f -Q -s KILL $bins >/dev/null 2>&1" </dev/null
			sleep 1
		fi
		qnx_ssh "cat $rdir/o 2>/dev/null" </dev/null >"$tmp/out"
		st=$(qnx_ssh "cat $rdir/s 2>/dev/null" </dev/null)
		[ -n "$st" ] || st=none
		[ "$rc" -eq 124 ] || [ "$rc" -eq 137 ] && { echo "(timed out after ${limit}s: SIGQUIT, then SIGKILL)" >>"$tmp/out"; st="timeout"; }
		[ "$rc" -eq 255 ] && { echo "(ssh failed)" >>"$tmp/out"; st="ssh-failed"; }
		dur=$(awk -v a="$t0" -v b="$(date +%s%N)" 'BEGIN {printf "%.1f", (b - a) / 1e9}')
	}
	bad() { result=fail; msg+="  expected: $1"$'\n'; }
	showq() { printf '%q' "$1"; }

	# evaluate CHECKS BIN: the checks of a row on $tmp/out and $st; sets
	# result (pass, fail or skip) and msg.
	evaluate() {
		local rest=$1 c kind arg text out
		out=$(cat "$tmp/out"; printf x)
		out=${out%x}
		# As testenv.Command does, a run that does not end in time fails.
		case "$st" in
		timeout) bad "the entry to finish within ${limit}s" ;;
		ssh-failed | none) bad "an exit status from the target" ;;
		esac
		while [ -n "$rest" ]; do
			c=${rest%% && *}
			if [ "$c" = "$rest" ]; then rest=""; else rest=${rest#* && }; fi
			kind=${c%%:*}
			arg=""
			[ "$kind" = "$c" ] || arg=${c#*:}
			text=$(printf '%bx' "$arg")
			text=${text%x}
			case "$kind" in
			exact) [[ $out == "$text" ]] || bad "output is $(showq "$text")" ;;
			prefix) [[ $out == "$text"* ]] || bad "output starts with $(showq "$text")" ;;
			contains) [[ $out == *"$text"* ]] || bad "output contains $(showq "$text")" ;;
			absent) [[ $out != *"$text"* ]] || bad "output does not contain $(showq "$text")" ;;
			status) [ "$st" = "$arg" ] || bad "exit status $arg (got $st)" ;;
			intmax) { [[ $out =~ ^[0-9]+$ ]] && [ "$out" -le "$arg" ]; } || bad "output is an integer <= $arg" ;;
			skipif-exact | skipif-contains)
				if { [ "$kind" = skipif-exact ] && [[ $out == "$text" ]]; } ||
					{ [ "$kind" = skipif-contains ] && [[ $out == *"$text"* ]]; }; then
					# The test stops at its skip, failed or not.
					if [ "$result" = pass ]; then
						result=skip
						msg="the test skips itself: output $([ "$kind" = skipif-exact ] && echo is || echo contains) $(showq "$text")"
					fi
					return
				fi
				;;
			coro)
				local first rest2 expect
				if [[ $out != *$'\n'* ]]; then
					bad "at least one complete line"
				else
					first=${out%%$'\n'*}
					rest2=${out#*$'\n'}
					if [[ $first != "expect: "* ]]; then
						bad "a first line starting with \"expect: \""
					else
						expect=${first#expect: }
						if [ "$expect" = OK ] && [ "$rest2" != $'OK\n' ]; then
							bad "just OK after the expect line"
						elif [[ $rest2 != *"$expect"* ]]; then
							bad "$(showq "$expect") after the expect line"
						fi
					fi
				fi
				;;
			pprof) pprof_check "${arg%%:*}" "${arg#*:}" "$2" ;;
			*) bad "a known check (table error: '$kind')"; tablebad=$((tablebad + 1)) ;;
			esac
		done
	}

	# pprof_check TOP BOTTOM BIN: testCgoPprof's check on the profile whose
	# name the entry printed.
	pprof_check() {
		local fn try last
		fn=$(tr -d ' \t\r\n' <"$tmp/out")
		if [ -z "$fn" ] || ! qnx_ssh "cat $fn" </dev/null >"$tmp/prof" 2>/dev/null; then
			bad "the name of a profile file on the target"
			return
		fi
		mkdir -p "$tmp/pbin"
		cp "$tmp/$3" "$tmp/pbin/$3"
		for try in 0 1; do
			local args=("$tmp/prof")
			[ "$try" = 0 ] && args=("$tmp/pbin/$3" "$tmp/prof")
			{
				echo "\$ go tool pprof -tagignore=ignore -traces $([ "$try" = 0 ] && echo "$3 ")profile"
				PPROF_TMPDIR=$tmp PPROF_BINARY_PATH=$tmp/pbin "$go" tool pprof -tagignore=ignore -traces "${args[@]}" 2>&1 | tee "$tmp/pprof.out"
				echo "exit status: ${PIPESTATUS[0]}"
			} >>"$tmp/extra"
			if ! grep -q '^exit status: 0$' <(tail -1 "$tmp/extra"); then
				bad "go tool pprof to succeed (try $try)"
				continue
			fi
			if ! last=$(awk -v top="$1" "$findtrace_awk" "$tmp/pprof.out"); then
				bad "a trace starting at $1 (try $try)"
			elif [ "$last" != "$2" ]; then
				bad "the trace from $1 to end at $2, not $last (try $try)"
			fi
		done
	}

	local envw shown nrows=0
	while IFS=$'\t' read -r test harness build entry env check verdict reason why; do
		nrows=$((nrows + 1))
		echo
		echo "=== $test"
		if [ "$why" != RUN ]; then
			echo "NOT-RUN: $why"
			notrun=$((notrun + 1))
			continue
		fi
		bin=${binname[$build]:-}
		envw=""
		[ "$env" = - ] || envw=$env
		[ "$harness" = runTestProg ] && [ "$long" != 1 ] && envw="${envw:+$envw }RUNTIME_TEST_SHORT=1"
		result=pass
		msg=""
		: >"$tmp/extra"
		if [ -z "$bin" ] || [ ! -f "$tmp/$bin" ]; then
			echo "\$ ./${bin:-testprogcgo($build)} $entry"
			echo "FAIL: no ${build} build of testprogcgo"
			fail=$((fail + 1))
			continue
		fi
		case "$check" in
		cgocheckbytes)
			echo "\$ for try in 0..9: time GODEBUG=cgocheck=0 GO_CGOCHECKBYTES_TRY=\$try ./$bin $entry (d1), then GO_CGOCHECKBYTES_TRY=\$try ./$bin $entry (d2)"
			local i line d1 d2 ok=0 rc
			: >"$tmp/out"
			st=0 dur=0
			for i in 0 1 2 3 4 5 6 7 8 9; do
				line=$(timeout -k 10 "$limit" bash -c '. "$1/lib.sh"; qnx_ssh "$2"' _ "$here" \
					"cd $rdir && a=\$(date +%s%N); TMPDIR=$rdir GODEBUG=cgocheck=0 GO_CGOCHECKBYTES_TRY=$i ./$bin $entry >/dev/null 2>&1; b=\$(date +%s%N); TMPDIR=$rdir GO_CGOCHECKBYTES_TRY=$i ./$bin $entry >/dev/null 2>&1; c=\$(date +%s%N); echo \$((b - a)) \$((c - b))" </dev/null)
				rc=$?
				if [ "$rc" -ne 0 ]; then
					qnx_ssh "slay -f -Q -s KILL $bins >/dev/null 2>&1" </dev/null
					echo "try $i: no result (exit status $rc)" >>"$tmp/out"
					continue
				fi
				read -r d1 d2 <<<"$line"
				echo "try $i: d1 $(awk -v n="$d1" 'BEGIN {printf "%.3f", n / 1e9}') s, d2 $(awk -v n="$d2" 'BEGIN {printf "%.3f", n / 1e9}') s" >>"$tmp/out"
				if [ $((d1 * 20)) -gt "$d2" ]; then ok=1; break; fi
			done
			[ "$ok" = 1 ] || bad "20*d1 > d2 in one of 10 tries"
			;;
		trace:*)
			local cats=${check#trace:} v cat n
			echo "\$ for v in 1 0: GODEBUG=tracefpunwindoff=\$v ${envw:+$envw }./$bin $entry; then go tool trace -d=parsed on the host"
			: >"$tmp/out.all"
			for v in 1 0; do
				run_entry "$bin" "GODEBUG=tracefpunwindoff=$v $envw" "$entry"
				{ echo "[GODEBUG=tracefpunwindoff=$v, exit status $st]"; cat "$tmp/out"; echo; } >>"$tmp/out.all"
				out=$(cat "$tmp/out")
				if [[ $out != "trace path:"* ]]; then
					bad "output \"trace path:FILE\" (tracefpunwindoff=$v)"
					continue
				fi
				if ! qnx_ssh "cat ${out#trace path:}" </dev/null >"$tmp/trace$v" 2>/dev/null ||
					! "$go" tool trace -d=parsed "$tmp/trace$v" >"$tmp/parsed$v" 2>&1; then
					bad "a trace file that go tool trace -d=parsed reads (tracefpunwindoff=$v)"
					continue
				fi
				for cat in ${cats//,/ }; do
					awk -v cat="$cat" "$tracelog_awk" "$tmp/parsed$v" >"$tmp/stack.$v.$cat"
					n=$(sed -n 's/^events //p' "$tmp/stack.$v.$cat")
					if [ "$n" != 1 ]; then
						bad "exactly one log event of category $cat (tracefpunwindoff=$v: $n)"
					elif [ "$v" = 0 ] && [ -f "$tmp/stack.1.$cat" ] && ! cmp -s "$tmp/stack.1.$cat" "$tmp/stack.0.$cat"; then
						bad "the same stack for $cat with tracefpunwindoff=1 and 0"
						{ echo "stack of $cat, tracefpunwindoff=1:"; cat "$tmp/stack.1.$cat"; echo "tracefpunwindoff=0:"; cat "$tmp/stack.0.$cat"; } >>"$tmp/extra"
					fi
				done
			done
			cp "$tmp/out.all" "$tmp/out"
			[ "$result" = fail ] || for cat in ${cats//,/ }; do
				echo "stack of the $cat log event (the same with tracefpunwindoff=1 and 0):"
				grep -v '^events ' "$tmp/stack.1.$cat" | sed 's/^[0-9]*://'
			done >>"$tmp/extra"
			;;
		*)
			echo "\$ ${envw:+$envw }./$bin $entry"
			run_entry "$bin" "$envw" "$entry"
			if [ "$verdict" != run ] && [ "$(cat "$tmp/out")" = "unknown function: $entry" ]; then
				echo "NOT-RUN: the entry point is not in the qnx build of testprogcgo (the row is for another OS)"
				notrun=$((notrun + 1))
				continue
			fi
			evaluate "$check" "$bin"
			;;
		esac
		shown=""
		[ "$verdict" = run ] || shown=" (a not-run row, $reason, run on request)"
		case "$result" in
		pass)
			echo "PASS (${dur}s, exit status $st)$shown"
			pass=$((pass + 1))
			[ "$check" = cgocheckbytes ] && sed 's/^/  /' "$tmp/out"
			[[ $check == trace:* ]] && sed 's/^/  /' "$tmp/extra"
			;;
		skip)
			echo "NOT-RUN: $msg (${dur}s, exit status $st)"
			notrun=$((notrun + 1))
			;;
		fail)
			echo "FAIL (${dur}s, exit status $st)$shown"
			printf '%s' "$msg"
			echo "  output ($(wc -l <"$tmp/out") lines):"
			head -n "$maxlines" "$tmp/out" | sed 's/^/    /'
			[ "$(wc -l <"$tmp/out")" -le "$maxlines" ] || echo "    ... ($(($(wc -l <"$tmp/out") - maxlines)) more lines)"
			[ ! -s "$tmp/extra" ] || sed 's/^/  /' "$tmp/extra"
			fail=$((fail + 1))
			;;
		esac
	done <"$tmp/plan"

	echo
	[ "$tablebad" -eq 0 ] || echo "# table: $tablebad problems (see TABLE: lines)"
	[ "$buildbad" -eq 0 ] || echo "# build: failed (see BUILD: lines)"
	echo "# result: pass $pass, fail $fail, not run $notrun ($nrows rows)"
	[ "$fail" -eq 0 ] && [ "$tablebad" -eq 0 ] && [ "$buildbad" -eq 0 ]
}

main 2>&1 | scrub
exit "${PIPESTATUS[0]}"
