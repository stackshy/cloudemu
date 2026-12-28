package monitoring

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the alert policies, channels and other resources of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.gcpMu.Lock()
	defer m.gcpMu.Unlock()

	containers.DeleteProjectKeys(in.Project, m.resources, m.channels, m.alarms)

	return nil
}
