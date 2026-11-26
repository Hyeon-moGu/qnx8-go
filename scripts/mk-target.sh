#!/usr/bin/env bash
# Build the QNX 8.0 QEMU target image with the SDP's mkqnximage.
# Usage: scripts/mk-target.sh [mkqnximage options...]
# Environment: QNX_ARCH (selects the architecture), QNX_SDP,
#   QNX8GO_TARGET_DIR, QNX8GO_SSH_KEY (created if missing) (see lib.sh)
set -euo pipefail
. "$(dirname "$0")/lib.sh"
qnx_sdp_env

if [ ! -f "$QNX8GO_SSH_KEY" ]; then
    mkdir -p "$(dirname "$QNX8GO_SSH_KEY")"
    chmod 700 "$(dirname "$QNX8GO_SSH_KEY")"
    ssh-keygen -q -t ed25519 -N '' -C qnx8go-target -f "$QNX8GO_SSH_KEY"
fi

mkdir -p "$QNX8GO_IMAGE_DIR"
cd "$QNX8GO_IMAGE_DIR"

# --ip=dhcp: QEMU user-mode networking hands out 10.0.2.15.
# --data-size: room on /data for test binaries and Go test data.
# --data-inodes: the default gives /data only 3072 inodes, too few for a
#   copy of GOROOT/src (12,000 files) used by std-wide test runs.
mkqnximage --type=qemu --arch="$QNX_ARCH" \
    --hostname=qnx8go --ip=dhcp \
    --ram=2G --cpu=4 --data-size=4096 --data-inodes=65536 \
    --ssh-ident="$QNX8GO_SSH_KEY.pub" \
    --noprompt "$@"
