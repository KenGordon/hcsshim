#!/usr/bin/env bash
# Boot a locally built hcsshim initrd under OpenVMM on the remote MSHV host,
# capture COM1, and copy the serial log back to $LP_LOCAL_OUT/boot/<ts>/.
#
# Usage: boot-openvmm.sh [initrd.img]
#   default initrd: newest $LP_LOCAL_OUT/*/initrd.img
#
# Environment:
#   LP_OPENVMM        local path to the pinned OpenVMM musl binary (required
#                     unless LP_OPENVMM_REMOTE is set)
#   LP_OPENVMM_REMOTE OpenVMM binary already on the remote host (relative paths
#                     are under ~/$LP_REMOTE_DIR), for example one built with
#                     the patches in openvmm-patches/ by build-openvmm.sh
#   LP_GUEST_KERNEL   kernel on the remote host; relative paths are under
#                     ~/$LP_REMOTE_DIR (default kernel/vmlinuz, see fetch-kernel.sh)
#   LP_BOOT_SECONDS   how long to let the guest run before quitting (30)
#   LP_BOOT_CPUS / LP_BOOT_MEMORY_MB   (2 / 1024)
#   LP_BOOT_MODE      startup (default): append startup_2056.sh to the initrd
#                     and boot rdinit=/startup_2056.sh, which reports STAGE
#                     lines on vsock port 2056 and runs /init with GCS logging
#                     to port 109, like the test boots in Makefile.bootfiles.
#                     init: boot rdinit=/init directly, GCS logging to serial.
#   LP_INIT_ARGS      arguments after `--`: for /init (init mode) or to replace
#                     the script's default /init arguments (startup mode)
#   LP_SERIAL         1 (default) guest console on COM1; 0 disables the guest
#                     UARTs (8250_core.nr_uarts=0) as confidential boots do, so
#                     vsock is the only output
#   LP_GCS_PROBE      1 (default) to run gcsprobe on the GCS bridge socket, plus
#                     entropy on port 1 and logs from ports 2056 (stages),
#                     2058 (guest kernel log) and 109 (GCS)
#                     (vsock-<port>.log); needs VMBus vsock (the default
#                     LP_OPENVMM_ARGS). 0 disables.
#   LP_VM_API         cli (default): launch OpenVMM with command-line options
#                     and stop it through its REPL.
#                     vmservice: start OpenVMM as a ttrpc VM service
#                     (--rpc path=...,transport=ttrpc) and have gcsprobe create,
#                     resume and tear down the VM through it, as hcsshim will.
#                     Needs LP_GCS_PROBE=1; ignores LP_OPENVMM_ARGS and serial.
#                     vmmanager: like vmservice, but through the shim's own
#                     code: gcsprobe -vmmanager builds an HCS document and
#                     boots it with internal/vm/vmmanager (which starts
#                     OpenVMM) and internal/vm/guestmanager.
#   LP_SCSI_TEST      1 to hot-add and remove test disks after the cold start
#                     (vmservice only)
#   LP_CONTAINER_TEST OCI image archive on the remote host (relative paths are
#                     under ~/$LP_REMOTE_DIR; see containerd.sh) to run as an
#                     LCOW container after the cold start (vmservice only;
#                     needs the openvmm-patches SCSI controller change)
#   LP_OPENVMM_ARGS   extra OpenVMM arguments (word-split); "@RUN" is replaced
#                     with the remote run directory. Default enables Hyper-V
#                     enlightenments and VMBus, and relays guest hvsock
#                     connections to Unix sockets @RUN/vsock_<service GUID>.
#
# This is an exploratory boot, not an acceptance run. OpenVMM's flags match
# uvmtester's accepted Linux MSHV launch (--hypervisor mshv, single process,
# COM1 to a file, guest power actions), but the guest is started without
# --paused and stopped with the REPL `quit` command after LP_BOOT_SECONDS.
# Nothing is installed on the host; staging is under ~/$LP_REMOTE_DIR/boot.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

remote_openvmm=${LP_OPENVMM_REMOTE:-}
if [[ -z "$remote_openvmm" ]]; then
    : "${LP_OPENVMM:?set LP_OPENVMM to the local pinned OpenVMM musl binary, or LP_OPENVMM_REMOTE}"
    lp_verify_sha256 "$LP_OPENVMM" "$LP_OPENVMM_SHA256"
fi

