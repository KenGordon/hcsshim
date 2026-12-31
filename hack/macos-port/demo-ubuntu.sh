#!/usr/bin/env bash
# Walk through an Ubuntu container in an LCOW pod on this Mac, through the
# private containerd's CRI (crictl): pull into the lcow snapshotter, run the
# pod (an OpenVMM utility VM on Hypervisor.framework), use the network, a
# host bind mount over Plan9 and stats, then tear down. The transcript is
# saved; ExecutiveSummary.md quotes it.
#
# Usage: demo-ubuntu.sh
#   Needs containerd.sh start (with containerd-patches/), deploy-snapshotter.sh
#   start and deploy-shim.sh first.
#   Output: $MP_OUT/demo/<ts>/transcript.txt

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
image=${MP_DEMO_IMAGE:-mcr.microsoft.com/mirror/docker/library/ubuntu:resolute}
out="$MP_OUT/demo/$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "$out"
snaps=$MP_STATE/ctrd/lcow/root/snapshots
share=$(mktemp -d /tmp/lcow-demo.XXXXXX)
trap 'rm -rf "$share"' EXIT

demo() {
    set +e +o pipefail
    crictl() { "$here/containerd.sh" crictl "$@"; }
    step() { printf '\n### %s\n' "$*"; }
    run() { printf '$ %s\n' "$1"; eval "$1" 2>&1; }
    cd "$here/cri"
    mkdir -p "$share/ro" "$share/rw"
    rm -f /tmp/lcow-pod-logs/ubuntu.log /tmp/lcow-pod-logs/hostbind.log
    echo "hello from the Mac" > "$share/ro/file.txt"
    sed -e "s|/tmp/lcow-share/file.txt|$share/ro/file.txt|" -e "s|/tmp/lcow-share|$share/ro|" \
        -e "s|/tmp/lcow-rw|$share/rw|" ctr-hostbind.json > "$share/ctr-hostbind.json"

    step "Host"
    run 'sw_vers; uname -sm; sysctl -n hw.ncpu hw.memsize'
    run 'crictl version'
    run "sed -n '1,22p' $MP_STATE/ctrd/conf.d/lcow.toml"
    run "ls $here/containerd-patches"

    step "Pull: the lcow snapshotter turns each linux/arm64 layer into an ext4 layer.vhd"
    run "crictl rmi $image >/dev/null"
    touch "$share/t0"; sleep 1
    run "time crictl pull $image"
    run "find $snaps -name layer.vhd -newer $share/t0 -exec ls -lsh {} +"
    for L in $(find "$snaps" -name layer.vhd -newer "$share/t0"); do
        run "file -b $L"
    done

    step "Pod sandbox"
    run 'cat pod.json'
    run 'time crictl runp pod.json'
    POD=$(crictl pods -q --name mac-net 2>/dev/null | head -1)
    run 'crictl pods'
    run "ps -eo pid,comm | awk '\$2 ~ /(containerd-shim-lcow-v2|openvmm)\$/'"

    step "Container"
    run 'cat ctr-ubuntu.json'
    run 'CTR=$(crictl create $POD ctr-ubuntu.json pod.json); echo $CTR'
    run 'crictl start $CTR'
    run 'crictl ps'
    run 'crictl logs $CTR'

    step "Inside the container"
    for c in 'cat /etc/os-release' 'uname -a' 'hostname' 'nproc' 'free -m' 'df -h /' 'cat /etc/resolv.conf'; do
        run "crictl exec \$CTR $c"
    done
    run "crictl exec \$CTR sh -c 'apt-get update 2>&1 | tail -3'"
    run "crictl exec \$CTR sh -c 'DEBIAN_FRONTEND=noninteractive apt-get install -y -q iputils-ping iproute2 curl 2>&1 | tail -2'"
    run 'crictl exec $CTR ip -br addr'
    run 'crictl exec $CTR ip route'
    run 'crictl exec $CTR ping -c 3 1.1.1.1'
    run "crictl exec \$CTR sh -c 'curl -sSI https://www.microsoft.com | head -1'"
    run "crictl stats \$CTR | sed 's/\x1b\[[0-9;]*[A-Za-z]//g'"
    run "find $snaps -name sandbox.vhd -newer $share/t0 -exec ls -lsh {} +"

    step "Host directories bind-mounted over Plan9"
    run "cat $share/ctr-hostbind.json"
    run "CTR2=\$(crictl create \$POD $share/ctr-hostbind.json pod.json); crictl start \$CTR2"
    sleep 3
    run 'crictl logs $CTR2'
    run "cat $share/rw/out"
    run "crictl exec \$CTR2 sh -c 'mount | grep -e hostdata -e /rw'"

    step "Teardown"
    run 'crictl stopp $POD; crictl rmp $POD'
    # containerd removes the scratch snapshots in its background GC.
    for _ in $(seq 30); do
        [[ $(find "$snaps" -name sandbox.vhd | wc -l) -eq 0 ]] && break
        sleep 1
    done
    run "pgrep -f '$MP_STATE/shim/(containerd-shim-lcow-v2|openvmm)' | wc -l"
    run "find $snaps -name sandbox.vhd | wc -l"
}

demo 2>&1 | tee "$out/transcript.txt"
echo "transcript: $out/transcript.txt" >&2
