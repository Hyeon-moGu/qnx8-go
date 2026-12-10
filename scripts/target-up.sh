#!/usr/bin/env bash
# Boot the QNX 8.0 target headless in QEMU and wait until ssh answers.
# Usage: scripts/target-up.sh
# Environment: QNX_ARCH, QNX8GO_TARGET_DIR, QNX8GO_SSH_KEY, QNX8GO_SSH_PORT
#   (see lib.sh)
#   QNX8GO_TARGET_RAM  memory of the virtual machine (default 2G). All
#                      recorded results were made with that size.
#   QNX8GO_TARGET_CPUS number of virtual CPUs (default 4). All recorded
#                      results use 4 unless their header says otherwise.
#   QNX8GO_TARGET_TCG  aarch64le only. "single" runs all virtual CPUs on one
#                      host thread (-accel tcg,thread=single). The default
#                      is the QEMU default, one host thread per virtual CPU.
#                      QEMU's multi-threaded emulation of an arm64 guest on
#                      an x86 host does not keep the order of a store and a
#                      later load (qnx/tests/facts/seqcst.c). The
#                      single-threaded one does, and is slower under load.
#
# Each start writes three files beside the image, in output/:
#   target.info  one line with the fields accel=kvm, tcg or tcg-single,
#                cpus=N and ram=SIZE. The accel is tcg-single when
#                QNX8GO_TARGET_TCG=single. Every log made on the target
#                prints the line as "# target:".
#   target.opts  the CPU count and the TCG mode where they differ from the
#                default machine, printed in the logs as "# target started
#                with:". It is empty for the default machine.
#   target.tag   the same as a short name, for example tcg-single.
# The amount of RAM is not part of target.opts or target.tag. It is in
# target.info only.
# Gate results are published from one boot per architecture. It is the
# default boot on x86_64 and the boot with QNX8GO_TARGET_TCG=single on
# aarch64le. A gate on any other boot writes outside the repository
# (qnx8go_gate_dir in lib.sh).
#
# The --run option of mkqnximage uses bridged networking, which needs root
# to set up (qemu-bridge-helper, virbr0). This script boots the same image
# with QEMU user-mode networking and forwards 127.0.0.1:$QNX8GO_SSH_PORT to
# port 22 of the target. No root is needed.
set -euo pipefail
. "$(dirname "$0")/lib.sh"

out=$QNX8GO_IMAGE_DIR/output
ram=${QNX8GO_TARGET_RAM:-2G}
cpus=${QNX8GO_TARGET_CPUS:-4}
if [ ! -f "$out/ifs.bin" ]; then
    echo "no image in $out. Run scripts/mk-target.sh first." >&2
    exit 1
fi

if qnx_target_alive; then
    echo "target already up on port $QNX8GO_SSH_PORT"
    exit 0
fi

