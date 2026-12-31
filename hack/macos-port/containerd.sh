#!/usr/bin/env bash
# Run a private, pinned upstream containerd on this Mac, as the user (MAC0).
#
# Usage: containerd.sh fetch|start|stop|status|pull|ctr|crictl|critest [args...]
#   fetch    build containerd and ctr for darwin/arm64 from the pinned commit
#            (MP_CONTAINERD_COMMIT) plus containerd-patches/, and download
#            crictl/critest (sha256 verified) into $MP_STATE/ctrd
#   start    write a private config and start containerd in the background;
#            idempotent
#   stop     stop it and remove its sockets (data under root/ is kept)
#   status   show version, pid and socket
#   pull <ref> [snapshotter]  pull a linux/arm64 image into the k8s.io
#            namespace for CRI (default snapshotter: MP_SNAPSHOTTER or native).
#            containerd 2.4's CRI pulls always use the host platform (darwin)
#            and ignore runtime_platforms' platform, so Linux images must be
#            pulled this way (see PLAN.md, MAC0 findings)
#   ctr/crictl/critest  run the client against the private socket
#
# Everything lives under $MP_STATE/ctrd (default ~/hcsshim-macos-port/ctrd):
# binaries, config, root, state, sockets and logs. It never touches a system
# containerd. Runtime handlers and proxy plugins are added by later steps as
# fragments in conf.d/.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

cmd=${1:-}
[[ -n "$cmd" ]] || { sed -n '2,24p' "$0" | sed 's/^# \{0,1\}//'; exit 1; }
shift

base=$MP_STATE/ctrd
bin=$base/bin
sock=$base/run/c.sock

