#!/usr/bin/env bash
# Copy one binary to a scratch directory on the target, run it with the given
# arguments, remove it, and exit with its exit status.
# Usage: scripts/qnx-run.sh <binary> [args...]
# Environment: QNX_ARCH, QNX8GO_SSH_KEY, QNX8GO_SSH_PORT (see lib.sh)
set -euo pipefail
. "$(dirname "$0")/lib.sh"

if [ $# -lt 1 ] || [ ! -f "$1" ]; then
    echo "usage: $0 <binary> [args...]" >&2
    exit 2
fi
bin=$1
shift

dir=/data/tmp/qnx8go-run.$$
name=$(basename "$bin")
args=""
for a in "$@"; do
    args+=" $(printf '%q' "$a")"
done

# Copy through the stdin of ssh, which needs nothing beyond sshd and sh on
# the target.
qnx_ssh "mkdir -p $dir && cat > $dir/$name && chmod +x $dir/$name" < "$bin"
set +e
qnx_ssh "cd $dir && ./$name$args"
rc=$?
set -e
qnx_ssh "rm -rf $dir" || true
exit $rc
