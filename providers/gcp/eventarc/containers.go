package eventarc

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the channels and other resources, and the triggers of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	containers.DeleteProjectKeys(in.Project, m.resources)

	_, err := m.buses.DeleteWhere(func(name string, _ *busData) (bool, error) {
		return strings.HasSuffix(name, "."+in.Project), nil
	})

	return err
}
