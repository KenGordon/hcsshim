#!/usr/bin/env bash
# Build containerd-shim-lcow-v2 for darwin and install it as the CRI runtime
# handler "lcow" of the private containerd (containerd.sh), with OpenVMM on
# Hypervisor.framework and the standard guest (D-M10). Counterpart of
# hack/linux-port/deploy-shim.sh.
#
# Usage: deploy-shim.sh
#   MP_OPENVMM   OpenVMM binary (default: build-openvmm.sh's, $MP_STATE/openvmm-src/target/release/openvmm)
#   MP_GUEST     standard guest build dir (default: newest out/macos-port-hv/*-guest)
#   MP_KERNEL    its kernel (default: newest out/macos-port-hv/*-kernel/Image)
#
# Layout, under $MP_STATE/shim (on containerd's PATH):
#   containerd-shim-lcow-v2
#   openvmm                   ad-hoc signed with com.apple.security.hypervisor;
#                             the shim finds it beside its own executable
#   LinuxBootFiles/kernel, LinuxBootFiles/initrd.img
#   base-spec.json            containerd's default linux/arm64 spec plus an
#                             empty "windows" section, which is how
#                             containerd marks an LCOW spec (D9)
# and ctrd/conf.d/lcow.toml with the "lcow" handler: the podsandbox
# sandboxer (CRI runs a pause container, whose task brings up the UVM), the
# lcow snapshotter (deploy-snapshotter.sh), and io.microsoft.* annotations
# passed to the shim. lcow is also the default runtime (runc cannot run on
# darwin), and its runtime_platforms entry makes CRI pull linux/arm64 images
# into the lcow snapshotter (containerd-patches/0001). Restart containerd to pick up a changed handler; a new
# shim binary takes effect for the next sandbox.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

hvout=$MP_ROOT/out/macos-port-hv
openvmm=${MP_OPENVMM:-$MP_STATE/openvmm-src/target/release/openvmm}
guest=${MP_GUEST:-$(ls -d "$hvout"/*-guest | tail -1)}
kernel=${MP_KERNEL:-$(ls "$hvout"/*-kernel/Image | tail -1)}
d=$MP_STATE/shim
base=$MP_STATE/ctrd
[[ -x $openvmm ]] || { echo "error: $openvmm not found (build-openvmm.sh)" >&2; exit 1; }

echo "==> building containerd-shim-lcow-v2 (darwin/arm64)"
mkdir -p "$d/LinuxBootFiles" "$base/conf.d"
# Write to a temporary name and rename, so a running shim's binary is not
# overwritten in place.
(cd "$MP_ROOT" && CGO_ENABLED=0 go build -o "$d/.shim.tmp" ./cmd/containerd-shim-lcow-v2)
mv -f "$d/.shim.tmp" "$d/containerd-shim-lcow-v2"

echo "==> staging OpenVMM and boot files"
cat > "$d/hv.entitlements" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>com.apple.security.hypervisor</key><true/></dict></plist>
EOF
install -m 0755 "$openvmm" "$d/.openvmm.tmp"
codesign --force --sign - --entitlements "$d/hv.entitlements" "$d/.openvmm.tmp" 2>/dev/null
mv -f "$d/.openvmm.tmp" "$d/openvmm"
install -m 0644 "$kernel" "$d/LinuxBootFiles/kernel"
install -m 0644 "$guest/initrd.img" "$d/LinuxBootFiles/initrd.img"
"$base/bin/ctr" oci spec --platform linux/arm64 |
    python3 -c 'import json,sys; s=json.load(sys.stdin); s["windows"]={}; json.dump(s,sys.stdout,indent=1)' > "$d/base-spec.json"

cat > "$base/conf.d/lcow.toml" <<EOF
[plugins."io.containerd.cri.v1.runtime".containerd]
  default_runtime_name = "lcow"
[plugins."io.containerd.cri.v1.images".runtime_platforms.lcow]
  platform = "linux/arm64"
  snapshotter = "lcow"
[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.lcow]
  runtime_type = "io.containerd.runhcs.v1"
  runtime_path = "$d/containerd-shim-lcow-v2"
  sandboxer = "podsandbox"
  snapshotter = "lcow"
  base_runtime_spec = "$d/base-spec.json"
  pod_annotations = ["io.microsoft.*"]
  container_annotations = ["io.microsoft.*"]
  [plugins."io.containerd.cri.v1.runtime".containerd.runtimes.lcow.options]
    Debug = true
    LogLevel = "debug"
    SandboxPlatform = "linux/arm64"
    BootFilesRootPath = "$d/LinuxBootFiles"
EOF
echo "guest: $guest"
echo "kernel: $kernel"
(cd "$d" && mp_sha256 containerd-shim-lcow-v2 openvmm LinuxBootFiles/*)
