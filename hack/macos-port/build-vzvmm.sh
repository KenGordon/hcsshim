#!/usr/bin/env bash
# Build vzvmm (the Swift Virtualization.framework helper) and ad-hoc sign it
# with the virtualization entitlement. Needs the Xcode command-line tools.
#
# Usage: build-vzvmm.sh
# Output: $MP_STATE/bin/vzvmm

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

pkg="$MP_DIR/vzvmm"
swift build -c release --package-path "$pkg" --scratch-path "$MP_STATE/vzvmm-build" >&2
bin=$(swift build -c release --package-path "$pkg" --scratch-path "$MP_STATE/vzvmm-build" --show-bin-path)/vzvmm
mkdir -p "$MP_STATE/bin"
install -m 0755 "$bin" "$MP_STATE/bin/vzvmm"
codesign --force --sign - --entitlements "$pkg/vzvmm.entitlements" "$MP_STATE/bin/vzvmm"
echo "$MP_STATE/bin/vzvmm"
