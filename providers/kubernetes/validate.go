package kubernetes

import (
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// CheckClusters returns an error that names every cluster of uids, a map from
// the name a control plane knows a cluster by to its UID here, that s does not
// hold. A nil s is a server without a data plane: there is nothing to check.
func (s *APIServer) CheckClusters(kind string, uids map[string]string) error {
	if s == nil {
		return nil
	}

	var missing []string

	for _, name := range slices.Sorted(maps.Keys(uids)) {
		if s.Lookup(uids[name]) == nil {
			missing = append(missing, name+" (data plane "+uids[name]+")")
		}
	}

	if len(missing) == 0 {
		return nil
	}

	return cerrors.Newf(cerrors.FailedPrecondition, "%s clusters without their Kubernetes data plane: %s", kind, strings.Join(missing, ", "))
}
