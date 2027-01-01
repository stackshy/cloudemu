// Package mysqlflex provides an in-memory mock of Azure Database for MySQL,
// Flexible Server. It implements relationaldb/driver.RelationalDB so the same
// backend serves both the typed Go API and the SDK-compat
// HTTP layer (server/azure/mysqlflex).
//
// MySQL Flexible Server is flat: a flexibleServer maps directly to a database
// "instance"; there is no Aurora-style cluster. Cluster methods on the driver
// interface return InvalidArgument. Snapshots are exposed as portable-only
// synthetic backups (Azure surfaces backups via the dataprotection RP, not
// flexibleServers itself); ClusterSnapshot ops are unsupported.
package mysqlflex

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	dbengine "github.com/stackshy/cloudemu/v2/services/relationaldb/dbengine"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	defaultPort           = 3306
	defaultStorageGB      = 20
	defaultStorageType    = "Premium_LRS"
	defaultSKU            = "Standard_B1ms"
	defaultSKUTier        = "Burstable" // pairs with defaultSKU (a B-series compute)
	defaultBackupDays     = 7           // Azure Flexible Server default backup retention
	defaultEngine         = "MySQL"
	statusEnabled         = "Enabled"
	statusDisabled        = "Disabled"
	resourceGroupTag      = "cloud-mock"
	providerNamespace     = "Microsoft.DBforMySQL"
	resourceTypeFlexible  = "flexibleServers"
	endpointSuffix        = ".mysql.database.azure.com"
	cpuMetricRunning      = 25.0
	cpuMetricStopped      = 0.0
	connectionMetricValue = 5.0
	storageUsedFraction   = 0.4
	diskReadOpsRunning    = 10.0
	diskWriteOpsRunning   = 5.0
)

var (
	_ rdsdriver.RelationalDB = (*Mock)(nil)
	_ rdsdriver.ScopedDelete = (*Mock)(nil)
)

// Mock is the in-memory Azure MySQL Flexible Server implementation.
type Mock struct {
	containers.Reporter

	mu sync.RWMutex

	// engineOps holds a server while its real database is created,
	// changed or removed, so no engine call runs under mu.
	engineOps idempotency.Keys

	instances *memstore.Store[rdsdriver.Instance]
	snapshots *memstore.Store[rdsdriver.Snapshot]

	databases      *memstore.Store[rdsdriver.Database]
	firewallRules  *memstore.Store[rdsdriver.FirewallRule]
	configurations *memstore.Store[rdsdriver.Configuration]
	// adminPasswords holds the administrator password of each server with a
	// real database, to make that again after a restore. No operation returns
	// it.
	adminPasswords *memstore.Store[string]

	// instSettle overlays a transient Starting / Updating window over a server's
	// stored available state so create/modify/restart report the real Azure
	// MySQL Flex ServerState before settling to Ready. A no-op unless
	// config.Options.AsyncSettle is set (SettleDuration returns 0 → inactive
	// window → the historical synchronous behavior). The Set carries its own lock.
	instSettle *settle.Set

	opts       *config.Options
	monitoring mondriver.Monitoring

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new MySQL Flexible Server mock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:         writes,
		instances:      memstore.New[rdsdriver.Instance](counted),
		snapshots:      memstore.New[rdsdriver.Snapshot](counted),
		databases:      memstore.New[rdsdriver.Database](counted),
		firewallRules:  memstore.New[rdsdriver.FirewallRule](counted),
		configurations: memstore.New[rdsdriver.Configuration](counted),
		adminPasswords: memstore.New[string](counted),
		instSettle:     settle.NewSet(),
		opts:           opts,
	}
}

// settleState overlays the server's settle window (if any) onto its stored
// terminal state: the transient value while the window is active and unelapsed,
// otherwise final. Absent window → final.
func (m *Mock) settleState(id, final string) string {
	return m.instSettle.State(id, m.opts.Clock.Now(), final)
}

