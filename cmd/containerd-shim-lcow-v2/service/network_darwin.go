package service

import (
	"strings"

	"github.com/opencontainers/runtime-spec/specs-go"

	"github.com/Microsoft/hcsshim/internal/oci"
	"github.com/Microsoft/hcsshim/pkg/annotations"
)

// podNetworkNamespace names a sandbox's network. Darwin CRI creates no
// network namespace and runs no CNI, so every pod gets a network of its own,
// named after the sandbox, on its VM's Consomme NIC (see the darwin network
// controller), unless it asks for none with skip-pod-networking.
func podNetworkNamespace(spec *specs.Spec) (string, error) {
	if strings.EqualFold(spec.Annotations[annotations.SkipPodNetworking], "true") {
		return "", nil
	}
	_, sid, err := oci.GetSandboxTypeAndID(spec.Annotations)
	if err != nil {
		return "", err
	}
	return "pod-" + sid, nil
}
