package lcow

// grantVMGroupAccess is a no-op on Linux hosts: the VMM runs as the shim's
// user, which already owns the files.
func grantVMGroupAccess(string) error { return nil }
