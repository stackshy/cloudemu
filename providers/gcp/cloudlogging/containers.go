package cloudlogging

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the logs, sinks, metrics, buckets and views of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	containers.DeleteProjectKeys(in.Project, m.groups, m.sinks, m.metrics, m.buckets, m.views)

	return nil
}
