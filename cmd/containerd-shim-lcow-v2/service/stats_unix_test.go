//go:build linux || darwin

package service

import (
	"testing"

	cg1 "github.com/containerd/cgroups/v3/cgroup1/stats"

	"github.com/Microsoft/hcsshim/cmd/containerd-shim-runhcs-v1/stats"
)

// containerd's CRI on a Linux host decodes only cgroup metrics.
func TestTaskMetrics_Linux(t *testing.T) {
	m := &cg1.Metrics{Pids: &cg1.PidsStat{Current: 3}}
	if got := taskMetrics(&stats.Statistics{Container: &stats.Statistics_Linux{Linux: m}}); got != m {
		t.Errorf("taskMetrics = %T, want the guest's cgroup metrics", got)
	}
}
