#!/usr/bin/env bash
# Boot the QNX 8.0 target headless in QEMU and wait until ssh answers.
# Usage: scripts/target-up.sh
# Environment: QNX_ARCH, QNX8GO_TARGET_DIR, QNX8GO_SSH_KEY, QNX8GO_SSH_PORT
#   (see lib.sh)
#   QNX8GO_TARGET_RAM  memory of the virtual machine (default 2G, the size
#                      all recorded results were made with)
#   QNX8GO_TARGET_CPUS number of virtual CPUs (default 4, as in all recorded
#                      results unless their header says otherwise)
#   QNX8GO_TARGET_TCG  aarch64le only: "single" runs all virtual CPUs on one
#                      host thread (-accel tcg,thread=single); the default
#                      is QEMU's own (one host thread per virtual CPU).
#                      QEMU's multi-threaded emulation of an arm64 guest
#                      on an x86 host does not keep the order of a store
#                      and a later load (qnx/tests/facts/seqcst.c); the
#                      single-threaded one does, and is slower under load.
#   Test logs made on a target started with QNX8GO_TARGET_CPUS or
#   QNX8GO_TARGET_TCG say so in their header, and the gates write to
#   evidence/<arch>/m3-<tag>/ and m4-<tag>/ (for example m4-tcg-single).
#
# mkqnximage's own --run uses bridged networking, which needs root to set up
# (qemu-bridge-helper, virbr0). We boot the same image with QEMU user-mode
# networking instead and forward 127.0.0.1:$QNX8GO_SSH_PORT to the target's
# port 22. No root needed.
set -euo pipefail
. "$(dirname "$0")/lib.sh"

out=$QNX8GO_IMAGE_DIR/output
ram=${QNX8GO_TARGET_RAM:-2G}
cpus=${QNX8GO_TARGET_CPUS:-4}
if [ ! -f "$out/ifs.bin" ]; then
    echo "no image in $out; run scripts/mk-target.sh first" >&2
    exit 1
fi

if qnx_target_alive; then
    echo "target already up on port $QNX8GO_SSH_PORT"
    exit 0
fi

# The disk is the flat image mkqnximage writes (disk-qemu), given to QEMU
# as raw. The descriptor beside it (disk-qemu.vmdk, one 512-byte sector
# naming that file) is not used: QEMU 8.2 adds a line to it on every
# writable open, and after about twenty boots the line that names the
# image no longer fits and the guest finds no disk.
case "$QNX_ARCH" in
    x86_64)
        if [ -w /dev/kvm ]; then
            cpu=(-enable-kvm -cpu host)
        else
            echo "warning: /dev/kvm not writable, using slow emulation" >&2
            cpu=(-cpu max)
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
        # The machine, CPU and devices of the SDP's mkqnximage/qemu/runimage
        # for --aarch64-version=8 (the default): virt-4.2 with a Cortex-A57,
        # virtio-mmio block, network and rng devices. There is no KVM for
        # an arm64 guest on an x86 host, so this is full emulation (TCG),
        # much slower than the x86_64 target.
        accel=()
        case "${QNX8GO_TARGET_TCG:-}" in
            "") ;;
            single | multi) accel=(-accel "tcg,thread=$QNX8GO_TARGET_TCG") ;;
            *) echo "target-up.sh: QNX8GO_TARGET_TCG is single or multi" >&2; exit 2 ;;
        esac
        qemu=(qemu-system-aarch64 -machine virt-4.2 -cpu cortex-a57 "${accel[@]}" -smp "$cpus" -m "$ram"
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

# Two sockets are for a target that stops answering ssh: the serial console
# (a root shell; "nc -U $out/qemu.ser", then e.g. "pidin") and the QEMU
# monitor ("nc -U $out/qemu.mon", then "info registers -a"). The console
# output is also logged to qemu.out.
rm -f "$out/qemu.out" "$out/qemu.mon" "$out/qemu.ser"

# What differs from the default machine goes into target.opts; qnx-test.sh
# copies it into the header of every log made on this target. target.tag
# is the same as a short name: the gates add it to the name of their
# evidence directory (m4-tcg-single), so that results made on another
# machine never replace those of the default one.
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
"${qemu[@]}" -pidfile "$out/qemu.pid" -display none \
    -chardev "socket,id=ser0,path=$out/qemu.ser,server=on,wait=off,logfile=$out/qemu.out" \
    -serial chardev:ser0 \
    -monitor "unix:$out/qemu.mon,server,nowait" -daemonize

start=$SECONDS
until qnx_target_alive; do
    if (( SECONDS - start > timeout )); then
        echo "target did not answer ssh within ${timeout}s; console log:" >&2
        tail -30 "$out/qemu.out" >&2
        exit 1
    fi
    sleep 2
done
echo "target up after $((SECONDS - start))s on port $QNX8GO_SSH_PORT"
