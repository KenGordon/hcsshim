#!/bin/sh
# MAC0 stub runtime handler: proves containerd's CRI on darwin reaches a shim
# for a pod sandbox. It records how it was invoked and refuses to start.
echo "$(date -u +%FT%TZ) $0 $*" >> "${STUB_SHIM_LOG:-$HOME/hcsshim-macos-port/stub-shim.log}"
echo "stub shim: not a real runtime" >&2
exit 1
