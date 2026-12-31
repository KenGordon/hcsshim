//go:build linux || darwin

package service

import (
	"github.com/opencontainers/runtime-spec/specs-go"
)

// podNetworkNamespace returns the path of the network namespace that CRI
// created for a sandbox, or "" for a host-network pod.
func podNetworkNamespace(spec *specs.Spec) (string, error) {
	if spec.Linux == nil {
		return "", nil
	}
	for _, ns := range spec.Linux.Namespaces {
		if ns.Type == specs.NetworkNamespace {
			return ns.Path, nil
		}
	}
	return "", nil
}
