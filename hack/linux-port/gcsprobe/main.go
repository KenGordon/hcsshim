// gcsprobe is a minimal Linux host-side GCS bridge probe for the Linux-host
// port. It listens on an OpenVMM hybrid-vsock Unix socket for the guest's GCS
// bridge connection and runs the same cold-start sequence as the Windows host
// (internal/gcs GuestConnection.connect): NegotiateProtocol, then Create and
// Start on the null container when the guest asks for them.
//
// It also serves the guest's other vsock ports (see ports.go): entropy for
// init's -e option, and vsockexec text streams such as boot progress on 2056.
//
// It is a bring-up tool, not the host implementation; it reuses only the wire
// types in internal/gcs/prot.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"time"

	"github.com/Microsoft/hcsshim/internal/gcs/prot"
)

const (
	protocolVersion = 4
	nullContainerID = "00000000-0000-0000-0000-000000000000"
)

// hvsockServiceID returns the Hyper-V socket service GUID for a vsock port,
// which OpenVMM appends to --vmbus-vsock-path to name the host Unix socket.
func hvsockServiceID(port uint32) string {
	return fmt.Sprintf("%08x-facb-11e6-bd58-64006a7986d3", port)
}

type conn struct {
	rw     io.ReadWriter
	nextID int64
}

func (c *conn) rpc(proc prot.RPCProc, req, resp interface{}) (time.Duration, error) {
	c.nextID++
	id := c.nextID
	var buf bytes.Buffer
	var h [prot.HdrSize]byte
	binary.LittleEndian.PutUint32(h[prot.HdrOffType:], uint32(prot.MsgType(proc)|prot.MsgTypeRequest))
	binary.LittleEndian.PutUint64(h[prot.HdrOffID:], uint64(id))
	buf.Write(h[:])
	if err := json.NewEncoder(&buf).Encode(req); err != nil {
		return 0, err
	}
	binary.LittleEndian.PutUint32(buf.Bytes()[prot.HdrOffSize:], uint32(buf.Len()))
	start := time.Now()
	if _, err := buf.WriteTo(c.rw); err != nil {
		return 0, fmt.Errorf("write %s: %w", proc, err)
	}
	for {
		typ, rid, body, err := readMessage(c.rw)
		if err != nil {
			return 0, fmt.Errorf("read %s response: %w", proc, err)
		}
		if typ&prot.MsgTypeMask != prot.MsgTypeResponse || rid != id {
			log.Printf("ignoring %s id=%d: %s", typ, rid, body)
			continue
		}
		if prot.RPCProc(typ&^prot.MsgTypeMask) != proc {
			return 0, fmt.Errorf("response type %s for %s", typ, proc)
		}
		log.Printf("%s response (%s): %s", proc, time.Since(start), bytes.TrimSpace(body))
		if err := json.Unmarshal(body, resp); err != nil {
			return 0, fmt.Errorf("decode %s response: %w", proc, err)
		}
		return time.Since(start), nil
	}
}

func readMessage(r io.Reader) (prot.MsgType, int64, []byte, error) {
	var h [prot.HdrSize]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, 0, nil, err
	}
	typ := prot.MsgType(binary.LittleEndian.Uint32(h[prot.HdrOffType:]))
	n := binary.LittleEndian.Uint32(h[prot.HdrOffSize:])
	id := int64(binary.LittleEndian.Uint64(h[prot.HdrOffID:]))
	if n < prot.HdrSize || n > prot.MaxMsgSize {
		return 0, 0, nil, fmt.Errorf("invalid message size %d", n)
	}
	b := make([]byte, n-prot.HdrSize)
	if _, err := io.ReadFull(r, b); err != nil {
		return 0, 0, nil, err
	}
	return typ, id, b, nil
}

func checkResult(proc prot.RPCProc, r *prot.ResponseBase) error {
	if r.Result != 0 {
		return fmt.Errorf("%s failed: result 0x%08x: %s", proc, uint32(r.Result), r.ErrorMessage)
	}
	return nil
}

// serveBridge accepts the guest's GCS bridge connection on l, runs the cold
// start and then holds the bridge open. During the hold, during (if set) runs
// alongside; its error fails the probe.
func serveBridge(l *net.UnixListener, timeout, hold time.Duration, during func() error) error {
	if err := l.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	uc, err := l.AcceptUnix()
	if err != nil {
		return fmt.Errorf("accept GCS bridge: %w", err)
	}
	defer uc.Close()
	accepted := time.Now()
	log.Printf("GCS bridge connected")
	if err := uc.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	c := &conn{rw: uc}

	var neg prot.NegotiateProtocolResponse
	if _, err := c.rpc(prot.RPCNegotiateProtocol, &prot.NegotiateProtocolRequest{
		RequestBase:    prot.RequestBase{ContainerID: nullContainerID},
		MinimumVersion: protocolVersion,
		MaximumVersion: protocolVersion,
	}, &neg); err != nil {
		return err
	}
	if err := checkResult(prot.RPCNegotiateProtocol, &neg.ResponseBase); err != nil {
		return err
	}
	if neg.Version != protocolVersion {
		return fmt.Errorf("negotiated version %d, want %d", neg.Version, protocolVersion)
	}
	caps, _ := json.Marshal(neg.Capabilities)
	log.Printf("negotiated protocol v%d; os=%q capabilities=%s", neg.Version, neg.Capabilities.RuntimeOsType, caps)

	if neg.Capabilities.SendHostCreateMessage {
		var resp prot.ResponseBase
		if _, err := c.rpc(prot.RPCCreate, &prot.ContainerCreate{
			RequestBase:     prot.RequestBase{ContainerID: nullContainerID},
			ContainerConfig: prot.AnyInString{Value: &prot.UvmConfig{SystemType: "Container"}},
		}, &resp); err != nil {
			return err
		}
		if err := checkResult(prot.RPCCreate, &resp); err != nil {
			return err
		}
		if neg.Capabilities.SendHostStartMessage {
			var resp prot.ResponseBase
			if _, err := c.rpc(prot.RPCStart, &prot.RequestBase{ContainerID: nullContainerID}, &resp); err != nil {
				return err
			}
			if err := checkResult(prot.RPCStart, &resp); err != nil {
				return err
			}
		}
	}
	log.Printf("GCS cold start complete %s after connect", time.Since(accepted))

	duringErr := make(chan error, 1)
	if during != nil {
		go func() { duringErr <- during() }()
	} else {
		duringErr <- nil
	}
	if hold > 0 {
		// Keep the bridge open, logging any guest notifications.
		_ = uc.SetDeadline(time.Now().Add(hold))
		for {
			typ, id, b, err := readMessage(uc)
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					break
				}
				// The VM shutting down closes the bridge; the cold start already passed.
				log.Printf("bridge closed during hold: %v", err)
				break
			}
			log.Printf("guest message %s id=%d: %s", typ, id, bytes.TrimSpace(b))
		}
	}
	return <-duringErr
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
	flag.Parse()
	log.SetFlags(log.Ltime | log.Lmicroseconds)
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
	var during func() error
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
			os.Exit(1)
		}
		defer vm.teardown(context.Background())
		if vo.scsiTest {
			during = func() error {
				return vm.scsiHotplugTest(context.Background(), vo.workDir, side, 30*time.Second)
			}
		}
	}
	err = serveBridge(bl, *timeout, *hold, during)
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