// SetMonitoring wires an Azure Monitor backend for auto-metric emission.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// emitInstanceMetrics pushes a representative datapoint set on the
// Microsoft.DBforMySQL/flexibleServers namespace, matching the metric names
// that real Azure Monitor surfaces for MySQL Flex.
func (m *Mock) emitInstanceMetrics(ctx context.Context, instanceID string, cpuPct, connections, readOps, writeOps float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	dims := map[string]string{"resourceId": m.armResourceID(instanceID)}

	data := []mondriver.MetricDatum{
		{Namespace: providerNamespace + "/" + resourceTypeFlexible, MetricName: "cpu_percent",
			Value: cpuPct, Unit: "Percent", Dimensions: dims, Timestamp: now},
		{Namespace: providerNamespace + "/" + resourceTypeFlexible, MetricName: "active_connections",
			Value: connections, Unit: "Count", Dimensions: dims, Timestamp: now},
		{Namespace: providerNamespace + "/" + resourceTypeFlexible, MetricName: "storage_used",
			Value: storageUsedFraction, Unit: "Bytes", Dimensions: dims, Timestamp: now},
		{Namespace: providerNamespace + "/" + resourceTypeFlexible, MetricName: "io_consumption_percent",
			Value: readOps, Unit: "Percent", Dimensions: dims, Timestamp: now},
		{Namespace: providerNamespace + "/" + resourceTypeFlexible, MetricName: "iops",
			Value: writeOps, Unit: "Count", Dimensions: dims, Timestamp: now},
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

func (m *Mock) armResourceID(instanceID string) string {
	return idgen.AzureID(m.opts.AccountID, resourceGroupTag, providerNamespace, resourceTypeFlexible, instanceID)
}

func copyTags(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}

	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}

	return out
}

// CreateInstance creates a new MySQL Flexible Server. The in-memory row is
// reserved under the provider lock, then the (potentially slow, cold-start)
// engine provisioning runs WITHOUT the lock so concurrent reads are never
// blocked, and only the resulting reachable host:port is written back afterward.
//
//nolint:gocritic // cfg matches the driver signature.
func (m *Mock) CreateInstance(ctx context.Context, cfg rdsdriver.InstanceConfig) (*rdsdriver.Instance, error) {
	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "server name is required")
	}

	if err := checkHAMode(cfg.HighAvailabilityMode); err != nil {
		return nil, err
	}

	// Resolve the engine up front so dbengine matches the family (cfg.Engine may
	// arrive empty; Azure MySQL Flex is always MySQL).
	if cfg.Engine == "" {
		cfg.Engine = defaultEngine
	}

	release := m.engineOps.HoldKeys(ctx, cfg.ID)
	defer release()

	inst, err := m.reserveInstance(cfg)
	if err != nil {
		return nil, err
	}

	if err := dbengine.Provision(ctx, m.opts.DatabaseEngine, &inst, &cfg); err != nil {
		m.rollbackReserved(cfg.ID)
		return nil, err
	}

	out := m.finalizeInstance(cfg.ID, inst)

	// Under AsyncSettle a fresh server reports Starting until the window elapses,
	// matching real Azure MySQL Flex (ServerState has no Creating; a provisioning
	// server reports Starting → Ready). Default off → SettleDuration 0 → inactive
	// window → Ready immediately.
	m.instSettle.Begin(cfg.ID, rdsdriver.StateCreating, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultAzureDBSettle))

	out.State = m.settleState(cfg.ID, out.State)

	release()
	m.emitInstanceMetrics(ctx, cfg.ID, cpuMetricRunning, connectionMetricValue, diskReadOpsRunning, diskWriteOpsRunning)

	return &out, nil
}

