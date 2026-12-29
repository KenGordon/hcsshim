# Run on the remote host by build-initrd.sh (sent over SSH, not copied).
# Build an Azure Linux 3.0 base rootfs tarball from Azure Linux 3.0 RPMs
# with `tdnf --installroot`, inside the linux-port working directory. The
# host's own packages and configuration are not changed.
#
# This approximates parma-azure's utilityvm-base image config
# (internal/linux/azurelinux-build-config/utilityvm-base.json) without the
# Azure Linux image toolkit: same package list, then the same post-install
# steps (remove-unused-files.sh, symlink-busybox.sh).
#
# Positional parameters: <remote dir> <output name> <packages...>

root=$HOME/$1 name=$2
shift 2

out=$root/base/$name
mkdir -p "$root/base"
work=$(mktemp -d "$root/base/.azl3.XXXXXX")
trap 'sudo rm -rf "$work"' EXIT
r=$work/root
mkdir "$r"

sudo tdnf -q -y --installroot="$r" --releasever=3.0 install "$@" >"$work/tdnf.log" 2>&1 ||
    { tail -50 "$work/tdnf.log" >&2; exit 1; }

# Record the package set before the RPM database is removed below.
sudo rpm --root "$r" -qa --qf '%{NAME}-%{EPOCHNUM}:%{VERSION}-%{RELEASE}.%{ARCH}\n' |
    sort > "$work/packages.txt"

# parma-azure postinstallscripts/remove-unused-files.sh (paths under $r),
# plus the tdnf cache that an installroot leaves behind.
sudo bash -c '
r=$1
shopt -s nullglob
rm -rf \
    "$r"/etc/dnf/protected.d/systemd.conf \
    "$r"/etc/systemd/* \
    "$r"/usr/bin/*systemd* \
    "$r"/usr/include \
    "$r"/usr/lib/*systemd* \
    "$r"/usr/lib/libpython* \
    "$r"/usr/lib/python3.12 \
    "$r"/usr/share/cracklib \
    "$r"/usr/share/doc \
    "$r"/usr/share/licenses \
    "$r"/usr/share/locale \
    "$r"/usr/share/man \
    "$r"/usr/share/misc \
    "$r"/usr/share/systemd \
    "$r"/usr/share/zoneinfo \
    "$r"/var/lib/rpm \
    "$r"/var/cache/tdnf
' _ "$r"

# parma-azure postinstallscripts/symlink-busybox.sh: link every applet into
# /usr/bin, replacing existing files of the same name. Run busybox from the
# image (static) on the host; Azure Linux is usr-merged so /sbin is usr/sbin.
bb=$r/usr/sbin/busybox
[[ -x $bb ]] || bb=$r/usr/bin/busybox
for tool in $("$bb" --list); do
    sudo ln -sf /sbin/busybox "$r/usr/bin/$tool"
done

# Mount points stay empty: the guest init mounts them.
sudo tar -C "$r" --numeric-owner -czf "$work/base.tar.gz" \
    --exclude='./dev/*' --exclude='./proc/*' --exclude='./sys/*' \
    --exclude='./run/*' --exclude='./tmp/*' \
    .
sudo chown "$(id -u):$(id -g)" "$work/base.tar.gz"
mv "$work/base.tar.gz" "$out"
mv "$work/packages.txt" "$out.packages.txt"
echo "built $out ($(du -h "$out" | cut -f1), $(wc -l < "$out.packages.txt") packages)"
