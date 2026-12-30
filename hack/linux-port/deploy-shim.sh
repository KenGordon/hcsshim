#!/usr/bin/env bash
# Build containerd-shim-lcow-v2 for Linux and install it as the CRI runtime
# handler "lcow" of the private containerd (containerd.sh) on the remote
# host (PLAN.md M5.4).
#
# Usage: deploy-shim.sh [initrd.img]
#   default initrd: newest $LP_LOCAL_OUT/*/initrd.img (build-initrd.sh)
#
# Also copies the CRI test configs in cri/ to ~/$LP_REMOTE_DIR/cri.
#
# Remote layout, under ~/$LP_REMOTE_DIR/shim:
#   containerd-shim-lcow-v2
#   openvmm                   the patched OpenVMM (build-openvmm.sh), found by
#                             the shim beside its own executable
#   LinuxBootFiles/kernel     $LP_GUEST_KERNEL
#   LinuxBootFiles/initrd.img
# and ctrd/conf.d/lcow.toml, imported by containerd's config, with two CRI
# runtime handlers, both using the lcow snapshotter (deploy-snapshotter.sh),
# a base OCI spec with a "windows" section (so that containerd treats the
# containers as LCOW, PLAN.md D9), and passing io.microsoft.* pod and
# container annotations to the shim:
#   lcow     upstream containerd's default "podsandbox" sandboxer: CRI runs a
#            pause container, whose task brings up the UVM
#   lcow-sb  the "shim" sandboxer: CRI drives the UVM through the shim's
#            Sandbox API; there is no pause container, so this handler can
#            only run pods, not containers, for now
# Restart
# containerd (containerd.sh stop; containerd.sh start) to pick up a changed
# handler; a new shim binary takes effect for the next sandbox.
#
# The handler uses runtime_type io.containerd.runhcs.v1 only so that CRI
# decodes its options as runhcs options. containerd's shim sandboxer ignores
# runtime_path and looks up containerd-shim-runhcs-v1 on PATH, so the shim
# directory holds a symlink of that name and containerd.sh puts the directory
# on containerd's PATH.
#
# Environment:
#   LP_OPENVMM_REMOTE  OpenVMM on the remote host
#                      (default openvmm-src/src/target/release/openvmm)

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

initrd=${1:-}
if [[ -z "$initrd" ]]; then
    initrd=$(ls -t "$LP_LOCAL_OUT"/*/initrd.img 2>/dev/null | head -1 || true)
    [[ -n "$initrd" ]] || { echo "error: no initrd found; run build-initrd.sh" >&2; exit 1; }
fi
[[ -f "$initrd" ]] || { echo "error: $initrd not found" >&2; exit 1; }
openvmm=${LP_OPENVMM_REMOTE:-openvmm-src/src/target/release/openvmm}

echo "==> building containerd-shim-lcow-v2 (linux/amd64)"
mkdir -p "$LP_LOCAL_OUT/bin"
(cd "$LP_ROOT" && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build \
    -o "$LP_LOCAL_OUT/bin/containerd-shim-lcow-v2" ./cmd/containerd-shim-lcow-v2)

echo "==> staging shim, $openvmm and boot files on $LP_SSH_HOST"
lp_remote 'mkdir -p "$HOME/$1/shim/LinuxBootFiles"' "$LP_REMOTE_DIR"
# Write to a temporary name and rename, so a running shim's binary is not
# overwritten in place.
lp_remote 'd=$HOME/$1/shim; cat > "$d/.shim.tmp"; chmod 0755 "$d/.shim.tmp"; mv -f "$d/.shim.tmp" "$d/containerd-shim-lcow-v2"' \
    "$LP_REMOTE_DIR" < "$LP_LOCAL_OUT/bin/containerd-shim-lcow-v2"
lp_remote 'cat > "$HOME/$1/shim/LinuxBootFiles/initrd.img"' "$LP_REMOTE_DIR" < "$initrd"
# CRI test configs (README).
COPYFILE_DISABLE=1 tar -C "$(dirname "${BASH_SOURCE[0]}")/cri" -cf - . | lp_remote 'mkdir -p "$HOME/$1/cri" && tar -C "$HOME/$1/cri" -xf -' "$LP_REMOTE_DIR"
lp_remote '
cd "$HOME/$1"
d=$HOME/$1/shim
[[ -x $2 ]] || { echo "error: $2 not found; run build-openvmm.sh" >&2; exit 1; }
install -m 0755 "$2" "$d/.openvmm.tmp" && mv -f "$d/.openvmm.tmp" "$d/openvmm"
install -m 0644 "$(readlink -f "$3")" "$d/LinuxBootFiles/kernel"
ln -sfn containerd-shim-lcow-v2 "$d/containerd-shim-runhcs-v1"
# Base OCI spec: containerd default Linux spec plus an empty "windows"
# section, which is how containerd marks an LCOW spec (PLAN.md D9).
ctr=$(ls -d "$HOME/$1"/ctrd/v*/bin/ctr | tail -1)
"$ctr" oci spec | python3 -c "import json,sys; s=json.load(sys.stdin); s[\"windows\"]={}; json.dump(s,sys.stdout,indent=1)" > "$d/base-spec.json"
mkdir -p "$HOME/$1/ctrd/conf.d"
handler() { # name sandboxer
cat <<EOF
[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.$1]
  runtime_type = "io.containerd.runhcs.v1"
  runtime_path = "$d/containerd-shim-lcow-v2"
  sandboxer = "$2"
  snapshotter = "lcow"
  base_runtime_spec = "$d/base-spec.json"
  pod_annotations = ["io.microsoft.*"]
  container_annotations = ["io.microsoft.*"]
  [plugins."io.containerd.cri.v1.runtime".containerd.runtimes.$1.options]
    Debug = true
    LogLevel = "debug"
    SandboxPlatform = "linux/amd64"
    BootFilesRootPath = "$d/LinuxBootFiles"
EOF
}
{ handler lcow podsandbox; handler lcow-sb shim; } > "$HOME/$1/ctrd/conf.d/lcow.toml"
sha256sum "$d/containerd-shim-lcow-v2" "$d/openvmm" "$d"/LinuxBootFiles/*
' "$LP_REMOTE_DIR" "$openvmm" "$LP_GUEST_KERNEL"
echo "initrd: $initrd"
