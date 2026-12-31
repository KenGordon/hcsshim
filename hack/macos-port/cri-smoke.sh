#!/usr/bin/env bash
# CRI smoke test of the "lcow" runtime handler on macOS (MAC4): run a pod,
# create and start a busybox container in it, check its log and exec, then
# stop and remove the pod and check that no shim, OpenVMM process, VM state
# directory or shim socket is left behind.
#
# Usage: cri-smoke.sh [iterations]   (default 1)
# Needs containerd.sh start, deploy-snapshotter.sh and deploy-shim.sh.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
cri() { timeout 120 "$here/containerd.sh" crictl "$@"; }
image=docker.io/library/busybox:1.37
runroot=/tmp/hcsshim-$(id -u)

if ! cri inspecti "$image" >/dev/null 2>&1; then
    "$here/containerd.sh" pull "$image" lcow >/dev/null
fi

leftovers() {
    local n=0
    if pgrep -f "$MP_STATE/shim/(containerd-shim-lcow-v2|openvmm)" >/dev/null; then
        echo "leftover processes:" >&2
        pgrep -fl "$MP_STATE/shim/(containerd-shim-lcow-v2|openvmm)" >&2
        n=1
    fi
    for d in "$runroot/vm" "$runroot/s"; do
        if [[ -d $d && -n $(ls -A "$d") ]]; then
            echo "leftover entries in $d:" >&2
            ls -A "$d" >&2
            n=1
        fi
    done
    return $n
}

iterations=${1:-1}
start=$SECONDS
for ((i = 1; i <= iterations; i++)); do
    pod=$(cri runp -r lcow "$here/cri/pod.json")
    ctr=$(cri create "$pod" "$here/cri/ctr-busybox.json" "$here/cri/pod.json")
    cri start "$ctr" >/dev/null
    for _ in $(seq 20); do
        out=$(cri logs "$ctr" 2>&1)
        [[ $out == *"hello from lcow"* ]] && break
        sleep 0.5
    done
    [[ $out == *"hello from lcow"* ]] || { echo "iteration $i: no output from container: $out" >&2; exit 1; }
    kernel=$(cri exec "$ctr" uname -r)
    cri stopp "$pod" >/dev/null
    cri rmp "$pod" >/dev/null
    sleep 1
    leftovers || { echo "iteration $i: teardown left state behind" >&2; exit 1; }
    echo "iteration $i: ok (guest kernel $kernel)"
done
echo "$iterations iteration(s) in $((SECONDS - start)) s"
