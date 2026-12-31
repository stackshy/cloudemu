package bigtable

import (
	"context"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	btdriver "github.com/stackshy/cloudemu/v2/services/bigtable/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the instances with their tables and backups of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	containers.DeleteProjectKeys(in.Project, m.instances, m.clusters, m.tables, m.appProfiles, m.backups)
	maps.DeleteFunc(m.policies, func(key string, _ btdriver.Policy) bool { return containers.InProject(key, in.Project) })

	return nil
}
