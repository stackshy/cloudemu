package cloudtasks

import (
	"context"
	"maps"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the queues and tasks of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	containers.DeleteProjectKeys(in.Project, m.queues, m.tasks)
	maps.DeleteFunc(m.queueTombs, func(key string, _ time.Time) bool { return containers.InProject(key, in.Project) })
	maps.DeleteFunc(m.taskTombs, func(key string, _ time.Time) bool { return containers.InProject(key, in.Project) })

	return nil
}
