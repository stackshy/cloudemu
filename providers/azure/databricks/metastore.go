package databricks

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.Metastores = (*Mock)(nil)

const (
	privilegeModel     = "1.0"
	sharingInternal    = "INTERNAL"
	defaultCatalogName = "hive_metastore"
)

// unityCatalog is the account's Unity Catalog. metastores is keyed by id and
// assignments by workspace id. The other stores keep an object under
// "<metastore id>/<name>", as the workspace stores do under the workspace id,
// so a metastore's workspaceKey is its id. mu is held for a whole call, for an
// update touches several objects; it is taken after dataPlaneMu.
type unityCatalog struct {
	mu          sync.Mutex
	metastores  *memstore.Store[*driver.Metastore]
	assignments *memstore.Store[*driver.MetastoreAssignment]
	catalogs    *memstore.Store[*driver.Catalog]
	schemas     *memstore.Store[*driver.Schema]
	tables      *memstore.Store[*driver.Table]
	volumes     *memstore.Store[*driver.Volume]
	credentials *memstore.Store[*driver.StorageCredential]
	locations   *memstore.Store[*driver.ExternalLocation]
}

func newUnityCatalog() *unityCatalog {
	return &unityCatalog{
		metastores:  memstore.New[*driver.Metastore](),
		assignments: memstore.New[*driver.MetastoreAssignment](),
		catalogs:    memstore.New[*driver.Catalog](),
		schemas:     memstore.New[*driver.Schema](),
		tables:      memstore.New[*driver.Table](),
		volumes:     memstore.New[*driver.Volume](),
		credentials: memstore.New[*driver.StorageCredential](),
		locations:   memstore.New[*driver.ExternalLocation](),
	}
}

// lockCatalog is openWorkspace for a Unity Catalog call: done also ends the
// call's hold on the catalog.
func (m *Mock) lockCatalog(workspaceID string) (ws workspaceKey, done func(), err error) {
	ws, unlock, err := m.openWorkspace(workspaceID)
	if err != nil {
		return "", nil, err
	}

	m.uc.mu.Lock()

	return ws, func() {
		m.uc.mu.Unlock()
		unlock()
	}, nil
}

// openMetastore is lockCatalog that returns the metastore the workspace uses.
func (m *Mock) openMetastore(ctx context.Context, workspaceID string) (ms workspaceKey, done func(), err error) {
	ws, done, err := m.lockCatalog(workspaceID)
	if err != nil {
		return "", nil, err
	}

	a, err := m.assignment(ctx, ws)
	if err != nil {
		done()

		return "", nil, err
	}

	return workspaceKey(a.MetastoreID), done, nil
}

// assignment returns the assignment of a workspace. The default workspace is
// never created, so it is assigned the first time it asks.
func (m *Mock) assignment(ctx context.Context, ws workspaceKey) (*driver.MetastoreAssignment, error) {
	if !m.uc.assignments.Has(string(ws)) && ws == defaultWorkspace() {
		m.assignRegional(ctx, string(ws), m.opts.Region)
	}

	// An assignment without a metastore is of a workspace that was unassigned.
	a, ok := m.uc.assignments.Get(string(ws))
	if !ok || a.MetastoreID == "" {
		return nil, errors.NewReason(errors.NotFound, driver.ReasonMetastoreDoesNotExist,
			"No metastore assigned for the current workspace.")
	}

	return a, nil
}

// joinRegionalMetastore assigns a new workspace to the metastore of its region.
func (m *Mock) joinRegionalMetastore(ctx context.Context, workspaceID, region string) {
	m.uc.mu.Lock()
	defer m.uc.mu.Unlock()

	m.assignRegional(ctx, workspaceID, region)
}

// assignRegional assigns a workspace to the metastore of a region and makes
// that metastore if the region has none.
func (m *Mock) assignRegional(ctx context.Context, workspaceID, region string) {
	region = regionName(region)

	id, ok := m.regionalMetastore(region)
	if !ok {
		id = m.addMetastore(ctx, driver.MetastoreConfig{Name: "metastore_azure_" + region, Region: region}).ID
	}

	m.uc.assignments.Set(workspaceID, &driver.MetastoreAssignment{
		WorkspaceID: workspaceID, MetastoreID: id, DefaultCatalogName: defaultCatalogName,
	})
}

