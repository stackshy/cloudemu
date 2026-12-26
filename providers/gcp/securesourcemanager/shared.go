package securesourcemanager

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/securesourcemanager/driver"
)

// The server picks one of the services that share a REST path with these
// lookups, before the call the client made. They are no operation of the API, so
// an interceptor neither sees them nor changes which service answers.

// OwnsInstance reports whether this store holds the named instance.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsInstance(project, location, id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.instances.Has(resourceName(instancesColl, project, location, id))
}

// HasInstances reports whether this store holds any instance in the project and location.
//
//cloudemu:nointercept route probe
func (m *Mock) HasInstances(project, location string) bool {
	return m.hasAny(m.instances, resourceName(instancesColl, project, location, ""))
}

// OwnsRepository reports whether this store holds the named repository.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsRepository(project, location, id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.repositories.Has(resourceName(repositoriesColl, project, location, id))
}

// HasRepositories reports whether this store holds any repository in the project and location.
//
//cloudemu:nointercept route probe
func (m *Mock) HasRepositories(project, location string) bool {
	return m.hasAny(m.repositories, resourceName(repositoriesColl, project, location, ""))
}

// hasAny reports whether store holds a resource whose name starts with prefix.
func (m *Mock) hasAny(store *memstore.Store[ssmdriver.Resource], prefix string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return store.Any(func(key string, _ ssmdriver.Resource) bool { return strings.HasPrefix(key, prefix) })
}
