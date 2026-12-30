package datacatalog

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the entry groups, entries, tag templates and tags of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	containers.DeleteProjectKeys(in.Project, m.entryGroups, m.entries, m.tagTemplates, m.tags)

	return nil
}
