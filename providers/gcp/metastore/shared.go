package metastore

// The server picks one of the services that share a REST path with these
// lookups, before the call the client made. They are no operation of the API, so
// an interceptor neither sees them nor changes which service answers.

// OwnsService reports whether this store holds the named service.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsService(project, location, id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.services.Has(resourceName(project, location, id))
}
