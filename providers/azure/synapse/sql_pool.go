package synapse

import (
	"context"
	"maps"

	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

func sqlPools() childKind[driver.SQLPool] {
	return childKind[driver.SQLPool]{
		noun: "SQL pool", segment: "sqlPools",
		in: func(d *workspaceData) map[string]driver.SQLPool { return d.SQLPools },
		fresh: func(id, name string) driver.SQLPool {
			return driver.SQLPool{
				ID: id, Name: name, ProvisioningState: provisioningSucceeded, Status: driver.SQLPoolOnline,
				Encryption: driver.SettingDisabled, GeoBackup: driver.SettingEnabled,
			}
		},
	}
}

// CreateOrUpdateSQLPool creates or replaces a SQL pool. A replace keeps its
// run state, encryption and geo backup setting.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdateSQLPool(
	_ context.Context, ws driver.WorkspaceRef, name string, in *driver.SQLPoolInput,
) (*driver.SQLPool, error) {
	return putChild(m, sqlPools(), ws, name, func(p *driver.SQLPool) {
		p.Location = in.Location
		p.Tags = maps.Clone(in.Tags)
		p.SKU = cloneSKU(in.SKU)
		p.Collation = in.Collation
		p.MaxSizeBytes = cloneSize(in.MaxSizeBytes)
		p.CreateMode = in.CreateMode
		p.StorageAccountType = in.StorageAccountType
	})
}

// UpdateSQLPool changes only the fields the input sets.
func (m *Mock) UpdateSQLPool(
	_ context.Context, ws driver.WorkspaceRef, name string, in *driver.SQLPoolInput,
) (*driver.SQLPool, error) {
	return editChild(m, sqlPools(), ws, name, func(p *driver.SQLPool) {
		if in.Tags != nil {
			p.Tags = maps.Clone(in.Tags)
		}

		if in.SKU != nil {
			p.SKU = cloneSKU(in.SKU)
		}

		if in.MaxSizeBytes != nil {
			p.MaxSizeBytes = cloneSize(in.MaxSizeBytes)
		}

		setIfGiven(&p.Location, in.Location)
		setIfGiven(&p.Collation, in.Collation)
		setIfGiven(&p.CreateMode, in.CreateMode)
		setIfGiven(&p.StorageAccountType, in.StorageAccountType)
	})
}

// GetSQLPool returns one SQL pool.
func (m *Mock) GetSQLPool(_ context.Context, ws driver.WorkspaceRef, name string) (*driver.SQLPool, error) {
	return getChild(m, sqlPools(), ws, name)
}

// DeleteSQLPool deletes a SQL pool.
//
//cloudemu:operation arm
func (m *Mock) DeleteSQLPool(ctx context.Context, ws driver.WorkspaceRef, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ws.Subscription, ws.ResourceGroup, "Microsoft.Synapse/workspaces/sqlPools", ws.Name, name)

	return deleteChild(m, sqlPools(), ws, name)
}

// ListSQLPools returns the SQL pools of a workspace, ordered by name.
func (m *Mock) ListSQLPools(_ context.Context, ws driver.WorkspaceRef) ([]driver.SQLPool, error) {
	return listChildren(m, sqlPools(), ws)
}

// PauseSQLPool pauses a SQL pool.
//
//cloudemu:operation arm
func (m *Mock) PauseSQLPool(_ context.Context, ws driver.WorkspaceRef, name string) (*driver.SQLPool, error) {
	return editChild(m, sqlPools(), ws, name, func(p *driver.SQLPool) { p.Status = driver.SQLPoolPaused })
}

// ResumeSQLPool brings a paused SQL pool online.
//
//cloudemu:operation arm
func (m *Mock) ResumeSQLPool(_ context.Context, ws driver.WorkspaceRef, name string) (*driver.SQLPool, error) {
	return editChild(m, sqlPools(), ws, name, func(p *driver.SQLPool) { p.Status = driver.SQLPoolOnline })
}

// SetSQLPoolEncryption turns transparent data encryption of a SQL pool on or
// off.
func (m *Mock) SetSQLPoolEncryption(
	_ context.Context, ws driver.WorkspaceRef, name string, state driver.SettingState,
) (*driver.SQLPool, error) {
	state, err := settingState("status", state)
	if err != nil {
		return nil, err
	}

	return editChild(m, sqlPools(), ws, name, func(p *driver.SQLPool) { p.Encryption = state })
}

// SetSQLPoolGeoBackup turns geo backups of a SQL pool on or off.
func (m *Mock) SetSQLPoolGeoBackup(
	_ context.Context, ws driver.WorkspaceRef, name string, state driver.SettingState,
) (*driver.SQLPool, error) {
	state, err := settingState("state", state)
	if err != nil {
		return nil, err
	}

	return editChild(m, sqlPools(), ws, name, func(p *driver.SQLPool) { p.GeoBackup = state })
}

func cloneSKU(in *driver.SKU) *driver.SKU {
	if in == nil {
		return nil
	}

	out := in.Clone()

	return &out
}

func cloneSize(in *int64) *int64 {
	if in == nil {
		return nil
	}

	out := *in

	return &out
}
