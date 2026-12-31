//go:build (windows && lcow) || linux || darwin

package service

import (
	"fmt"
	"sync"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	runhcsopts "github.com/Microsoft/hcsshim/cmd/containerd-shim-runhcs-v1/options"
)

// podSandboxConfigTypeURL is the type URL of the options that upstream
// containerd's CRI plugin passes to CreateSandbox: the Kubernetes CRI
// PodSandboxConfig, rather than the runtime handler's options.
const podSandboxConfigTypeURL = "runtime.v1.PodSandboxConfig"

// podSandboxConfigAnnotationsField is the field number of the annotations map
// in the CRI PodSandboxConfig message (k8s.io/cri-api runtime/v1).
const podSandboxConfigAnnotationsField = 7

var (
	bootstrapOptsMu sync.Mutex
	bootstrapOpts   *runhcsopts.Options
)

// SetBootstrapRuntimeOptions records the runtime handler's options that
// containerd passed to the shim at launch. They are used for a sandbox whose
// CreateSandbox request carries a PodSandboxConfig instead.
func SetBootstrapRuntimeOptions(opts *runhcsopts.Options) {
	bootstrapOptsMu.Lock()
	defer bootstrapOptsMu.Unlock()
	bootstrapOpts = opts
}

// bootstrapRuntimeOptions returns a copy of the options recorded by
// SetBootstrapRuntimeOptions, or empty options.
func bootstrapRuntimeOptions() *runhcsopts.Options {
	bootstrapOptsMu.Lock()
	defer bootstrapOptsMu.Unlock()
	if bootstrapOpts == nil {
		return &runhcsopts.Options{}
	}
	return proto.Clone(bootstrapOpts).(*runhcsopts.Options)
}

// podSandboxConfigAnnotations decodes the annotations of a serialized CRI
// PodSandboxConfig without depending on the CRI API module.
func podSandboxConfigAnnotations(b []byte) (map[string]string, error) {
	annotations := map[string]string{}
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, fmt.Errorf("invalid PodSandboxConfig: %w", protowire.ParseError(n))
		}
		b = b[n:]
		if num != podSandboxConfigAnnotationsField || typ != protowire.BytesType {
			n = protowire.ConsumeFieldValue(num, typ, b)
			if n < 0 {
				return nil, fmt.Errorf("invalid PodSandboxConfig field %d: %w", num, protowire.ParseError(n))
			}
			b = b[n:]
			continue
		}
		entry, n := protowire.ConsumeBytes(b)
		if n < 0 {
			return nil, fmt.Errorf("invalid PodSandboxConfig annotation: %w", protowire.ParseError(n))
		}
		b = b[n:]
		k, v, err := mapEntry(entry)
		if err != nil {
			return nil, err
		}
		annotations[k] = v
	}
	return annotations, nil
}

// mapEntry decodes a map<string, string> entry (key = 1, value = 2).
func mapEntry(b []byte) (key, value string, err error) {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", "", fmt.Errorf("invalid map entry: %w", protowire.ParseError(n))
		}
		b = b[n:]
		if (num == 1 || num == 2) && typ == protowire.BytesType {
			s, n := protowire.ConsumeString(b)
			if n < 0 {
				return "", "", fmt.Errorf("invalid map entry: %w", protowire.ParseError(n))
			}
			b = b[n:]
			if num == 1 {
				key = s
			} else {
				value = s
			}
			continue
		}
		n = protowire.ConsumeFieldValue(num, typ, b)
		if n < 0 {
			return "", "", fmt.Errorf("invalid map entry: %w", protowire.ParseError(n))
		}
		b = b[n:]
	}
	return key, value, nil
}
