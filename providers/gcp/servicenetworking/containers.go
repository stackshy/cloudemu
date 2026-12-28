package servicenetworking

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

// SetProjectNumberResolver lets a purge find the connections whose network names
// the project by its number, as Terraform sends it. The factory calls it once,
// before the provider is used.
func (m *Mock) SetProjectNumberResolver(fn func(number string) (string, bool)) { m.projectID = fn }

// Purge implements scope.Purger: it deletes the private connections of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	containers.DeleteProjectKeys(in.Project, m.connections)

	if m.projectID == nil {
		return nil
	}

	_, err := m.connections.DeleteWhere(func(network string, _ driver.Connection) (bool, error) {
		number, _, _ := strings.Cut(strings.TrimPrefix(network, "projects/"), "/")
		id, ok := m.projectID(number)

		return ok && id == in.Project, nil
	})

	return err
}
