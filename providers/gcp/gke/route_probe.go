package gke

// The server picks one of the services that share a REST path with these
// lookups, before the call the client made. They are no operation of the API, so
// an interceptor neither sees them nor changes which service answers.

// OwnsCluster reports whether this store holds the named cluster in the location.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsCluster(location, name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.clusters.Has(clusterKey(location, name))
}

// HasClusters reports whether this store holds any cluster in the location
// ("-" for all).
//
//cloudemu:nointercept route probe
func (m *Mock) HasClusters(location string) bool {
	return m.anyCluster(func(c *Cluster) bool {
		return location == "" || location == "-" || c.Location == location
	})
}

// HasClusterNamed reports whether this store holds a cluster with the name in
// any location.
//
//cloudemu:nointercept route probe
func (m *Mock) HasClusterNamed(name string) bool {
	return name != "" && m.anyCluster(func(c *Cluster) bool { return c.Name == name })
}

// HasOperation reports whether this store recorded the operation, so the handler
// claims only polls of its own operations.
//
//cloudemu:nointercept route probe
func (m *Mock) HasOperation(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.operations.Has(name)
}

// anyCluster reports whether a stored cluster satisfies match.
func (m *Mock) anyCluster(match func(*Cluster) bool) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.clusters.Any(func(_ string, c Cluster) bool { return match(&c) }) //nolint:gocritic // Any passes the stored value
}
