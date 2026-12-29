package dataform

import (
	"strings"

	dfdriver "github.com/stackshy/cloudemu/v2/services/dataform/driver"
)

// The server picks one of the services that share a REST path with these
// lookups, before the call the client made. They are no operation of the API, so
// an interceptor neither sees them nor changes which service answers.

// OwnsRepository reports whether this store holds the named repository.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsRepository(project, location, id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.repositories.Has(repoName(project, location, id))
}

// HasRepositories reports whether this store holds any repository in the project and location.
//
//cloudemu:nointercept route probe
func (m *Mock) HasRepositories(project, location string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	prefix := repoName(project, location, "")

	return m.repositories.Any(func(key string, _ dfdriver.Repository) bool { return strings.HasPrefix(key, prefix) })
}
