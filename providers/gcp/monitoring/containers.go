package monitoring

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the alert policies, channels and other resources of the project.
// An alarm of the Go library has a bare name and belongs to no project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.gcpMu.Lock()
	defer m.gcpMu.Unlock()

	containers.DeleteProjectKeys(in.Project, m.resources, m.channels)

	prefix := "projects/" + in.Project + "/"
	_, err := m.alarms.DeleteWhere(func(name string, _ *alarmData) (bool, error) { return strings.HasPrefix(name, prefix), nil })

	return err
}
