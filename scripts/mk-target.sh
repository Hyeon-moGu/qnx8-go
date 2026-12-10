#!/usr/bin/env bash
# Build the QNX 8.0 QEMU target image with the SDP's mkqnximage.
# Usage: scripts/mk-target.sh [mkqnximage options...]
# Environment: QNX_ARCH, QNX_SDP, QNX8GO_TARGET_DIR, QNX8GO_SSH_KEY (see
#   lib.sh). QNX_ARCH selects the architecture. The key is created if it is
#   missing.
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
# --data-inodes: the default gives /data only 3072 inodes. That is too few
#   for the copy of GOROOT/src that std-wide test runs use, which has about
#   12,000 files.
mkqnximage --type=qemu --arch="$QNX_ARCH" \
    --hostname=qnx8go --ip=dhcp \
    --ram=2G --cpu=4 --data-size=4096 --data-inodes=65536 \
    --ssh-ident="$QNX8GO_SSH_KEY.pub" \
    --noprompt "$@"
