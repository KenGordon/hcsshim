package linuxcontainer

import (
	"context"
	"path/filepath"
)

// grantVMAccess and resolvePath are converted to vars for unit testing.
var (
	// grantVMAccess is a no-op on Linux hosts: the VMM runs as the shim's
	// user, which can already open the disks.
	grantVMAccess = func(context.Context, string, string) error { return nil }
	resolvePath   = filepath.EvalSymlinks
)
