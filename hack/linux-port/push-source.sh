#!/usr/bin/env bash
# Replace the remote source copy with this checkout: tracked and untracked
# non-ignored files, plus .git (the Makefile records commit and branch).
# The remote copy is never edited in place; rerun this after local changes.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

cd "$LP_ROOT"
echo "==> pushing $(git rev-parse --short HEAD) ($(git status --porcelain | wc -l | tr -d ' ') local changes) to $LP_SSH_HOST:~/$LP_REMOTE_DIR/src"

{
    printf '.git\0'
    git ls-files -z --cached --others --exclude-standard |
        while IFS= read -r -d '' f; do
            # Skip tracked files deleted in the working tree.
            [[ -e "$f" || -L "$f" ]] && printf '%s\0' "$f"
        done
} | COPYFILE_DISABLE=1 tar --no-xattrs --no-mac-metadata --null -T - -czf - |
    lp_remote '
root=$HOME/$1
mkdir -p "$root"
rm -rf "$root/src.new"
mkdir "$root/src.new"
tar -xzf - -C "$root/src.new" 2> >(grep -v "Ignoring unknown extended header" >&2)
rm -rf "$root/src"
mv "$root/src.new" "$root/src"
' "$LP_REMOTE_DIR"
