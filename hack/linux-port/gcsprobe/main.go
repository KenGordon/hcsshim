// gcsprobe is a Linux host-side bring-up tool for the Linux-host port. It
// listens on OpenVMM hybrid-vsock Unix sockets for the guest's GCS bridge
// connection and connects to GCS with internal/gcs (GuestConnection), the
// same client the Windows host uses.
//
// It also serves the guest's other vsock ports (see ports.go): entropy for
// init's -e option, and vsockexec text streams such as boot progress on 2056.
// With -vmservice it creates the VM through OpenVMM's ttrpc VM service
// (vm.go), and can hot-plug test disks (-scsi-test) or run a container from an
// OCI image archive (-container-test, container.go). With -vmmanager it boots
// and runs the container through the shim's vmmanager and guestmanager
// instead (manager.go).
//
// It is a bring-up tool, not the host implementation.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/Microsoft/hcsshim/internal/gcs"
	"github.com/Microsoft/hcsshim/internal/gcs/prot"
)

// hvsockServiceID returns the Hyper-V socket service GUID for a vsock port,
// which OpenVMM appends to --vmbus-vsock-path to name the host Unix socket.
func hvsockServiceID(port uint32) string {
	return gcs.VsockServiceID(port).String()
}

// serveBridge accepts the guest's GCS bridge connection on l and connects to
// GCS with internal/gcs. during (if set) then runs with the connection; the
// bridge is held open until hold has passed since the connection, or the
// guest closes it.
func serveBridge(l *net.UnixListener, prefix string, timeout, hold time.Duration, during func(*gcs.GuestConnection) error) error {
	if err := l.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	uc, err := l.AcceptUnix()
	if err != nil {
		return fmt.Errorf("accept GCS bridge: %w", err)
	}
	accepted := time.Now()
	log.Printf("GCS bridge connected")

	logger := logrus.New()
	logger.SetOutput(os.Stderr)
	logger.SetLevel(logrus.InfoLevel)
	gcc := &gcs.GuestConnectionConfig{
		Conn: uc,
		Log:  logrus.NewEntry(logger),
		IoListen: func(port uint32) (net.Listener, error) {
			return listenHybrid(prefix, port)
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	gc, err := gcc.Connect(ctx, true)
	cancel()
	if err != nil {
		return fmt.Errorf("GCS connect: %w", err)
	}
	defer gc.Close()
	caps, _ := json.Marshal(gc.Capabilities())
	log.Printf("GCS connected (internal/gcs) in %s: protocol v%d os=%q guest capabilities=%s",
		time.Since(accepted), gc.Protocol(), gc.OS(), caps)

	var duringErr error
	if during != nil {
		duringErr = during(gc)
	}
	for time.Since(accepted) < hold && gc.IsBridgeConnected() {
		time.Sleep(200 * time.Millisecond)
	}
	if !gc.IsBridgeConnected() {
		log.Printf("bridge closed by the guest")
	}
	return duringErr
}

var exitCode int

func main() {
	probeMain()
	os.Exit(exitCode)
}

func probeMain() {
	prefix := flag.String("vsock-path", "", "OpenVMM --vmbus-vsock-path prefix")
	timeout := flag.Duration("timeout", 60*time.Second, "bound for the guest to connect and for each response")
	hold := flag.Duration("hold", 0, "keep the bridge open this long after cold start")
	entropyPort := flag.Uint("entropy-port", 0, "serve init's entropy seeding on this vsock port (hcsshim uses 1)")
	logDir := flag.String("log-dir", ".", "directory for vsock-<port>.log files")
	var logPorts portList
	flag.Var(&logPorts, "log-port", "record a vsockexec text stream from this vsock port (repeatable; for example 2056, 109)")
	var vo vmOptions
	flag.StringVar(&vo.rpc, "vmservice", "", "create the VM through the OpenVMM ttrpc VM service at this socket instead of expecting an already started VM")
	flag.StringVar(&vo.kernel, "kernel", "", "guest kernel (with -vmservice)")
	flag.StringVar(&vo.initrd, "initrd", "", "guest initrd (with -vmservice)")
	flag.StringVar(&vo.cmdline, "cmdline", "", "guest kernel command line (with -vmservice)")
	flag.UintVar(&vo.cpus, "cpus", 2, "guest processors (with -vmservice)")
	flag.Uint64Var(&vo.memoryMB, "memory-mb", 1024, "guest memory (with -vmservice)")
	flag.BoolVar(&vo.scsiTest, "scsi-test", false, "after the cold start, hot-add and remove test disks and check the guest sees them (with -vmservice; needs -log-port 2056)")
	image := flag.String("container-test", "", "after the cold start, run a container from this OCI image archive (ctr images export) and check its output (with -vmservice or -vmmanager)")
	useManager := flag.Bool("vmmanager", false, "boot through the shim's vmmanager (which runs OpenVMM itself) and guestmanager instead of the raw VM service; -vsock-path and -vmservice are not used")
	openvmmPath := flag.String("openvmm", "openvmm", "OpenVMM binary (with -vmmanager)")
	flag.Parse()
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	if *useManager {
		if err := managerMain(vo, *openvmmPath, *logDir, logPorts, uint32(*entropyPort), *image, *timeout, *hold); err != nil {
			log.Printf("FAIL: %v", err)
			exitCode = 1
			return
		}
		log.Printf("PASS")
		return
	}
	if *prefix == "" {
		log.Fatal("-vsock-path is required")
	}
	side, err := serveSidePorts(*prefix, *logDir, logPorts, uint32(*entropyPort))
	if err != nil {
		log.Fatal(err)
	}
	bl, err := listenHybrid(*prefix, prot.LinuxGcsVsockPort)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening for GCS bridge on %s", bl.Addr())
	var tests []func(*gcs.GuestConnection) error
	if vo.rpc != "" {
		vo.workDir = *logDir
		ctx, cancel := context.WithTimeout(context.Background(), *timeout)
		vm, err := dialVMService(ctx, vo.rpc)
		if err == nil {
			err = vm.create(ctx, vo, *prefix)
			if err != nil {
				vm.teardown(context.Background())
			}
		}
		cancel()
		if err != nil {
			side.close()
			log.Printf("FAIL: %v", err)
			exitCode = 1
			return
		}
		defer vm.teardown(context.Background())
		if vo.scsiTest {
			tests = append(tests, func(*gcs.GuestConnection) error {
				return vm.scsiHotplugTest(context.Background(), vo.workDir, side, 30*time.Second)
			})
		}
		if *image != "" {
			tests = append(tests, func(gc *gcs.GuestConnection) error {
				return containerTest(context.Background(), probeHost{gc, vm}, *image, vo.workDir, *timeout)
			})
		}
	} else if vo.scsiTest || *image != "" {
		log.Fatal("-scsi-test and -container-test need -vmservice")
	}
	err = serveBridge(bl, *prefix, *timeout, *hold, func(gc *gcs.GuestConnection) error {
		for _, t := range tests {
			if err := t(gc); err != nil {
				return err
			}
		}
		return nil
	})
	bl.Close()
	if stages := side.close(); len(stages) > 0 {
		log.Printf("stages: %s (last: %s)", strings.Join(stages, ", "), stages[len(stages)-1])
	} else if len(logPorts) > 0 {
		log.Printf("stages: none")
	}
	if err != nil {
		log.Printf("FAIL: %v", err)
		exitCode = 1
		return
	}
	log.Printf("PASS")
}
