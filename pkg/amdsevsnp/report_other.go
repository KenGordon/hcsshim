//go:build !linux && !windows

package amdsevsnp

import "errors"

var errNotSupported = errors.New("SEV-SNP is not supported on this host")

// IsSNP reports whether the current machine is an SNP guest: never on this
// host.
func IsSNP() (bool, error) {
	return false, nil
}

// FetchRawSNPReport is not supported on this host.
func FetchRawSNPReport(reportData []byte) ([]byte, error) {
	return nil, errNotSupported
}

// CheckDriverError is not supported on this host.
func CheckDriverError() error {
	return errNotSupported
}
