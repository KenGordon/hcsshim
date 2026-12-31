package shim

import (
	"fmt"
	"os"
)

// socketPathLimit is the usable length of sun_path on macOS (104 bytes,
// including the terminating NUL).
const socketPathLimit = 103

// DefaultSocketRoot is where the shim places its sockets. macOS has no /run
// and containerd runs as the user there, so it is a short per-user directory
// under /tmp.
var DefaultSocketRoot = fmt.Sprintf("/tmp/hcsshim-%d/s", os.Getuid())
