# shellcheck shell=bash
# Shared settings for the hack/linux-port scripts. Source this file; do not run it.
#
# All work on the remote Linux host is driven from this machine over SSH. The
# remote host is disposable: it holds only copies of files from this checkout,
# downloaded toolchains and build outputs, and can be recreated at any time.

set -euo pipefail

LP_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
LP_DIR="$LP_ROOT/hack/linux-port"

# Local, uncommitted settings (SSH config path etc.). See env.template.sh.
if [[ -f "$LP_DIR/env.sh" ]]; then
    # shellcheck source=/dev/null
    source "$LP_DIR/env.sh"
fi

: "${LP_SSH_CONFIG:?set LP_SSH_CONFIG in hack/linux-port/env.sh (see env.template.sh)}"
LP_SSH_HOST=${LP_SSH_HOST:-uvmtester}
# Relative to the remote user's home directory.
LP_REMOTE_DIR=${LP_REMOTE_DIR:-hcsshim-linux-port}
# Local output root; out/ is ignored by Git.
LP_LOCAL_OUT=${LP_LOCAL_OUT:-$LP_ROOT/out/linux-port}

# Pinned inputs. GO_VERSION must equal the `go` directive in go.mod.
LP_GO_VERSION=1.26.8
LP_GO_SHA256=d0f743b33e8d8945e6b1f432edd15785c70507121d6e2a723b21285eddf8b57b

# Guest base rootfs for `make all`: azl3 (default) or alpine.
LP_BASE=${LP_BASE:-azl3}
# Azure Linux 3.0 packages for the base. Mirrors parma-azure's
# internal/linux/azurelinux-build-config/packagelists/utilityvm-base-packages.json.
# Guest tools: runc (moby-runc), mkfs.ext4/mkfs.xfs, cryptsetup, udhcpc and
# /bin/sh (busybox), mount.cifs (cifs-utils), keyctl (keyutils).
LP_AZL3_PACKAGES="azurelinux-release tzdata busybox cryptsetup xfsprogs e2fsprogs moby-runc cifs-utils keyutils"
# Alpine minirootfs base (boot/GCS smoke testing only; no runc).
LP_ALPINE_URL=https://dl-cdn.alpinelinux.org/alpine/v3.25/releases/x86_64/alpine-minirootfs-3.25.1-x86_64.tar.gz
LP_ALPINE_SHA256=b1382140c8e6c1b83d2aa7a1e2f1ea96d049110e9e75f79ea64af63ec0fa5a53

# OpenVMM for boot tests: the same pinned musl build uvmtester accepted
# (upstream ea38b80128a452a59406815d2c9ae8f880e263b8, CI run 50183106270,
# artifact x64-linux-musl-openvmm). Set LP_OPENVMM in env.sh to a local copy.
LP_OPENVMM_SHA256=46b7dc65979fa67e8c38b491b8664fa83e5bb9b68f823ac01b4da4a1f33ed2c2
# build-openvmm.sh builds this commit plus openvmm-patches/ on the host.
LP_OPENVMM_COMMIT=ea38b80128a452a59406815d2c9ae8f880e263b8