# The disk is the flat image that mkqnximage writes (disk-qemu), given to
# QEMU as raw. The descriptor beside it, disk-qemu.vmdk, is one 512-byte
# sector that names that file. It is not used, because QEMU 8.2 adds a line
# to it on every writable open. After enough boots the line that names the
# image no longer fits, and the guest finds no disk.
case "$QNX_ARCH" in
    x86_64)
        if [ -w /dev/kvm ]; then
            cpu=(-enable-kvm -cpu host)
            accel=kvm
        else
            echo "warning: /dev/kvm not writable, using slow emulation (accel=tcg in target.info)" >&2
            cpu=(-cpu max)
            accel=tcg
        fi
        qemu=(qemu-system-x86_64 -smp "$cpus" "${cpu[@]}" -m "$ram"
              -drive "file=$out/disk-qemu,format=raw,if=ide,id=drv0"
              -netdev "user,id=net0,hostfwd=tcp:127.0.0.1:$QNX8GO_SSH_PORT-:22"
              -device virtio-net-pci,netdev=net0
              -object rng-random,filename=/dev/urandom,id=rng0
              -device virtio-rng-pci,rng=rng0
              -kernel "$out/ifs.bin")
        timeout=120
        ;;
    aarch64le)
        # The machine, CPU and devices are those of mkqnximage/qemu/runimage
        # in the SDP for --aarch64-version=8, the default. They are virt-4.2
        # with a Cortex-A57 and virtio-mmio block, network and rng devices.
        # There is no KVM for an arm64 guest on an x86 host, so this is full
        # emulation (TCG), much slower than the x86_64 target.
        # Without QNX8GO_TARGET_TCG, or with multi, QEMU runs one host
        # thread per virtual CPU, and target.info says accel=tcg.
        tcg=()
        accel=tcg
        case "${QNX8GO_TARGET_TCG:-}" in
            "") ;;
            single | multi) tcg=(-accel "tcg,thread=$QNX8GO_TARGET_TCG") ;;
            *) echo "target-up.sh: QNX8GO_TARGET_TCG is single or multi" >&2; exit 2 ;;
        esac
        [ "${QNX8GO_TARGET_TCG:-}" != single ] || accel=tcg-single
        qemu=(qemu-system-aarch64 -machine virt-4.2 -cpu cortex-a57 "${tcg[@]}" -smp "$cpus" -m "$ram"
              -drive "file=$out/disk-qemu,format=raw,if=none,id=drv0"
              -device virtio-blk-device,drive=drv0
              -netdev "user,id=net0,hostfwd=tcp:127.0.0.1:$QNX8GO_SSH_PORT-:22"
              -device virtio-net-device,netdev=net0
              -object rng-random,filename=/dev/urandom,id=rng0
              -device virtio-rng-device,rng=rng0
              -kernel "$out/ifs.bin")
        timeout=600
        ;;
    *)
        echo "target-up.sh: unknown QNX_ARCH $QNX_ARCH" >&2
        exit 2
        ;;
esac

# Two sockets serve a target that stops answering ssh:
#   - qemu.ser, the serial console, is a root shell. Use
#     "nc -U $out/qemu.ser", then for example "pidin".
#   - qemu.mon is the QEMU monitor. Use "nc -U $out/qemu.mon", then
#     "info registers -a".
# The console output is also logged to qemu.out.
rm -f "$out/qemu.out" "$out/qemu.mon" "$out/qemu.ser"

# The run conditions, as the header describes them. target.info is always
# written. target.opts and target.tag give the CPU count and the TCG mode
# where they differ from the default machine. The scripts print the first
# two in the header of their logs (qnx8go_target_header in lib.sh). The
# gates choose their output directory by the tag (qnx8go_gate_dir).
opts=
tag=
if [ "$cpus" != 4 ]; then
    opts="$cpus CPU(s)"
    tag=${cpus}cpu
fi
if [ -n "${QNX8GO_TARGET_TCG:-}" ]; then
    opts="${opts:+$opts, }QEMU -accel tcg,thread=$QNX8GO_TARGET_TCG"
    tag="${tag:+$tag-}tcg-$QNX8GO_TARGET_TCG"
fi
printf %s "$opts" > "$out/target.opts"
printf %s "$tag" > "$out/target.tag"
echo "accel=$accel cpus=$cpus ram=$ram" > "$out/target.info"
"${qemu[@]}" -pidfile "$out/qemu.pid" -display none \
    -chardev "socket,id=ser0,path=$out/qemu.ser,server=on,wait=off,logfile=$out/qemu.out" \
    -serial chardev:ser0 \
    -monitor "unix:$out/qemu.mon,server,nowait" -daemonize

start=$SECONDS
until qnx_target_alive; do
    if (( SECONDS - start > timeout )); then
        echo "target did not answer ssh within ${timeout}s. Console log:" >&2
        tail -30 "$out/qemu.out" >&2
        exit 1
    fi
    sleep 2
done
echo "target up after $((SECONDS - start))s on port $QNX8GO_SSH_PORT"
