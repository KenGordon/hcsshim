//go:build (windows && lcow) || linux || darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	runhcsopts "github.com/Microsoft/hcsshim/cmd/containerd-shim-runhcs-v1/options"
	"github.com/Microsoft/hcsshim/internal/memory"
	"github.com/Microsoft/hcsshim/internal/ot"
	"github.com/Microsoft/hcsshim/internal/shim"
	hcsversion "github.com/Microsoft/hcsshim/internal/version"

	"github.com/containerd/containerd/api/types"
	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/containerd/errdefs"
	"github.com/containerd/typeurl/v2"
	"github.com/opencontainers/runtime-spec/specs-go"
	"github.com/sirupsen/logrus"
)

// shimManager implements the shim.Manager interface. It is the entry-point
// used by the containerd shim runner to create and destroy shim instances.
type shimManager struct {
	name string
}

// Verify that shimManager implements shim.Manager interface
var _ shim.Manager = (*shimManager)(nil)

// newShimManager returns a shimManager with the given binary name.
func newShimManager(name string) *shimManager {
	return &shimManager{
		name: name,
	}
}

// newCommand builds the exec.Cmd that will be used to spawn the long-running
// "serve" child process.
func newCommand(ctx context.Context,
	id,
	containerdAddress,
	socketAddr string,
	stderr io.Writer,
) (*exec.Cmd, error) {
	ns, err := namespaces.NamespaceRequired(ctx)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}

	args := []string{
		"-namespace", ns,
		"-id", id,
		"-address", containerdAddress,
		"-socket", socketAddr,
		"serve",
	}
	cmd := exec.Command(self, args...)
	cmd.Dir = cwd
	// Limit Go runtime parallelism in the child to avoid excessive CPU usage.
	cmd.Env = append(os.Environ(), "GOMAXPROCS=4")
	if launchedWithLegacyOptions() {
		cmd.Env = append(cmd.Env, legacyOptionsEnv+"=1")
	}
	// Place the child in its own process group so OS signals (e.g. Ctrl-C)
	// sent to the parent are not automatically forwarded to the child.
	cmd.SysProcAttr = newProcessGroupAttr()
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stderr
	cmd.Stderr = stderr

	return cmd, nil
}

// Name returns the name of the shim
func (m *shimManager) Name() string {
	return m.name
}

// Start starts a shim instance for 'containerd-shim-lcow-v2'.
// This shim relies on containerd's Sandbox API to start a sandbox.
// There can be following scenarios that will launch a shim-
//
// 1. Containerd Sandbox Controller calls the Start command to start
// the sandbox for the pod. All the container create requests will
// set the SandboxID via `WithSandbox` ContainerOpts. Thereby, the
// container create request within the pod will be routed directly to the
// shim without calling the start command again.
//
// NOTE: This shim will not support routing the create request to an existing
// shim based on annotations like `io.kubernetes.cri.sandbox-id`.
func (m *shimManager) Start(ctx context.Context, id string, opts shim.StartOpts) (_ shim.BootstrapParams, retErr error) {
	// We cant write anything to stdout/stderr for this cmd.
	logrus.SetOutput(io.Discard)

	var params shim.BootstrapParams
	params.Version = 3
	params.Protocol = "ttrpc"

	cwd, err := os.Getwd()
	if err != nil {
		return params, fmt.Errorf("failed to get current working directory: %w", err)
	}

	f, err := os.Create(filepath.Join(cwd, "panic.log"))
	if err != nil {
		return params, fmt.Errorf("failed to create panic log file: %w", err)
	}
	defer f.Close()

	ns, err := namespaces.NamespaceRequired(ctx)
	if err != nil {
		return params, fmt.Errorf("failed to get namespace from context: %w", err)
	}

	// Prepare the address the serve process will listen on and the means of
	// learning that it is ready to accept connections.
	address, socketArg, waitReady, cleanup, err := prepareServe(ctx, ns, id)
	if err != nil {
		return params, err
	}
	defer cleanup()

	// Create the serve command.
	cmd, err := newCommand(ctx, id, opts.Address, socketArg, f)
	if err != nil {
		return params, err
	}

	if err = cmd.Start(); err != nil {
		return params, err
	}

	defer func() {
		if retErr != nil {
			_ = cmd.Process.Kill()
		}
	}()

	// Block until the child is ready to serve.
	if err := waitReady(cmd); err != nil {
		return params, err
	}

	params.Address = address
	return params, nil
}

