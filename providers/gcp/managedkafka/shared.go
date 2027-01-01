package managedkafka

import (
	"strings"

	mkdriver "github.com/stackshy/cloudemu/v2/services/managedkafka/driver"
)

// The server picks one of the services that share a REST path with these
// lookups, before the call the client made. They are no operation of the API, so
// an interceptor neither sees them nor changes which service answers.

// OwnsCluster reports whether this store holds the named cluster.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsCluster(project, location, id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.clusters.Has(clusterName(project, location, id))
}

// HasClusters reports whether this store holds any cluster in the project and location.
//
//cloudemu:nointercept route probe
func (m *Mock) HasClusters(project, location string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := clusterName(project, location, "")

	return m.clusters.Any(func(key string, _ mkdriver.Cluster) bool { return strings.HasPrefix(key, prefix) })
}
