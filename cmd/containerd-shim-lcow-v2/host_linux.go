package main

import (
	"context"
	"fmt"
	"os"

	"github.com/sirupsen/logrus"

	"github.com/Microsoft/hcsshim/internal/plan9server"
	"github.com/Microsoft/hcsshim/internal/shim"
)

// runHelper runs a helper process instead of the shim when the shim
// re-executed itself as one, and exits.
func runHelper() {
	if len(os.Args) > 1 && os.Args[1] == plan9server.HelperCommand {
		os.Exit(plan9server.HelperMain(os.Args[2:]))
	}
}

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
