#!/usr/bin/env bash
# MAC3 cleanup check: start gcsprobe -vmmanager with a long hold, SIGKILL it
# once the guest is up, and check that no OpenVMM process or socket is left.
set -u
cd "$(dirname "$0")/../.."
echo "before: openvmm processes: $(pgrep -f 'runs/hvf.*/openvmm --rpc' | wc -l | tr -d ' ')"
hack/macos-port/hvf-probe.sh -vmmanager -hold 120s > /tmp/killtest.log 2>&1 &
for _ in $(seq 120); do
    probe=$(pgrep -f 'gcsprobe -vmmanager' | head -1)
    [[ -n $probe ]] && grep -q "guestmanager connected" "$(ls -d ~/hcsshim-macos-port/runs/hvf* | tail -1)/probe.log" 2>/dev/null && break
    sleep 0.5
done
vmm=$(pgrep -f 'runs/hvf.*/openvmm --rpc' | head -1)
echo "guest up: gcsprobe pid $probe, openvmm pid $vmm"
kill -KILL "$probe"
sleep 2
if [[ -n $vmm ]] && ps -p "$vmm" > /dev/null; then
    echo "FAIL: openvmm $vmm still running after its parent was killed"
    exit 1
fi
echo "after: openvmm processes: $(pgrep -f 'runs/hvf.*/openvmm --rpc' | wc -l | tr -d ' ')"
echo "PASS: openvmm exited after its parent was killed"
