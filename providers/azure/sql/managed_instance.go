package sql

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// Azure SQL Managed Instance is a distinct Microsoft.Sql resource type from the
// single-database logical server; it hosts managed databases. Modeled as an
// optional relationaldb capability discovered by type assertion.
var _ rdsdriver.ManagedInstances = (*Mock)(nil)

const (
	miDefaultSKU     = "GP_Gen5"
	miDefaultTier    = "GeneralPurpose"
	miDefaultVCores  = 4
	miDefaultStorage = 32

	miStateReady   = "Ready"
	miStateStopped = "Stopped"
)

func (m *Mock) miARN(name string) string {
	return idgen.AzureID(m.opts.Region, m.opts.Region, armProvider, "managedInstances", name)
}

func (m *Mock) mdbARN(instance, name string) string {
	return idgen.AzureID(m.opts.Region, m.opts.Region, armProvider, "managedInstances/"+instance+"/databases", name)
}

// CreateManagedInstance provisions a SQL Managed Instance.
//
//nolint:gocritic // cfg matches the ManagedInstances capability interface signature.
func (m *Mock) CreateManagedInstance(
	ctx context.Context, cfg rdsdriver.ManagedInstanceConfig,
) (*rdsdriver.ManagedInstance, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "managed instance name is required")
	}

	if cfg.SubnetID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "subnetId is required for a managed instance")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if existing, ok := m.managedInstances.Get(cfg.Name); ok {
		if err := nameTaken(existing.Scope, cfg.Scope, cfg.Name); err != nil {
			return nil, err
		}

		return nil, cerrors.Newf(cerrors.AlreadyExists, "managed instance %q already exists", cfg.Name)
	}

	mi := rdsdriver.ManagedInstance{
		Name:        cfg.Name,
		Location:    orDefault(cfg.Location, m.opts.Region),
		AdminLogin:  cfg.AdminLogin,
		SKUName:     orDefault(cfg.SKUName, miDefaultSKU),
		SKUTier:     orDefault(cfg.SKUTier, miDefaultTier),
		LicenseType: orDefault(cfg.LicenseType, "LicenseIncluded"),
		SubnetID:    cfg.SubnetID,
		VCores:      orDefaultInt(cfg.VCores, miDefaultVCores),
		StorageGB:   orDefaultInt(cfg.StorageGB, miDefaultStorage),
		// Real Azure defaults a managed instance's backup redundancy to
		// GeoRedundant when the request omits it.
		StorageAccountType: orDefault(cfg.StorageAccountType, "GeoRedundant"),
		State:              miStateReady,
		FQDN:               cfg.Name + ".managed.database.windows.net",
		ARN:                m.miARN(cfg.Name),
		Tags:               copyTags(cfg.Tags),
		Scope:              cfg.Scope,
	}

	m.managedInstances.Set(cfg.Name, mi)

	m.emitManagedInstanceMetrics(ctx, cfg.Name)

	out := mi
	out.Tags = copyTags(mi.Tags)

	return &out, nil
}

