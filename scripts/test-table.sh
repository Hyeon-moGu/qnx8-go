#!/usr/bin/env bash
# Turn the summary printed by qnx-test.sh (one line per package) into a
# Markdown table with totals, for docs/TEST_STATUS.md.
# Usage: scripts/test-table.sh evidence/m4/SUMMARY.txt
set -euo pipefail
summary=${1:?usage: $0 SUMMARY.txt}

awk '
	$1 == "ok"         { ok++;    pass[n++] = $2; next }
	$1 == "FAIL"       { fail++;  bad[m++] = $2 " | FAIL (" $4 }
	$1 == "BUILD-FAIL" { build++; bad[m++] = $2 " | BUILD-FAIL" }
	$1 == "no-tests"   { none++ }
	END {
		total = ok + fail + build
		printf("| Result | Packages |\n|---|---|\n")
		printf("| pass | %d |\n| fail | %d |\n| build failure | %d |\n| total with tests | %d |\n\n", ok, fail, build, total)
		if (m > 0) {
			printf("| Package | Result |\n|---|---|\n")
			for (i = 0; i < m; i++) {
				line = bad[i]
				sub(/,$/, ")", line)
				printf("| %s |\n", line)
			}
		}
	}
' "$summary"
