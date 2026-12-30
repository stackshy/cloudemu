package kubernetes

import (
	"strings"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// clusterPath splits a data-plane path into the cluster UID and the
// Kubernetes path below it: /k8s/<uid>/api/v1/pods gives <uid> and
// /api/v1/pods. ok is false when no slash follows the UID.
func clusterPath(p string) (uid, rest string, ok bool) {
	rest = strings.TrimPrefix(p, k8s.PathPrefix)

	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return "", "", false
	}

	return rest[:slash], rest[slash:], true
}
