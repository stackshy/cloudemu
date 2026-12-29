package driver

import (
	"cmp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// CheckGCPReplication requires the replication of a global secret. The portable
// create allows none, so CreateSecret can't refuse it.
func CheckGCPReplication(given bool) error {
	if given {
		return nil
	}

	return cerrors.NewReason(cerrors.InvalidArgument, "invalidArgument", "replication is required")
}

// GCPState returns the state of a version. One without a state is enabled.
func (v *SecretVersion) GCPState() string { return cmp.Or(v.State, VersionEnabled) }
