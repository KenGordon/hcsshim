#!/usr/bin/env bash
# Walk through an Ubuntu container in an LCOW pod on the remote host, through
# the private containerd's CRI (crictl) and the shim's UVM exec (uvmexec), and
# save the transcript. ExecutiveSummary.md quotes it.
#
# Usage: demo-ubuntu.sh
#   Needs containerd.sh start (LP_CONTAINERD, default 2.4 here),
#   deploy-snapshotter.sh start and deploy-shim.sh first.
#   Output: $LP_LOCAL_OUT/demo/<ts>/transcript.txt
#
# uvmexec (uvmexec/) is built and staged as ~/$LP_REMOTE_DIR/bin/uvmexec.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

ver=${LP_CONTAINERD:-2.4}
image=${LP_DEMO_IMAGE:-mcr.microsoft.com/mirror/docker/library/ubuntu:resolute}
out="$LP_LOCAL_OUT/demo/$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "$out" "$LP_LOCAL_OUT/bin"

echo "==> building uvmexec (linux/amd64)" >&2
(cd "$LP_ROOT" && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build \
    -o "$LP_LOCAL_OUT/bin/uvmexec" ./hack/linux-port/uvmexec)
lp_remote 'mkdir -p "$HOME/$1/bin"; cat > "$HOME/$1/bin/.uvmexec.tmp"; chmod 0755 "$HOME/$1/bin/.uvmexec.tmp"; mv -f "$HOME/$1/bin/.uvmexec.tmp" "$HOME/$1/bin/uvmexec"' \
    "$LP_REMOTE_DIR" < "$LP_LOCAL_OUT/bin/uvmexec"
COPYFILE_DISABLE=1 tar -C "$(dirname "${BASH_SOURCE[0]}")/cri" -cf - . | lp_remote 'mkdir -p "$HOME/$1/cri" && tar -C "$HOME/$1/cri" -xf -' "$LP_REMOTE_DIR"

