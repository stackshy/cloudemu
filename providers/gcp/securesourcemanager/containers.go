package securesourcemanager

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the instances and repositories of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	containers.DeleteProjectKeys(in.Project, m.instances, m.repositories, m.branchRules)

	return nil
}
