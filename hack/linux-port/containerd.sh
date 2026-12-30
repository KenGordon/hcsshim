#!/usr/bin/env bash
# Run a private, pinned upstream containerd on the remote host (PLAN.md M5.0).
#
# Usage: containerd.sh fetch|start|stop|status|ctr|crictl|critest [args...]
#   fetch    download pinned containerd (LP_CONTAINERD), runc, crictl, critest
#            and CNI plugins into ~/$LP_REMOTE_DIR/ctrd (sha256 verified)
#   start    write a private config and start containerd as root in the
#            background, and restart the lcow snapshotter if installed
#            (deploy-snapshotter.sh); idempotent
#   stop     stop it and remove its socket (data under v<ver>/root is kept)
#   status   show version, pid and socket
#   ctr/crictl/critest  run the client against the private socket, e.g.
#            containerd.sh ctr images ls
#
# Environment: LP_CONTAINERD=2.3 (default, LTS) or 2.4.
# HCSSHIM_PLAN9_DEBUG=1 is passed to the shims (log every Plan9 message).
#
# Everything lives under ~/$LP_REMOTE_DIR/ctrd: binaries, config, root,
# state, socket and logs. It never uses /etc/containerd, a system
# containerd, /etc/cni or /opt/cni. Shim sockets go to containerd's fixed
# /run/containerd/s (tmpfs), as for any containerd.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

cmd=${1:-}
[[ -n "$cmd" ]] || { sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'; exit 1; }
shift

ver=$LP_CONTAINERD_VER sum=$LP_CONTAINERD_SHA256

# Shared remote prologue: paths and the client wrappers.
prologue='
base=$HOME/$1/ctrd ver=$2
bin=$base/v$ver/bin tools=$base/tools
sock=$base/run/c.sock
'

case "$cmd" in
fetch)
    lp_remote "$prologue"'
sum=$3
mkdir -p "$base/dist" "$bin" "$tools/bin" "$tools/cni"
get() { # url sha256 dest
    local f=$base/dist/$(basename "$1")
    if ! echo "$2  $f" | sha256sum -c --status 2>/dev/null; then
        curl -fsSL --retry 3 -o "$f.tmp" "$1"
        echo "$2  $f.tmp" | sha256sum -c --status || { echo "error: sha256 mismatch for $1" >&2; exit 1; }
        mv "$f.tmp" "$f"
    fi
    echo "$f"
}
f=$(get "https://github.com/containerd/containerd/releases/download/v$ver/containerd-static-$ver-linux-amd64.tar.gz" "$sum")
tar -xzf "$f" -C "$bin" --strip-components=1
f=$(get "https://github.com/opencontainers/runc/releases/download/v$4/runc.amd64" "$5")
install -m 0755 "$f" "$tools/bin/runc"
f=$(get "https://github.com/kubernetes-sigs/cri-tools/releases/download/v$6/crictl-v$6-linux-amd64.tar.gz" "$7")
tar -xzf "$f" -C "$tools/bin"
f=$(get "https://github.com/kubernetes-sigs/cri-tools/releases/download/v$6/critest-v$6-linux-amd64.tar.gz" "$8")
tar -xzf "$f" -C "$tools/bin"
f=$(get "https://github.com/containernetworking/plugins/releases/download/v$9/cni-plugins-linux-amd64-v$9.tgz" "${10}")
tar -xzf "$f" -C "$tools/cni"
"$bin/containerd" --version
"$tools/bin/runc" --version | head -1
"$tools/bin/crictl" --version
' "$LP_REMOTE_DIR" "$ver" "$sum" \
        "$LP_RUNC_VERSION" "$LP_RUNC_SHA256" \
        "$LP_CRITOOLS_VERSION" "$LP_CRICTL_SHA256" "$LP_CRITEST_SHA256" \
        "$LP_CNI_VERSION" "$LP_CNI_SHA256"
    ;;
start)
    lp_remote "$prologue"'
[[ -x $bin/containerd ]] || { echo "error: run containerd.sh fetch first" >&2; exit 1; }
mkdir -p "$base/run" "$base/v$ver/root" "$base/v$ver/state" "$base/cni/net.d" "$base/opt"
if [[ -f $base/run/pid ]] && sudo -n kill -0 "$(cat "$base/run/pid")" 2>/dev/null; then
    echo "containerd already running (pid $(cat "$base/run/pid"))"
    exit 0
fi
# Pod networking (M5.6): the CNI bridge plugin, and the tap and tc redirect
# devices that carry a pod interface into the utility VM.
sudo -n modprobe -a tun bridge veth br_netfilter sch_ingress cls_u32 act_mirred ||
    echo "warning: could not load network modules" >&2
