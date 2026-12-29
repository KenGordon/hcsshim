package schemaversion

import (
	"encoding/json"

	hcsschema "github.com/Microsoft/hcsshim/internal/hcs/schema2"
)

// SchemaV10 makes it easy for callers to get a v1.0 schema version object
func SchemaV10() *hcsschema.Version {
	return &hcsschema.Version{Major: 1, Minor: 0}
}

// SchemaV21 makes it easy for callers to get a v2.1 schema version object
func SchemaV21() *hcsschema.Version {
	return &hcsschema.Version{Major: 2, Minor: 1}
}

// SchemaV25  makes it easy for callers to get a v2.5 schema version object.
func SchemaV25() *hcsschema.Version {
	return &hcsschema.Version{Major: 2, Minor: 5}
}

// IsV10 determines if a given schema version object is 1.0. This was the only thing
// supported in RS1..3. It lives on in RS5, but will be deprecated in a future release.
func IsV10(sv *hcsschema.Version) bool {
	if sv.Major == 1 && sv.Minor == 0 {
		return true
	}
	return false
}

// IsV21 determines if a given schema version object is 2.0. This was introduced in
// RS4, but not fully implemented. Recommended for applications using HCS in RS5
// onwards.
func IsV21(sv *hcsschema.Version) bool {
	if sv.Major == 2 && sv.Minor == 1 {
		return true
	}
	return false
}

// V25 schema introduced much later. Required to support SNP.
func IsV25(sv *hcsschema.Version) bool {
	if sv.Major == 2 && sv.Minor == 5 {
		return true
	}
	return false
}

// String returns a JSON encoding of a schema version object
func String(sv *hcsschema.Version) string {
	b, err := json.Marshal(sv)
	if err != nil {
		return ""
	}
	return string(b[:])
}
