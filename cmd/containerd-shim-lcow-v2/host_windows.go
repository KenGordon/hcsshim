//go:build windows && lcow

package main

import (
	"fmt"

	"github.com/Microsoft/hcsshim/osversion"
)

// checkHostSupported reports an error unless the host is Windows Build 26100
// or later.
func checkHostSupported() error {
	if osversion.Build() < osversion.V25H1Server {
		return fmt.Errorf("Windows version [%v] is not supported", osversion.Build())
	}
	return nil
}

// setupServeLogging does nothing: logs are delivered through ETW.
func setupServeLogging() error { return nil }
