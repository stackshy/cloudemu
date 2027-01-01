package compute

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the instances, groups, templates, disks, snapshots and images of the project.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	for _, id := range m.instances.Keys() {
		if !containers.InProject(id, in.Project) {
			continue
		}

		if err := m.removeInstance(ctx, id); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	containers.DeleteProjectKeys(in.Project, m.migs, m.instTemplates, m.volumes, m.snapshots, m.images, m.projectSettings)

	return nil
}

// PurgePhase implements scope.PurgePhaser: the instances hold addresses of the networks.
func (*Mock) PurgePhase() int { return scope.PurgePhaseCompute }
