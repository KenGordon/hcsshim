//go:build windows && lcow

package lcow

import "github.com/Microsoft/hcsshim/internal/security"

// grantVMGroupAccess gives the Hyper-V VM group full access to filename.
func grantVMGroupAccess(filename string) error {
	return security.GrantVmGroupAccessWithMask(filename, security.AccessMaskAll)
}
