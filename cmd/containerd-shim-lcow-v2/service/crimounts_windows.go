//go:build windows && lcow

package service

import (
	"context"

	"github.com/opencontainers/runtime-spec/specs-go"
)

// prepareCRISpec does nothing on Windows hosts, where containerd's CRI plugin
// produces LCOW specs.
func prepareCRISpec(ctx context.Context, _ *specs.Spec) context.Context { return ctx }

func joinSandboxNamespaces(context.Context, *specs.Spec, int) {}