// reserveInstance builds the server with its synthetic FQDN and stores it under
// the lock, returning a copy for provisioning.
//
//nolint:gocritic // cfg matches the driver signature.
func (m *Mock) reserveInstance(cfg rdsdriver.InstanceConfig) (rdsdriver.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if stored, ok := m.instances.Get(cfg.ID); ok {
		if !stored.Scope.Matches(cfg.Scope) {
			return rdsdriver.Instance{}, nameInUse(cfg.ID)
		}

		return rdsdriver.Instance{}, cerrors.Newf(cerrors.AlreadyExists, "MySQL Flexible Server %q already exists", cfg.ID)
	}

	inst := m.newInstance(cfg)
	m.instances.Set(cfg.ID, inst)

	if m.opts.DatabaseEngine != nil {
		m.adminPasswords.Set(cfg.ID, cfg.MasterUserPassword)
	}

	return inst, nil
}

// newInstance builds the server record with defaulted fields and the synthetic
// FQDN. The caller holds the lock.
//
//nolint:gocritic // cfg matches the driver signature.
func (m *Mock) newInstance(cfg rdsdriver.InstanceConfig) rdsdriver.Instance {
	port := cfg.Port
	if port == 0 {
		port = defaultPort
	}

	storage := cfg.AllocatedStorage
	if storage == 0 {
		storage = defaultStorageGB
	}

	storageType := cfg.StorageType
	if storageType == "" {
		storageType = defaultStorageType
	}

	sku := cfg.InstanceClass
	if sku == "" {
		sku = defaultSKU
	}

	skuTier := cfg.SKUTier
	if skuTier == "" {
		skuTier = defaultSKUTier
	}

	backupDays := cfg.BackupRetentionPeriod
	if backupDays == 0 {
		backupDays = defaultBackupDays
	}

	region := cfg.Location
	if region == "" {
		region = m.opts.Region
	}

	return rdsdriver.Instance{
		ID:                      cfg.ID,
		ARN:                     m.armResourceID(cfg.ID),
		Engine:                  cfg.Engine,
		EngineVersion:           cfg.EngineVersion,
		InstanceClass:           sku,
		SKUTier:                 skuTier,
		BackupRetentionPeriod:   backupDays,
		AllocatedStorage:        storage,
		StorageType:             storageType,
		MasterUsername:          cfg.MasterUsername,
		DBName:                  cfg.DBName,
		Endpoint:                cfg.ID + endpointSuffix,
		Port:                    port,
		State:                   rdsdriver.StateAvailable,
		MultiAZ:                 cfg.MultiAZ || rdsdriver.HAEnabled(cfg.HighAvailabilityMode),
		PubliclyAccessible:      cfg.PubliclyAccessible,
		VPCSecurityGroups:       append([]string(nil), cfg.VPCSecurityGroups...),
		SubnetGroupName:         cfg.SubnetGroupName,
		Location:                region,
		AvailabilityZone:        cfg.AvailabilityZone,
		HighAvailabilityMode:    rdsdriver.HAModeOr(cfg.HighAvailabilityMode, cfg.MultiAZ),
		StandbyAvailabilityZone: cfg.StandbyAvailabilityZone,
		AzureFlex:               resolveFlexOptions(cfg.AzureFlex),
		CreatedAt:               m.opts.Clock.Now().UTC(),
		Tags:                    copyTags(cfg.Tags),
		Scope:                   cfg.Scope,
	}
}

// finalizeInstance writes the engine's reachable host:port back onto the reserved
// row under the lock and returns the finalized server copy.
//
//nolint:gocritic // inst is finalized and returned by value on purpose.
func (m *Mock) finalizeInstance(id string, inst rdsdriver.Instance) rdsdriver.Instance {
	m.mu.Lock()
	defer m.mu.Unlock()

	if stored, ok := m.instances.Get(id); ok {
		stored.Endpoint = inst.Endpoint
		stored.Port = inst.Port
		m.instances.Set(id, stored)
		inst = stored
	}

	return inst
}

// rollbackReserved removes the reserved row when provisioning fails.
func (m *Mock) rollbackReserved(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.instances.Delete(id)
	m.adminPasswords.Delete(id)
}

