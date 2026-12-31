//go:build linux && !vzguest
// +build linux,!vzguest

package main

// platformInit performs hypervisor-specific guest set-up before the bridge
// starts. Nothing is needed on Hyper-V.
func platformInit() error { return nil }
