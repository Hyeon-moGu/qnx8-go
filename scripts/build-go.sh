#!/usr/bin/env bash
# Build the patched toolchain in $QNX8GO_WORK/go with the bootstrap Go.
# Usage: scripts/build-go.sh             full make.bash
#        scripts/build-go.sh --no-clean  make.bash --no-clean, a faster rebuild
# Environment: QNX8GO_WORK, QNX8GO_BOOTSTRAP (see lib.sh)
set -euo pipefail
. "$(dirname "$0")/lib.sh"

cd "$QNX8GO_GOROOT/src"
GOROOT_BOOTSTRAP=$QNX8GO_BOOTSTRAP ./make.bash "$@"
"$QNX8GO_GOROOT/bin/go" version
