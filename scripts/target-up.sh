#!/usr/bin/env bash
# Boot the QNX 8.0 target headless in QEMU and wait until ssh answers.
# Usage: scripts/target-up.sh
# Environment: QNX_ARCH, QNX8GO_TARGET_DIR, QNX8GO_SSH_KEY, QNX8GO_SSH_PORT
#   (see lib.sh)
#   QNX8GO_TARGET_RAM  memory of the virtual machine (default 2G, the size
#                      all recorded results were made with)
#
# mkqnximage's own --run uses bridged networking, which needs root to set up
# (qemu-bridge-helper, virbr0). We boot the same image with QEMU user-mode
# networking instead and forward 127.0.0.1:$QNX8GO_SSH_PORT to the target's
# port 22. No root needed.
set -euo pipefail
. "$(dirname "$0")/lib.sh"

out=$QNX8GO_IMAGE_DIR/output
ram=${QNX8GO_TARGET_RAM:-2G}
if [ ! -f "$out/ifs.bin" ]; then
    echo "no image in $out; run scripts/mk-target.sh first" >&2
    exit 1
fi

if qnx_target_alive; then
    echo "target already up on port $QNX8GO_SSH_PORT"
    exit 0
fi

case "$QNX_ARCH" in
    x86_64)
        if [ -w /dev/kvm ]; then
            cpu=(-enable-kvm -cpu host)
        else
            echo "warning: /dev/kvm not writable, using slow emulation" >&2
            cpu=(-cpu max)
        fi
        qemu=(qemu-system-x86_64 -smp 4 "${cpu[@]}" -m "$ram"
              -drive "file=$out/disk-qemu.vmdk,if=ide,id=drv0"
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
        qemu=(qemu-system-aarch64 -machine virt-4.2 -cpu cortex-a57 -smp 4 -m "$ram"
              -drive "file=$out/disk-qemu.vmdk,if=none,id=drv0"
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
