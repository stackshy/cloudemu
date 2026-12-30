package cloudids

import (
	"strings"

	idsdriver "github.com/stackshy/cloudemu/v2/services/cloudids/driver"
)

// The server picks one of the services that share a REST path with these
// lookups, before the call the client made. They are no operation of the API, so
// an interceptor neither sees them nor changes which service answers.

// OwnsEndpoint reports whether this store holds the named endpoint.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsEndpoint(project, location, id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.endpoints.Has(resourceName(project, location, id))
}

// HasEndpoints reports whether this store holds any endpoint in the project and location.
//
//cloudemu:nointercept route probe
func (m *Mock) HasEndpoints(project, location string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := resourceName(project, location, "")

	return m.endpoints.Any(func(key string, _ idsdriver.Resource) bool { return strings.HasPrefix(key, prefix) })
}
