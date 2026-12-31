# shellcheck shell=bash
# Shared settings for the hack/macos-port scripts. Source this file; do not run it.
#
# Everything is built on this Mac. Go is cross-compiled natively
# (GOOS=linux GOARCH=arm64, CGO_ENABLED=0). The C guest binaries, the Azure
# Linux base rootfs, the initrd and the kernel are built inside Linux
# containers run by Apple's `container` CLI (brew install container;
# container system start). Build trees live on the container's own
# filesystem, not on the case-insensitive APFS host volume. Only the outputs
# are copied back.

set -euo pipefail

MP_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
MP_DIR="$MP_ROOT/hack/macos-port"
# Local output root; out/ is ignored by Git.
MP_OUT=${MP_OUT:-$MP_ROOT/out/macos-port}

# Builder image: Azure Linux 3.0, the distribution the LCOW guest is built from.
MP_BUILDER_IMAGE=${MP_BUILDER_IMAGE:-mcr.microsoft.com/azurelinux/base/core:3.0}
MP_BUILDER_CPUS=${MP_BUILDER_CPUS:-8}
MP_BUILDER_MEM=${MP_BUILDER_MEM:-8192M}

# Go build tags for the macOS guest GCS: the Rego enforcer, as for the other
# LCOW guests, plus the virtio guest device model (D-M8).
MP_GO_TAGS=${MP_GO_TAGS:-rego virtioguest}

# The following pins track hack/linux-port/common.sh; keep them in step.
# Azure Linux 3.0 base packages (parma-azure utilityvm-base-packages.json).
MP_AZL3_PACKAGES="azurelinux-release tzdata busybox cryptsetup xfsprogs e2fsprogs moby-runc cifs-utils keyutils"
# Guest kernel source (Azure Linux 3.0 kernel).
MP_KERNEL_SRC_VERSION=6.6.165.2
MP_KERNEL_SRC_URL=https://github.com/microsoft/CBL-Mariner-Linux-Kernel/archive/refs/tags/rolling-lts/mariner-3/$MP_KERNEL_SRC_VERSION.tar.gz
MP_KERNEL_SRC_SHA256=7c32a18f9e6362ec0f39d46f9bd28a7205831389bf6564a176d47119d7a9cbb6

mp_sha256() { shasum -a 256 "$@"; }

mp_require_container() {
    command -v container >/dev/null || {
        echo "error: Apple container CLI not found (brew install container)" >&2
        exit 1
    }
    container system status >/dev/null 2>&1 || {
        echo "error: container system is not running (container system start)" >&2
        exit 1
    }
}

# mp_builder <container run args...> -- <script> [args...]
# Runs <script> with bash in the builder image.
mp_builder() {
    local args=()
    while [[ $1 != -- ]]; do args+=("$1"); shift; done
    shift
    local script=$1
    shift
    container run --rm -c "$MP_BUILDER_CPUS" -m "$MP_BUILDER_MEM" "${args[@]}" \
        "$MP_BUILDER_IMAGE" bash -euo pipefail -c "$script" _ "$@"
}

mp_stamp() {
    echo "$(date -u +%Y%m%dT%H%M%SZ)-$(git -C "$MP_ROOT" rev-parse --short HEAD)"
}

# OpenVMM (build-openvmm.sh): the Linux port's pinned upstream commit
# (LP_OPENVMM_COMMIT in hack/linux-port/common.sh), plus its patches and ours.
MP_OPENVMM_COMMIT=ea38b80128a452a59406815d2c9ae8f880e263b8

# Private containerd (containerd.sh). Built from source for darwin/arm64 at a
# pinned commit: upstream ships no darwin binaries. Runs as the user.
MP_STATE=${MP_STATE:-$HOME/hcsshim-macos-port}
MP_CONTAINERD_VERSION=2.4.4
MP_CONTAINERD_COMMIT=575b6ec1f834632945ce544c157809932e75af95
# cri-tools darwin/arm64 release archives.
MP_CRITOOLS_VERSION=1.38.0
MP_CRICTL_SHA256=f334f95e83bbdb5d364ae63037f5061d1a69d397393436a16bc83fe341505652
MP_CRITEST_SHA256=0c710c0e742a5873efa5683cacf575b07e8946f99db952314973d604d9be713d
