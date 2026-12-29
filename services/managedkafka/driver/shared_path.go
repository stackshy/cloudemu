package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// CheckClusterIDFree refuses a cluster name owner uses. Google Cloud keeps GKE,
// AlloyDB and Managed Kafka apart by hostname. The emulator serves them on one
// path, so it refuses the second cluster rather than hide one of the two.
func CheckClusterIDFree(name, owner string, used bool) error {
	if !used {
		return nil
	}

	return cerrors.New(cerrors.AlreadyExists, "cluster "+name+" already exists: the id is used by "+owner+
		" cluster on this emulator, which serves GKE, AlloyDB and Managed Kafka clusters on one path")
}
