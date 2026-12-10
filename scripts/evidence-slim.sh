#!/usr/bin/env bash
# Reduce a directory of qnx-test.sh logs to what is kept in the repository.
# Usage: scripts/evidence-slim.sh DIR
#   DIR  a directory that holds SUMMARY.txt
# Environment: none
#
# The directory keeps these files:
#   SUMMARY.txt   one line per package, under a header that says when the
#                 run was made, from which checkout and on which target
#   SKIPS.txt     every skipped top-level test with the reason it printed
#   NAME.txt      the full log of each package that did not pass
#
# Full logs of passing packages are removed because they are large, and the
# gates (scripts/gate-core.sh, gate-std.sh, gate-cgo.sh) recreate them.
# Other files in the directory are left alone. Running the script again on
# a directory that is already reduced changes nothing.
set -euo pipefail
dir=${1:?usage: $0 DIR}
summary=$dir/SUMMARY.txt
[ -f "$summary" ] || { echo "$summary not found" >&2; exit 2; }

# Packages with a result line, in the order they ran.
mapfile -t ran < <(awk '$1 == "ok" || $1 == "FAIL" || $1 == "no-tests" { print $1, $2 }' "$summary")
[ ${#ran[@]} -gt 0 ] || { echo "$summary has no result lines" >&2; exit 2; }

logs=()
for r in "${ran[@]}"; do
	pkg=${r#* }
	log=$dir/${pkg//\//_}.txt
	if [ ! -f "$log" ]; then
		[ "${r%% *}" = FAIL ] && { echo "missing log of failing package $pkg" >&2; exit 1; }
		echo "$dir is already reduced (no log for $pkg), nothing done"
		exit 0
	fi
	logs+=("$log")
done

# The header of the summary, taken from the headers of the logs.
if ! head -1 "$summary" | grep -q '^#'; then
	tmp=$(mktemp)
	{
		echo "# go test on QNX, one line per package (scripts/qnx-test.sh). The [pass skip fail] counts are of top-level tests."
		echo "# first log: $(grep -h -m1 '^# date: ' "${logs[@]}" | sed 's/^# date: //' | sort | head -1), last log: $(grep -h -m1 '^# date: ' "${logs[@]}" | sed 's/^# date: //' | sort | tail -1)"
		grep -h -m1 '^# upstream: ' "${logs[@]}" | sort -u
		# Every "# target:" line in the headers of the logs, which give the
		# system and the run conditions. A header ends at the first empty
		# line.
		awk 'FNR == 1 { head = 1 } /^$/ { head = 0 } head && /^# target: /' "${logs[@]}" | sort -u
		grep -h -m1 '^# test binary args: ' "${logs[@]}" | sort -u
		grep -h -m1 '^# go command on the target: ' "${logs[@]}" | sort -u
		grep -h -m1 '^# extra environment: ' "${logs[@]}" | sort -u || true
		grep -h -m1 '^# target memory: ' "${logs[@]}" | sort -u
		grep -h -m1 '^# target started with: ' "${logs[@]}" | sort -u || true
		echo "# full logs are kept for packages that did not pass. Skipped tests are listed in SKIPS.txt."
		cat "$summary"
	} > "$tmp"
	cat "$tmp" > "$summary"
	rm -f "$tmp"
fi

# Skipped top-level tests, one "package<TAB>test<TAB>reason" line each. The
# reason is the last message line printed for the test before its
# "--- SKIP" line. A message line starts with four spaces and file:line:.
{
	echo "# skipped top-level tests: package, test, reason printed by the test"
	for r in "${ran[@]}"; do
		pkg=${r#* }
		awk -v pkg="$pkg" '
			/^=== (RUN|NAME|CONT) / { why = "" }
			/^    [^ ].*\.go:[0-9]+: / { why = $0; sub(/^    [^ ]*\.go:[0-9]+: /, "", why) }
			/^--- SKIP: / { printf("%s\t%s\t%s\n", pkg, $3, why == "" ? "(no message)" : why); why = "" }
		' "$dir/${pkg//\//_}.txt"
	done
} > "$dir/SKIPS.txt"

removed=0
for r in "${ran[@]}"; do
	[ "${r%% *}" = FAIL ] && continue
	pkg=${r#* }
	rm -f "$dir/${pkg//\//_}.txt"
	removed=$((removed + 1))
done
echo "$dir: $(($(wc -l < "$dir/SKIPS.txt") - 1)) skips listed, $removed passing logs removed, $((${#ran[@]} - removed)) kept"
