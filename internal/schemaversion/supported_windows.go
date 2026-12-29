package schemaversion

import (
	"fmt"

	hcsschema "github.com/Microsoft/hcsshim/internal/hcs/schema2"
	"github.com/Microsoft/hcsshim/osversion"
	"github.com/sirupsen/logrus"
)

// isSupported determines if a given schema version is supported
func IsSupported(sv *hcsschema.Version) error {
	if IsV10(sv) {
		return nil
	}
	if IsV21(sv) {
		if osversion.Build() < osversion.RS5 {
			return fmt.Errorf("unsupported on this Windows build")
		}
		return nil
	}

	if IsV25(sv) {
		if osversion.Build() < osversion.LTSC2022 { // pending solution to question over version numbers re osversion.V21H2
			return fmt.Errorf("unsupported on this Windows build")
		}
		return nil
	}
	return fmt.Errorf("unknown schema version %s", String(sv))
}

// DetermineSchemaVersion works out what schema version to use based on build and
// requested option.
func DetermineSchemaVersion(requestedSV *hcsschema.Version) *hcsschema.Version {
	sv := SchemaV10()
	if osversion.Build() >= osversion.RS5 {
		sv = SchemaV21()
	}
	if requestedSV != nil {
		if err := IsSupported(requestedSV); err == nil {
			sv = requestedSV
		} else {
			logrus.WithField("schemaVersion", requestedSV).Warn("Ignoring unsupported requested schema version")
		}
	}
	return sv
}