# containerd integration (containerd.sh). Upstream static release builds.
LP_CONTAINERD_23=2.3.9
LP_CONTAINERD_23_SHA256=f4bf30757586f83e8b8e5adb2cf1a2d4b0056108b3fa88308a324a52da1469b6
LP_CONTAINERD_24=2.4.4
LP_CONTAINERD_24_SHA256=5524fcfb7c16530df6f1301a721dad58755c1bde9101a636bfa2faaab4ecc7cc
# The containerd selected by LP_CONTAINERD (2.3, the default, or 2.4).
case "${LP_CONTAINERD:-2.3}" in
2.3) LP_CONTAINERD_VER=$LP_CONTAINERD_23 LP_CONTAINERD_SHA256=$LP_CONTAINERD_23_SHA256 ;;
2.4) LP_CONTAINERD_VER=$LP_CONTAINERD_24 LP_CONTAINERD_SHA256=$LP_CONTAINERD_24_SHA256 ;;
*) echo "error: LP_CONTAINERD must be 2.3 or 2.4" >&2; exit 1 ;;
esac
LP_RUNC_VERSION=1.6.1
LP_RUNC_SHA256=6365b6142b042ad76e8bee7e9d2e55713f6ff67e7a764590257fc70b1a63fac8
LP_CRITOOLS_VERSION=1.38.0
LP_CRICTL_SHA256=0c88573bc61e6af0093ccd65297532d22955456a4cdd953454e32eb0c6be40a9
LP_CRITEST_SHA256=eaf9784311d60b94262ece661de47d9c1c4ed02e43a06cea831c994f4199d28c
LP_CNI_VERSION=1.10.0
LP_CNI_SHA256=ce8603d6a1bd448efba5bd6dc44f38dce349f821aa57e1bb354b52628ebf1853
# Guest kernel on the remote host. Default: the Azure Linux 3.0 `kernel`
# bzImage staged by fetch-kernel.sh (relative paths are under the remote
# working directory). kernel-uvm (/usr/share/cloud-hypervisor/vmlinux.bin)
# boots but lacks Hyper-V vsock/storage drivers.
LP_GUEST_KERNEL=${LP_GUEST_KERNEL:-kernel/vmlinuz}

# Source for build-kernel.sh: the public Azure Linux 3.0 kernel tree, same
# version as the packaged kernel fetch-kernel.sh stages (its config is the
# starting point).
LP_KERNEL_SRC_VERSION=6.6.165.2
LP_KERNEL_SRC_URL=https://github.com/microsoft/CBL-Mariner-Linux-Kernel/archive/refs/tags/rolling-lts/mariner-3/$LP_KERNEL_SRC_VERSION.tar.gz
LP_KERNEL_SRC_SHA256=7c32a18f9e6362ec0f39d46f9bd28a7205831389bf6564a176d47119d7a9cbb6
LP_KERNEL_BUILD_PACKAGES="flex bison bc elfutils-libelf-devel openssl-devel perl diffutils"

# Azure Linux 3 packages on the build host needed to run `make all`.
LP_PACKAGES="gcc binutils glibc-devel glibc-static kernel-headers make git file tar gzip cpio"

if [[ ! -r "$LP_SSH_CONFIG" ]]; then
    echo "error: SSH config not readable: $LP_SSH_CONFIG" >&2
    exit 1
fi

lp_ssh() {
    ssh -F "$LP_SSH_CONFIG" "$LP_SSH_HOST" "$@"
}

# Run a bash script on the remote host. Arguments after the script are passed
# as positional parameters. stdin is forwarded to the remote script.
lp_remote() {
    local script=$1
    shift
    local quoted="" a
    for a in "$@"; do
        quoted+=" $(printf '%q' "$a")"
    done
    lp_ssh "bash --noprofile --norc -c $(printf '%q' "set -euo pipefail
$script") lp-remote$quoted"
}

lp_sha256() {
    if command -v sha256sum >/dev/null; then
        sha256sum "$@"
    else
        shasum -a 256 "$@"
    fi
}

# lp_verify_sha256 FILE EXPECTED
lp_verify_sha256() {
    local got
    got=$(lp_sha256 "$1" | cut -d' ' -f1)
    if [[ "$got" != "$2" ]]; then
        echo "error: $1: sha256 $got, expected $2" >&2
        return 1
    fi
}

lp_check_go_version() {
    local want
    want=$(awk '$1 == "go" { print $2; exit }' "$LP_ROOT/go.mod")
    if [[ "$want" != "$LP_GO_VERSION" ]]; then
        echo "error: go.mod requires go $want but LP_GO_VERSION is $LP_GO_VERSION; update common.sh" >&2
        exit 1
    fi
}
