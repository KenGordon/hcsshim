package main

import (
	"context"
	"fmt"
	"os"

	"github.com/sirupsen/logrus"

	"github.com/Microsoft/hcsshim/internal/shim"
)

// checkHostSupported reports an error unless the host has MSHV.
func checkHostSupported() error {
	if _, err := os.Stat("/dev/mshv"); err != nil {
		return fmt.Errorf("host does not support MSHV: %w", err)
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
