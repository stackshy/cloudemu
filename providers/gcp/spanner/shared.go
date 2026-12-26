package spanner

import (
	"strings"

	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

// The server picks one of the services that share a REST path with these
// lookups, before the call the client made. They are no operation of the API, so
// an interceptor neither sees them nor changes which service answers.

// OwnsInstance reports whether this store holds the instance with the full resource name.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsInstance(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.instances.Has(name)
}

// HasInstances reports whether this store holds any instance in the project.
//
//cloudemu:nointercept route probe
func (m *Mock) HasInstances(project string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := "projects/" + project + "/instances/"

	return m.instances.Any(func(key string, _ spdriver.Instance) bool { return strings.HasPrefix(key, prefix) })
}