// Stop tears down a running shim instance identified by id.
// It reads and logs any panic messages written to panic.log, then tries to
// terminate the associated HCS compute system and waits up to 30 seconds for
// it to exit.
func (m *shimManager) Stop(ctx context.Context, id string) (resp shim.StopStatus, err error) {
	ctx, span := ot.StartSpan(ctx, "delete")
	defer span.End()
	defer func() { ot.SetSpanStatus(span, err) }()

	var bundlePath string
	if opts, ok := ctx.Value(shim.OptsKey{}).(shim.Opts); ok {
		bundlePath = opts.BundlePath
	}

	if bundlePath == "" {
		return resp, fmt.Errorf("bundle path not found in context")
	}

	// hcsshim shim writes panic logs in the bundle directory in a file named "panic.log"
	// log those messages (if any) on stderr so that it shows up in containerd's log.
	// This should be done as the first thing so that we don't miss any panic logs even if
	// something goes wrong during delete op.
	// The file can be very large so read only first 1MB of data.
	readLimit := int64(memory.MiB) // 1MB
	logBytes, err := limitedRead(filepath.Join(bundlePath, "panic.log"), readLimit)
	if err == nil && len(logBytes) > 0 {
		if int64(len(logBytes)) == readLimit {
			logrus.Warnf("shim panic log file %s is larger than 1MB, logging only first 1MB", filepath.Join(bundlePath, "panic.log"))
		}
		logrus.WithField("log", string(logBytes)).Warn("found shim panic logs during delete")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		logrus.WithError(err).Warn("failed to open shim panic log")
	}

	// The sandbox service creates the HCS system as <sandboxID>@vm.
	if err := terminateVM(ctx, fmt.Sprintf("%s@vm", id)); err != nil {
		return resp, err
	}
	removeShimSocket(ctx, id)

	resp = shim.StopStatus{
		ExitedAt: time.Now(),
		// 255 exit code is used by convention to indicate unknown exit reason.
		ExitStatus: 255,
	}
	return resp, nil
}

// limitedRead reads at max `readLimitBytes` bytes from the file at path `filePath`. If the file has
// more than `readLimitBytes` bytes of data then first `readLimitBytes` will be returned.
// Read at most readLimitBytes so delete does not flood logs.
func limitedRead(filePath string, readLimitBytes int64) ([]byte, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("open file %s: %w", filePath, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return []byte{}, fmt.Errorf("stat file %s: %w", filePath, err)
	}
	if fi.Size() < readLimitBytes {
		readLimitBytes = fi.Size()
	}
	buf := make([]byte, readLimitBytes)
	_, err = f.Read(buf)
	if err != nil {
		return []byte{}, fmt.Errorf("read file %s: %w", filePath, err)
	}
	return buf, nil
}

// Info returns runtime information about this shim including its name, version,
// git commit, OCI spec version, and any runtime options decoded from optionsR.
func (m *shimManager) Info(_ context.Context, optionsR io.Reader) (*types.RuntimeInfo, error) {
	info := &types.RuntimeInfo{
		Name: m.name,
		Version: &types.RuntimeVersion{
			Version: fmt.Sprintf("%s\ncommit: %s\nspec: %s", hcsversion.Version, hcsversion.Commit, specs.Version),
		},
		Annotations: nil,
	}

	opts, err := shim.ReadRuntimeOptions[*runhcsopts.Options](optionsR)
	if err != nil {
		if !errors.Is(err, errdefs.ErrNotFound) {
			return nil, fmt.Errorf("failed to read runtime options (*options.Options): %w", err)
		}
	}
	if opts != nil {
		info.Options, err = typeurl.MarshalAnyToProto(opts)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal %T: %w", opts, err)
		}
	}

	return info, nil
}
