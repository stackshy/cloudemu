package loadbalancer

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the load balancing resources of the project.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	containers.DeleteProjectKeys(in.Project, m.gcpResources, m.managedGroups, m.rules, m.listeners)

	for _, id := range m.lbs.Keys() {
		if !containers.InProject(id, in.Project) {
			continue
		}

		if err := m.DeleteLoadBalancer(ctx, id); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	for _, id := range m.tgs.Keys() {
		if !containers.InProject(id, in.Project) {
			continue
		}

		if err := m.DeleteTargetGroup(ctx, id); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	return nil
}

// PurgePhase implements scope.PurgePhaser: a forwarding rule holds an address of a network.
func (*Mock) PurgePhase() int { return scope.PurgePhaseNetworkUsers }
