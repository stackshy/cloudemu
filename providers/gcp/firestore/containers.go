package firestore

import (
	"context"
	"maps"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the databases with their documents and indexes of the project.
// A table of the Go library has a bare name and belongs to no project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	containers.DeleteProjectKeys(in.Project, m.admin.databases, m.admin.indexes, m.admin.fields)

	prefix := firestorevalue.ProjectPrefix(in.Project)

	maps.DeleteFunc(m.collections, func(key string, _ *collectionData) bool { return strings.HasPrefix(key, prefix) })
	maps.DeleteFunc(m.databases, func(key string, _ bool) bool { return strings.HasPrefix(key, prefix) })

	return nil
}