// DescribeInstances returns all instances if ids is empty, else only matching ones.
func (m *Mock) DescribeInstances(_ context.Context, ids []string) ([]rdsdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(ids) == 0 {
		all := m.instances.All()
		out := make([]rdsdriver.Instance, 0, len(all))

		//nolint:gocritic // map values are large structs; copy is unavoidable when materializing the result slice.
		for _, v := range all {
			v.State = m.settleState(v.ID, v.State)
			out = append(out, v)
		}

		return out, nil
	}

	out := make([]rdsdriver.Instance, 0, len(ids))

	for _, id := range ids {
		inst, ok := m.instances.Get(id)
		if !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "MySQL Flexible Server %q not found", id)
		}

		inst.State = m.settleState(inst.ID, inst.State)
		out = append(out, inst)
	}

	return out, nil
}

// ModifyInstance applies the supplied changes.
//
//nolint:gocritic // input matches the driver interface signature.
func (m *Mock) ModifyInstance(
	ctx context.Context, id string, input rdsdriver.ModifyInstanceInput,
) (*rdsdriver.Instance, error) {
	return m.ModifyInstanceInScope(ctx, id, input, scope.Scope{})
}

// GetInstanceInScope returns a server of filter.
func (m *Mock) GetInstanceInScope(_ context.Context, id string, filter scope.Scope) (*rdsdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, ok := m.instances.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "MySQL Flexible Server %q not found", id)
	}

	if !inst.Scope.Matches(filter) {
		return nil, outOfScope(id)
	}

	inst.State = m.settleState(inst.ID, inst.State)

	return &inst, nil
}

// ModifyInstanceInScope applies the supplied changes to a server of filter.
//
//nolint:gocritic // input matches the driver interface signature.
func (m *Mock) ModifyInstanceInScope(
	ctx context.Context, id string, input rdsdriver.ModifyInstanceInput, filter scope.Scope,
) (*rdsdriver.Instance, error) {
	if err := checkHAMode(input.HighAvailabilityMode); err != nil {
		return nil, err
	}

	release := m.engineOps.HoldKeys(ctx, id)
	defer release()

	if inst, ok := m.instances.Get(id); ok && !inst.Scope.Matches(filter) {
		return nil, outOfScope(id)
	}

	if err := m.rotatePassword(ctx, id, input.MasterUserPassword); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	stored, ok := m.instances.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "MySQL Flexible Server %q not found", id)
	}

	inst := stored.Clone()
	applyModify(&inst, &input)

	m.instances.Set(id, inst)

	// Under AsyncSettle a modified server briefly reports Updating before
	// settling back to Ready; a no-op when settle is off.
	m.instSettle.Begin(id, rdsdriver.StateModifying, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultAzureDBSettle))

	out := inst
	out.State = m.settleState(id, out.State)

	return &out, nil
}

// rotatePassword sets a new administrator password on the real database backing
// the server, if any, so the new credential authenticates. An empty password is
// a no-op. The caller holds the server's engine key and not mu: the engine can
// take seconds.
func (m *Mock) rotatePassword(ctx context.Context, id, password string) error {
	inst, ok := m.instances.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "MySQL Flexible Server %q not found", id)
	}

	if err := dbengine.RotatePassword(ctx, m.opts.DatabaseEngine, &inst, password); err != nil {
		return err
	}

	if password != "" && m.opts.DatabaseEngine != nil {
		m.adminPasswords.Set(id, password)
	}

	return nil
}

// applyModify overlays the non-empty fields of input onto inst; a zero-valued
// field means "no change". Split out of ModifyInstance so each side stays under
// the cyclomatic-complexity budget.
func applyModify(inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) {
	if input.InstanceClass != "" {
		inst.InstanceClass = input.InstanceClass
	}

	if input.SKUTier != "" {
		inst.SKUTier = input.SKUTier
	}

	if input.AllocatedStorage > 0 {
		inst.AllocatedStorage = input.AllocatedStorage
	}

	if input.BackupRetentionPeriod > 0 {
		inst.BackupRetentionPeriod = input.BackupRetentionPeriod
	}

	if input.EngineVersion != "" {
		inst.EngineVersion = input.EngineVersion
	}

	if input.MultiAZ != nil {
		inst.MultiAZ = *input.MultiAZ
		if rdsdriver.HAEnabled(inst.HighAvailabilityMode) != inst.MultiAZ {
			inst.HighAvailabilityMode = rdsdriver.HAModeOr("", inst.MultiAZ)
		}
	}

	applyModifyHA(inst, input)
	applyModifyFlex(&inst.AzureFlex, &input.AzureFlex)

	if input.Tags != nil {
		inst.Tags = copyTags(input.Tags)
	}
}

