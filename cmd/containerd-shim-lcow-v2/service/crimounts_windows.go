//go:build windows && lcow

package service

import (
	"context"

	"github.com/opencontainers/runtime-spec/specs-go"
)

// rewriteCRIHostMounts does nothing on Windows hosts, where containerd's CRI
// plugin adds no host-file mounts for LCOW containers.
func rewriteCRIHostMounts(context.Context, *specs.Spec) {}
