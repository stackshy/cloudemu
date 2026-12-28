package firestore

import (
	"context"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the databases with their documents and indexes of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	containers.DeleteProjectKeys(in.Project, m.admin.databases, m.admin.indexes, m.admin.fields)
	maps.DeleteFunc(m.collections, func(key string, _ *collectionData) bool { return containers.InProject(key, in.Project) })
	maps.DeleteFunc(m.databases, func(key string, _ bool) bool { return containers.InProject(key, in.Project) })

	return nil
}
