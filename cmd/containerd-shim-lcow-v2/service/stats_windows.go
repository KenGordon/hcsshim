//go:build windows && lcow

package service

import "github.com/Microsoft/hcsshim/cmd/containerd-shim-runhcs-v1/stats"

// includeVMStats: pod-level stats include the VM's.
const includeVMStats = true

// taskMetrics returns the metrics for a task Stats response: hcsshim's
// statistics, which containerd's CRI decodes on Windows hosts.
func taskMetrics(s *stats.Statistics) any { return s }