// emitManagedInstanceMetrics pushes a representative datapoint set on the
// Microsoft.Sql/managedInstances namespace, matching the instance-scoped
// metrics real Azure Monitor surfaces (siblings emit on create too).
func (m *Mock) emitManagedInstanceMetrics(ctx context.Context, name string) {
	if m.monitoring == nil {
		return
	}

	const ns = "Microsoft.Sql/managedInstances"

	now := m.opts.Clock.Now()
	dims := map[string]string{"resourceId": m.miARN(name)}

	data := []mondriver.MetricDatum{
		{Namespace: ns, MetricName: "avg_cpu_percent", Value: 25, Unit: "Percent", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "storage_space_used_mb", Value: 1024, Unit: "Count", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "virtual_core_count", Value: 4, Unit: "Count", Dimensions: dims, Timestamp: now},
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

// instance returns the managed instance name in the subscription of the call.
// The caller holds a lock.
func (m *Mock) instance(ctx context.Context, name string) (rdsdriver.ManagedInstance, bool) {
	mi, ok := m.managedInstances.Get(name)
	if !ok || !visible(ctx, mi.Scope) {
		return rdsdriver.ManagedInstance{}, false
	}

	return mi, true
}

// UpdateManagedInstance applies the non-zero fields of cfg to an existing
// managed instance (PATCH merge semantics).
//
//nolint:gocritic // cfg matches the ManagedInstances capability interface signature.
func (m *Mock) UpdateManagedInstance(
	ctx context.Context, cfg rdsdriver.ManagedInstanceConfig,
) (*rdsdriver.ManagedInstance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	mi, ok := m.instance(ctx, cfg.Name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed instance %q not found", cfg.Name)
	}

	// Merge: keep the stored value where the PATCH left the field zero.
	mi.Location = orDefault(cfg.Location, mi.Location)
	mi.AdminLogin = orDefault(cfg.AdminLogin, mi.AdminLogin)
	mi.SKUName = orDefault(cfg.SKUName, mi.SKUName)
	mi.SKUTier = orDefault(cfg.SKUTier, mi.SKUTier)
	mi.LicenseType = orDefault(cfg.LicenseType, mi.LicenseType)
	mi.SubnetID = orDefault(cfg.SubnetID, mi.SubnetID)
	mi.VCores = orDefaultInt(cfg.VCores, mi.VCores)
	mi.StorageGB = orDefaultInt(cfg.StorageGB, mi.StorageGB)
	mi.StorageAccountType = orDefault(cfg.StorageAccountType, mi.StorageAccountType)

	if mi.Scope.IsZero() {
		mi.Scope = cfg.Scope
	}

	if cfg.Tags != nil {
		mi.Tags = copyTags(cfg.Tags)
	}

	m.managedInstances.Set(cfg.Name, mi)

	out := mi
	out.Tags = copyTags(mi.Tags)

	return &out, nil
}

// GetManagedInstance returns a managed instance by name.
func (m *Mock) GetManagedInstance(ctx context.Context, name string) (*rdsdriver.ManagedInstance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	mi, ok := m.instance(ctx, name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed instance %q not found", name)
	}

	out := mi
	out.Tags = copyTags(mi.Tags)

	return &out, nil
}

// ListManagedInstances returns all managed instances.
func (m *Mock) ListManagedInstances(ctx context.Context) ([]rdsdriver.ManagedInstance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := []rdsdriver.ManagedInstance{}

	// SortedValues gives deterministic list ordering; Tags is cloned so a
	// caller mutating the returned map can't corrupt the store.
	mis := m.managedInstances.SortedValues()
	for i := range mis {
		mi := mis[i]
		if !visible(ctx, mi.Scope) {
			continue
		}

		mi.Tags = copyTags(mi.Tags)
		out = append(out, mi)
	}

	return out, nil
}

// DeleteManagedInstance removes a managed instance and cascades to its managed
// databases.
func (m *Mock) DeleteManagedInstance(ctx context.Context, name string) (err error) {
	at := m.managedInstanceScope(name)
	if !visible(ctx, at) {
		return cerrors.Newf(cerrors.NotFound, "managed instance %q not found", name)
	}

	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.Sql/managedInstances", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.instance(ctx, name); !ok || !m.managedInstances.Delete(name) {
		return cerrors.Newf(cerrors.NotFound, "managed instance %q not found", name)
	}

	deleteByPrefix(m.managedDatabases, name+"/")

	return nil
}

// purgeManagedInstancesLocked deletes every managed instance, with its
// databases, recorded under subscription/resourceGroup. The caller holds the
// write lock.
func (m *Mock) purgeManagedInstancesLocked(subscription, resourceGroup string) {
	for _, name := range m.managedInstances.Keys() {
		if mi, ok := m.managedInstances.Get(name); ok && mi.Scope.InResourceGroup(subscription, resourceGroup) {
			m.managedInstances.Delete(name)
			deleteByPrefix(m.managedDatabases, name+"/")
		}
	}
}

// StartManagedInstance moves a stopped managed instance back to ready.
func (m *Mock) StartManagedInstance(ctx context.Context, name string) error {
	return m.transitionManagedInstance(ctx, name, miStateStopped, miStateReady, "start")
}

// StopManagedInstance moves a ready managed instance to stopped.
func (m *Mock) StopManagedInstance(ctx context.Context, name string) error {
	return m.transitionManagedInstance(ctx, name, miStateReady, miStateStopped, "stop")
}

// FailoverManagedInstance fails a managed instance over to its standby. It must
// be ready (real ECS/SQL rejects a failover on a stopped instance); it stays
// ready afterwards and re-emits metrics.
func (m *Mock) FailoverManagedInstance(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	mi, ok := m.instance(ctx, name)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "managed instance %q not found", name)
	}

	if mi.State != miStateReady {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"managed instance %q is in state %q; failover requires %q", name, mi.State, miStateReady)
	}

	m.emitManagedInstanceMetrics(ctx, name)

	return nil
}

