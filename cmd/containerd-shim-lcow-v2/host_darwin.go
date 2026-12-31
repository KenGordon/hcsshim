package main

import (
	"context"
	"fmt"

	"github.com/sirupsen/logrus"
	"golang.org/x/sys/unix"

	"github.com/Microsoft/hcsshim/internal/shim"
)

// runHelper does nothing: the shim has no helper processes on macOS yet (the
// Plan9 share helpers are Linux-only).
func runHelper() {}

// checkHostSupported reports an error unless Hypervisor.framework is
// available, which OpenVMM's HVF backend needs.
func checkHostSupported() error {
	v, err := unix.SysctlUint32("kern.hv_support")
	if err != nil || v != 1 {
		return fmt.Errorf("host does not support Hypervisor.framework (kern.hv_support=%d): %v", v, err)
	}
	return nil
}

// setupServeLogging sends logs to the "log" FIFO that containerd reads from
// the bundle directory, as containerd's own shims do.
func setupServeLogging() error {
	f, err := shim.OpenLog(context.Background())
	if err != nil {
		return fmt.Errorf("open shim log: %w", err)
	}
	logrus.SetFormatter(&logrus.TextFormatter{FullTimestamp: true})
	logrus.SetOutput(f)
	return nil
}
