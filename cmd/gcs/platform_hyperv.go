//go:build linux && !virtioguest
// +build linux,!virtioguest

package main

// platformInit performs hypervisor-specific guest set-up before the bridge
// starts. Nothing is needed on Hyper-V.
func platformInit() error { return nil }
