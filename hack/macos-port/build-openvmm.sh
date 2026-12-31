#!/usr/bin/env bash
# Build OpenVMM for macOS (Hypervisor.framework) from the pinned upstream commit
# (MP_OPENVMM_COMMIT, the Linux port's), the Linux port's patches (hack/linux-port/openvmm-patches)
# and the macOS ones (openvmm-patches/), in a worktree of a local clone. The
# binary is left at $MP_STATE/openvmm-src/target/release/openvmm, which
# deploy-shim.sh uses by default; deploy-shim.sh signs it.
#
# Usage: build-openvmm.sh
#   MP_OPENVMM_SRC  local git clone of github.com/microsoft/openvmm
#                   (default: ../../ext/openvmm from the repository)
# Needs Rust (rustup) and Xcode command-line tools.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

src=${MP_OPENVMM_SRC:-$MP_ROOT/../../ext/openvmm}
wt=$MP_STATE/openvmm-src
patches=("$MP_ROOT"/hack/linux-port/openvmm-patches/*.patch "$MP_DIR"/openvmm-patches/*.patch)

git -C "$src" cat-file -e "$MP_OPENVMM_COMMIT^{commit}" ||
    { echo "error: $src lacks $MP_OPENVMM_COMMIT (git -C $src fetch)" >&2; exit 1; }

echo "==> openvmm $MP_OPENVMM_COMMIT plus ${#patches[@]} patch(es) in $wt"
if [[ ! -d $wt/.git && ! -f $wt/.git ]]; then
    git -C "$src" worktree add -q --detach "$wt" "$MP_OPENVMM_COMMIT"
else
    # target/ is untracked and kept, so rebuilds are incremental.
    git -C "$wt" checkout -q --detach -f "$MP_OPENVMM_COMMIT"
    git -C "$wt" clean -q -fd
fi
git -C "$wt" apply -p1 "${patches[@]}"

echo "==> building (this takes a while the first time)"
cd "$wt"
cargo xflowey restore-packages
cargo build --release -p openvmm
echo "==> $wt/target/release/openvmm"
