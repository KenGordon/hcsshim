package plan9server

// Share is a host directory served to the guest under Name, the attach name
// (HCS's AccessName). If AllowedFiles is set, only those entries of Path are
// visible (HCS's RestrictFileAccess).
type Share struct {
	Name         string
	Path         string
	ReadOnly     bool
	AllowedFiles []string
}
