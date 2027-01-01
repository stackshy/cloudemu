package databricks

import (
	"bytes"
	"cmp"
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.UCStorage = (*Mock)(nil)

// openMode is the isolation mode of a credential or location that every
// workspace of the metastore can use.
const openMode = "ISOLATION_MODE_OPEN"

// CreateStorageCredential creates a storage credential.
//
//nolint:gocritic // cfg matches the driver interface; copied once on entry.
func (m *Mock) CreateStorageCredential(
	ctx context.Context, workspaceID string, cfg driver.StorageCredentialConfig,
) (*driver.StorageCredential, error) {
	if cfg.Name == "" {
		return nil, required(fieldName)
	}

	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	c := cloneCredential(&driver.StorageCredential{
		StorageCredentialConfig: cfg, ID: idgen.UUID(), MetastoreID: string(ms), IsolationMode: openMode, Audit: m.newAudit(ctx),
	})

	if !m.uc.credentials.SetIfAbsent(ms.key(cfg.Name), c) {
		return nil, exists("Storage credential", cfg.Name)
	}

	return cloneCredential(c), nil
}

func cloneCredential(c *driver.StorageCredential) *driver.StorageCredential {
	out := *c
	out.AzureManagedIdentity = bytes.Clone(c.AzureManagedIdentity)
	out.AzureServicePrincipal = bytes.Clone(c.AzureServicePrincipal)

	return &out
}

// GetStorageCredential returns a storage credential by name.
func (m *Mock) GetStorageCredential(ctx context.Context, workspaceID, name string) (*driver.StorageCredential, error) {
	return read(ctx, m, workspaceID, m.uc.credentials, "Storage credential", name, cloneCredential)
}

// ListStorageCredentials lists the storage credentials of the metastore.
func (m *Mock) ListStorageCredentials(ctx context.Context, workspaceID string) ([]driver.StorageCredential, error) {
	return list(ctx, m, workspaceID, m.uc.credentials, "", cloneCredential)
}

// UpdateStorageCredential changes a storage credential. External locations
// follow a new name.
//
//nolint:gocritic // upd matches the driver interface; copied once on entry.
func (m *Mock) UpdateStorageCredential(
	ctx context.Context, workspaceID, name string, upd driver.StorageCredentialUpdate,
) (*driver.StorageCredential, error) {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	stored, ok := m.uc.credentials.Get(ms.key(name))
	if !ok {
		return nil, missing("Storage credential", name)
	}

	c := cloneCredential(stored)
	set(&c.Name, upd.NewName)

	if c.Name != name && m.uc.credentials.Has(ms.key(c.Name)) {
		return nil, exists("Storage credential", c.Name)
	}

	set(&c.Comment, upd.Comment)
	set(&c.Owner, upd.Owner)
	set(&c.IsolationMode, upd.IsolationMode)
	set(&c.ReadOnly, upd.ReadOnly)

	// A credential has one identity: a new kind replaces the old one.
	if upd.AzureManagedIdentity != nil || upd.AzureServicePrincipal != nil {
		c.AzureManagedIdentity = bytes.Clone(upd.AzureManagedIdentity)
		c.AzureServicePrincipal = bytes.Clone(upd.AzureServicePrincipal)
	}

	m.touch(ctx, &c.Audit)
	rekey(m.uc.credentials, ms, name, c.Name, c)

	for _, l := range listWorkspace(m.uc.locations, ms) {
		if l.CredentialID == c.ID && l.CredentialName != c.Name {
			l.CredentialName = c.Name
			m.uc.locations.Set(ms.key(l.Name), &l)
		}
	}

	return cloneCredential(c), nil
}

// DeleteStorageCredential deletes a storage credential.
func (m *Mock) DeleteStorageCredential(ctx context.Context, workspaceID, name string, force bool) error {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return err
	}
	defer done()

	c, ok := m.uc.credentials.Get(ms.key(name))
	if !ok {
		return missing("Storage credential", name)
	}

	locations := listWorkspace(m.uc.locations, ms)
	for i := range locations {
		if l := &locations[i]; !force && l.CredentialID == c.ID {
			return errors.Newf(errors.FailedPrecondition, "Storage credential '%s' is used by external location '%s'.", name, l.Name)
		}
	}

	m.uc.credentials.Delete(ms.key(name))

	return nil
}

// CreateExternalLocation creates an external location on a credential.
func (m *Mock) CreateExternalLocation(
	ctx context.Context, workspaceID string, cfg driver.ExternalLocationConfig,
) (*driver.ExternalLocation, error) {
	switch {
	case cfg.Name == "":
		return nil, required(fieldName)
	case cfg.URL == "":
		return nil, required("url")
	case cfg.CredentialName == "":
		return nil, required("credential_name")
	}

	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	c, ok := m.uc.credentials.Get(ms.key(cfg.CredentialName))
	if !ok {
		return nil, missing("Storage credential", cfg.CredentialName)
	}

	l := &driver.ExternalLocation{
		ExternalLocationConfig: cfg, CredentialID: c.ID, MetastoreID: string(ms), IsolationMode: openMode, Audit: m.newAudit(ctx),
	}

	if !m.uc.locations.SetIfAbsent(ms.key(cfg.Name), l) {
		return nil, exists("External location", cfg.Name)
	}

	return cloneFlat(l), nil
}

