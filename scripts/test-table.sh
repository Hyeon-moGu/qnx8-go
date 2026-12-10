#!/usr/bin/env bash
# Turn the summary printed by qnx-test.sh (one line per package) into a
# Markdown table with totals and a list of the packages that did not pass.
# Usage: scripts/test-table.sh SUMMARY.txt
#   SUMMARY.txt  for example evidence/x86_64/std/SUMMARY.txt
# Environment: none
set -euo pipefail
summary=${1:?usage: $0 SUMMARY.txt}

awk '
	# The optional "[pass P skip S fail F]" of qnx-test.sh -v counts
	# top-level tests.
	function counts() {
		if (match($0, /\[pass [0-9]+ skip [0-9]+ fail [0-9]+\]/)) {
			split(substr($0, RSTART + 1, RLENGTH - 2), c, " ")
			tp += c[2]; ts += c[4]; tf += c[6]; withcounts++
		}
	}
	$1 == "ok"         { ok++;    counts(); next }
	$1 == "FAIL"       {
		fail++; counts()
		line = $0
		sub(/^FAIL +[^ ]+ +/, "", line)
		sub(/, see [^,)]*/, "", line)
		bad[m++] = $2 " | FAIL " line
	}
	$1 == "BUILD-FAIL" { build++; bad[m++] = $2 " | BUILD-FAIL" }
	$1 == "no-tests"   { none++ }
	END {
		total = ok + fail + build
		printf("| Result | Packages |\n|---|---|\n")
		printf("| pass | %d |\n| fail | %d |\n| build failure | %d |\n", ok, fail, build)
		printf("| total with tests | %d |\n| no tests run | %d |\n\n", total, none)
		if (withcounts > 0)
			printf("Top-level tests and examples in %d packages: %d passed, %d skipped, %d failed.\n\n", withcounts, tp, ts, tf)
		if (m > 0) {
			printf("| Package | Result |\n|---|---|\n")
			for (i = 0; i < m; i++)
				printf("| %s |\n", bad[i])
		}
	}
' "$summary"
