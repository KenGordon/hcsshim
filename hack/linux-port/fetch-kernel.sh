#!/usr/bin/env bash
# Download the Azure Linux 3.0 `kernel` RPM on the remote host (not installed)
# and extract its bzImage to ~/$LP_REMOTE_DIR/kernel/, linking it as
# ~/$LP_REMOTE_DIR/kernel/vmlinuz for boot-openvmm.sh.
#
# Usage: fetch-kernel.sh [kernel-<version>]   (default: newest available)
#
# This kernel builds in the Hyper-V guest drivers hcsshim's guest relies on
# (CONFIG_HYPERV_VSOCKETS, HYPERV_STORAGE, HYPERV_NET, HYPERV_UTILS), unlike
# kernel-uvm, which targets virtio-only VMMs. It boots without PVH under
# OpenVMM's direct Linux loader.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

spec=${1:-kernel}
lp_remote '
root=$HOME/$1 spec=$2
dir=$root/kernel
mkdir -p "$dir"
work=$(mktemp -d "$dir/.fetch.XXXXXX")
trap "sudo rm -rf \"$work\"" EXIT
sudo tdnf -q -y install --downloadonly --downloaddir="$work" "$spec" >/dev/null
sudo chown -R "$(id -u):$(id -g)" "$work"
rpm=$(ls "$work"/kernel-[0-9]*.rpm | head -1)
ver=$(rpm -qp --qf "%{VERSION}-%{RELEASE}" "$rpm")
mkdir "$work/x"
(cd "$work/x" && rpm2cpio "$rpm" | cpio -idm --quiet "./boot/vmlinuz-*" "./boot/config-*")
mv "$work/x/boot/vmlinuz-$ver" "$dir/vmlinuz-$ver"
mv "$work/x/boot/config-$ver" "$dir/config-$ver"
ln -sfn "vmlinuz-$ver" "$dir/vmlinuz"
echo "kernel $ver: $dir/vmlinuz-$ver sha256=$(sha256sum "$dir/vmlinuz-$ver" | cut -d" " -f1)"
grep -E "^CONFIG_(HYPERV_VSOCKETS|HYPERV_STORAGE|HYPERV_NET|HYPERV_UTILS)=" "$dir/config-$ver"
' "$LP_REMOTE_DIR" "$spec"
