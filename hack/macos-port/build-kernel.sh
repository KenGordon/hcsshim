#!/usr/bin/env bash
# Build the macOS (Virtualization.framework) guest kernel locally, in an Azure
# Linux 3.0 arm64 container, from the same Azure Linux 3.0 kernel source as the
# Linux port (MP_KERNEL_SRC_*). The starting config is the packaged Azure
# Linux arm64 kernel's, with kernel-vz.config merged on top: the VZ device
# model, loop, dm-verity, dm-crypt and the filesystems built in (the initrd
# carries no modules), and no Hyper-V drivers. Module signing, the Azure Linux
# trusted keys and BTF are off, as in hack/linux-port/build-kernel.sh. The
# build fails if any fragment setting did not survive olddefconfig. The kernel
# tree is built on the container's own filesystem (APFS is case-insensitive).
#
# Usage: build-kernel.sh
#   MP_KERNEL_FRAGMENT  config fragment to merge (default: kernel-vz.config)
# Output: $MP_OUT/<timestamp>-<commit>-kernel/{Image,config,build-info.txt,SHA256SUMS}
#   Image is the uncompressed arm64 kernel that VZLinuxBootLoader requires.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"
mp_require_container

dl="$MP_OUT/downloads"
tarball="$dl/CBL-Mariner-Linux-Kernel-$MP_KERNEL_SRC_VERSION.tar.gz"
mkdir -p "$dl"
if ! echo "$MP_KERNEL_SRC_SHA256  $tarball" | shasum -a 256 -c --quiet 2>/dev/null; then
    echo "==> downloading $MP_KERNEL_SRC_URL"
    curl -fsSL -o "$tarball.tmp" "$MP_KERNEL_SRC_URL"
    echo "$MP_KERNEL_SRC_SHA256  $tarball.tmp" | shasum -a 256 -c --quiet
    mv "$tarball.tmp" "$tarball"
fi

frag=${MP_KERNEL_FRAGMENT:-$MP_DIR/kernel-vz.config}
dest="$MP_OUT/$(mp_stamp)-kernel"
mkdir -p "$dest"

echo "==> building kernel $MP_KERNEL_SRC_VERSION in $MP_BUILDER_IMAGE"
# shellcheck disable=SC2016
mp_builder -v "$dl:/dl" -v "$dest:/out" --mount "type=bind,source=$(cd "$(dirname "$frag")" && pwd),target=/frag,readonly" -- '
tarball=/dl/$1
tdnf -q -y install gcc glibc-devel kernel-headers binutils make flex bison bc elfutils-libelf-devel openssl-devel perl diffutils \
    tar gzip cpio rpm kmod findutils gawk sed grep xz >/dev/null

# Packaged Azure Linux arm64 kernel config.
mkdir -p /build/pkg && cd /build/pkg
tdnf -q -y install --downloadonly --downloaddir=/build/pkg kernel >/dev/null
rpm=$(ls kernel-[0-9]*.rpm | head -1)
rpm2cpio "$rpm" | cpio -idm --quiet "./boot/config-*"
cfg=$(ls boot/config-* | head -1)
echo "base config: $rpm $cfg"

mkdir -p /build/linux && cd /build/linux
tar -xzf "$tarball" --strip-components=1
cp "/build/pkg/$cfg" .config

scripts/kconfig/merge_config.sh -m -O . .config /frag/$2 >/dev/null
make -s olddefconfig
bad=""
while IFS= read -r l; do
    case $l in
    CONFIG_*=*) grep -qxF "$l" .config || bad="$bad ${l%%=*}" ;;
    "# CONFIG_"*" is not set") o=${l#\# }; o=${o%% *}; ! grep -q "^$o=" .config || bad="$bad $o" ;;
    esac
done < /frag/$2
[[ -z $bad ]] || { echo "error: $2 settings not applied:$bad" >&2; exit 1; }
grep -qx "# CONFIG_HYPERV is not set" /frag/$2 && hv=$(grep -E "^CONFIG_(HYPERV|HYPERV_[A-Z_]*|PCI_HYPERV[A-Z_]*|HID_HYPERV_MOUSE|FB_HYPERV|DRM_HYPERV)=" .config || true)
[[ -z ${hv:-} ]] || { echo "error: Hyper-V options still set: $hv" >&2; exit 1; }
make -s -j"$(nproc)" Image
kver=$(make -s kernelrelease)
cp arch/arm64/boot/Image /out/Image
cp .config /out/config
{
    echo "kernel: $kver (source $1)"
    echo "base-config: $rpm + $2"
    echo "builder: $(. /etc/os-release && echo "$PRETTY_NAME") $(uname -m)"
    echo "gcc: $(gcc --version | head -1)"
} > /out/build-info.container.txt
'  "$(basename "$tarball")" "$(basename "$frag")"

{
    echo "commit: $(git -C "$MP_ROOT" rev-parse HEAD)"
    echo "host: macOS $(sw_vers -productVersion) $(uname -m), $(container --version)"
    echo "source-sha256: $MP_KERNEL_SRC_SHA256"
    cat "$dest/build-info.container.txt"
} > "$dest/build-info.txt"
rm "$dest/build-info.container.txt"
(cd "$dest" && mp_sha256 Image config > SHA256SUMS)
cat "$dest/build-info.txt" "$dest/SHA256SUMS"
echo "==> $dest"
