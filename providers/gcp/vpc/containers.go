package vpc

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the networks and everything in them of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	_, err := m.netResources.DeleteWhere(func(_ string, r *driver.GCPNetResource) (bool, error) { return r.Project == in.Project, nil })
	if err != nil {
		return err
	}

	containers.DeleteProjectKeys(in.Project,
		m.firewalls, m.addresses, m.endpoints, m.natGateways, m.flowLogs, m.igws, m.eips, m.peerings,
		m.rtAssocs, m.routeTables, m.networkACLs, m.securityGroups, m.subnets, m.vpcs, m.defaulted,
	)

	return nil
}

// PurgePhase implements scope.PurgePhaser: nothing uses the networks any more.
func (*Mock) PurgePhase() int { return scope.PurgePhaseNetwork }
