//go:build linux || darwin

package processorinfo

import (
	"context"
	"runtime"

	hcsschema "github.com/Microsoft/hcsshim/internal/hcs/schema2"
)

// HostProcessorInfo returns the host's logical processor count. Unlike HCS,
// it does not list the processors.
func HostProcessorInfo(context.Context) (*hcsschema.ProcessorTopology, error) {
	return &hcsschema.ProcessorTopology{LogicalProcessorCount: uint32(ProcessorCount())}, nil
}

// ProcessorCount returns the number of logical processors the process may
// use.
func ProcessorCount() int32 {
	return int32(runtime.NumCPU())
}
