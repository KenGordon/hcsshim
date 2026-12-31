#!/usr/bin/env bash
# D-M10: run the standard LCOW guest (Hyper-V device model: VMBus, hv_sock,
# storvsc; GCS built without virtioguest) on OpenVMM's Hypervisor.framework
# backend on this Mac, driven by the Linux port's gcsprobe through OpenVMM's
# ttrpc VM service, exactly as on a Linux host.
#
# Prerequisites:
#   - an OpenVMM checkout with the Linux port's VM service changes
#     (MP_OPENVMM_SRC), built with `cargo xflowey restore-packages` then
#     `cargo build --release -p openvmm`; this script ad-hoc signs a copy with
#     the com.apple.security.hypervisor entitlement;
#   - the standard guest: MP_OUT=$PWD/out/macos-port-hv MP_GO_TAGS=rego build-guest.sh
#   - its kernel: MP_OUT=$PWD/out/macos-port-hv MP_KERNEL_FRAGMENT=hack/macos-port/kernel-hv.config build-kernel.sh
#   - mkfs.ext4 on the host for test disks (brew install e2fsprogs).
#
# Usage: hvf-probe.sh [-vmmanager] [gcsprobe args...]   for example -scsi-test, or
#        -container-test <archive from `containerd.sh ctr -n k8s.io images export --platform linux/arm64`>
#   -vmmanager  boot through the shim's vmmanager and guestmanager (which start
#               OpenVMM themselves) instead of driving the VM service directly
# Output: $MP_STATE/runs/hvf<time>/ (openvmm.log, probe.log, vsock-<port>.log)

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

src=${MP_OPENVMM_SRC:-$MP_ROOT/../../ext/openvmm}
hvout=$MP_ROOT/out/macos-port-hv
guest=${MP_GUEST:-$(ls -d "$hvout"/*-guest | tail -1)}
kernel=${MP_KERNEL:-$(ls "$hvout"/*-kernel/Image | tail -1)}
seconds=${MP_SECONDS:-60}
PATH=$(brew --prefix e2fsprogs 2>/dev/null)/sbin:$PATH

run="$MP_STATE/runs/hvf$(date +%H%M%S)"
mkdir -p "$run/stage"
cp "$src/target/release/openvmm" "$run/openvmm"
cat > "$run/hv.entitlements" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>com.apple.security.hypervisor</key><true/></dict></plist>
EOF
codesign --force --sign - --entitlements "$run/hv.entitlements" "$run/openvmm" 2>/dev/null
(cd "$MP_ROOT" && go build -o "$run/gcsprobe" ./hack/linux-port/gcsprobe)

cp "$guest/initrd.img" "$run/initrd.img"
pad=$(( (4 - $(stat -f %z "$run/initrd.img") % 4) % 4 ))
head -c "$pad" /dev/zero >> "$run/initrd.img"
install -m 0755 "$MP_ROOT/hack/linux-port/startup_2056.sh" "$run/stage/startup_2056.sh"
(cd "$run/stage" && echo startup_2056.sh | cpio -o -H newc -R 0:0 --quiet) >> "$run/initrd.img"

rc=0
if [[ ${1:-} == -vmmanager ]]; then
    shift
    "$run/gcsprobe" -vmmanager -openvmm "$run/openvmm" -timeout "${seconds}s" -entropy-port 1 \
        -log-port 2056 -log-port 2058 -log-port 109 -log-dir "$run" \
        -kernel "$kernel" -initrd "$run/initrd.img" -cmdline "panic=-1 rdinit=/startup_2056.sh" \
        -cpus 2 -memory-mb 1024 "$@" > "$run/probe.log" 2>&1 || rc=$?
    echo "run: $run"
    cat "$run/probe.log"
    exit "$rc"
fi

(cd "$run" && exec ./openvmm --rpc "path=$run/vm.sock,transport=ttrpc" > openvmm.log 2>&1) &
vmm=$!
for _ in $(seq 50); do [[ -S $run/vm.sock ]] && break; sleep 0.1; done

"$run/gcsprobe" -vmservice "$run/vm.sock" -vsock-path "$run/v" -timeout "${seconds}s" -entropy-port 1 \
    -log-port 2056 -log-port 2058 -log-port 109 -log-dir "$run" \
    -kernel "$kernel" -initrd "$run/initrd.img" -cmdline "panic=-1 rdinit=/startup_2056.sh" \
    -cpus 2 -memory-mb 1024 "$@" > "$run/probe.log" 2>&1 || rc=$?
kill "$vmm" 2>/dev/null || true
wait "$vmm" 2>/dev/null || true
echo "run: $run"
cat "$run/probe.log"
exit "$rc"
