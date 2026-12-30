#!/usr/bin/env bash
# Build the guest kernel on the remote host from the public Azure Linux 3.0
# kernel source (LP_KERNEL_SRC_*), starting from the packaged kernel's config
# that fetch-kernel.sh staged, with the drivers LCOW needs built in. The
# initrd carries no modules, and the packaged kernel has these as modules:
#   9p over fd (NET_9P, NET_9P_FD, 9P_FS)  host directory shares (Plan9)
#   BRIDGE (STP, LLC)                      bridges inside containers
# Module signing, the Azure Linux trusted keys and BTF are turned off (they
# need Azure Linux build inputs), and only the bzImage is built.
#
# Usage: build-kernel.sh   (after fetch-kernel.sh)
# Output: ~/$LP_REMOTE_DIR/kernel/vmlinuz-<version>-lcow and its config;
# kernel/vmlinuz (LP_GUEST_KERNEL's default) is pointed at it. Run
# fetch-kernel.sh again to go back to the packaged kernel.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

lp_remote '
root=$HOME/$1 ver=$2 url=$3 sum=$4
shift 4
pkgs="$*"
missing=$(for p in $pkgs; do rpm -q "$p" >/dev/null 2>&1 || echo "$p"; done)
[[ -z $missing ]] || sudo tdnf -q -y install $missing >/dev/null
cfg=$(ls "$root"/kernel/config-"$ver"-* 2>/dev/null | grep -v -- -lcow | head -1)
[[ -n $cfg ]] || { echo "error: no packaged config for $ver in $root/kernel; run fetch-kernel.sh" >&2; exit 1; }
src=$root/kernel-src
tarball=$src/CBL-Mariner-Linux-Kernel-$ver.tar.gz
mkdir -p "$src"
if ! echo "$sum  $tarball" | sha256sum -c --quiet 2>/dev/null; then
    curl -fsSL -o "$tarball.tmp" "$url"
    echo "$sum  $tarball.tmp" | sha256sum -c --quiet
    mv "$tarball.tmp" "$tarball"
fi
tree=$src/linux-$ver
if [[ ! -f $tree/Makefile ]]; then
    rm -rf "$tree" && mkdir -p "$tree"
    tar -xzf "$tarball" -C "$tree" --strip-components=1
fi
cd "$tree"
cp "$cfg" .config
scripts/config --set-str LOCALVERSION "-lcow" \
    --enable NETFS_SUPPORT --enable NET_9P --enable NET_9P_FD --enable 9P_FS --enable 9P_FS_POSIX_ACL \
    --enable LLC --enable STP --enable BRIDGE \
    --disable MODULE_SIG_ALL --set-str MODULE_SIG_KEY "" \
    --set-str SYSTEM_TRUSTED_KEYS "" --set-str SYSTEM_REVOCATION_KEYS "" \
    --disable DEBUG_INFO_BTF --disable DEBUG_INFO_BTF_MODULES \
    --disable DEBUG_INFO_DWARF_TOOLCHAIN_DEFAULT --disable DEBUG_INFO_DWARF4 --disable DEBUG_INFO_DWARF5 \
    --enable DEBUG_INFO_NONE
make -s olddefconfig
for o in NET_9P NET_9P_FD 9P_FS BRIDGE; do
    grep -qx "CONFIG_$o=y" .config || { echo "error: CONFIG_$o is not built in" >&2; exit 1; }
done
make -s -j"$(nproc)" bzImage
kver=$(make -s kernelrelease)
install -m 0644 arch/x86/boot/bzImage "$root/kernel/vmlinuz-$kver"
install -m 0644 .config "$root/kernel/config-$kver"
ln -sfn "vmlinuz-$kver" "$root/kernel/vmlinuz"
echo "built $root/kernel/vmlinuz-$kver"
sha256sum "$root/kernel/vmlinuz-$kver"
' "$LP_REMOTE_DIR" "$LP_KERNEL_SRC_VERSION" "$LP_KERNEL_SRC_URL" "$LP_KERNEL_SRC_SHA256" $LP_KERNEL_BUILD_PACKAGES
