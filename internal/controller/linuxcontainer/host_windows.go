//go:build windows && lcow

package linuxcontainer

import (
	"github.com/Microsoft/go-winio/pkg/fs"

	"github.com/Microsoft/hcsshim/internal/wclayer"
)

// grantVMAccess and resolvePath are converted to vars for unit testing.
var (
	grantVMAccess = wclayer.GrantVmAccess
	resolvePath   = fs.ResolvePath
)