// resolveFlexOptions fills the storage and backup toggles a create omitted with
// the MySQL Flexible Server defaults: storage auto-grow on, auto IO scaling,
// log on disk and geo-redundant backup off. Real Azure always returns all four.
func resolveFlexOptions(in rdsdriver.AzureFlexOptions) rdsdriver.AzureFlexOptions {
	return rdsdriver.AzureFlexOptions{
		StorageAutoGrow:      orDefault(in.StorageAutoGrow, statusEnabled),
		StorageAutoIOScaling: orDefault(in.StorageAutoIOScaling, statusDisabled),
		StorageLogOnDisk:     orDefault(in.StorageLogOnDisk, statusDisabled),
		GeoRedundantBackup:   orDefault(in.GeoRedundantBackup, statusDisabled),
	}
}

// applyModifyFlex overlays the submitted toggles; an empty one is left as is.
func applyModifyFlex(cur, in *rdsdriver.AzureFlexOptions) {
	*cur = rdsdriver.AzureFlexOptions{
		StorageAutoGrow:      orDefault(in.StorageAutoGrow, cur.StorageAutoGrow),
		StorageAutoIOScaling: orDefault(in.StorageAutoIOScaling, cur.StorageAutoIOScaling),
		StorageLogOnDisk:     orDefault(in.StorageLogOnDisk, cur.StorageLogOnDisk),
		GeoRedundantBackup:   orDefault(in.GeoRedundantBackup, cur.GeoRedundantBackup),
	}
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

// applyModifyHA applies a high-availability mode change: an empty mode is left
// untouched, disabling HA clears the standby zone, and enabling it records the
// requested one.
func applyModifyHA(inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) {
	if input.HighAvailabilityMode == "" {
		return
	}

	inst.HighAvailabilityMode = input.HighAvailabilityMode
	inst.MultiAZ = rdsdriver.HAEnabled(input.HighAvailabilityMode)

	if inst.MultiAZ {
		inst.StandbyAvailabilityZone = input.StandbyAvailabilityZone
	} else {
		inst.StandbyAvailabilityZone = ""
	}
}

// DeleteInstance removes a server.
func (m *Mock) DeleteInstance(ctx context.Context, id string) error {
	return m.deleteInstanceScoped(ctx, id, scope.Scope{})
}

// DeleteInstanceInScope removes a server, refusing (NotFound) when it exists
// but was created under a different subscription/resource group. Implements
// the optional rdsdriver.ScopedDelete capability so a cross-tenant DELETE
// through the ARM handler can never remove another scope's server.
func (m *Mock) DeleteInstanceInScope(ctx context.Context, id string, filter scope.Scope) error {
	return m.deleteInstanceScoped(ctx, id, filter)
}

// Purge deletes every server recorded under the resource group,
// with its databases, firewall rules and configurations. It backs the ARM
// resource-group delete cascade. An unscoped server is never selected.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	var errs []error

	for _, id := range m.instances.Keys() {
		inst, ok := m.instances.Get(id)
		if !ok || !inst.Scope.InResourceGroup(in.Subscription, in.ResourceGroup) {
			continue
		}

		if err := m.deleteInstanceScoped(ctx, id, inst.Scope); err != nil && !cerrors.IsNotFound(err) {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// deleteInstanceScoped checks the scope, removes the server, then tears the
// real database down without holding mu. The engine key keeps a create, a
// password change or another delete of the same server out meanwhile. A zero filter
// matches any scope (see scope.Scope.Matches), so DeleteInstance's unscoped
// callers are unaffected.
func (m *Mock) deleteInstanceScoped(ctx context.Context, id string, filter scope.Scope) (err error) {
	at := m.serverScope(id)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.DBforMySQL/flexibleServers", id)

	release := m.engineOps.HoldKeys(ctx, id)
	defer release()

	inst, ok := m.instances.Get(id)
	if !ok || !inst.Scope.Matches(filter) {
		return cerrors.Newf(cerrors.NotFound, "MySQL Flexible Server %q not found", id)
	}

	m.mu.Lock()
	m.instances.Delete(id)
	m.adminPasswords.Delete(id)
	m.instSettle.Clear(id)
	m.deleteChildren(id)
	m.mu.Unlock()

	// Tear down the real database backing the server, if any.
	dbengine.Release(ctx, m.opts.DatabaseEngine, &inst, m.opts.EngineTeardownFailed)

	return nil
}

// deleteChildren removes the databases, firewall rules and configurations that
// belong to server id, matching Azure's cascade delete on server removal. The
// caller already holds the write lock.
func (m *Mock) deleteChildren(server string) {
	prefix := server + "/"

	for key := range m.databases.All() {
		if strings.HasPrefix(key, prefix) {
			m.databases.Delete(key)
		}
	}

	for key := range m.firewallRules.All() {
		if strings.HasPrefix(key, prefix) {
			m.firewallRules.Delete(key)
		}
	}

	for key := range m.configurations.All() {
		if strings.HasPrefix(key, prefix) {
			m.configurations.Delete(key)
		}
	}
}

// StartInstance moves a stopped server back to runnable.
func (m *Mock) StartInstance(ctx context.Context, id string) error {
	return m.transitionInstance(ctx, id, rdsdriver.StateStopped, rdsdriver.StateAvailable,
		cpuMetricRunning, connectionMetricValue, diskReadOpsRunning, diskWriteOpsRunning, "start")
}

// StopInstance moves a runnable server to stopped.
func (m *Mock) StopInstance(ctx context.Context, id string) error {
	return m.transitionInstance(ctx, id, rdsdriver.StateAvailable, rdsdriver.StateStopped,
		cpuMetricStopped, 0, 0, 0, "stop")
}

// RebootInstance restarts a running server.
func (m *Mock) RebootInstance(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "MySQL Flexible Server %q not found", id)
	}

	if inst.State != rdsdriver.StateAvailable {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"MySQL Flexible Server %q is in state %q; restart requires %q", id, inst.State, rdsdriver.StateAvailable)
	}

	m.instances.Set(id, inst)

	// A restart briefly reports Updating (StateRebooting → Updating) before
	// settling back to Ready under AsyncSettle; a no-op when settle is off.
	m.instSettle.Begin(id, rdsdriver.StateRebooting, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultDBRebootSettle))

	m.emitInstanceMetrics(ctx, id, cpuMetricRunning, connectionMetricValue, diskReadOpsRunning, diskWriteOpsRunning)

	return nil
}

