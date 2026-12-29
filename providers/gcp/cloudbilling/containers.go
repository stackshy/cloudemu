package cloudbilling

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the billing link of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.projectInfo, in.Project)

	return nil
}
