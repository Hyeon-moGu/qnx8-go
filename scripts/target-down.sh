#!/usr/bin/env bash
# Stop the QEMU target started by target-up.sh.
# Usage: scripts/target-down.sh
# Environment: QNX_ARCH, QNX8GO_TARGET_DIR (see lib.sh)
set -euo pipefail
. "$(dirname "$0")/lib.sh"

pidfile=$QNX8GO_IMAGE_DIR/output/qemu.pid
if [ ! -f "$pidfile" ]; then
    echo "target not running (no pidfile)"
    exit 0
fi
pid=$(cat "$pidfile")
if kill -0 "$pid" 2>/dev/null; then
    # Try a clean shutdown first so the data partition is not left dirty.
    qnx_ssh shutdown >/dev/null 2>&1 || true
    for _ in $(seq 1 15); do
        kill -0 "$pid" 2>/dev/null || break
        sleep 1
    done
    kill "$pid" 2>/dev/null || true
    for _ in $(seq 1 10); do
        kill -0 "$pid" 2>/dev/null || break
        sleep 1
    done
fi
rm -f "$pidfile"
echo "target stopped"