// transitionManagedInstance moves a managed instance from one state to another,
// no-op when already in the target state and a precondition error when it is in
// neither, matching the sibling flex/Cloud SQL lifecycle guards.
func (m *Mock) transitionManagedInstance(ctx context.Context, name, from, to, verb string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	mi, ok := m.instance(ctx, name)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "managed instance %q not found", name)
	}

	if mi.State == to {
		return nil
	}

	if mi.State != from {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"managed instance %q is in state %q; %s requires %q", name, mi.State, verb, from)
	}

	mi.State = to
	m.managedInstances.Set(name, mi)

	return nil
}

// CreateManagedDatabase adds a database to a managed instance.
func (m *Mock) CreateManagedDatabase(
	ctx context.Context, cfg rdsdriver.ManagedDatabaseConfig,
) (*rdsdriver.ManagedDatabase, error) {
	if err := m.otherSubscriptionInstance(ctx, cfg.Instance); err != nil {
		return nil, err
	}

	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "managed database name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.managedInstances.Get(cfg.Instance); !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed instance %q not found", cfg.Instance)
	}

	key := subKey(cfg.Instance, cfg.Name)
	if _, ok := m.managedDatabases.Get(key); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "managed database %q already exists", cfg.Name)
	}

	mdb := rdsdriver.ManagedDatabase{
		Instance:  cfg.Instance,
		Name:      cfg.Name,
		Collation: orDefault(cfg.Collation, "SQL_Latin1_General_CP1_CI_AS"),
		Status:    "Online",
		ARN:       m.mdbARN(cfg.Instance, cfg.Name),
		Tags:      copyTags(cfg.Tags),
	}

	m.managedDatabases.Set(key, mdb)

	out := mdb
	out.Tags = copyTags(mdb.Tags)

	return &out, nil
}

// UpdateManagedDatabase applies the non-zero fields of cfg to an existing
// managed database (PATCH merge semantics).
func (m *Mock) UpdateManagedDatabase(
	ctx context.Context, cfg rdsdriver.ManagedDatabaseConfig,
) (*rdsdriver.ManagedDatabase, error) {
	if err := m.otherSubscriptionInstance(ctx, cfg.Instance); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := subKey(cfg.Instance, cfg.Name)

	mdb, ok := m.managedDatabases.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed database %q not found", cfg.Name)
	}

	if cfg.Collation != "" {
		mdb.Collation = cfg.Collation
	}

	if cfg.Tags != nil {
		mdb.Tags = copyTags(cfg.Tags)
	}

	m.managedDatabases.Set(key, mdb)

	out := mdb
	out.Tags = copyTags(mdb.Tags)

	return &out, nil
}

// GetManagedDatabase returns a managed database.
func (m *Mock) GetManagedDatabase(ctx context.Context, instance, name string) (*rdsdriver.ManagedDatabase, error) {
	if err := m.otherSubscriptionInstance(ctx, instance); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	mdb, ok := m.managedDatabases.Get(subKey(instance, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed database %q not found", name)
	}

	out := mdb
	out.Tags = copyTags(mdb.Tags)

	return &out, nil
}

// ListManagedDatabases returns all databases on a managed instance.
func (m *Mock) ListManagedDatabases(ctx context.Context, instance string) ([]rdsdriver.ManagedDatabase, error) {
	if err := m.otherSubscriptionInstance(ctx, instance); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.managedInstances.Get(instance); !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed instance %q not found", instance)
	}

	out := []rdsdriver.ManagedDatabase{}

	for _, mdb := range m.managedDatabases.SortedValues() {
		if mdb.Instance == instance {
			mdb.Tags = copyTags(mdb.Tags)
			out = append(out, mdb)
		}
	}

	return out, nil
}

// DeleteManagedDatabase removes a managed database.
func (m *Mock) DeleteManagedDatabase(ctx context.Context, instance, name string) (err error) {
	if gate := m.otherSubscriptionInstance(ctx, instance); gate != nil {
		return gate
	}

	at := m.managedInstanceScope(instance)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.Sql/managedInstances/databases", instance, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.managedDatabases.Delete(subKey(instance, name)) {
		return cerrors.Newf(cerrors.NotFound, "managed database %q not found", name)
	}

	return nil
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

func orDefaultInt(v, def int) int {
	if v == 0 {
		return def
	}

	return v
}
