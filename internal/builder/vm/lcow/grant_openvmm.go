//go:build linux || darwin

package lcow

// grantVMGroupAccess is a no-op on OpenVMM hosts (Linux and macOS): the VMM runs as the shim's
// user, which already owns the files.
func grantVMGroupAccess(string) error { return nil }