func (m *Mock) regionalMetastore(region string) (id string, ok bool) {
	ok = m.uc.metastores.Any(func(k string, ms *driver.Metastore) bool {
		id = k

		return ms.Region == region
	})

	return id, ok
}

func (m *Mock) addMetastore(ctx context.Context, cfg driver.MetastoreConfig) *driver.Metastore {
	ms := &driver.Metastore{
		ID: idgen.UUID(), Name: cfg.Name, Region: cfg.Region, StorageRoot: cfg.StorageRoot,
		DeltaSharingScope: sharingInternal, PrivilegeModelVersion: privilegeModel,
		ExternalAccessEnabled: cfg.ExternalAccessEnabled, Audit: m.newAudit(ctx),
	}
	m.uc.metastores.Set(ms.ID, ms)

	return ms
}

// regionName returns an Azure location in the form of its name: "East US" is
// "eastus".
func regionName(location string) string {
	return strings.ToLower(strings.ReplaceAll(location, " ", ""))
}

// CreateMetastore makes the metastore of a region.
func (m *Mock) CreateMetastore(ctx context.Context, workspaceID string, cfg driver.MetastoreConfig) (*driver.Metastore, error) {
	if cfg.Name == "" {
		return nil, required(fieldName)
	}

	ws, done, err := m.lockCatalog(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	cfg.Region = regionName(cmp.Or(cfg.Region, m.regionOf(ws)))

	if _, taken := m.regionalMetastore(cfg.Region); taken {
		return nil, errors.Newf(errors.FailedPrecondition, "This account with id %s has reached the limit for metastores in region %s.",
			m.opts.AccountID, cfg.Region)
	}

	if m.metastoreNamed(cfg.Name) {
		return nil, exists("Metastore", cfg.Name)
	}

	out := *m.addMetastore(ctx, cfg)

	return &out, nil
}

func (m *Mock) metastoreNamed(name string) bool {
	return m.uc.metastores.Any(func(_ string, ms *driver.Metastore) bool { return ms.Name == name })
}

// regionOf returns the region of a workspace. The default workspace is in the
// provider's.
func (m *Mock) regionOf(ws workspaceKey) string {
	region := m.opts.Region

	m.workspaces.Any(func(_ string, w *driver.Workspace) bool {
		if w.WorkspaceID != string(ws) {
			return false
		}

		region = w.Location

		return true
	})

	return region
}

// GetMetastore returns a metastore by id.
func (m *Mock) GetMetastore(_ context.Context, workspaceID, id string) (*driver.Metastore, error) {
	_, done, err := m.lockCatalog(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	return m.metastore(id)
}

func (m *Mock) metastore(id string) (*driver.Metastore, error) {
	ms, ok := m.uc.metastores.Get(id)
	if !ok {
		return nil, errors.NewReasonf(errors.NotFound, driver.ReasonMetastoreDoesNotExist, "Metastore '%s' does not exist.", id)
	}

	return cloneFlat(ms), nil
}

// ListMetastores lists the metastores of the account.
func (m *Mock) ListMetastores(_ context.Context, workspaceID string) ([]driver.Metastore, error) {
	_, done, err := m.lockCatalog(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	all := m.uc.metastores.SortedValues()
	out := make([]driver.Metastore, 0, len(all))

	for _, ms := range all {
		out = append(out, *ms)
	}

	return out, nil
}

// UpdateMetastore changes a metastore.
func (m *Mock) UpdateMetastore(ctx context.Context, workspaceID, id string, upd driver.MetastoreUpdate) (*driver.Metastore, error) {
	_, done, err := m.lockCatalog(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	cur, err := m.metastore(id)
	if err != nil {
		return nil, err
	}

	ms := cloneFlat(cur)

	if upd.NewName != nil && *upd.NewName != ms.Name && m.metastoreNamed(*upd.NewName) {
		return nil, exists("Metastore", *upd.NewName)
	}

	set(&ms.Name, upd.NewName)
	set(&ms.Owner, upd.Owner)
	set(&ms.StorageRootCredentialID, upd.StorageRootCredentialID)
	set(&ms.DeltaSharingScope, upd.DeltaSharingScope)
	set(&ms.DeltaSharingOrganizationName, upd.DeltaSharingOrganizationName)
	set(&ms.DeltaSharingTokenLifetimeSeconds, upd.DeltaSharingTokenLifetimeSeconds)
	set(&ms.PrivilegeModelVersion, upd.PrivilegeModelVersion)
	set(&ms.ExternalAccessEnabled, upd.ExternalAccessEnabled)
	m.touch(ctx, &ms.Audit)

	m.uc.metastores.Set(id, ms)

	return cloneFlat(ms), nil
}

// DeleteMetastore deletes a metastore with everything in it and unassigns its
// workspaces.
func (m *Mock) DeleteMetastore(_ context.Context, workspaceID, id string, force bool) error {
	_, done, err := m.lockCatalog(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if _, err := m.metastore(id); err != nil {
		return err
	}

	ms := workspaceKey(id)

	if !force && (holds(m.uc.catalogs, ms.prefix()) || holds(m.uc.credentials, ms.prefix()) || holds(m.uc.locations, ms.prefix())) {
		return notEmpty("Metastore", id)
	}

	m.uc.metastores.Delete(id)
	deletePrefix(m.uc.catalogs, ms.prefix())
	deletePrefix(m.uc.schemas, ms.prefix())
	deletePrefix(m.uc.tables, ms.prefix())
	deletePrefix(m.uc.volumes, ms.prefix())
	deletePrefix(m.uc.credentials, ms.prefix())
	deletePrefix(m.uc.locations, ms.prefix())

	for ws, a := range m.uc.assignments.All() {
		if a.MetastoreID == id {
			m.uc.assignments.Set(ws, &driver.MetastoreAssignment{WorkspaceID: ws})
		}
	}

	return nil
}

// CurrentMetastore returns the metastore assignment of the workspace.
func (m *Mock) CurrentMetastore(ctx context.Context, workspaceID string) (*driver.MetastoreAssignment, error) {
	ws, done, err := m.lockCatalog(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	a, err := m.assignment(ctx, ws)
	if err != nil {
		return nil, err
	}

	out := *a

	return &out, nil
}

// MetastoreSummary returns the metastore of the workspace.
func (m *Mock) MetastoreSummary(ctx context.Context, workspaceID string) (*driver.Metastore, error) {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	return m.metastore(string(ms))
}

// AssignMetastore assigns a metastore to a workspace of its region.
func (m *Mock) AssignMetastore(_ context.Context, workspaceID string, a driver.MetastoreAssignment) error {
	target, done, err := m.lockTarget(workspaceID, a.WorkspaceID)
	if err != nil {
		return err
	}
	defer done()

	if old, ok := m.uc.assignments.Get(string(target)); ok {
		a.MetastoreID = cmp.Or(a.MetastoreID, old.MetastoreID)
		a.DefaultCatalogName = cmp.Or(a.DefaultCatalogName, old.DefaultCatalogName)
	}

	ms, err := m.metastore(a.MetastoreID)
	if err != nil {
		return err
	}

	if region := regionName(m.regionOf(target)); region != ms.Region {
		return errors.Newf(errors.InvalidArgument, "Metastore '%s' is in region %s and workspace %s in region %s.",
			ms.ID, ms.Region, target, region)
	}

	m.uc.assignments.Set(string(target), &driver.MetastoreAssignment{
		WorkspaceID: string(target), MetastoreID: a.MetastoreID,
		DefaultCatalogName: cmp.Or(a.DefaultCatalogName, defaultCatalogName),
	})

	return nil
}

// UnassignMetastore takes the metastore away from a workspace. Its objects stay
// in the metastore.
func (m *Mock) UnassignMetastore(ctx context.Context, workspaceID, target, metastoreID string) error {
	ws, done, err := m.lockTarget(workspaceID, target)
	if err != nil {
		return err
	}
	defer done()

	a, err := m.assignment(ctx, ws)
	if err != nil {
		return err
	}

	if a.MetastoreID != metastoreID {
		return errors.NewReasonf(errors.NotFound, driver.ReasonMetastoreDoesNotExist,
			"Metastore '%s' is not assigned to workspace %s.", metastoreID, target)
	}

	m.uc.assignments.Set(string(ws), &driver.MetastoreAssignment{WorkspaceID: string(ws)})

	return nil
}

// lockTarget is lockCatalog for a call through one workspace about another.
func (m *Mock) lockTarget(caller, target string) (ws workspaceKey, done func(), err error) {
	if target == "" {
		return "", nil, required("workspace_id")
	}

	_, unlock, err := m.openWorkspace(caller)
	if err != nil {
		return "", nil, err
	}

	unlock()

	return m.lockCatalog(target)
}

// newAudit returns the owner and times of an object the caller makes now.
func (m *Mock) newAudit(ctx context.Context) driver.Audit {
	who, now := callerName(ctx), m.opts.Clock.Now().UnixMilli()

	return driver.Audit{Owner: who, CreatedBy: who, UpdatedBy: who, CreatedAt: now, UpdatedAt: now}
}

func (m *Mock) touch(ctx context.Context, a *driver.Audit) {
	a.UpdatedBy, a.UpdatedAt = callerName(ctx), m.opts.Clock.Now().UnixMilli()
}

// set stores *v in dst, or nothing for nil.
func set[T any](dst, v *T) {
	if v != nil {
		*dst = *v
	}
}

// updated returns a copy of v, or old for nil.
func updated(old, v map[string]string) map[string]string {
	if v == nil {
		return old
	}

	return maps.Clone(v)
}

// holds reports whether s has an object whose key starts with prefix.
func holds[V any](s *memstore.Store[V], prefix string) bool {
	return s.Any(func(k string, _ V) bool { return strings.HasPrefix(k, prefix) })
}

// rekey moves an object to a new name.
func rekey[V any](s *memstore.Store[V], ms workspaceKey, from, to string, v V) {
	if from != to {
		s.Delete(ms.key(from))
	}

	s.Set(ms.key(to), v)
}

func required(field string) error {
	return errors.Newf(errors.InvalidArgument, "%s is required", field)
}

func missing(kind, name string) error {
	return errors.Newf(errors.NotFound, "%s '%s' does not exist.", kind, name)
}

func exists(kind, name string) error {
	return errors.Newf(errors.AlreadyExists, "%s '%s' already exists", kind, name)
}

func notEmpty(kind, name string) error {
	return errors.Newf(errors.FailedPrecondition, "%s '%s' is not empty.", kind, name)
}

// ucSnapshot is the saved Unity Catalog.
type ucSnapshot struct {
	Metastores  json.RawMessage `json:"metastores,omitempty"`
	Assignments json.RawMessage `json:"assignments,omitempty"`
	Catalogs    json.RawMessage `json:"catalogs,omitempty"`
	Schemas     json.RawMessage `json:"schemas,omitempty"`
	Tables      json.RawMessage `json:"tables,omitempty"`
	Volumes     json.RawMessage `json:"volumes,omitempty"`
	Credentials json.RawMessage `json:"credentials,omitempty"`
	Locations   json.RawMessage `json:"locations,omitempty"`
}

// ucStore is one store of the Unity Catalog and its field of the snapshot.
type ucStore struct {
	field *json.RawMessage
	save  func() ([]byte, error)
	load  func([]byte) error
}

func (u *unityCatalog) stores(s *ucSnapshot) []ucStore {
	return []ucStore{
		{&s.Metastores, u.metastores.Snapshot, u.metastores.LoadSnapshot},
		{&s.Assignments, u.assignments.Snapshot, u.assignments.LoadSnapshot},
		{&s.Catalogs, u.catalogs.Snapshot, u.catalogs.LoadSnapshot},
		{&s.Schemas, u.schemas.Snapshot, u.schemas.LoadSnapshot},
		{&s.Tables, u.tables.Snapshot, u.tables.LoadSnapshot},
		{&s.Volumes, u.volumes.Snapshot, u.volumes.LoadSnapshot},
		{&s.Credentials, u.credentials.Snapshot, u.credentials.LoadSnapshot},
		{&s.Locations, u.locations.Snapshot, u.locations.LoadSnapshot},
	}
}

func (u *unityCatalog) snapshot() ([]byte, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	var snap ucSnapshot

	for _, st := range u.stores(&snap) {
		b, err := st.save()
		if err != nil {
			return nil, err
		}

		*st.field = b
	}

	return json.Marshal(snap)
}

func (u *unityCatalog) restore(data []byte) error {
	var snap ucSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}

	u.mu.Lock()
	defer u.mu.Unlock()

	for _, st := range u.stores(&snap) {
		if len(*st.field) == 0 {
			continue
		}

		if err := st.load(*st.field); err != nil {
			return err
		}
	}

	return nil
}
