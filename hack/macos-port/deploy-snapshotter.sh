#!/usr/bin/env bash
# Build cmd/containerd-lcow-snapshotter for darwin and run it as the user, as
# the private containerd's (containerd.sh) "lcow" snapshotter and "lcow-diff"
# differ. Counterpart of hack/linux-port/deploy-snapshotter.sh.
#
# Usage: deploy-snapshotter.sh [start|stop|status]   (default: start)
#   start   build, install, write conf.d/lcow-snapshotter.toml and (re)start
#   stop    stop the snapshotter
#
# Everything lives under $MP_STATE/ctrd: the binary in lcow/bin, the socket
# in run/lcow.sock, the log in lcow/snapshotter.log and snapshots and metadata
# in lcow/root. Restart containerd (containerd.sh stop; containerd.sh start)
# after the first start so it loads the proxy plugins. The fragment also gives
# the transfer service an unpack entry per snapshotter (native with the
# walking differ, lcow with lcow-diff) for linux/arm64 images. Scratch disks
# are formatted with mkfs.ext4 from Homebrew's e2fsprogs (brew install
# e2fsprogs; it is keg-only, so its sbin is put on the snapshotter's PATH).

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

cmd=${1:-start}
base=$MP_STATE/ctrd
dir=$base/lcow
sock=$base/run/lcow.sock
pidfile=$dir/pid

stop() {
    if [[ -f $pidfile ]]; then
        pid=$(cat "$pidfile")
        kill "$pid" 2>/dev/null || true
        for _ in $(seq 50); do kill -0 "$pid" 2>/dev/null || break; sleep 0.1; done
        rm -f "$pidfile"
    fi
}

case "$cmd" in
start)
    echo "==> building containerd-lcow-snapshotter (darwin/arm64)"
    mkdir -p "$dir/bin" "$dir/root" "$base/run" "$base/conf.d"
    (cd "$MP_ROOT/cmd/containerd-lcow-snapshotter" && CGO_ENABLED=0 go build -o "$dir/bin/.tmp" . &&
        mv -f "$dir/bin/.tmp" "$dir/bin/containerd-lcow-snapshotter")
    cat > "$base/conf.d/lcow-snapshotter.toml" <<EOF
[proxy_plugins.lcow]
  type = "snapshot"
  address = "$sock"
[proxy_plugins.lcow-diff]
  type = "diff"
  address = "$sock"
[plugins."io.containerd.service.v1.diff-service"]
  default = ["lcow-diff", "walking"]
[[plugins."io.containerd.transfer.v1.local".unpack_config]]
  platform = "linux/arm64"
  snapshotter = "native"
  differ = "walking"
[[plugins."io.containerd.transfer.v1.local".unpack_config]]
  platform = "linux/arm64"
  snapshotter = "lcow"
  differ = "lcow-diff"
EOF
    e2fs=$(brew --prefix e2fsprogs 2>/dev/null)/sbin
    [[ -x $e2fs/mkfs.ext4 ]] || { echo "error: mkfs.ext4 not found (brew install e2fsprogs)" >&2; exit 1; }
    stop
    rm -f "$sock"
    PATH="$e2fs:/usr/bin:/bin:/usr/sbin:/sbin" nohup "$dir/bin/containerd-lcow-snapshotter" -address "$sock" -root "$dir/root" \
        -containerd-address "$base/run/c.sock" -log-level debug \
        > "$dir/snapshotter.log" 2>&1 < /dev/null &
    echo $! > "$pidfile"
    for _ in $(seq 50); do [[ -S $sock ]] && break; sleep 0.1; done
    [[ -S $sock ]] || { echo "error: snapshotter did not start; tail of log:" >&2; tail -20 "$dir/snapshotter.log" >&2; exit 1; }
    echo "lcow snapshotter running (pid $(cat "$pidfile")), root $dir/root, socket $sock"
    ;;
stop)
    stop
    echo stopped
    ;;
status)
    if [[ -f $pidfile ]] && kill -0 "$(cat "$pidfile")" 2>/dev/null; then
        echo "running pid $(cat "$pidfile") socket $sock"
    else
        echo "not running"
    fi
    ;;
*)
    echo "error: unknown command $cmd" >&2
    exit 1
    ;;
esac
