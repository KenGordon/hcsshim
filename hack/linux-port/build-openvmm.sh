#!/usr/bin/env bash
# Build OpenVMM on the remote MSHV host from the pinned upstream commit plus
# the port's patches in openvmm-patches/, for features the VM service lacks
# (see openvmm-gaps.md). The binary is left at
# ~/$LP_REMOTE_DIR/openvmm-src/src/target/release/openvmm; use it with
# LP_OPENVMM_REMOTE=openvmm-src/src/target/release/openvmm.
#
# Usage: build-openvmm.sh
#
# Environment:
#   LP_OPENVMM_SRC    local git clone of github.com/microsoft/openvmm (required)
#
# Rust (the version openvmm's Cargo.toml asks for) is installed with rustup
# under ~/$LP_REMOTE_DIR/toolchain. The build needs openssl-devel, perl,
# cmake and clang from the distribution; they are installed with tdnf.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

: "${LP_OPENVMM_SRC:?set LP_OPENVMM_SRC to a local clone of microsoft/openvmm}"
patches=("$LP_ROOT"/hack/linux-port/openvmm-patches/*.patch)

echo "==> sending openvmm $LP_OPENVMM_COMMIT plus ${#patches[@]} patch(es) to $LP_SSH_HOST"
git -C "$LP_OPENVMM_SRC" archive --format=tar "$LP_OPENVMM_COMMIT" | gzip -1 |
    lp_remote '
d=$HOME/$1/openvmm-src
mkdir -p "$d"
rm -rf "$d/src.new" && mkdir "$d/src.new" && tar -xzf - -C "$d/src.new"
# Keep target/ so rebuilds are incremental.
if [[ -d $d/src/target ]]; then mv "$d/src/target" "$d/src.new/target"; fi
rm -rf "$d/src" && mv "$d/src.new" "$d/src"
' "$LP_REMOTE_DIR"
cat "${patches[@]}" | lp_remote 'cd "$HOME/$1/openvmm-src/src" && git apply -p1' "$LP_REMOTE_DIR"

echo "==> building (this takes a while the first time)"
lp_remote '
rust=$(sed -n "s/^rust-version = \"\(.*\)\"/\1/p" "$HOME/$1/openvmm-src/src/Cargo.toml")
sudo -n tdnf install -y -q openssl-devel pkg-config perl cmake clang > /dev/null
export RUSTUP_HOME=$HOME/$1/toolchain/rustup CARGO_HOME=$HOME/$1/toolchain/cargo
export PATH=$CARGO_HOME/bin:/usr/bin:/bin:/usr/sbin:/sbin
if [[ ! -x $CARGO_HOME/bin/rustup ]]; then
    curl -fsSL --proto "=https" --tlsv1.2 https://sh.rustup.rs -o /tmp/rustup-init.sh
    sh /tmp/rustup-init.sh -y --no-modify-path --profile minimal --default-toolchain "$rust"
fi
rustup toolchain install --profile minimal "$rust"
cd "$HOME/$1/openvmm-src/src"
cargo +"$rust" xflowey restore-packages
cargo +"$rust" build --release -p openvmm
sha256sum target/release/openvmm
' "$LP_REMOTE_DIR"
echo "==> built; boot with LP_OPENVMM_REMOTE=openvmm-src/src/target/release/openvmm"
