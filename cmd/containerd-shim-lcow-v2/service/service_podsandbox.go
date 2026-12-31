//go:build (windows && lcow) || linux || darwin

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/containerd/containerd/api/runtime/task/v3"
	"github.com/opencontainers/runtime-spec/specs-go"

	runhcsopts "github.com/Microsoft/hcsshim/cmd/containerd-shim-runhcs-v1/options"
	"github.com/Microsoft/hcsshim/internal/controller/vm"
	"github.com/Microsoft/hcsshim/internal/gcs"
	"github.com/Microsoft/hcsshim/internal/gcs/prot"
	"github.com/Microsoft/hcsshim/internal/log"
	"github.com/Microsoft/hcsshim/internal/oci"
	"github.com/Microsoft/hcsshim/internal/vm/vmutils"
	vmsandbox "github.com/Microsoft/hcsshim/sandbox-spec/vm/v2"
)

// maybeStartImplicitSandbox brings up the sandbox for a sandbox container's
// task if no CreateSandbox preceded it (upstream containerd's "podsandbox"
// sandboxer). Other requests are left to createInternal.
func (s *Service) maybeStartImplicitSandbox(ctx context.Context, request *task.CreateTaskRequest) error {
	if s.vmController.State() != vm.StateNotCreated {
		return nil
	}
	f, err := os.Open(filepath.Join(request.Bundle, "config.json"))
	if err != nil {
		return fmt.Errorf("failed to open config.json: %w", err)
	}
	var spec specs.Spec
	err = json.NewDecoder(f).Decode(&spec)
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("failed to decode config.json: %w", err)
	}
	ct, sid, err := oci.GetSandboxTypeAndID(spec.Annotations)
	if err != nil || ct != oci.KubernetesContainerTypeSandbox {
		return err
	}
	return s.startImplicitSandbox(ctx, sid, request, &spec)
}

// startImplicitSandbox creates and starts the sandbox VM for a sandbox
// container's task when no CreateSandbox preceded it. Upstream containerd's
// default "podsandbox" sandboxer does not use the Sandbox API: it starts the
// shim for the pause container and creates the pause container's task, with
// the runtime handler's options and the pod annotations in its spec.
func (s *Service) startImplicitSandbox(ctx context.Context, sandboxID string, request *task.CreateTaskRequest, spec *specs.Spec) error {
	var shimOpts *runhcsopts.Options
	if request.Options != nil {
		var err error
		shimOpts, err = vmutils.UnmarshalRuntimeOptions(ctx, request.Options)
		if err != nil {
			return err
		}
	} else {
		shimOpts = bootstrapRuntimeOptions()
	}

	s.mu.Lock()
	if s.sandboxID != "" {
		s.mu.Unlock()
		return fmt.Errorf("sandbox already exists with ID %s", s.sandboxID)
	}
	// Recorded before the VM is created so that, if creation fails, the
	// TaskService.Shutdown that containerd then sends still ends this shim.
	s.sandboxID = sandboxID
	s.implicitSandbox = true
	err := s.vmController.CreateVM(ctx, &vm.CreateOptions{
		ID:          fmt.Sprintf("%s@vm", sandboxID),
		Owner:       ShimName,
		BundlePath:  request.Bundle,
		ShimOpts:    shimOpts,
		SandboxSpec: &vmsandbox.Spec{Annotations: spec.Annotations},
	})
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("failed to create VM: %w", err)
	}

	log.G(ctx).WithField("sandboxID", sandboxID).Info("created sandbox VM for the sandbox container")
	if err := s.vmController.StartVM(ctx, &vm.StartOptions{
		GCSServiceID: gcs.VsockServiceID(prot.LinuxGcsVsockPort),
	}); err != nil {
		return fmt.Errorf("failed to start VM: %w", err)
	}
	return nil
}

// isImplicitSandbox reports whether id is a sandbox started by
// startImplicitSandbox.
func (s *Service) isImplicitSandbox(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.implicitSandbox && id == s.sandboxID
}

// shutdownImplicitSandbox terminates the VM and lets the shim exit, as
// ShutdownSandbox does: containerd shuts the shim down after deleting the
// sandbox container's task.
func (s *Service) shutdownImplicitSandbox(ctx context.Context) error {
	if s.vmController.State() != vm.StateTerminated {
		if err := s.vmController.TerminateVM(ctx); err != nil {
			log.G(ctx).WithError(err).Error("failed to terminate VM during shutdown")
		}
	}
	// Exit after the response is sent; see shutdownSandboxInternal.
	go func() {
		<-ctx.Done()
		time.Sleep(20 * time.Millisecond)
		s.shutdown.Shutdown()
	}()
	return nil
}
