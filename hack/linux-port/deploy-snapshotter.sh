#!/usr/bin/env bash
# Build cmd/containerd-lcow-snapshotter for Linux and run it on the remote
# host as containerd's "lcow" snapshotter and "lcow-diff" differ (PLAN.md
# M5.5).
#
# Usage: deploy-snapshotter.sh [start|stop|status]   (default: start)
#   start   build, install, write ctrd/conf.d/lcow-snapshotter.toml and
#           (re)start the daemon as root
#   stop    stop the daemon
#
# Everything lives under ~/$LP_REMOTE_DIR/ctrd: the binary in lcow/bin,
# snapshots and metadata in lcow/root, the socket in run/lcow.sock and the
# log in lcow/snapshotter.log. Restart containerd (containerd.sh stop;
# containerd.sh start) after the first start so it loads the proxy plugins.
# The fragment also gives the transfer service, which pulls CRI images
# from containerd 2.4, an unpack entry per snapshotter (overlayfs with the
# walking differ, lcow with lcow-diff).
# deploy-shim.sh points the lcow handlers at this snapshotter.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

cmd=${1:-start}

prologue='
base=$HOME/$1/ctrd
dir=$base/lcow
sock=$base/run/lcow.sock
pidfile=$dir/pid
stop() {
    if [[ -f $pidfile ]]; then
        pid=$(cat "$pidfile")
        sudo -n kill "$pid" 2>/dev/null || true
        for _ in $(seq 50); do sudo -n kill -0 "$pid" 2>/dev/null || break; sleep 0.1; done
        rm -f "$pidfile"
    fi
}
'

case "$cmd" in
start)
    echo "==> building containerd-lcow-snapshotter (linux/amd64)"
    mkdir -p "$LP_LOCAL_OUT/bin"
    (cd "$LP_ROOT/cmd/containerd-lcow-snapshotter" && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build \
        -o "$LP_LOCAL_OUT/bin/containerd-lcow-snapshotter" .)
    lp_remote "$prologue"'
mkdir -p "$dir/bin" "$dir/root" "$base/run" "$base/conf.d"
cat > "$dir/bin/.tmp"; chmod 0755 "$dir/bin/.tmp"; mv -f "$dir/bin/.tmp" "$dir/bin/containerd-lcow-snapshotter"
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
  platform = "linux/amd64"
  snapshotter = "overlayfs"
  differ = "walking"
[[plugins."io.containerd.transfer.v1.local".unpack_config]]
  platform = "linux/amd64"
  snapshotter = "lcow"
  differ = "lcow-diff"
EOF
stop
sudo -n env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin setsid "$dir/bin/containerd-lcow-snapshotter" \
    -address "$sock" -root "$dir/root" -containerd-address "$base/run/c.sock" -log-level debug \
    > "$dir/snapshotter.log" 2>&1 < /dev/null &
for _ in $(seq 50); do [[ -S $sock ]] && break; sleep 0.1; done
[[ -S $sock ]] || { echo "error: snapshotter did not start; tail of log:" >&2; tail -20 "$dir/snapshotter.log" >&2; exit 1; }
pgrep -f "^$dir/bin/containerd-lcow-snapshotter " | head -1 > "$pidfile"
echo "lcow snapshotter running (pid $(cat "$pidfile")), socket $sock"
' "$LP_REMOTE_DIR" < "$LP_LOCAL_OUT/bin/containerd-lcow-snapshotter"
    ;;
stop)
    lp_remote "$prologue"'stop; echo stopped' "$LP_REMOTE_DIR"
    ;;
status)
    lp_remote "$prologue"'
if [[ -f $pidfile ]] && sudo -n kill -0 "$(cat "$pidfile")" 2>/dev/null; then
    echo "running pid $(cat "$pidfile") socket $sock"
else
    echo "not running"
fi' "$LP_REMOTE_DIR"
    ;;
*)
    echo "error: unknown command $cmd" >&2
    exit 1
    ;;
esac
