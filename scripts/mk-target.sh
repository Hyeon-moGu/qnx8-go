#!/usr/bin/env bash
# Build the QNX 8.0 QEMU target image with the SDP's mkqnximage.
# Usage: scripts/mk-target.sh            (QNX_ARCH selects the architecture)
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
mkqnximage --type=qemu --arch="$QNX_ARCH" \
    --hostname=qnx8go --ip=dhcp \
    --ram=2G --cpu=4 --data-size=4096 \
    --ssh-ident="$QNX8GO_SSH_KEY.pub" \
    --noprompt "$@"