case "$cmd" in
fetch)
    mkdir -p "$base/src" "$bin" "$base/dist"
    src=$base/src/containerd
    if [[ "$(git -C "$src" rev-parse HEAD 2>/dev/null)" != "$MP_CONTAINERD_COMMIT" ]]; then
        rm -rf "$src"
        git clone -q --branch "v$MP_CONTAINERD_VERSION" --depth 1 https://github.com/containerd/containerd "$src"
        [[ "$(git -C "$src" rev-parse HEAD)" == "$MP_CONTAINERD_COMMIT" ]] ||
            { echo "error: v$MP_CONTAINERD_VERSION is not $MP_CONTAINERD_COMMIT" >&2; exit 1; }
    fi
    # The pinned release plus containerd-patches/ (proposed upstream).
    git -C "$src" checkout -q -- .
    for p in "$MP_DIR"/containerd-patches/*.patch; do
        git -C "$src" apply "$p"
    done
    ldflags="-s -w -X github.com/containerd/containerd/v2/version.Version=v$MP_CONTAINERD_VERSION -X github.com/containerd/containerd/v2/version.Revision=$MP_CONTAINERD_COMMIT"
    (cd "$src" && CGO_ENABLED=0 go build -trimpath -ldflags "$ldflags" -o "$bin/containerd" ./cmd/containerd &&
        CGO_ENABLED=0 go build -trimpath -ldflags "$ldflags" -o "$bin/ctr" ./cmd/ctr)
    get() { # name sha256
        local f=$base/dist/$1-v$MP_CRITOOLS_VERSION-darwin-arm64.tar.gz
        if ! echo "$2  $f" | shasum -a 256 -c --status 2>/dev/null; then
            curl -fsSL --retry 3 -o "$f.tmp" \
                "https://github.com/kubernetes-sigs/cri-tools/releases/download/v$MP_CRITOOLS_VERSION/$(basename "$f")"
            echo "$2  $f.tmp" | shasum -a 256 -c --status || { echo "error: sha256 mismatch for $1" >&2; exit 1; }
            mv "$f.tmp" "$f"
        fi
        tar -xzf "$f" -C "$bin"
    }
    get crictl "$MP_CRICTL_SHA256"
    get critest "$MP_CRITEST_SHA256"
    "$bin/containerd" --version
    "$bin/crictl" --version
    ;;
start)
    [[ -x $bin/containerd ]] || { echo "error: run containerd.sh fetch first" >&2; exit 1; }
    mkdir -p "$base/run" "$base/root" "$base/state" "$base/opt" "$base/conf.d"
    if [[ -f $base/run/pid ]] && kill -0 "$(cat "$base/run/pid")" 2>/dev/null; then
        echo "containerd already running (pid $(cat "$base/run/pid"))"
        exit 0
    fi
    # darwin defaults expect an erofs snapshotter and differ, which need
    # mkfs.erofs. Until the lcow snapshotter is deployed (MAC6) images are
    # unpacked with native/walking; deploy-snapshotter.sh overrides this in
    # conf.d.
    cat > "$base/config.toml" <<EOF
version = 3
root = "$base/root"
state = "$base/state"
imports = ["$base/conf.d/*.toml"]
disabled_plugins = ["io.containerd.nri.v1.nri"]

[grpc]
  address = "$sock"
  uid = $(id -u)
  gid = $(id -g)
[ttrpc]
  address = "$sock.ttrpc"
  uid = $(id -u)
  gid = $(id -g)
[debug]
  level = "debug"

[plugins."io.containerd.internal.v1.opt"]
  path = "$base/opt"
[plugins."io.containerd.service.v1.diff-service"]
  default = ["walking"]
[[plugins."io.containerd.transfer.v1.local".unpack_config]]
  platform = "linux/arm64"
  snapshotter = "native"
  differ = "walking"
[plugins."io.containerd.cri.v1.images"]
  snapshotter = "native"
[plugins."io.containerd.cri.v1.runtime".cni]
  bin_dirs = ["$base/cni/bin"]
  conf_dir = "$base/cni/net.d"
EOF
    rm -f "$sock" "$sock.ttrpc"
    PATH="$bin:$MP_STATE/shim:/usr/bin:/bin:/usr/sbin:/sbin" \
        nohup "$bin/containerd" --config "$base/config.toml" > "$base/containerd.log" 2>&1 < /dev/null &
    echo $! > "$base/run/pid"
    for _ in $(seq 50); do [[ -S $sock ]] && break; sleep 0.2; done
    [[ -S $sock ]] || { echo "error: containerd did not start; tail of log:" >&2; tail -20 "$base/containerd.log" >&2; exit 1; }
    echo "containerd v$MP_CONTAINERD_VERSION running (pid $(cat "$base/run/pid")), socket $sock"
    ;;
stop)
    if [[ -f $base/run/pid ]]; then
        pid=$(cat "$base/run/pid")
        kill "$pid" 2>/dev/null || true
        for _ in $(seq 50); do kill -0 "$pid" 2>/dev/null || break; sleep 0.2; done
        rm -f "$base/run/pid"
    fi
    rm -f "$sock" "$sock.ttrpc"
    echo stopped
    ;;
status)
    pid=$(cat "$base/run/pid" 2>/dev/null || true)
    if [[ -n $pid ]] && kill -0 "$pid" 2>/dev/null; then
        echo "running pid $pid socket $sock"
        "$bin/ctr" -a "$sock" version
    else
        echo "not running"
    fi
    ;;
pull)
    [[ $# -ge 1 ]] || { echo "usage: containerd.sh pull <ref> [snapshotter]" >&2; exit 1; }
    exec "$bin/ctr" -a "$sock" -n k8s.io images pull --platform linux/arm64 \
        --snapshotter "${2:-${MP_SNAPSHOTTER:-native}}" "$1"
    ;;
ctr)
    exec "$bin/ctr" -a "$sock" "$@"
    ;;
crictl)
    exec "$bin/crictl" --config /dev/null --timeout 60s --runtime-endpoint "unix://$sock" --image-endpoint "unix://$sock" "$@"
    ;;
critest)
    exec "$bin/critest" --runtime-endpoint "unix://$sock" --image-endpoint "unix://$sock" "$@"
    ;;
*)
    echo "error: unknown command $cmd" >&2
    exit 1
    ;;
esac
