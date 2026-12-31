#!/usr/bin/env bash
# Build the macOS (Virtualization.framework) guest kernel locally, in an Azure
# Linux 3.0 arm64 container, from the same Azure Linux 3.0 kernel source as the
# Linux port (MP_KERNEL_SRC_*). The starting config is the packaged Azure
# Linux arm64 kernel's. The VZ device model is then built in, because the
# initrd carries no modules:
#   PCI_HOST_GENERIC, VIRTIO_PCI         VZ's virtio devices on an ECAM PCI host
#   VIRTIO_BLK, VIRTIO_NET, VIRTIO_CONSOLE, HW_RANDOM_VIRTIO, VIRTIO_BALLOON
#   VSOCKETS, VIRTIO_VSOCKETS            GCS bridge (AF_VSOCK)
#   FUSE_FS, VIRTIO_FS                   disk shares (D-M2) and directory shares
#   BLK_DEV_LOOP                         virtio-fs files as disks (D-M2)
#   BLK_DEV_DM, DM_VERITY                read-only layers
#   DM_CRYPT, DM_INTEGRITY, CRYPTO_*     encrypted scratch (LUKS2 aes-xts-plain64
#                                        + hmac-sha256, internal/guest/storage/crypt)
#   EXT4_FS, XFS_FS, OVERLAY_FS          layer, scratch and container rootfs
#   BRIDGE, VETH                         in-guest pod networking
#   RTC_DRV_PL031                        VZ's RTC (there is no Hyper-V clock)
#   BINFMT_MISC                          Rosetta for amd64 images (D-M6); also
#                                        lets Apple's vminitd boot this kernel
#                                        (container run -k) for disk-scheme tests
# Module signing, the Azure Linux trusted keys and BTF are turned off, as in
# hack/linux-port/build-kernel.sh. TRUSTED_KEYS and ENCRYPTED_KEYS (modules in
# the packaged config, and no TPM under VZ) are disabled; as modules they would
# limit DM_CRYPT to a module. The kernel tree is built on the container's
# own filesystem (APFS is case-insensitive).
#
# Usage: build-kernel.sh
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

dest="$MP_OUT/$(mp_stamp)-kernel"
mkdir -p "$dest"

echo "==> building kernel $MP_KERNEL_SRC_VERSION in $MP_BUILDER_IMAGE"
# shellcheck disable=SC2016
mp_builder -v "$dl:/dl" -v "$dest:/out" -- '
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

builtin="PCI PCI_HOST_GENERIC VIRTIO VIRTIO_MENU VIRTIO_PCI VIRTIO_BLK VIRTIO_NET VIRTIO_CONSOLE
    HW_RANDOM HW_RANDOM_VIRTIO VIRTIO_BALLOON VSOCKETS VIRTIO_VSOCKETS VIRTIO_VSOCKETS_COMMON
    FUSE_FS VIRTIO_FS BLK_DEV_LOOP MD BLK_DEV_DM DM_VERITY DM_CRYPT DM_INTEGRITY
    CRYPTO_AES CRYPTO_XTS CRYPTO_HMAC CRYPTO_SHA256 CRYPTO_AUTHENC
    CRYPTO_USER_API_HASH CRYPTO_USER_API_SKCIPHER EXT4_FS XFS_FS OVERLAY_FS
    LLC STP BRIDGE VETH RTC_CLASS RTC_DRV_PL031 BINFMT_MISC"
args=()
for o in $builtin; do args+=(--enable "$o"); done
scripts/config --set-str LOCALVERSION "-lcow-vz" "${args[@]}" \
    --disable MODULE_SIG_ALL --set-str MODULE_SIG_KEY "" \
    --disable TRUSTED_KEYS --disable ENCRYPTED_KEYS \
    --set-str SYSTEM_TRUSTED_KEYS "" --set-str SYSTEM_REVOCATION_KEYS "" \
    --disable DEBUG_INFO_BTF --disable DEBUG_INFO_BTF_MODULES \
    --disable DEBUG_INFO_DWARF_TOOLCHAIN_DEFAULT --disable DEBUG_INFO_DWARF4 --disable DEBUG_INFO_DWARF5 \
    --enable DEBUG_INFO_NONE
make -s olddefconfig
missing=""
for o in $builtin; do grep -qx "CONFIG_$o=y" .config || missing="$missing $o"; done
[[ -z $missing ]] || { echo "error: not built in:$missing" >&2; exit 1; }
make -s -j"$(nproc)" Image
kver=$(make -s kernelrelease)
cp arch/arm64/boot/Image /out/Image
cp .config /out/config
{
    echo "kernel: $kver (source $1)"
    echo "base-config: $rpm"
    echo "builder: $(. /etc/os-release && echo "$PRETTY_NAME") $(uname -m)"
    echo "gcc: $(gcc --version | head -1)"
} > /out/build-info.container.txt
' "$(basename "$tarball")"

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
