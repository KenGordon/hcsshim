#!/usr/bin/env bash
# Build the hcsshim LCOW guest artifacts (`make all`) on the remote Linux host
# from a fresh copy of this checkout, then copy the outputs back to
# $LP_LOCAL_OUT/<timestamp>-<commit>/ with SHA256SUMS and build-info.txt.
#
# Usage: build-initrd.sh [extra make arguments...]
# Requires setup-host.sh to have been run on the host.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"
lp_check_go_version

dl="$LP_LOCAL_OUT/downloads"
base="$dl/$(basename "$LP_ALPINE_URL")"
mkdir -p "$dl"
if [[ ! -f "$base" ]]; then
    echo "==> downloading $LP_ALPINE_URL"
    curl -fsSL -o "$base.tmp" "$LP_ALPINE_URL"
    mv "$base.tmp" "$base"
fi
lp_verify_sha256 "$base" "$LP_ALPINE_SHA256"

echo "==> staging base rootfs on $LP_SSH_HOST"
remote_base_sum=$(lp_remote '
f=$HOME/$1/base/$2
[[ -f $f ]] && sha256sum "$f" | cut -d" " -f1 || true
' "$LP_REMOTE_DIR" "$(basename "$base")")
if [[ "$remote_base_sum" != "$LP_ALPINE_SHA256" ]]; then
    lp_remote 'mkdir -p "$HOME/$1/base" && cat > "$HOME/$1/base/$2"' \
        "$LP_REMOTE_DIR" "$(basename "$base")" < "$base"
fi

"$LP_DIR/push-source.sh"

echo "==> make all on $LP_SSH_HOST"
lp_remote '
root=$HOME/$1 base=$HOME/$1/base/$2
shift 2
export PATH=$root/toolchain/go/bin:$PATH GOTOOLCHAIN=local
cd "$root/src"
make BASE="$base" "$@" all
' "$LP_REMOTE_DIR" "$(basename "$base")" "$@"

cd "$LP_ROOT"
dest="$LP_LOCAL_OUT/$(date -u +%Y%m%dT%H%M%SZ)-$(git rev-parse --short HEAD)"
mkdir -p "$dest"
echo "==> copying outputs to $dest"
lp_remote 'cd "$HOME/$1/src/out" && tar -cf - initrd.img rootfs.tar.gz delta.tar.gz' \
    "$LP_REMOTE_DIR" | tar -xf - -C "$dest"

{
    echo "commit: $(git rev-parse HEAD)"
    echo "branch: $(git rev-parse --abbrev-ref HEAD)"
    echo "local-changes: $(git status --porcelain | wc -l | tr -d ' ')"
    echo "base: $(basename "$base") sha256=$LP_ALPINE_SHA256"
    echo "make-args: $*"
    lp_remote '
echo "host-kernel: $(uname -r)"
echo "go: $("$HOME/$1/toolchain/go/bin/go" version)"
echo "gcc: $(gcc --version | head -1)"
echo "glibc-static: $(rpm -q glibc-static)"
' "$LP_REMOTE_DIR"
} > "$dest/build-info.txt"
(cd "$dest" && lp_sha256 initrd.img rootfs.tar.gz delta.tar.gz > SHA256SUMS)
cat "$dest/build-info.txt" "$dest/SHA256SUMS"