func (m *Mock) transitionInstance(ctx context.Context, id, from, to string, cpu, conns, readOps, writeOps float64, verb string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "MySQL Flexible Server %q not found", id)
	}

	if inst.State == to {
		return nil // idempotent
	}

	if inst.State != from {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"MySQL Flexible Server %q is in state %q; %s requires %q", id, inst.State, verb, from)
	}

	inst.State = to
	m.instances.Set(id, inst)

	// A start/stop transition supersedes any post-create settle window, so the
	// new terminal state is observed immediately.
	m.instSettle.Clear(id)

	m.emitInstanceMetrics(ctx, id, cpu, conns, readOps, writeOps)

	return nil
}

// CreateCluster is unsupported on MySQL Flexible Server.
//
//nolint:gocritic // signature matches the driver interface.
func (*Mock) CreateCluster(_ context.Context, _ rdsdriver.ClusterConfig) (*rdsdriver.Cluster, error) {
	return nil, cerrors.New(cerrors.InvalidArgument,
		"MySQL Flexible Server does not support Aurora-style clusters; use replicas instead")
}

// DescribeClusters returns an empty list: Flex MySQL has no clusters.
func (*Mock) DescribeClusters(_ context.Context, _ []string) ([]rdsdriver.Cluster, error) {
	return []rdsdriver.Cluster{}, nil
}

