package synapse

import (
	"context"
	"maps"

	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

func bigDataPools() childKind[driver.BigDataPool] {
	return childKind[driver.BigDataPool]{
		noun: "Big Data pool", segment: "bigDataPools",
		in: func(d *workspaceData) map[string]driver.BigDataPool { return d.BigDataPools },
		fresh: func(id, name string) driver.BigDataPool {
			return driver.BigDataPool{ID: id, Name: name, ProvisioningState: provisioningSucceeded}
		},
	}
}

// CreateOrUpdateBigDataPool creates or replaces a Spark pool.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdateBigDataPool(
	_ context.Context, ws driver.WorkspaceRef, name string, in *driver.BigDataPoolInput,
) (*driver.BigDataPool, error) {
	return putChild(m, bigDataPools(), ws, name, func(p *driver.BigDataPool) {
		p.Location = in.Location
		p.Tags = maps.Clone(in.Tags)
		p.Settings = in.Settings.Clone()
	})
}

// GetBigDataPool returns one Spark pool.
func (m *Mock) GetBigDataPool(_ context.Context, ws driver.WorkspaceRef, name string) (*driver.BigDataPool, error) {
	return getChild(m, bigDataPools(), ws, name)
}

// DeleteBigDataPool deletes a Spark pool.
//
//cloudemu:operation arm
func (m *Mock) DeleteBigDataPool(ctx context.Context, ws driver.WorkspaceRef, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ws.Subscription, ws.ResourceGroup, "Microsoft.Synapse/workspaces/bigDataPools", ws.Name, name)

	return deleteChild(m, bigDataPools(), ws, name)
}

// ListBigDataPools returns the Spark pools of a workspace, ordered by name.
func (m *Mock) ListBigDataPools(_ context.Context, ws driver.WorkspaceRef) ([]driver.BigDataPool, error) {
	return listChildren(m, bigDataPools(), ws)
}