initrd=${1:-}
if [[ -z "$initrd" ]]; then
    initrd=$(ls -t "$LP_LOCAL_OUT"/*/initrd.img 2>/dev/null | head -1 || true)
    [[ -n "$initrd" ]] || { echo "error: no initrd found; run build-initrd.sh" >&2; exit 1; }
fi
[[ -f "$initrd" ]] || { echo "error: $initrd not found" >&2; exit 1; }

seconds=${LP_BOOT_SECONDS:-30}
cpus=${LP_BOOT_CPUS:-2}
mem=${LP_BOOT_MEMORY_MB:-1024}
# gcs gets -disable-time-sync because the Azure Linux base has no chronyd.
# (Without --hv there is also no Hyper-V PTP clock, and gcs exits.) gcs dials
# the host bridge on vsock port 0x40000000; gcsprobe answers it unless
# LP_GCS_PROBE=0.
mode=${LP_BOOT_MODE:-startup}
openvmm_args=${LP_OPENVMM_ARGS---hv --vmbus-vsock-path @RUN/vsock}
if [[ "${LP_SERIAL:-1}" == 1 ]]; then
    cmdline="console=ttyS0,115200 panic=-1"
else
    cmdline="8250_core.nr_uarts=0 panic=-1"
fi
case "$mode" in
startup)
    cmdline+=" rdinit=/startup_2056.sh${LP_INIT_ARGS:+ -- $LP_INIT_ARGS}"
    ;;
init)
    # Skip hcsshim's usual `-e 1 /bin/vsockexec -e 109` wrapper so gcs logs
    # to the console.
    cmdline+=" rdinit=/init -- ${LP_INIT_ARGS:-/bin/gcs -v4 -log-format text -loglevel debug -disable-time-sync}"
    ;;
*)
    echo "error: LP_BOOT_MODE must be startup or init" >&2
    exit 1
    ;;
esac
probe=${LP_GCS_PROBE:-1}
api=${LP_VM_API:-cli}
case "$api" in
cli | vmservice | vmmanager) ;;
*) echo "error: LP_VM_API must be cli, vmservice or vmmanager" >&2; exit 1 ;;
esac
[[ "$api" == cli || "$probe" == 1 ]] || { echo "error: LP_VM_API=$api needs LP_GCS_PROBE=1" >&2; exit 1; }
scsi_test=${LP_SCSI_TEST:-0}
container_test=${LP_CONTAINER_TEST:-}
[[ -z "$container_test" || "$api" != cli ]] || { echo "error: LP_CONTAINER_TEST needs LP_VM_API=vmservice or vmmanager" >&2; exit 1; }

run=$(date -u +%Y%m%dT%H%M%SZ)
dest="$LP_LOCAL_OUT/boot/$run"
mkdir -p "$dest"

echo "==> staging openvmm and $(basename "$(dirname "$initrd")")/initrd.img on $LP_SSH_HOST"
lp_remote '
d=$HOME/$1/boot
mkdir -p "$d/bin" "$d/runs/$2"
' "$LP_REMOTE_DIR" "$run"
if [[ -z "$remote_openvmm" ]]; then
    remote_openvmm=boot/bin/openvmm
    remote_vmm=$(lp_remote '
f=$HOME/$1/boot/bin/openvmm
[[ -f $f ]] && sha256sum "$f" | cut -d" " -f1 || true
' "$LP_REMOTE_DIR")
    if [[ "$remote_vmm" != "$LP_OPENVMM_SHA256" ]]; then
        lp_remote 'f=$HOME/$1/boot/bin/openvmm; cat > "$f.tmp" && chmod 0755 "$f.tmp" && mv "$f.tmp" "$f"' \
            "$LP_REMOTE_DIR" < "$LP_OPENVMM"
    fi
fi
lp_remote 'cat > "$HOME/$1/boot/runs/$2/initrd.img"' "$LP_REMOTE_DIR" "$run" < "$initrd"
if [[ "$mode" == startup ]]; then
    # The kernel unpacks concatenated initramfs archives in order, so a small
    # second archive adds the script without rebuilding the initrd.
    stage_dir=$(mktemp -d)
    trap 'rm -rf "$stage_dir"' EXIT
    install -m 0755 "$LP_ROOT/hack/linux-port/startup_2056.sh" "$stage_dir/startup_2056.sh"
    tar --format newc --uid 0 --gid 0 --uname root --gname root -cf - -C "$stage_dir" startup_2056.sh |
        gzip -9n > "$stage_dir/startup.cpio.gz"
    lp_remote 'cat >> "$HOME/$1/boot/runs/$2/initrd.img"' "$LP_REMOTE_DIR" "$run" < "$stage_dir/startup.cpio.gz"
fi
if [[ "$probe" == 1 ]]; then
    echo "==> building gcsprobe"
    mkdir -p "$LP_LOCAL_OUT/bin"
    (cd "$LP_ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
        -o "$LP_LOCAL_OUT/bin/gcsprobe" ./hack/linux-port/gcsprobe)
    lp_remote 'f=$HOME/$1/boot/bin/gcsprobe; cat > "$f.tmp" && chmod 0755 "$f.tmp" && mv "$f.tmp" "$f"' \
        "$LP_REMOTE_DIR" < "$LP_LOCAL_OUT/bin/gcsprobe"
fi

echo "==> booting for ${seconds}s on $LP_SSH_HOST"
set +e
lp_remote '
dir=$HOME/$1/boot/runs/$2 kernel=$3 seconds=$4 cpus=$5 mem=$6 cmdline=$7 extra=${8//@RUN/$HOME/$1/boot/runs/$2} probe=$9 api=${10} scsi_test=${11} vmm=${12} image=${13}
[[ $kernel == /* ]] || kernel=$HOME/$1/$kernel
kernel=$(readlink -f "$kernel")
[[ -f $kernel ]] || { echo "error: guest kernel $3 not found on host; run fetch-kernel.sh" >&2; exit 1; }
[[ $vmm == /* ]] || vmm=$HOME/$1/$vmm
[[ -x $vmm ]] || { echo "error: OpenVMM $vmm not found on host" >&2; exit 1; }
if [[ -n $image ]]; then
    [[ $image == /* ]] || image=$HOME/$1/$image
    [[ -f $image ]] || { echo "error: container image archive $image not found on host" >&2; exit 1; }
fi
cd "$dir"
echo "kernel: $kernel sha256=$(sha256sum "$kernel" | cut -d" " -f1)" > run-info.txt
echo "openvmm: $vmm sha256=$(sha256sum "$vmm" | cut -d" " -f1)" >> run-info.txt
echo "cmdline: $cmdline" >> run-info.txt
probe_args=(-vsock-path "$dir/vsock" -timeout "${seconds}s" -entropy-port 1 -log-port 2056 -log-port 2058 -log-port 109 -log-dir "$dir")
if [[ $api == vmmanager ]]; then
    echo "vm-api: vmmanager" >> run-info.txt
    start=$(date +%s)
    image_flag=()
    [[ -n $image ]] && image_flag=(-container-test "$image") && echo "container-test: $image" >> run-info.txt
    sudo -n timeout -k 5 "$((seconds * 2 + 30))" "$HOME/$1/boot/bin/gcsprobe" -vmmanager -openvmm "$vmm" \
        -timeout "${seconds}s" -hold "${seconds}s" -entropy-port 1 -log-port 2056 -log-port 2058 -log-port 109 -log-dir "$dir" \
        -kernel "$kernel" -initrd "$dir/initrd.img" -cmdline "$cmdline" -cpus "$cpus" -memory-mb "$mem" \
        "${image_flag[@]}" > probe.log 2>&1 || true
    echo "elapsed: $(( $(date +%s) - start ))s" >> run-info.txt
    sudo -n chown -R "$(id -u):$(id -g)" "$dir"
    echo "gcsprobe: $(grep -E "PASS|FAIL" probe.log | tail -1)" >> run-info.txt
    echo "gcsprobe-$(grep -m1 -o "stages: .*" probe.log || echo "stages: none")" >> run-info.txt
    : > serial.log
    exit 0
fi
if [[ $api == vmservice ]]; then
    echo "vm-api: vmservice" >> run-info.txt
    start=$(date +%s)
    sudo -n env -i PATH=/usr/bin:/bin HOME="$dir" XDG_CONFIG_HOME="$dir" XDG_DATA_HOME="$dir" \
        timeout -k 5 "$((seconds * 2 + 60))" "$vmm" --rpc "path=$dir/vm.sock,transport=ttrpc" \
        > openvmm.log 2>&1 < /dev/null &
    vmm_pid=$!
    scsi_flag=()
    [[ $scsi_test == 1 ]] && scsi_flag=(-scsi-test)
    [[ -n $image ]] && scsi_flag+=(-container-test "$image") && echo "container-test: $image" >> run-info.txt
    sudo -n timeout -k 5 "$((seconds * 2 + 30))" "$HOME/$1/boot/bin/gcsprobe" "${probe_args[@]}" \
        -hold "${seconds}s" -vmservice "$dir/vm.sock" \
        -kernel "$kernel" -initrd "$dir/initrd.img" -cmdline "$cmdline" -cpus "$cpus" -memory-mb "$mem" \
        "${scsi_flag[@]}" > probe.log 2>&1 || true
    rc=0
    wait "$vmm_pid" || rc=$?
    echo "openvmm-exit: $rc after $(( $(date +%s) - start ))s" >> run-info.txt
    sudo -n chown -R "$(id -u):$(id -g)" "$dir"
    echo "gcsprobe: $(grep -E "PASS|FAIL" probe.log | tail -1)" >> run-info.txt
    echo "gcsprobe-$(grep -m1 -o "stages: .*" probe.log || echo "stages: none")" >> run-info.txt
    : > serial.log
    exit 0
fi
echo "openvmm-extra-args: $extra" >> run-info.txt
probe_pid=
if [[ $probe == 1 ]]; then
    "$HOME/$1/boot/bin/gcsprobe" "${probe_args[@]}" -hold "$((seconds + 5))s" > probe.log 2>&1 &
    probe_pid=$!
    sleep 0.5
fi
start=$(date +%s)
# REPL on stdin: keep it open for $seconds, then ask OpenVMM to quit.
{ sleep "$seconds"; echo quit; sleep 10; } |
    sudo -n env -i PATH=/usr/bin:/bin HOME="$dir" XDG_CONFIG_HOME="$dir" XDG_DATA_HOME="$dir" \
    timeout -k 5 "$((seconds + 30))" "$vmm" \
        --hypervisor mshv --single-process \
        --kernel "$kernel" --initrd "$dir/initrd.img" \
        --processors "$cpus" --memory "${mem}M" \
        --cmdline "$cmdline" \
        --com1 "file=$dir/serial.log" --com2 none --com3 none --com4 none \
        --serial-tx-only \
        --guest-shutdown-action exit:0 \
        --guest-reset-action exit:2 --guest-crash-action exit:3 \
        $extra \
        > openvmm.log 2>&1
rc=$?
echo "openvmm-exit: $rc after $(( $(date +%s) - start ))s" >> run-info.txt
if [[ -n $probe_pid ]]; then
    kill "$probe_pid" 2>/dev/null || true
    wait "$probe_pid" || true
    echo "gcsprobe: $(grep -E "PASS|FAIL" probe.log | tail -1)" >> run-info.txt
    echo "gcsprobe-$(grep -m1 -o "stages: .*" probe.log || echo "stages: none")" >> run-info.txt
fi
sudo -n chown "$(id -u):$(id -g)" serial.log 2>/dev/null || true
' "$LP_REMOTE_DIR" "$run" "$LP_GUEST_KERNEL" "$seconds" "$cpus" "$mem" "$cmdline" "$openvmm_args" "$probe" "$api" "$scsi_test" "$remote_openvmm" "$container_test"
set -e

echo "==> fetching logs to $dest"
lp_remote 'cd "$HOME/$1/boot/runs/$2" && tar -cf - run-info.txt openvmm.log serial.log $(ls probe.log vsock-*.log 2>/dev/null)' \
    "$LP_REMOTE_DIR" "$run" | tar -xf - -C "$dest" || true
lp_remote 'd=$HOME/$1/boot/runs/$2; rm -rf "$d/initrd.img" "$d/container-test" "$d"/*.vhd "$d"/*.img' "$LP_REMOTE_DIR" "$run"
{
    echo "initrd: $initrd sha256=$(lp_sha256 "$initrd" | cut -d' ' -f1)"
    [[ -n "${LP_OPENVMM_REMOTE:-}" ]] || echo "openvmm-sha256: $LP_OPENVMM_SHA256"
    echo "cpus: $cpus memory-mb: $mem seconds: $seconds"
} >> "$dest/run-info.txt"
cat "$dest/run-info.txt"
echo "serial log: $dest/serial.log ($(wc -l < "$dest/serial.log" 2>/dev/null || echo 0) lines)"