// ModifyCluster is unsupported on MySQL Flexible Server.
//
//nolint:gocritic // input matches the driver interface signature.
func (*Mock) ModifyCluster(
	_ context.Context, _ string, _ rdsdriver.ModifyInstanceInput,
) (*rdsdriver.Cluster, error) {
	return nil, cerrors.New(cerrors.InvalidArgument, "MySQL Flexible Server does not support clusters")
}

// DeleteCluster is unsupported on MySQL Flexible Server.
func (*Mock) DeleteCluster(_ context.Context, _ string) error {
	return cerrors.New(cerrors.InvalidArgument, "MySQL Flexible Server does not support clusters")
}

// StartCluster is unsupported on MySQL Flexible Server.
func (*Mock) StartCluster(_ context.Context, _ string) error {
	return cerrors.New(cerrors.InvalidArgument, "MySQL Flexible Server does not support clusters")
}

// StopCluster is unsupported on MySQL Flexible Server.
func (*Mock) StopCluster(_ context.Context, _ string) error {
	return cerrors.New(cerrors.InvalidArgument, "MySQL Flexible Server does not support clusters")
}

// CreateSnapshot creates a portable-only synthetic backup. Azure exposes MySQL
// Flex backups via Microsoft.DataProtection, not flexibleServers itself, so
// the SDK-compat handler does not surface this op. Go callers can still
// drive backups through the typed API.
func (m *Mock) CreateSnapshot(_ context.Context, cfg rdsdriver.SnapshotConfig) (*rdsdriver.Snapshot, error) {
	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "snapshot id is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(cfg.InstanceID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "MySQL Flexible Server %q not found", cfg.InstanceID)
	}

	if _, ok := m.snapshots.Get(cfg.ID); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "backup %q already exists", cfg.ID)
	}

	snap := rdsdriver.Snapshot{
		ID:               cfg.ID,
		ARN:              idgen.AzureID(m.opts.AccountID, resourceGroupTag, providerNamespace, "backups", cfg.ID),
		InstanceID:       cfg.InstanceID,
		Engine:           inst.Engine,
		EngineVersion:    inst.EngineVersion,
		AllocatedStorage: inst.AllocatedStorage,
		State:            rdsdriver.SnapshotAvailable,
		CreatedAt:        m.opts.Clock.Now().UTC(),
		Tags:             copyTags(cfg.Tags),
	}

	m.snapshots.Set(cfg.ID, snap)

	out := snap

	return &out, nil
}

// DescribeSnapshots returns snapshots filtered by ids and/or instance.
func (m *Mock) DescribeSnapshots(
	_ context.Context, ids []string, instanceID string,
) ([]rdsdriver.Snapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	all := m.snapshots.All()
	idSet := stringSet(ids)

	out := make([]rdsdriver.Snapshot, 0, len(all))

	//nolint:gocritic // map values are sized for accuracy; copy is unavoidable when materializing the result slice.
	for _, snap := range all {
		if instanceID != "" && snap.InstanceID != instanceID {
			continue
		}

		if len(idSet) > 0 {
			if _, ok := idSet[snap.ID]; !ok {
				continue
			}
		}

		out = append(out, snap)
	}

	return out, nil
}

// DeleteSnapshot removes a portable backup.
func (m *Mock) DeleteSnapshot(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.snapshots.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "backup %q not found", id)
	}

	return nil
}

