package gcs

import "github.com/Microsoft/go-winio/pkg/guid"

// VsockServiceID returns the Hyper-V socket service ID that corresponds to
// vsock port `port`, as go-winio's VsockServiceID does on Windows. Hybrid
// vsock relays (OpenVMM's --vmbus-vsock-path) name host Unix sockets after
// it.
func VsockServiceID(port uint32) guid.GUID {
	return guid.GUID{
		Data1: port,
		Data2: 0xfacb,
		Data3: 0x11e6,
		Data4: [8]byte{0xbd, 0x58, 0x64, 0x00, 0x6a, 0x79, 0x86, 0xd3},
	}
}