script=$(cat <<'EOF'
set +e +o pipefail
dir=$HOME/$1; image=$3
base=$dir/ctrd
ver=$(ls -d "$base"/v"$2".* | tail -1); ver=${ver##*/v}
work=$(mktemp -d "$dir/demo.XXXXXX")
trap 'rm -rf "$work"' EXIT
sock=$base/run/c.sock
printf 'runtime-endpoint: unix://%s\nimage-endpoint: unix://%s\ntimeout: 300\n' "$sock" "$sock" > "$work/crictl.yaml"
cat > "$work/jsel.py" <<'PY'
# Print only the given dotted paths of a JSON document, keeping its structure.
import json, sys
d = json.load(sys.stdin); out = {}
for p in sys.argv[1:]:
    keys, v = p.split('.'), d
    try:
        for k in keys: v = v[k]
    except (KeyError, TypeError):
        continue
    o = out
    for k in keys[:-1]: o = o.setdefault(k, {})
    o[keys[-1]] = v
print(json.dumps(out, indent=2))
PY
crictl() { sudo -n "$base/tools/bin/crictl" --config "$work/crictl.yaml" "$@"; }
uvmexec() { sudo -n "$dir/bin/uvmexec" "$SHIM" "$@"; }
jsel() { python3 "$work/jsel.py" "$@"; }
step() { printf '\n### %s\n' "$*"; }
run() { printf '$ %s\n' "$1"; eval "$1" 2>&1; }
cd "$dir/cri"
snaps=$base/v$ver/lcow/snapshots

step "Host"
run 'uname -sr; grep PRETTY_NAME /etc/os-release; nproc; free -g | head -2'
run 'ls -l /dev/mshv /dev/kvm'
run 'crictl version'
run "sed -n '1,14p' ~/hcsshim-linux-port/ctrd/conf.d/lcow.toml"
run 'cat ~/hcsshim-linux-port/ctrd/conf.d/lcow-snapshotter.toml'

step "Pull: the lcow snapshotter turns each layer into an ext4 layer.vhd"
run "crictl rmi $image"
touch "$work/t0"; sleep 1
run 'cat pull-lcow.json'
run "time crictl pull --pod-config pull-lcow.json $image"
run "sudo find $snaps -name layer.vhd -newer $work/t0 -exec ls -lsh {} +"
for L in $(sudo -n find "$snaps" -name layer.vhd -newer "$work/t0"); do
    run "sudo file -b $L; sudo tail -c 512 $L | head -c 8; echo"
done

step "Pod sandbox"
run 'cat pod.json'
run 'time crictl runp --runtime lcow pod.json'
POD=$(crictl pods -q --name lcow-net 2>/dev/null | head -1)
SHIM=$(ps -eo args | sed -n "s/.*containerd-shim-lcow-v2 .*-id $POD .*-socket \([^ ]*\) serve.*/\1/p" | head -1)
run 'crictl pods'
run 'crictl inspectp $POD | jsel status info.pid info.runtimeType info.runtimeOptions info.snapshotter info.runtimeSpec.linux.namespaces'
run "ps -eo pid,comm,args | awk '\$2 ~ /^(containerd-shim|openvmm)/' | cut -c1-230"
NETNS=$(crictl inspectp "$POD" 2>/dev/null | python3 -c 'import json,sys; print([n["path"] for n in json.load(sys.stdin)["info"]["runtimeSpec"]["linux"]["namespaces"] if n["type"]=="network"][0].rsplit("/",1)[1])')
run "sudo ip netns exec $NETNS ip -br link"

step "Container"
run 'cat ctr-ubuntu.json'
run 'CTR=$(crictl create $POD ctr-ubuntu.json pod.json); echo $CTR'
run 'crictl start $CTR'
run 'crictl ps'
run 'crictl inspect $CTR | jsel status info.pid info.snapshotter info.runtimeSpec.root info.runtimeSpec.windows info.runtimeSpec.process.args'
run 'crictl logs $CTR'
run "sudo find $snaps -name sandbox.vhd -newer $work/t0 -exec ls -lsh {} +"

step "Inside the container"
for c in 'cat /etc/os-release' 'uname -a' 'pwd' 'ls /' 'mount' 'df -h' 'nproc' 'free -m' 'cat /etc/resolv.conf'; do
    run "crictl exec \$CTR $c"
done
run "crictl exec \$CTR sh -c 'apt-get update 2>&1 | tail -5'"
run "crictl exec \$CTR sh -c 'DEBIAN_FRONTEND=noninteractive apt-get install -y -q iputils-ping iproute2 2>&1 | tail -4'"
run 'crictl exec $CTR ip -br addr'
run 'crictl exec $CTR ip route'
run 'crictl exec $CTR ping -c 4 www.microsoft.com'

step "Inside the utility VM"
run 'uvmexec uname -a'
run 'uvmexec cat /proc/cmdline'
run "uvmexec sh -c 'ps -o pid,args | grep -v \"]\$\"'"
run 'uvmexec cat /proc/partitions'
run "uvmexec sh -c 'mount | grep -e /run/mounts -e /run/gcs'"
run 'uvmexec df -h'
run 'uvmexec ls /run/gcs/pods/$POD'
run 'uvmexec ls /run/gcs/pods/$POD/$CTR'
run 'uvmexec ls /run/gcs/pods/$POD/$CTR/rootfs'
run "uvmexec sh -c 'ls -l /run/mounts/scsi/*/scratch/$POD/$CTR/upper/usr/bin/ping'"

step "Teardown"
run 'crictl stop $CTR; crictl rm $CTR; crictl stopp $POD; crictl rmp $POD'
# containerd removes the scratch snapshots in its background GC.
for _ in $(seq 30); do
    [[ $(sudo -n find "$snaps" -name sandbox.vhd | wc -l) == 0 ]] && break
    sleep 1
done
run "ps -eo comm | grep -c -e '^openvmm' -e '^containerd-shim'"
run 'ip netns | wc -l'
run "sudo find $snaps -name sandbox.vhd | wc -l"
EOF
)

LP_CONTAINERD=$ver lp_remote "$script" "$LP_REMOTE_DIR" "$ver" "$image" 2>&1 | grep -v '^Welcome to Microsoft Azure Linux' | tee "$out/transcript.txt"
echo "transcript: $out/transcript.txt" >&2
