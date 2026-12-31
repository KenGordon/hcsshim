#!/usr/bin/env bash
# Boot the macOS guest with vzvmm and talk to it with gcsprobe (MAC1/MAC2).
#
# gcsprobe (hack/linux-port/gcsprobe, built for darwin) listens on the
# hybrid-vsock sockets <run>/v_<service GUID>: entropy on port 1, the stage,
# kernel and GCS logs on 2056, 2058 and 109, and the GCS bridge. vzvmm relays
# the guest's vsock connections to them, as OpenVMM does on Linux.
#
# The initrd is the build-guest.sh one with hack/linux-port/startup_2056.sh
# appended, booted with rdinit=/startup_2056.sh, which reports STAGE lines on
# port 2056 and starts GCS with its log on 109.
#
# Usage: boot-vz.sh [gcsprobe args...]
#   MP_GUEST   guest build dir (default: newest $MP_OUT/*-guest)
#   MP_KERNEL  kernel Image (default: newest $MP_OUT/*-kernel/Image)
#   MP_SECONDS bound for the guest to connect (default 60)
#   MP_INIT_ARGS  replace startup_2056.sh's default /init arguments
# Output: $MP_STATE/runs/<time>/ (console.log, vsock-<port>.log, probe.log)

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

guest=${MP_GUEST:-$(ls -d "$MP_OUT"/*-guest | tail -1)}
kernel=${MP_KERNEL:-$(ls "$MP_OUT"/*-kernel/Image | tail -1)}
seconds=${MP_SECONDS:-60}
vzvmm="$MP_STATE/bin/vzvmm"
[[ -x $vzvmm ]] || "$MP_DIR/build-vzvmm.sh" >/dev/null

# Unix socket paths are limited to 104 bytes on macOS: keep the run dir short.
run="$MP_STATE/runs/$(date +%H%M%S)"
mkdir -p "$run/bin" "$run/stage" "$run/disks/ro" "$run/disks/rw"
(cd "$MP_ROOT" && go build -o "$run/bin/gcsprobe" ./hack/linux-port/gcsprobe)

cp "$guest/initrd.img" "$run/initrd.img"
install -m 0755 "$MP_ROOT/hack/linux-port/startup_2056.sh" "$run/stage/startup_2056.sh"
# The kernel only accepts an appended uncompressed cpio at a 4-byte aligned
# offset; it skips zero padding between archives.
pad=$(( (4 - $(stat -f %z "$run/initrd.img") % 4) % 4 ))
head -c "$pad" /dev/zero >> "$run/initrd.img"
(cd "$run/stage" && echo startup_2056.sh | cpio -o -H newc -R 0:0 --quiet) >> "$run/initrd.img"

cmdline="console=hvc0 panic=-1 rdinit=/startup_2056.sh${MP_INIT_ARGS:+ -- $MP_INIT_ARGS}"
{
    echo "guest: $guest"
    echo "kernel: $kernel"
    echo "cmdline: $cmdline"
} > "$run/run-info.txt"

"$run/bin/gcsprobe" -vsock-path "$run/v" -timeout "${seconds}s" -entropy-port 1 \
    -log-port 2056 -log-port 2058 -log-port 109 -log-dir "$run" "$@" > "$run/probe.log" 2>&1 &
probe=$!
for _ in $(seq 50); do
    [[ -S $run/v_$(printf %08x 0x40000000)-facb-11e6-bd58-64006a7986d3 ]] && break
    sleep 0.1
done

"$vzvmm" boot --kernel "$kernel" --initrd "$run/initrd.img" --cmdline "$cmdline" \
    --cpus 2 --memory-mib 1024 --console "$run/console.log" --hvsocket-prefix "$run/v" \
    --share "hcs-ro=$run/disks/ro:ro" --share "hcs-rw=$run/disks/rw" \
    --timeout "$((seconds * 2 + 30))" > "$run/vzvmm.log" 2>&1 &
vm=$!

rc=0
wait "$probe" || rc=$?
kill "$vm" 2>/dev/null || true
wait "$vm" 2>/dev/null || true
echo "run: $run"
cat "$run/probe.log"
exit "$rc"
