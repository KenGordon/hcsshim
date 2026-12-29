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

# Report SCSI disks as they appear and disappear: "scsi-add <dev> size=<sectors>
# ro=<0|1> marker=<contents of /lp-marker or none>" and "scsi-remove <dev>".
# Used to check hot-add and hot-remove (gcsprobe -scsi-test). Disks show up
# once /init has mounted /sys and /dev. Like GCS (internal/guest/storage/scsi),
# rescan the SCSI hosts instead of relying on the host to announce new disks.
watch_scsi() {
    seen=""
    while :; do
        for h in /sys/class/scsi_host/host*/scan; do
            [ -e "$h" ] && echo "- - -" > "$h" 2>/dev/null
        done
        now=""
        for d in /sys/block/sd*; do
            n=${d##*/}
            [ -b "/dev/$n" ] || continue
            now="$now $n"
            case " $seen " in *" $n "*) continue ;; esac
            m=/tmp/lp-$n marker=none
            mkdir -p "$m"
            if mount -o ro "/dev/$n" "$m" 2>/dev/null; then
                marker=$(cat "$m/lp-marker" 2>/dev/null || echo none)
                umount "$m"
            fi
            stage "scsi-add $n size=$(cat "$d/size") ro=$(cat "$d/ro") marker=$marker"
        done
        for n in $seen; do
            case " $now " in *" $n "*) ;; *) stage "scsi-remove $n" ;; esac
        done
        seen=$now
        sleep 0.5
    done
}

# Stream the kernel log on vsock port 2058 once /init has mounted /dev.
watch_kmsg() {
    while [ ! -c /dev/kmsg ]; do sleep 0.2; done
    /bin/vsockexec -o 2058 -e 2058 cat /dev/kmsg
}

# Background jobs need /dev/null. /init mounts devtmpfs too and tolerates it
# already being mounted (init.c init_dev); use the same flags.
mount -t devtmpfs -o nosuid,noexec dev /dev

stage startup
watch_kmsg &
watch_scsi &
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
