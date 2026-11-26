# Common settings for the scripts in this directory.
# Usage: . "$(dirname "$0")/lib.sh"   (source it; do not run it)
#
# Everything here runs inside WSL2/Linux. Overridable through the environment:
#   QNX_SDP            SDP 8.0 install root            (default ~/qnx800)
#   QNX8GO_TARGET_DIR  where target images are built   (default ~/qnx8go-target)
#   QNX_ARCH           x86_64 | aarch64le              (default x86_64)
#   QNX8GO_SSH_KEY     private key with root access    (default ~/.ssh/qnx8go_ed25519)
#   QNX8GO_SSH_PORT    host port forwarded to the target's sshd
#                                                      (default 2222 x86_64, 2223 aarch64le)
#   QNX8GO_WORK        upstream checkout and bootstrap (default ~/qnx8go-work)
#   QNX8GO_BOOTSTRAP   bootstrap Go                    (default $QNX8GO_WORK/bootstrap)
#
# The target images contain QNX binaries and therefore live outside this
# repository: QNX SDP material is proprietary and is never committed.

QNX_SDP=${QNX_SDP:-$HOME/qnx800}
QNX8GO_TARGET_DIR=${QNX8GO_TARGET_DIR:-$HOME/qnx8go-target}
QNX_ARCH=${QNX_ARCH:-x86_64}
QNX8GO_SSH_KEY=${QNX8GO_SSH_KEY:-$HOME/.ssh/qnx8go_ed25519}

case "$QNX_ARCH" in
    x86_64)    QNX8GO_SSH_PORT=${QNX8GO_SSH_PORT:-2222} ;;
    aarch64le) QNX8GO_SSH_PORT=${QNX8GO_SSH_PORT:-2223} ;;
    *) echo "unknown QNX_ARCH: $QNX_ARCH" >&2; exit 2 ;;
esac

QNX8GO_IMAGE_DIR=$QNX8GO_TARGET_DIR/$QNX_ARCH

# Repository root, pinned upstream, and the work directory for upstream
# checkouts. The work directory defaults to the Linux file system because
# building Go on a Windows drive mounted in WSL is very slow.
QNX8GO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
QNX8GO_WORK=${QNX8GO_WORK:-$HOME/qnx8go-work}
QNX8GO_GOROOT=$QNX8GO_WORK/go
QNX8GO_BOOTSTRAP=${QNX8GO_BOOTSTRAP:-$QNX8GO_WORK/bootstrap}
QNX8GO_BRANCH=qnx

# Evidence logs are published. The host account name gets into them through
# the GOROOT path compiled into test binaries (tracebacks, file names), so
# the home directory is rewritten to /home/user in the given log files.
qnx8go_scrub() {
    sed -i "s#$HOME/#/home/user/#g" "$@"
}

upstream_get() {
    sed -n "s/^$1=//p" "$QNX8GO_ROOT/UPSTREAM"
}

qnx_sdp_env() {
    if [ ! -f "$QNX_SDP/qnxsdp-env.sh" ]; then
        echo "QNX SDP not found at $QNX_SDP (set QNX_SDP)" >&2
        exit 2
    fi
    # shellcheck disable=SC1091
    . "$QNX_SDP/qnxsdp-env.sh" >/dev/null
}

# ssh to the target as root. Host keys change on every image rebuild, so they
# are not recorded.
qnx_ssh() {
    ssh -i "$QNX8GO_SSH_KEY" -p "$QNX8GO_SSH_PORT" \
        -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
        -o BatchMode=yes -o LogLevel=ERROR -o ConnectTimeout=5 \
        root@127.0.0.1 "$@"
}

qnx_target_alive() {
    qnx_ssh true 2>/dev/null
}
