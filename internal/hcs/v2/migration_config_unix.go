//go:build linux || darwin

package hcsv2

// MigrationConfig holds parameters for starting a compute system as a live migration
// destination, or for initiating the source side of a live migration.
type MigrationConfig struct {
	// Socket is the file descriptor of the live migration transport socket.
	Socket int
	// SessionID identifies the migration session.
	SessionID uint32
}