// cloneFlat copies a value that holds no map, slice or pointer.
func cloneFlat[V any](v *V) *V {
	out := *v

	return &out
}

// GetExternalLocation returns an external location by name.
func (m *Mock) GetExternalLocation(ctx context.Context, workspaceID, name string) (*driver.ExternalLocation, error) {
	return read(ctx, m, workspaceID, m.uc.locations, "External location", name, cloneFlat)
}

// ListExternalLocations lists the external locations of the metastore.
func (m *Mock) ListExternalLocations(ctx context.Context, workspaceID string) ([]driver.ExternalLocation, error) {
	return list(ctx, m, workspaceID, m.uc.locations, "", cloneFlat)
}

// UpdateExternalLocation changes an external location.
func (m *Mock) UpdateExternalLocation(
	ctx context.Context, workspaceID, name string, upd driver.ExternalLocationUpdate,
) (*driver.ExternalLocation, error) {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	stored, ok := m.uc.locations.Get(ms.key(name))
	if !ok {
		return nil, missing("External location", name)
	}

	l := cloneFlat(stored)
	set(&l.Name, upd.NewName)

	if l.Name != name && m.uc.locations.Has(ms.key(l.Name)) {
		return nil, exists("External location", l.Name)
	}

	if upd.CredentialName != nil {
		c, ok := m.uc.credentials.Get(ms.key(*upd.CredentialName))
		if !ok {
			return nil, missing("Storage credential", *upd.CredentialName)
		}

		l.CredentialName, l.CredentialID = c.Name, c.ID
	}

	set(&l.URL, upd.URL)
	set(&l.Comment, upd.Comment)
	set(&l.Owner, upd.Owner)
	set(&l.IsolationMode, upd.IsolationMode)
	set(&l.ReadOnly, upd.ReadOnly)
	set(&l.Fallback, upd.Fallback)
	set(&l.EnableFileEvents, upd.EnableFileEvents)
	m.touch(ctx, &l.Audit)
	rekey(m.uc.locations, ms, name, l.Name, l)

	return cloneFlat(l), nil
}

// DeleteExternalLocation deletes an external location.
func (m *Mock) DeleteExternalLocation(ctx context.Context, workspaceID, name string) error {
	return remove(ctx, m, workspaceID, m.uc.locations, "External location", name)
}

// CreateVolume creates a volume in a schema.
//
//nolint:gocritic // cfg matches the driver interface; copied once on entry.
func (m *Mock) CreateVolume(ctx context.Context, workspaceID string, cfg driver.VolumeConfig) (*driver.Volume, error) {
	if err := checkNames([]string{fieldCatalog, fieldSchema, fieldName}, cfg.CatalogName, cfg.SchemaName, cfg.Name); err != nil {
		return nil, err
	}

	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	if schema := cfg.CatalogName + "." + cfg.SchemaName; !m.uc.schemas.Has(ms.key(schema)) {
		return nil, missing("Schema", schema)
	}

	cfg.VolumeType = cmp.Or(cfg.VolumeType, managedType)
	v := &driver.Volume{VolumeConfig: cfg, ID: idgen.UUID(), MetastoreID: string(ms), Audit: m.newAudit(ctx)}

	if !m.uc.volumes.SetIfAbsent(ms.key(v.FullName()), v) {
		return nil, exists("Volume", v.FullName())
	}

	return cloneFlat(v), nil
}

// GetVolume returns a volume by "catalog.schema.volume".
func (m *Mock) GetVolume(ctx context.Context, workspaceID, fullName string) (*driver.Volume, error) {
	return read(ctx, m, workspaceID, m.uc.volumes, "Volume", fullName, cloneFlat)
}

// ListVolumes lists the volumes of a catalog and schema; "" is any.
func (m *Mock) ListVolumes(ctx context.Context, workspaceID, catalog, schema string) ([]driver.Volume, error) {
	return list(ctx, m, workspaceID, m.uc.volumes, within(catalog, schema), cloneFlat)
}

// UpdateVolume changes a volume.
func (m *Mock) UpdateVolume(ctx context.Context, workspaceID, fullName string, upd driver.VolumeUpdate) (*driver.Volume, error) {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	stored, ok := m.uc.volumes.Get(ms.key(fullName))
	if !ok {
		return nil, missing("Volume", fullName)
	}

	if err := checkRename("Volume", upd.NewName, stored.Name, func(to string) bool {
		return m.uc.volumes.Has(ms.key(within(stored.CatalogName, stored.SchemaName) + to))
	}); err != nil {
		return nil, err
	}

	v := cloneFlat(stored)
	set(&v.Name, upd.NewName)
	set(&v.Comment, upd.Comment)
	set(&v.Owner, upd.Owner)
	m.touch(ctx, &v.Audit)
	rekey(m.uc.volumes, ms, fullName, v.FullName(), v)

	return cloneFlat(v), nil
}

// DeleteVolume deletes a volume.
func (m *Mock) DeleteVolume(ctx context.Context, workspaceID, fullName string) error {
	return remove(ctx, m, workspaceID, m.uc.volumes, "Volume", fullName)
}
