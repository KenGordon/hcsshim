package openvmm

import (
	"fmt"
	"os"
)

// DefaultStateRoot is where StateDirFor puts per-VM state directories. macOS
// has no /run, the shim runs as the user, and Unix socket paths are limited
// to 104 bytes, so it is a short per-user directory under /tmp.
var DefaultStateRoot = fmt.Sprintf("/tmp/hcsshim-%d/vm", os.Getuid())
