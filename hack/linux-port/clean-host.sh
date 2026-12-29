#!/usr/bin/env bash
# Remove everything the linux-port scripts created under the remote working
# directory. With --caches, also remove the remote user's Go build and module
# caches. Installed packages are left; recreate the VM to remove those.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

caches=0
[[ "${1:-}" == "--caches" ]] && caches=1

lp_remote '
rm -rf "$HOME/$1"
if [[ $2 == 1 ]]; then
    chmod -R u+w "$HOME/go/pkg/mod" 2>/dev/null || true
    rm -rf "$HOME/.cache/go-build" "$HOME/go/pkg/mod"
fi
echo "removed ~/$1"
' "$LP_REMOTE_DIR" "$caches"
