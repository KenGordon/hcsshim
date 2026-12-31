//go:build linux || darwin

package service

import "github.com/Microsoft/hcsshim/cmd/containerd-shim-runhcs-v1/stats"

// includeVMStats: on Linux hosts a task's stats are only the container's
// cgroup metrics, with no room for the VM's (which OpenVMM does not report).
const includeVMStats = false

// taskMetrics returns the metrics for a task Stats response. containerd's CRI
// on a Linux host decodes only cgroup metrics, so return the guest's.
func taskMetrics(s *stats.Statistics) any {
	if m := s.GetLinux(); m != nil {
		return m
	}
	return s
}
