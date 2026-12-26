package alloydb

// The server picks one of the services that share a REST path with these
// lookups, before the call the client made. They are no operation of the API, so
// an interceptor neither sees them nor changes which service answers.

// OwnsCluster reports whether this store holds the named cluster. The store keys clusters by id alone.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsCluster(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.clusters.Has(id)
}

// HasClusters reports whether this store holds any cluster.
//
//cloudemu:nointercept route probe
func (m *Mock) HasClusters() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.clusters.Len() > 0
}
