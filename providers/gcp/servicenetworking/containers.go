package servicenetworking

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the private connections of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	containers.DeleteProjectKeys(in.Project, m.connections)

	return nil
}
