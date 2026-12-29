#!/usr/bin/env bash
# Build the hcsshim LCOW guest artifacts (`make all`) on the remote Linux host
# from a fresh copy of this checkout, then copy the outputs back to
# $LP_LOCAL_OUT/<timestamp>-<commit>-<base>/ with SHA256SUMS and build-info.txt.
#
# Usage: [LP_BASE=azl3|alpine] [LP_REBUILD_BASE=1] build-initrd.sh [make args...]
# Requires setup-host.sh to have been run on the host.
#
# azl3 (default): Azure Linux 3.0 base built on the host with
#   `tdnf --installroot` from LP_AZL3_PACKAGES; reused until the package list
#   changes or LP_REBUILD_BASE=1. Built with USR_MERGED_ROOTFS=1.
# alpine: pinned Alpine minirootfs, downloaded and verified locally.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"
lp_check_go_version

cd "$LP_ROOT"
# The Rego security-policy enforcer (C-ACI/CCE) is only compiled with `rego`;
# parma-azure builds the UVM the same way. Later make arguments override this.
make_args=(GO_BUILD_TAGS=rego)
case "$LP_BASE" in
azl3)
    pkg_hash=$(printf '%s\n' $LP_AZL3_PACKAGES | sort | lp_sha256 | cut -c1-12)
    base_name=azl3-base-$pkg_hash.tar.gz
    have=$(lp_remote '[[ -f $HOME/$1/base/$2 ]] && echo yes || true' "$LP_REMOTE_DIR" "$base_name")
    if [[ "$have" != yes || "${LP_REBUILD_BASE:-0}" == 1 ]]; then
        echo "==> building Azure Linux 3.0 base on $LP_SSH_HOST"
        # shellcheck disable=SC2086
        lp_remote "$(cat "$LP_DIR/remote/make-azl3-base.sh")" \
            "$LP_REMOTE_DIR" "$base_name" $LP_AZL3_PACKAGES
    else
        echo "==> reusing $base_name on $LP_SSH_HOST"
    fi
    make_args+=(USR_MERGED_ROOTFS=1)
    ;;
alpine)
    dl="$LP_LOCAL_OUT/downloads"
    local_base="$dl/$(basename "$LP_ALPINE_URL")"
    base_name=$(basename "$local_base")
    mkdir -p "$dl"
    if [[ ! -f "$local_base" ]]; then
        echo "==> downloading $LP_ALPINE_URL"
        curl -fsSL -o "$local_base.tmp" "$LP_ALPINE_URL"
        mv "$local_base.tmp" "$local_base"
    fi
    lp_verify_sha256 "$local_base" "$LP_ALPINE_SHA256"
    remote_sum=$(lp_remote '
f=$HOME/$1/base/$2
[[ -f $f ]] && sha256sum "$f" | cut -d" " -f1 || true
' "$LP_REMOTE_DIR" "$base_name")
    if [[ "$remote_sum" != "$LP_ALPINE_SHA256" ]]; then
        echo "==> staging $base_name on $LP_SSH_HOST"
        lp_remote 'mkdir -p "$HOME/$1/base" && cat > "$HOME/$1/base/$2"' \
            "$LP_REMOTE_DIR" "$base_name" < "$local_base"
    fi
    ;;
*)
    echo "error: LP_BASE must be azl3 or alpine, not '$LP_BASE'" >&2
    exit 1
    ;;
esac
make_args+=("$@")

"$LP_DIR/push-source.sh"

echo "==> make all on $LP_SSH_HOST (${make_args[*]})"
lp_remote '
root=$HOME/$1 base=$HOME/$1/base/$2
shift 2
export PATH=$root/toolchain/go/bin:$PATH GOTOOLCHAIN=local
cd "$root/src"
make BASE="$base" "$@" all
' "$LP_REMOTE_DIR" "$base_name" "${make_args[@]}"

dest="$LP_LOCAL_OUT/$(date -u +%Y%m%dT%H%M%SZ)-$(git rev-parse --short HEAD)-$LP_BASE"
mkdir -p "$dest"
echo "==> copying outputs to $dest"
lp_remote 'cd "$HOME/$1/src/out" && tar -cf - initrd.img rootfs.tar.gz delta.tar.gz' \
    "$LP_REMOTE_DIR" | tar -xf - -C "$dest"
if [[ "$LP_BASE" == azl3 ]]; then
    lp_remote 'cat "$HOME/$1/base/$2.packages.txt"' "$LP_REMOTE_DIR" "$base_name" \
        > "$dest/base-packages.txt"
fi

{
    echo "commit: $(git rev-parse HEAD)"
    echo "branch: $(git rev-parse --abbrev-ref HEAD)"
    echo "local-changes: $(git status --porcelain | wc -l | tr -d ' ')"
    echo "base: $LP_BASE $base_name"
    lp_remote 'echo "base-sha256: $(sha256sum "$HOME/$1/base/$2" | cut -d" " -f1)"' \
        "$LP_REMOTE_DIR" "$base_name"
    echo "make-args: ${make_args[*]}"
    lp_remote '
echo "host-kernel: $(uname -r)"
echo "go: $("$HOME/$1/toolchain/go/bin/go" version)"
echo "gcc: $(gcc --version | head -1)"
echo "glibc-static: $(rpm -q glibc-static)"
' "$LP_REMOTE_DIR"
} > "$dest/build-info.txt"
(cd "$dest" && lp_sha256 initrd.img rootfs.tar.gz delta.tar.gz > SHA256SUMS)
cat "$dest/build-info.txt" "$dest/SHA256SUMS"
