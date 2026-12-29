//go:build windows && lcow

package service

import (
	"fmt"

	"github.com/containerd/errdefs"
	"github.com/opencontainers/runtime-spec/specs-go"
)

// podNetworkNamespace returns the HNS namespace ID for a sandbox spec.
func podNetworkNamespace(spec *specs.Spec) (string, error) {
	// Validate that required config fields are present for a sandbox.
	if spec.Windows == nil || spec.Windows.Network == nil {
		return "", fmt.Errorf("spec is missing required Windows network configuration: %w", errdefs.ErrInvalidArgument)
	}

	// If any unsupported param is specified, return an explicit error.
	if len(spec.Windows.Network.EndpointList) > 0 {
		return "", fmt.Errorf("spec has unsupported network configuration: endpoints should not be part of spec: %w", errdefs.ErrInvalidArgument)
	}
	return spec.Windows.Network.NetworkNamespace, nil
}
