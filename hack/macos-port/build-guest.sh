#!/usr/bin/env bash
# Build the macOS (Virtualization.framework) guest initrd and rootfs locally.
#
#   1. Cross-compile the Go guest binaries natively on macOS
#      (GOOS=linux GOARCH=arm64, tags "$MP_GO_TAGS").
#   2. In an Azure Linux 3.0 arm64 container:
#      - build (or reuse) the Azure Linux base rootfs with tdnf --installroot,
#        the same way hack/linux-port/remote/make-azl3-base.sh does;
#      - build the C init and vsockexec and assemble delta.tar.gz,
#        initrd.img and rootfs.tar.gz with the repository Makefile, out of
#        tree, using the Go binaries from step 1.
#
# Usage: build-guest.sh [extra make args...]
# Output: $MP_OUT/<timestamp>-<commit>-guest/{initrd.img,rootfs.tar.gz,delta.tar.gz,
#         base-packages.txt,build-info.txt,SHA256SUMS}

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"
mp_require_container

dest="$MP_OUT/$(mp_stamp)-guest"
gobin="$dest/gobin"
mkdir -p "$gobin" "$MP_OUT/base"

echo "==> cross-compiling Go guest binaries (linux/arm64, tags: $MP_GO_TAGS)"
for pkg in cmd/gcs cmd/gcstools cmd/hooks/wait-paths; do
    (cd "$MP_ROOT" && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
        go build -trimpath -tags "$MP_GO_TAGS" -ldflags "-s -w" -o "$gobin/$pkg" "./$pkg")
done

pkg_hash=$(printf '%s\n' $MP_AZL3_PACKAGES | sort | mp_sha256 | cut -c1-12)
base_name=azl3-base-$pkg_hash-aarch64.tar.gz

echo "==> building in $MP_BUILDER_IMAGE"
# shellcheck disable=SC2016
mp_builder -v "$MP_ROOT:/src" -v "$dest:/out" -v "$MP_OUT/base:/base" -- '
base=/base/$1 tags=$2 pkgs=$3
shift 3
tdnf -q -y install gcc glibc-devel glibc-static kernel-headers binutils make git file cpio gzip tar >/dev/null

if [[ ! -f $base || ${MP_REBUILD_BASE:-0} == 1 ]]; then
    echo "==> building Azure Linux 3.0 base ($pkgs)"
    r=/build/base-root
    rm -rf "$r" && mkdir -p "$r"
    # shellcheck disable=SC2086
    tdnf -q -y --installroot="$r" --releasever=3.0 install $pkgs >/build/tdnf.log 2>&1 ||
        { tail -50 /build/tdnf.log >&2; exit 1; }
    rpm --root "$r" -qa --qf "%{NAME}-%{EPOCHNUM}:%{VERSION}-%{RELEASE}.%{ARCH}\n" | sort > "$base.packages.txt"
    # parma-azure remove-unused-files.sh and symlink-busybox.sh, as in
    # hack/linux-port/remote/make-azl3-base.sh.
    shopt -s nullglob
    rm -rf "$r"/etc/dnf/protected.d/systemd.conf "$r"/etc/systemd/* "$r"/usr/bin/*systemd* \
        "$r"/usr/include "$r"/usr/lib/*systemd* "$r"/usr/lib/libpython* "$r"/usr/lib/python3.12 \
        "$r"/usr/share/cracklib "$r"/usr/share/doc "$r"/usr/share/licenses "$r"/usr/share/locale \
        "$r"/usr/share/man "$r"/usr/share/misc "$r"/usr/share/systemd "$r"/usr/share/zoneinfo \
        "$r"/var/lib/rpm "$r"/var/cache/tdnf
    shopt -u nullglob
    bb=$r/usr/sbin/busybox
    [[ -x $bb ]] || bb=$r/usr/bin/busybox
    for tool in $("$bb" --list); do ln -sf /sbin/busybox "$r/usr/bin/$tool"; done
    tar -C "$r" --numeric-owner -czf /build/base.tar.gz \
        --exclude="./dev/*" --exclude="./proc/*" --exclude="./sys/*" \
        --exclude="./run/*" --exclude="./tmp/*" .
    cp /build/base.tar.gz "$base.tmp" && mv "$base.tmp" "$base"
    echo "built $base ($(du -h "$base" | cut -f1), $(wc -l < "$base.packages.txt") packages)"
else
    echo "==> reusing $base"
fi

git config --global --add safe.directory /src
mkdir -p /build/work && cd /build/work
cp -r /out/gobin bin
# -o: use the Go binaries cross-compiled on macOS instead of rebuilding them.
make -s -I /src -f /src/Makefile \
    -o bin/cmd/gcs -o bin/cmd/gcstools -o bin/cmd/hooks/wait-paths \
    BASE="$base" USR_MERGED_ROOTFS=1 GO_BUILD_TAGS="$tags" "$@" all
cp out/initrd.img out/rootfs.tar.gz out/delta.tar.gz /out/
cp "$base.packages.txt" /out/base-packages.txt
{
    echo "builder: $(. /etc/os-release && echo "$PRETTY_NAME") $(uname -m)"
    echo "builder-kernel: $(uname -r)"
    echo "gcc: $(gcc --version | head -1)"
    echo "glibc-static: $(rpm -q glibc-static)"
    echo "base: $(basename "$base") $(sha256sum "$base" | cut -d" " -f1)"
} > /out/build-info.container.txt
' "$base_name" "$MP_GO_TAGS" "$MP_AZL3_PACKAGES" "$@"

rm -rf "$gobin"
{
    echo "commit: $(git -C "$MP_ROOT" rev-parse HEAD)"
    echo "branch: $(git -C "$MP_ROOT" rev-parse --abbrev-ref HEAD)"
    echo "local-changes: $(git -C "$MP_ROOT" status --porcelain | wc -l | tr -d ' ')"
    echo "go: $(go version) (GOOS=linux GOARCH=arm64 CGO_ENABLED=0 tags: $MP_GO_TAGS)"
    echo "host: macOS $(sw_vers -productVersion) $(uname -m), $(container --version)"
    cat "$dest/build-info.container.txt"
} > "$dest/build-info.txt"
rm "$dest/build-info.container.txt"
(cd "$dest" && mp_sha256 initrd.img rootfs.tar.gz delta.tar.gz > SHA256SUMS)
cat "$dest/build-info.txt" "$dest/SHA256SUMS"
echo "==> $dest"