# A bridge network with NAT, unless a CNI config is already there.
if ! ls "$base/cni/net.d"/*.conf* >/dev/null 2>&1; then
cat > "$base/cni/net.d/10-lcow.conflist" <<EOF
{
  "cniVersion": "1.0.0",
  "name": "lcow",
  "plugins": [
    {
      "type": "bridge",
      "bridge": "lcow0",
      "isGateway": true,
      "ipMasq": true,
      "ipam": {
        "type": "host-local",
        "ranges": [[{"subnet": "10.99.0.0/24"}]],
        "routes": [{"dst": "0.0.0.0/0"}]
      }
    },
    {"type": "portmap", "capabilities": {"portMappings": true}},
    {"type": "firewall"}
  ]
}
EOF
fi
# Hosts whose firewall drops input by default: let pods reach the host on
# the bridge (the firewall plugin above accepts forwarded pod traffic).
sudo -n iptables -C INPUT -i lcow0 -j ACCEPT 2>/dev/null ||
    sudo -n iptables -I INPUT -i lcow0 -j ACCEPT
# Extra containerd config fragments (runtime handlers, proxy plugins) are
# dropped into conf.d by later steps.
mkdir -p "$base/conf.d"
cat > "$base/config.toml" <<EOF
version = 3
root = "$base/v$ver/root"
state = "$base/v$ver/state"
imports = ["$base/conf.d/*.toml"]
disabled_plugins = ["io.containerd.nri.v1.nri"]

[grpc]
  address = "$sock"
[ttrpc]
  address = "$sock.ttrpc"
[debug]
  address = "$base/run/debug.sock"
  level = "debug"

[plugins."io.containerd.internal.v1.opt"]
  path = "$base/opt"
[plugins."io.containerd.cri.v1.runtime".cni]
  bin_dirs = ["$tools/cni"]
  conf_dir = "$base/cni/net.d"
[plugins."io.containerd.cri.v1.runtime".containerd]
  default_runtime_name = "runc"
[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.runc]
  runtime_type = "io.containerd.runc.v2"
[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.runc.options]
  BinaryName = "$tools/bin/runc"
  SystemdCgroup = false
EOF
sudo -n rm -f "$sock" "$sock.ttrpc"
# The shim directory (deploy-shim.sh) is on PATH for the lcow handler.
sudo -n env -i PATH="$bin:$tools/bin:$HOME/$1/shim:/usr/sbin:/usr/bin:/sbin:/bin" HCSSHIM_PLAN9_DEBUG="$3" \
    setsid "$bin/containerd" --config "$base/config.toml" \
    > "$base/containerd.log" 2>&1 < /dev/null &
echo $! > "$base/run/pid.sudo"
for _ in $(seq 50); do
    [[ -S $sock ]] && break
    sleep 0.2
done
[[ -S $sock ]] || { echo "error: containerd did not start; tail of log:" >&2; tail -20 "$base/containerd.log" >&2; exit 1; }
pgrep -f "^$bin/containerd --config $base/config.toml" | head -1 > "$base/run/pid"
sudo -n chmod 0666 "$sock"
echo "containerd v$ver running (pid $(cat "$base/run/pid")), socket $sock"
' "$LP_REMOTE_DIR" "$ver" "${HCSSHIM_PLAN9_DEBUG:-}"
    # The lcow snapshotter keeps a root per containerd version.
    if lp_ssh "test -x ~/$LP_REMOTE_DIR/ctrd/lcow/bin/containerd-lcow-snapshotter" 2>/dev/null; then
        "$(dirname "${BASH_SOURCE[0]}")/deploy-snapshotter.sh" restart
    fi
    ;;
stop)
    lp_remote "$prologue"'
if [[ -f $base/run/pid ]]; then
    pid=$(cat "$base/run/pid")
    sudo -n kill "$pid" 2>/dev/null || true
    for _ in $(seq 50); do sudo -n kill -0 "$pid" 2>/dev/null || break; sleep 0.2; done
    rm -f "$base/run/pid" "$base/run/pid.sudo"
fi
sudo -n rm -f "$sock" "$sock.ttrpc"
echo stopped
' "$LP_REMOTE_DIR" "$ver"
    ;;
status)
    lp_remote "$prologue"'
pid=$(cat "$base/run/pid" 2>/dev/null || true)
if [[ -n $pid ]] && sudo -n kill -0 "$pid" 2>/dev/null; then
    echo "running pid $pid socket $sock"
    sudo -n "$bin/ctr" -a "$sock" version
else
    echo "not running"
fi
' "$LP_REMOTE_DIR" "$ver"
    ;;
ctr)
    lp_remote "$prologue"'shift 2; sudo -n "$bin/ctr" -a "$sock" "$@"' "$LP_REMOTE_DIR" "$ver" "$@"
    ;;
crictl)
    lp_remote "$prologue"'shift 2; sudo -n "$tools/bin/crictl" --runtime-endpoint "unix://$sock" --image-endpoint "unix://$sock" "$@"' \
        "$LP_REMOTE_DIR" "$ver" "$@"
    ;;
critest)
    lp_remote "$prologue"'shift 2; sudo -n "$tools/bin/critest" --runtime-endpoint "unix://$sock" --image-endpoint "unix://$sock" "$@"' \
        "$LP_REMOTE_DIR" "$ver" "$@"
    ;;
*)
    echo "error: unknown command $cmd" >&2
    exit 1
    ;;
esac
