#!/usr/bin/env bash
# Prepare the disposable Linux host to build hcsshim guest artifacts.
#
# This is the only linux-port script that changes the remote system: it
# installs Azure Linux packages with tdnf (sudo) and downloads a pinned Go
# toolchain into the remote working directory. Safe to rerun.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"
lp_check_go_version

echo "==> installing packages on $LP_SSH_HOST: $LP_PACKAGES"
# shellcheck disable=SC2086
lp_remote 'sudo tdnf install -y --quiet "$@" >/dev/null && rpm -q "$@"' $LP_PACKAGES

echo "==> installing Go $LP_GO_VERSION under ~/$LP_REMOTE_DIR/toolchain"
lp_remote '
root=$HOME/$1 version=$2 sum=$3
dest=$root/toolchain/go
if [[ -x $dest/bin/go ]] && [[ "$("$dest/bin/go" env GOVERSION)" == "go$version" ]]; then
    echo "already present: $("$dest/bin/go" version)"
    exit 0
fi
mkdir -p "$root/toolchain"
tmp=$(mktemp -d "$root/toolchain/.go.XXXXXX")
trap "rm -rf \"$tmp\"" EXIT
curl -fsSL -o "$tmp/go.tgz" "https://go.dev/dl/go$version.linux-amd64.tar.gz"
echo "$sum  $tmp/go.tgz" | sha256sum -c --quiet
tar -xzf "$tmp/go.tgz" -C "$tmp"
rm -rf "$dest"
mv "$tmp/go" "$dest"
"$dest/bin/go" version
' "$LP_REMOTE_DIR" "$LP_GO_VERSION" "$LP_GO_SHA256"
