package filestore

import (
	"context"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the instances of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	maps.DeleteFunc(m.instances, func(key string, _ *driver.Instance) bool { return containers.InProject(key, in.Project) })

	return nil
}
