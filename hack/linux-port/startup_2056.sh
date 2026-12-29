#!/bin/sh
# Test startup script for non-confidential bring-up of the hcsshim guest on a
# Linux host (OpenVMM on MSHV). Counterpart of boot/startup_simple.sh and
# boot/startup_v2056.sh, which the test variants (out/simple.vmgs,
# out/v2056*.vmgs) use; production (out/kernel.vmgs) runs boot/startup.sh,
# which has no progress output.
#
# It reports boot progress as "STAGE <name>" lines on vsock port 2056 so a host
# listener can tell how far the boot got without a serial console, which the
# confidential configuration excludes. Booted with rdinit=/startup_2056.sh;
# arguments after "--" on the kernel command line replace the default /init
# arguments.

export PATH="/usr/bin:/usr/local/bin:/bin:/root/bin:/sbin:/usr/sbin:/usr/local/sbin"
export HOME="/root"

port=2056

stage() {
    /bin/vsockexec -o $port -e $port echo "STAGE $*"
}

run() {
    /bin/vsockexec -o $port -e $port "$@"
}

stage startup
run uname -a

if [ $# -eq 0 ]; then
    # -disable-time-sync: the Azure Linux base has no chronyd, and gcs would
    # retry starting it every few seconds.
    set -- -e 1 /bin/vsockexec -o $port -e 109 /bin/gcs -v4 -log-format text -loglevel debug -disable-time-sync
fi

stage init
run echo "/init $*"
/init "$@"
stage "init-exited rc=$?"

run dmesg
stage end