// RestoreInstanceFromSnapshot creates a new server from a portable backup.
//
//nolint:gocritic // input matches the driver interface signature.
func (m *Mock) RestoreInstanceFromSnapshot(
	ctx context.Context, input rdsdriver.RestoreInstanceInput,
) (*rdsdriver.Instance, error) {
	if input.NewInstanceID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "new server name is required")
	}

	if err := checkHAMode(input.HighAvailabilityMode); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	snap, ok := m.snapshots.Get(input.SnapshotID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "backup %q not found", input.SnapshotID)
	}

	if _, ok := m.instances.Get(input.NewInstanceID); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists,
			"MySQL Flexible Server %q already exists", input.NewInstanceID)
	}

	sku := input.InstanceClass
	if sku == "" {
		sku = defaultSKU
	}

	skuTier := input.SKUTier
	if skuTier == "" {
		skuTier = defaultSKUTier
	}

	now := m.opts.Clock.Now().UTC()

	inst := rdsdriver.Instance{
		ID:                    input.NewInstanceID,
		ARN:                   m.armResourceID(input.NewInstanceID),
		Engine:                snap.Engine,
		EngineVersion:         snap.EngineVersion,
		InstanceClass:         sku,
		SKUTier:               skuTier,
		BackupRetentionPeriod: defaultBackupDays,
		AllocatedStorage:      snap.AllocatedStorage,
		StorageType:           defaultStorageType,
		AzureFlex:             resolveFlexOptions(rdsdriver.AzureFlexOptions{}),
		Endpoint:              input.NewInstanceID + endpointSuffix,
		Port:                  defaultPort,
		State:                 rdsdriver.StateAvailable,
		Location:              m.opts.Region,
		HighAvailabilityMode:  rdsdriver.HAModeDisabled,
		CreatedAt:             now,
		Tags:                  copyTags(input.Tags),
	}

	m.instances.Set(input.NewInstanceID, inst)

	// A restore provisions a fresh server, so it settles Starting → Ready like a
	// create under AsyncSettle; a no-op when settle is off.
	m.instSettle.Begin(input.NewInstanceID, rdsdriver.StateCreating, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultAzureDBSettle))

	m.emitInstanceMetrics(ctx, input.NewInstanceID, cpuMetricRunning, connectionMetricValue, diskReadOpsRunning, diskWriteOpsRunning)

	out := inst
	out.State = m.settleState(input.NewInstanceID, out.State)

	return &out, nil
}

// CreateClusterSnapshot is unsupported on MySQL Flexible Server.
func (*Mock) CreateClusterSnapshot(
	_ context.Context, _ rdsdriver.ClusterSnapshotConfig,
) (*rdsdriver.ClusterSnapshot, error) {
	return nil, cerrors.New(cerrors.InvalidArgument, "MySQL Flexible Server does not support cluster snapshots")
}

// DescribeClusterSnapshots returns an empty list: Flex MySQL has no clusters.
func (*Mock) DescribeClusterSnapshots(
	_ context.Context, _ []string, _ string,
) ([]rdsdriver.ClusterSnapshot, error) {
	return []rdsdriver.ClusterSnapshot{}, nil
}

// DeleteClusterSnapshot is unsupported on MySQL Flexible Server.
func (*Mock) DeleteClusterSnapshot(_ context.Context, _ string) error {
	return cerrors.New(cerrors.InvalidArgument, "MySQL Flexible Server does not support cluster snapshots")
}

// RestoreClusterFromSnapshot is unsupported on MySQL Flexible Server.
func (*Mock) RestoreClusterFromSnapshot(
	_ context.Context, _ rdsdriver.RestoreClusterInput,
) (*rdsdriver.Cluster, error) {
	return nil, cerrors.New(cerrors.InvalidArgument, "MySQL Flexible Server does not support clusters")
}

func stringSet(values []string) map[string]struct{} {
	if len(values) == 0 {
		return nil
	}

	out := make(map[string]struct{}, len(values))
	for _, v := range values {
		out[v] = struct{}{}
	}

	return out
}
