# Common settings for the scripts in this directory. Source the file, do not
# run it.
# Usage: . "$(dirname "$0")/lib.sh"
#
# Everything here runs inside WSL2 or Linux. These settings can be overridden
# through the environment:
#   QNX_SDP            SDP 8.0 install root            (default ~/qnx800)
#   QNX8GO_TARGET_DIR  where target images are built   (default ~/qnx8go-target)
#   QNX_ARCH           x86_64 | aarch64le              (default x86_64)
#   QNX8GO_SSH_KEY     private key with root access    (default ~/.ssh/qnx8go_ed25519)
#   QNX8GO_SSH_PORT    host port forwarded to the target's sshd
#                                                      (default 2222 x86_64, 2223 aarch64le)
#   QNX8GO_WORK        upstream checkout and bootstrap (default ~/qnx8go-work)
#   QNX8GO_BOOTSTRAP   bootstrap Go                    (default $QNX8GO_WORK/bootstrap)
#   QNX8GO_EVIDENCE_OTHER  where gates write results made on a boot that is
#                      not published (default $QNX8GO_WORK/evidence-other,
#                      see qnx8go_gate_dir)
#
# The target images contain QNX binaries and therefore live outside this
# repository. QNX SDP material is proprietary and is never committed.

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
QNX8GO_EVIDENCE_OTHER=${QNX8GO_EVIDENCE_OTHER:-$QNX8GO_WORK/evidence-other}
QNX8GO_BRANCH=qnx

# Evidence logs are published. The host account name gets into them through
# the GOROOT path that test binaries carry into tracebacks and file names.
# It also gets in through the repository path, which on WSL can be under the
# Windows user directory. qnx8go_scrub rewrites the repository root to
# $QNX8GO_ROOT and then the home directory to /home/user in the given log
# files.
qnx8go_scrub() {
    sed -i "s#$QNX8GO_ROOT/#\$QNX8GO_ROOT/#g; s#$HOME/#/home/user/#g" "$@"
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

# qnx8go_target_info prints how QEMU runs the target, as
# scripts/target-up.sh started it. The line comes from output/target.info
# beside the image, for example "accel=kvm cpus=4 ram=2G". It is "unknown"
# when target-up.sh did not write that file.
qnx8go_target_info() {
    local f=$QNX8GO_IMAGE_DIR/output/target.info
    if [ -s "$f" ]; then
        cat "$f"
    else
        echo "unknown (no target.info: the target was not started by scripts/target-up.sh)"
    fi
}

# The run conditions in the header of a log. The line "# target:" with
# qnx8go_target_info is always printed. The line "# target started with:"
# follows when the CPU count or the TCG mode differs from the default
# machine (target.opts). The amount of RAM is not part of target.opts or
# target.tag. It is in the "# target:" line only, and qnx8go_gate_dir reads
# it from target.info.
qnx8go_target_header() {
    local opts
    echo "# target: $(qnx8go_target_info)"
    opts=$(cat "$QNX8GO_IMAGE_DIR/output/target.opts" 2>/dev/null || true)
    [ -z "$opts" ] || echo "# target started with: $opts"
}

# qnx8go_size_mb SIZE prints SIZE in MB. SIZE is a QEMU memory size as
# target-up.sh takes it: a number with G or M, or a number of MB. It prints
# nothing for anything else.
qnx8go_size_mb() {
    if [[ $1 =~ ^([0-9]+)([GgMm]?)$ ]]; then
        case "${BASH_REMATCH[2]}" in
            [Gg]) echo $(( 10#${BASH_REMATCH[1]} * 1024 )) ;;
            *)    echo $(( 10#${BASH_REMATCH[1]} )) ;;
        esac
    fi
}

# qnx8go_gate_dir NAME prints the directory a gate writes its results to.
# NAME is core, std, std-long, std-user, std-pie, cgo or cmd. Each result set
# is published from one boot of the target, given by two things:
#   - the boot of the architecture. On x86_64 it is the default boot. On
#     aarch64le it is the boot started with QNX8GO_TARGET_TCG=single, tag
#     tcg-single. The reason is that QEMU's multi-threaded emulation of an
#     arm64 guest does not keep the order of a store and a later load
#     (qnx/tests/facts/seqcst.c).
#   - the memory of the set, the ram= field of target.info. It is 6G for
#     std-long and cmd, whose tests need more than 2 GB: several long tests
#     of std, and cmd/cover and cmd/internal/testdir of cmd. It is 2G, the
#     default of target-up.sh, for every other set.
# A gate on that boot writes to evidence/<arch>/NAME/. A gate on any other
# boot writes outside the repository, to
# $QNX8GO_EVIDENCE_OTHER/<arch>/NAME-<tag>/. The tag is the one that
# target-up.sh wrote to target.tag, or "default" when that file is empty.
# When the memory is not the one of the set, its size is added to the name
# (cmd-default-2G). One line on stderr says so.
qnx8go_gate_dir() {
    local name=$1 tag pub ram want dir
    tag=$(cat "$QNX8GO_IMAGE_DIR/output/target.tag" 2>/dev/null || true)
    case "$QNX_ARCH" in
        x86_64)    pub= ;;
        aarch64le) pub=tcg-single ;;
    esac
    case "$name" in
        std-long | cmd) want=6G ;;
        *)              want=2G ;;
    esac
    ram=$(sed -n 's/.*ram=\([^ ]*\).*/\1/p' "$QNX8GO_IMAGE_DIR/output/target.info" 2>/dev/null || true)
    if [ "$tag" = "$pub" ] && [ -n "$(qnx8go_size_mb "$ram")" ] &&
        [ "$(qnx8go_size_mb "$ram")" = "$(qnx8go_size_mb "$want")" ]; then
        echo "$QNX8GO_ROOT/evidence/$QNX_ARCH/$name"
        return 0
    fi
    dir=$QNX8GO_EVIDENCE_OTHER/$QNX_ARCH/$name-${tag:-default}
    [ "$(qnx8go_size_mb "$ram")" = "$(qnx8go_size_mb "$want")" ] || dir+=-${ram:-unknown}
    echo "$name: the target runs boot ${tag:-default} with ram=${ram:-unknown}, and $QNX_ARCH $name results are published from boot ${pub:-default} with ram=$want only. Writing to $dir" >&2
    echo "$dir"
}
