package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// CheckClusterIDFree refuses a cluster id in use. GKE and AlloyDB clusters are on
// one path here, so they share their ids.
func CheckClusterIDFree(id string, used bool) error {
	if !used {
		return nil
	}

	return cerrors.New(cerrors.AlreadyExists, "cluster "+id+" already exists")
}
