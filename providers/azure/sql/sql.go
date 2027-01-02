// Package sql provides an in-memory mock of Microsoft.Sql (Azure SQL
// Database). It implements relationaldb/driver.RelationalDB so the same
// backend serves both the typed Go API and the SDK-compat
// HTTP layer.
//
// Mapping into the relationaldb shape:
//
//   - Cluster                 → Microsoft.Sql logical server (a connection
//     endpoint that groups databases, billed per-DB).
//   - Instance with ClusterID → A database under that server. The instance ID
//     in the portable API is the DB name; the
//     ClusterID is the server name.
//   - Snapshot                → A database long-term retention backup.
//   - ClusterSnapshot         → Not supported (Azure SQL has no server-level
//     snapshots). Cluster-snapshot methods return
//     InvalidArgument.
//
// Lifecycle: Azure SQL databases are "always on": there is no native
// start/stop API. The mock still tracks state transitions so portable-API
// users can drive Start/Stop and observe deterministic behavior; the
// transitions don't affect the ARM-visible state.
package sql

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	defaultPort        = 1433
	defaultStorageGB   = 32
	defaultStorageType = "GeneralPurpose"
	defaultSKU         = "GP_S_Gen5_2"
	armProvider        = "Microsoft.Sql"
	cpuMetricRunning   = 0.25
	cpuMetricStopped   = 0.0
	dtuRunning         = 50.0

	// Azure SQL logical-server defaults synthesized when a create omits them, so
	// a read round-trips like real Azure SQL. minimalTlsVersion defaults to "1.2",
	// public endpoint access is Enabled, and outbound access is unrestricted.
	defaultServerVersion           = "12.0"
	defaultMinimalTLSVersion       = "1.2"
	defaultPublicNetworkAccess     = "Enabled"
	defaultRestrictOutboundNetwork = "Disabled"
)

var (
	_ rdsdriver.RelationalDB         = (*Mock)(nil)
	_ rdsdriver.DatabaseUpdater      = (*Mock)(nil)
	_ rdsdriver.LocationCapabilities = (*Mock)(nil)
)

// Mock is the in-memory Azure SQL implementation.
type Mock struct {
	containers.Reporter

	mu sync.RWMutex

	// clusters key = server name
	clusters *memstore.Store[rdsdriver.Cluster]
	// instances key = "server/database"
	instances *memstore.Store[rdsdriver.Instance]
	// snapshots key = snapshot id
	snapshots *memstore.Store[rdsdriver.Snapshot]

	// child resources keyed "server/name"
	firewallRules  *memstore.Store[rdsdriver.FirewallRule]
	vnetRules      *memstore.Store[rdsdriver.VNetRule]
	elasticPools   *memstore.Store[rdsdriver.ElasticPool]
	failoverGroups *memstore.Store[rdsdriver.FailoverGroup]
	// aadAdmins key = server name (a server has at most one)
	aadAdmins *memstore.Store[rdsdriver.AADAdmin]

	// managed instances key = instance name; managed databases key = "mi/db"
	managedInstances *memstore.Store[rdsdriver.ManagedInstance]
	managedDatabases *memstore.Store[rdsdriver.ManagedDatabase]

	// logical databases on a SQL server, key = "server/name"
	databases *memstore.Store[rdsdriver.Database]
	// transparent-data-encryption records, key = "server/database"
	tde *memstore.Store[rdsdriver.TransparentDataEncryption]
	// retention policies, key = "server/database"; connPolicies key = server
	str          *memstore.Store[rdsdriver.ShortTermRetentionPolicy]
	ltr          *memstore.Store[rdsdriver.LongTermRetentionPolicy]
	connPolicies *memstore.Store[string]

	// instSettle overlays a transient Creating / Updating window over a database
	// instance's stored available state on the portable relationaldb path
	// (keyed "server/database"). dbSettle overlays the ARM database status
	// (Creating / Scaling → Online) on the wire Databases-capability path (keyed
	// "server/name"). Both are no-ops unless config.Options.AsyncSettle is set
	// (SettleDuration returns 0 → inactive window → historical synchronous
	// behavior); each Set carries its own lock.
	instSettle *settle.Set
	dbSettle   *settle.Set

	opts       *config.Options
	monitoring mondriver.Monitoring

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Azure SQL mock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:           writes,
		clusters:         memstore.New[rdsdriver.Cluster](counted),
		instances:        memstore.New[rdsdriver.Instance](counted),
		snapshots:        memstore.New[rdsdriver.Snapshot](counted),
		firewallRules:    memstore.New[rdsdriver.FirewallRule](counted),
		vnetRules:        memstore.New[rdsdriver.VNetRule](counted),
		elasticPools:     memstore.New[rdsdriver.ElasticPool](counted),
		failoverGroups:   memstore.New[rdsdriver.FailoverGroup](counted),
		aadAdmins:        memstore.New[rdsdriver.AADAdmin](counted),
		databases:        memstore.New[rdsdriver.Database](counted),
		tde:              memstore.New[rdsdriver.TransparentDataEncryption](counted),
		str:              memstore.New[rdsdriver.ShortTermRetentionPolicy](counted),
		ltr:              memstore.New[rdsdriver.LongTermRetentionPolicy](counted),
		connPolicies:     memstore.New[string](counted),
		managedInstances: memstore.New[rdsdriver.ManagedInstance](counted),
		managedDatabases: memstore.New[rdsdriver.ManagedDatabase](counted),
		instSettle:       settle.NewSet(),
		dbSettle:         settle.NewSet(),
		opts:             opts,
	}
}

// settleInstState overlays an instance's settle window (if any) onto its stored
// terminal state: the transient value while the window is active and unelapsed,
// otherwise final. Absent window → final.
func (m *Mock) settleInstState(server, database, final string) string {
	return m.instSettle.State(instanceKey(server, database), m.opts.Clock.Now(), final)
}

// SetMonitoring wires an Azure-Monitor-style backend for auto-metric emission.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// emitDatabaseMetrics emits Microsoft.Sql/servers/databases-shaped metrics.
func (m *Mock) emitDatabaseMetrics(ctx context.Context, server, database string, cpuFrac, dtu float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	resourceID := serverDatabaseResourceID(m.opts.Region, server, database)
	dims := map[string]string{"resourceId": resourceID}

	data := []mondriver.MetricDatum{
		{Namespace: "Microsoft.Sql/servers/databases", MetricName: "cpu_percent",
			Value: cpuFrac * 100, Unit: "Percent", Dimensions: dims, Timestamp: now},
		{Namespace: "Microsoft.Sql/servers/databases", MetricName: "dtu_consumption_percent",
			Value: dtu, Unit: "Percent", Dimensions: dims, Timestamp: now},
		{Namespace: "Microsoft.Sql/servers/databases", MetricName: "storage_percent",
			Value: 25, Unit: "Percent", Dimensions: dims, Timestamp: now},
		{Namespace: "Microsoft.Sql/servers/databases", MetricName: "connection_successful",
			Value: 5, Unit: "Count", Dimensions: dims, Timestamp: now},
		{Namespace: "Microsoft.Sql/servers/databases", MetricName: "connection_failed",
			Value: 0, Unit: "Count", Dimensions: dims, Timestamp: now},
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

// serverDatabaseResourceID constructs the canonical Azure resource ID for a
// (server, database) pair.
func serverDatabaseResourceID(region, server, database string) string {
	return fmt.Sprintf("/subscriptions/%s/resourceGroups/%s/providers/%s/servers/%s/databases/%s",
		region, region, armProvider, server, database)
}

// instanceKey is the storage key used for an instance in the relationaldb
// model: "{server}/{database}". Encoding the server in the key is what lets
// the same database name exist under different servers without collision.
func instanceKey(server, database string) string {
	return server + "/" + database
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

// cloneInstance / cloneCluster / cloneSnapshot deep-copy the slice/map fields so
// a returned value never aliases the memstore: a caller mutating its result
// (or a concurrent reader) can't corrupt the store or trigger a concurrent-map
// read/write panic. Callers own the returned copy.
//
//nolint:gocritic // value copy is intentional: the result must not alias the store.
func cloneInstance(inst rdsdriver.Instance) rdsdriver.Instance {
	inst.Tags = copyTags(inst.Tags)
	inst.VPCSecurityGroups = cloneStrings(inst.VPCSecurityGroups)
	inst.ReadReplicaTargets = cloneStrings(inst.ReadReplicaTargets)

	return inst
}

//nolint:gocritic // value copy is intentional: the result must not alias the store.
func cloneCluster(c rdsdriver.Cluster) rdsdriver.Cluster {
	c.Tags = copyTags(c.Tags)
	c.VPCSecurityGroups = cloneStrings(c.VPCSecurityGroups)
	c.Members = cloneStrings(c.Members)
	c.Identity = c.Identity.Clone()
	c.AzureADAdministrator = cloneAzureADAdministrator(c.AzureADAdministrator)

	return c
}

func cloneAzureADAdministrator(admin *rdsdriver.AzureADAdministrator) *rdsdriver.AzureADAdministrator {
	if admin == nil {
		return nil
	}

	out := *admin

	return &out
}

// setServerIdentity applies the managed identity of a request to cluster. A nil
// identity and an empty primary keep the stored ones. A server without
// user-assigned identities has no primary one; an explicit or stale primary
// that is no longer attached is rejected.
func setServerIdentity(cluster *rdsdriver.Cluster, identity *azureidentity.Identity, primary string) error {
	if identity != nil {
		cluster.Identity = azureidentity.Resolve(identity.Over(cluster.Identity),
			idgen.AzureID(cluster.Scope.Subscription, cluster.Scope.ResourceGroup, armProvider, "servers", cluster.ID))
	}

	if primary != "" {
		cluster.PrimaryUserAssignedIdentityID = primary
	}

	if cluster.PrimaryUserAssignedIdentityID == "" {
		return nil
	}

	if !validPrimaryUserAssignedIdentity(cluster.Identity, cluster.PrimaryUserAssignedIdentityID) {
		if primary != "" || (cluster.Identity != nil && len(cluster.Identity.UserAssigned) > 0) {
			return cerrors.NewReason(
				cerrors.InvalidArgument,
				reasonInvalidPrimaryIdentity,
				"primaryUserAssignedIdentityId is not attached to the server",
			)
		}

		cluster.PrimaryUserAssignedIdentityID = ""
	}

	return nil
}

//nolint:gocritic // value copy is intentional: the result must not alias the store.
func cloneSnapshot(s rdsdriver.Snapshot) rdsdriver.Snapshot {
	s.Tags = copyTags(s.Tags)

	return s
}

// CreateInstance creates a new database under an existing logical server.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) CreateInstance(ctx context.Context, cfg rdsdriver.InstanceConfig) (*rdsdriver.Instance, error) {
	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "database name is required")
	}

	if cfg.ClusterID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"ClusterID (Azure SQL logical server) is required to create a database")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	server, ok := m.clusters.Get(cfg.ClusterID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Azure SQL server %q not found", cfg.ClusterID)
	}

	key := instanceKey(cfg.ClusterID, cfg.ID)
	if _, ok := m.instances.Get(key); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists,
			"database %q already exists on server %q", cfg.ID, cfg.ClusterID)
	}

	if err := m.requireElasticPool(cfg.ClusterID, cfg.ElasticPoolID); err != nil {
		return nil, err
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

	inst := rdsdriver.Instance{
		ID:               cfg.ID,
		ARN:              serverDatabaseResourceID(m.opts.Region, cfg.ClusterID, cfg.ID),
		Engine:           "SQLServer",
		EngineVersion:    cfg.EngineVersion,
		InstanceClass:    sku,
		AllocatedStorage: storage,
		StorageType:      storageType,
		Endpoint:         cfg.ClusterID + ".database.windows.net",
		Port:             defaultPort,
		State:            rdsdriver.StateAvailable,
		ClusterID:        cfg.ClusterID,
		ElasticPoolID:    cfg.ElasticPoolID,
		Location:         server.Location,
		CreatedAt:        m.opts.Clock.Now().UTC(),
		Tags:             copyTags(cfg.Tags),
	}

	m.instances.Set(key, inst)

	server.Members = append(server.Members, cfg.ID)
	m.clusters.Set(cfg.ClusterID, server)

	// Under AsyncSettle a fresh database reports creating until the window
	// elapses, matching real Azure SQL (status Creating → Online). Default off →
	// SettleDuration 0 → inactive window → available immediately.
	m.instSettle.Begin(instanceKey(cfg.ClusterID, cfg.ID), rdsdriver.StateCreating,
		m.opts.Clock.Now(), m.opts.SettleDuration(settle.DefaultAzureDBSettle))

	m.emitDatabaseMetrics(ctx, cfg.ClusterID, cfg.ID, cpuMetricRunning, dtuRunning)

	out := cloneInstance(inst)
	out.State = m.settleInstState(cfg.ClusterID, cfg.ID, out.State)

	return &out, nil
}

// DescribeInstances returns instances. With ids empty: all databases across
// all servers. With ids set: each id may be either bare "{database}" (resolved
// against the unique server, ambiguity error otherwise) or the composite
// "{server}/{database}".
func (m *Mock) DescribeInstances(_ context.Context, ids []string) ([]rdsdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(ids) == 0 {
		all := m.instances.All()
		out := make([]rdsdriver.Instance, 0, len(all))

		//nolint:gocritic // map values are large structs; copy is unavoidable when materializing the result slice.
		for _, v := range all {
			c := cloneInstance(v)
			c.State = m.settleInstState(c.ClusterID, c.ID, c.State)
			out = append(out, c)
		}

		return out, nil
	}

	out := make([]rdsdriver.Instance, 0, len(ids))

	for _, id := range ids {
		inst, err := m.lookupInstance(id)
		if err != nil {
			return nil, err
		}

		c := cloneInstance(inst)
		c.State = m.settleInstState(c.ClusterID, c.ID, c.State)
		out = append(out, c)
	}

	return out, nil
}

// lookupInstance resolves an id (either "{server}/{db}" or just "{db}") to an
// Instance. Bare names are accepted only when a single matching database
// exists across all servers. Caller must hold m.mu (read or write).
func (m *Mock) lookupInstance(id string) (rdsdriver.Instance, error) {
	if inst, ok := m.instances.Get(id); ok {
		return inst, nil
	}

	matches := m.instances.Filter(func(_ string, inst rdsdriver.Instance) bool {
		return inst.ID == id
	})

	switch len(matches) {
	case 0:
		return rdsdriver.Instance{}, cerrors.Newf(cerrors.NotFound, "database %q not found", id)
	case 1:
		//nolint:gocritic // single iteration to extract the only match; copy unavoidable.
		for _, v := range matches {
			return v, nil
		}
	}

	return rdsdriver.Instance{}, cerrors.Newf(cerrors.InvalidArgument,
		"database name %q is ambiguous across servers; pass {server}/{database}", id)
}

// ModifyInstance applies the supplied changes to a database.
//
//nolint:gocritic // input matches the driver interface signature.
func (m *Mock) ModifyInstance(
	_ context.Context, id string, input rdsdriver.ModifyInstanceInput,
) (*rdsdriver.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, err := m.lookupInstance(id)
	if err != nil {
		return nil, err
	}

	if input.InstanceClass != "" {
		inst.InstanceClass = input.InstanceClass
	}

	if input.AllocatedStorage > 0 {
		inst.AllocatedStorage = input.AllocatedStorage
	}

	if input.EngineVersion != "" {
		inst.EngineVersion = input.EngineVersion
	}

	if input.ElasticPoolID != "" {
		if err := m.requireElasticPool(inst.ClusterID, input.ElasticPoolID); err != nil {
			return nil, err
		}

		inst.ElasticPoolID = input.ElasticPoolID
	}

	if input.Tags != nil {
		inst.Tags = copyTags(input.Tags)
	}

	m.instances.Set(instanceKey(inst.ClusterID, inst.ID), inst)

	// Under AsyncSettle a modified database briefly reports updating before
	// settling back to available; a no-op when settle is off.
	m.instSettle.Begin(instanceKey(inst.ClusterID, inst.ID), rdsdriver.StateModifying,
		m.opts.Clock.Now(), m.opts.SettleDuration(settle.DefaultAzureDBSettle))

	out := cloneInstance(inst)
	out.State = m.settleInstState(inst.ClusterID, inst.ID, out.State)

	return &out, nil
}

// DeleteInstance removes a database.
func (m *Mock) DeleteInstance(ctx context.Context, id string) (err error) {
	server, name := m.serverOf(id)
	at := m.serverScope(server)
	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.Sql/servers/databases", server, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	inst, err := m.lookupInstance(id)
	if err != nil {
		return err
	}

	m.instances.Delete(instanceKey(inst.ClusterID, inst.ID))
	m.instSettle.Clear(instanceKey(inst.ClusterID, inst.ID))

	cluster, ok := m.clusters.Get(inst.ClusterID)
	if ok {
		cluster.Members = removeString(cluster.Members, inst.ID)
		m.clusters.Set(inst.ClusterID, cluster)
	}

	return nil
}

// StartInstance flips a database to available state. Azure SQL doesn't have a
// native start endpoint, so this is observable only via the portable API.
func (m *Mock) StartInstance(ctx context.Context, id string) error {
	return m.transitionInstance(ctx, id, rdsdriver.StateStopped, rdsdriver.StateAvailable, cpuMetricRunning, dtuRunning, "start")
}

// StopInstance flips a database to stopped state.
func (m *Mock) StopInstance(ctx context.Context, id string) error {
	return m.transitionInstance(ctx, id, rdsdriver.StateAvailable, rdsdriver.StateStopped, cpuMetricStopped, 0, "stop")
}

// RebootInstance is a no-op state-wise; emits a fresh metric tick.
func (m *Mock) RebootInstance(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, err := m.lookupInstance(id)
	if err != nil {
		return err
	}

	if inst.State != rdsdriver.StateAvailable {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"database %q is in state %q; reboot requires %q", id, inst.State, rdsdriver.StateAvailable)
	}

	m.emitDatabaseMetrics(ctx, inst.ClusterID, inst.ID, cpuMetricRunning, dtuRunning)

	return nil
}

func (m *Mock) transitionInstance(ctx context.Context, id, from, to string, cpu, dtu float64, verb string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, err := m.lookupInstance(id)
	if err != nil {
		return err
	}

	if inst.State == to {
		return nil // idempotent
	}

	if inst.State != from {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"database %q is in state %q; %s requires %q", id, inst.State, verb, from)
	}

	inst.State = to
	m.instances.Set(instanceKey(inst.ClusterID, inst.ID), inst)

	// A start/stop transition supersedes any post-create settle window, so the
	// new terminal state is observed immediately.
	m.instSettle.Clear(instanceKey(inst.ClusterID, inst.ID))

	m.emitDatabaseMetrics(ctx, inst.ClusterID, inst.ID, cpu, dtu)

	return nil
}

// visible reports whether the subscription of the call sees a server or managed
// instance recorded at at. One without a subscription is seen by every call.
func visible(ctx context.Context, at scope.Scope) bool {
	return at.Subscription == "" || scope.Lists(ctx, at.Subscription)
}

// server returns the logical server id in the subscription of the call. The
// caller holds a lock.
func (m *Mock) server(ctx context.Context, id string) (rdsdriver.Cluster, bool) {
	c, ok := m.clusters.Get(id)
	if !ok || !visible(ctx, c.Scope) {
		return rdsdriver.Cluster{}, false
	}

	return c, true
}

// otherSubscription refuses a call on a child of a server that another
// subscription holds. A missing server is answered by the operation itself.
func (m *Mock) otherSubscription(ctx context.Context, server string) error {
	c, ok := m.clusters.Get(server)
	if ok && !visible(ctx, c.Scope) {
		return cerrors.Newf(cerrors.NotFound, "Azure SQL server %q not found", server)
	}

	return nil
}

// otherSubscriptionInstance is otherSubscription for a managed instance.
func (m *Mock) otherSubscriptionInstance(ctx context.Context, name string) error {
	mi, ok := m.managedInstances.Get(name)
	if ok && !visible(ctx, mi.Scope) {
		return cerrors.Newf(cerrors.NotFound, "managed instance %q not found", name)
	}

	return nil
}

// nameTaken refuses a create of a name that another resource group or
// subscription holds: it is a host name, so it is taken for everyone. One that
// was made without a scope, or without a part of it, is free for the caller to
// take over.
func nameTaken(have, want scope.Scope, name string) error {
	differ := func(a, b string) bool { return a != "" && b != "" && !strings.EqualFold(a, b) }
	if !differ(have.Subscription, want.Subscription) && !differ(have.ResourceGroup, want.ResourceGroup) {
		return nil
	}

	return cerrors.Newf(cerrors.FailedPrecondition, "The name '%s' already exists. Choose a different name.", name)
}

// CreateCluster creates an Azure SQL logical server.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) CreateCluster(_ context.Context, cfg rdsdriver.ClusterConfig) (*rdsdriver.Cluster, error) {
	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "server name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if existing, ok := m.clusters.Get(cfg.ID); ok {
		if err := nameTaken(existing.Scope, cfg.Scope, cfg.ID); err != nil {
			return nil, err
		}

		return nil, cerrors.Newf(cerrors.AlreadyExists, "Azure SQL server %q already exists", cfg.ID)
	}

	if err := validateServerCreate(&cfg); err != nil {
		return nil, err
	}

	masterUsername := cfg.MasterUsername
	if cfg.AzureADOnlyAuthentication && masterUsername == "" {
		masterUsername = generatedAzureSQLLogin(cfg.Scope.Subscription, cfg.Scope.ResourceGroup, cfg.ID)
	}

	cluster := rdsdriver.Cluster{
		ID:                            cfg.ID,
		ARN:                           idgen.AzureID(m.opts.Region, m.opts.Region, armProvider, "servers", cfg.ID),
		Engine:                        "SQLServer",
		EngineVersion:                 orDefault(cfg.EngineVersion, defaultServerVersion),
		MasterUsername:                masterUsername,
		Endpoint:                      cfg.ID + ".database.windows.net",
		Port:                          defaultPort,
		State:                         rdsdriver.StateAvailable,
		Location:                      orDefault(cfg.Location, m.opts.Region),
		CreatedAt:                     m.opts.Clock.Now().UTC(),
		Tags:                          copyTags(cfg.Tags),
		Scope:                         cfg.Scope,
		MinimalTLSVersion:             orDefault(cfg.MinimalTLSVersion, defaultMinimalTLSVersion),
		PublicNetworkAccess:           orDefault(cfg.PublicNetworkAccess, defaultPublicNetworkAccess),
		RestrictOutboundNetworkAccess: orDefault(cfg.RestrictOutboundNetworkAccess, defaultRestrictOutboundNetwork),
		AzureADOnlyAuthentication:     cfg.AzureADOnlyAuthentication,
		AzureADAdministrator:          cloneAzureADAdministrator(cfg.AzureADAdministrator),
	}

	if err := setServerIdentity(&cluster, cfg.Identity, cfg.PrimaryUserAssignedIdentityID); err != nil {
		return nil, err
	}

	m.clusters.Set(cfg.ID, cluster)

	if cluster.AzureADAdministrator != nil {
		m.aadAdmins.Set(cfg.ID, rdsdriver.AADAdmin{
			Server:   cfg.ID,
			Name:     aadAdminName,
			Login:    cluster.AzureADAdministrator.Login,
			SID:      cluster.AzureADAdministrator.SID,
			TenantID: cluster.AzureADAdministrator.TenantID,
			ARN:      m.childARN(cfg.ID, "administrators", aadAdminName),
		})
	}

	out := cloneCluster(cluster)

	return &out, nil
}

// DescribeClusters returns servers (or all if ids empty).
func (m *Mock) DescribeClusters(ctx context.Context, ids []string) ([]rdsdriver.Cluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(ids) == 0 {
		all := m.clusters.All()
		out := make([]rdsdriver.Cluster, 0, len(all))

		//nolint:gocritic // map values are large structs; copy is unavoidable when materializing the result slice.
		for _, v := range all {
			if visible(ctx, v.Scope) {
				out = append(out, cloneCluster(v))
			}
		}

		return out, nil
	}

	out := make([]rdsdriver.Cluster, 0, len(ids))

	for _, id := range ids {
		cluster, ok := m.server(ctx, id)
		if !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "Azure SQL server %q not found", id)
		}

		out = append(out, cloneCluster(cluster))
	}

	return out, nil
}

// ModifyCluster updates server-level fields (admin password reset, version).
//
//nolint:gocritic // input matches the driver interface signature.
func (m *Mock) ModifyCluster(
	ctx context.Context, id string, input rdsdriver.ModifyInstanceInput,
) (*rdsdriver.Cluster, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cluster, ok := m.server(ctx, id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Azure SQL server %q not found", id)
	}

	if err := validateServerEnums(
		input.MinimalTLSVersion,
		input.PublicNetworkAccess,
		input.RestrictOutboundNetworkAccess,
	); err != nil {
		return nil, err
	}

	if input.EngineVersion != "" {
		cluster.EngineVersion = input.EngineVersion
	}

	if input.MinimalTLSVersion != "" {
		cluster.MinimalTLSVersion = input.MinimalTLSVersion
	}

	if input.PublicNetworkAccess != "" {
		cluster.PublicNetworkAccess = input.PublicNetworkAccess
	}

	if input.RestrictOutboundNetworkAccess != "" {
		cluster.RestrictOutboundNetworkAccess = input.RestrictOutboundNetworkAccess
	}

	if input.Tags != nil {
		cluster.Tags = copyTags(input.Tags)
	}

	if err := setServerIdentity(&cluster, input.Identity, input.PrimaryUserAssignedIdentityID); err != nil {
		return nil, err
	}

	m.clusters.Set(id, cluster)

	out := cloneCluster(cluster)

	return &out, nil
}

// DeleteCluster removes a server. Real Azure cascade-deletes child databases;
// the mock matches that behavior so tests don't have to manually clean up.
func (m *Mock) DeleteCluster(ctx context.Context, id string) (err error) {
	at := m.serverScope(id)
	if !visible(ctx, at) {
		return cerrors.Newf(cerrors.NotFound, "Azure SQL server %q not found", id)
	}

	defer m.Extensions().Deleted(ctx, &err, at.Subscription, at.ResourceGroup, "Microsoft.Sql/servers", id)

	m.mu.Lock()
	defer m.mu.Unlock()

	cluster, ok := m.server(ctx, id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "Azure SQL server %q not found", id)
	}

	m.deleteClusterLocked(id, &cluster)

	return nil
}

// Purge deletes every logical server recorded under the resource
// group, cascading to its databases, firewall and vnet rules, elastic pools,
// failover groups, AAD admin, TDE and retention policies and connection
// policy, and every managed instance with its databases. It backs the ARM
// resource-group delete cascade. An unscoped server or instance is never
// selected.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.purgeManagedInstancesLocked(in.Subscription, in.ResourceGroup)

	for _, id := range m.clusters.Keys() {
		if cluster, ok := m.clusters.Get(id); ok && cluster.Scope.InResourceGroup(in.Subscription, in.ResourceGroup) {
			m.deleteClusterLocked(id, &cluster)
		}
	}

	return nil
}

// deleteClusterLocked removes a server and everything under it. The caller
// holds the write lock.
func (m *Mock) deleteClusterLocked(id string, cluster *rdsdriver.Cluster) {
	for _, member := range cluster.Members {
		m.instances.Delete(instanceKey(id, member))
	}

	m.clusters.Delete(id)
	m.deleteChildren(id)
}

// deleteByPrefix removes every entry of store whose key starts with prefix.
// Keys in every child store here are "{server}/{name}", so this is the shared
// cascade primitive deleteChildren applies to each one.
func deleteByPrefix[V any](store *memstore.Store[V], prefix string) {
	for key := range store.All() {
		if strings.HasPrefix(key, prefix) {
			store.Delete(key)
		}
	}
}

// deleteChildren removes the logical databases, firewall rules, vnet rules,
// elastic pools, failover groups and AAD admin belonging to server id,
// matching Azure's cascade delete on server removal ("a logical container
// with strong lifetime semantics - delete a server and it deletes its
// databases and elastic pools": learn.microsoft.com/azure/azure-sql/database/
// logical-servers). The caller already holds the write lock.
func (m *Mock) deleteChildren(server string) {
	prefix := server + "/"

	deleteByPrefix(m.databases, prefix)
	deleteByPrefix(m.tde, prefix)
	deleteByPrefix(m.str, prefix)
	deleteByPrefix(m.ltr, prefix)
	deleteByPrefix(m.firewallRules, prefix)
	deleteByPrefix(m.vnetRules, prefix)
	deleteByPrefix(m.elasticPools, prefix)
	deleteByPrefix(m.failoverGroups, prefix)

	m.aadAdmins.Delete(server)
	m.connPolicies.Delete(server)
}

// StartCluster / StopCluster are no-ops on Azure SQL servers. They aren't
// "started" / "stopped" the way RDS clusters are; the underlying databases
// are independently controlled.
func (*Mock) StartCluster(_ context.Context, _ string) error { return nil }

// StopCluster is a no-op on Azure SQL servers.
func (*Mock) StopCluster(_ context.Context, _ string) error { return nil }

// CreateSnapshot creates a long-term retention backup of a database.
func (m *Mock) CreateSnapshot(_ context.Context, cfg rdsdriver.SnapshotConfig) (*rdsdriver.Snapshot, error) {
	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "snapshot id is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	inst, err := m.lookupInstance(cfg.InstanceID)
	if err != nil {
		return nil, err
	}

	if _, ok := m.snapshots.Get(cfg.ID); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "backup %q already exists", cfg.ID)
	}

	snap := rdsdriver.Snapshot{
		ID:               cfg.ID,
		ARN:              idgen.AzureID(m.opts.Region, m.opts.Region, armProvider, "longTermRetentionBackups", cfg.ID),
		InstanceID:       instanceKey(inst.ClusterID, inst.ID),
		Engine:           inst.Engine,
		EngineVersion:    inst.EngineVersion,
		AllocatedStorage: inst.AllocatedStorage,
		State:            rdsdriver.SnapshotAvailable,
		CreatedAt:        m.opts.Clock.Now().UTC(),
		Tags:             copyTags(cfg.Tags),
	}

	m.snapshots.Set(cfg.ID, snap)

	out := cloneSnapshot(snap)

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

		out = append(out, cloneSnapshot(snap))
	}

	return out, nil
}

// DeleteSnapshot removes a backup.
func (m *Mock) DeleteSnapshot(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.snapshots.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "backup %q not found", id)
	}

	return nil
}

// RestoreInstanceFromSnapshot creates a new database from a backup.
//
//nolint:gocritic // input matches the driver method.
func (m *Mock) RestoreInstanceFromSnapshot(
	ctx context.Context, input rdsdriver.RestoreInstanceInput,
) (*rdsdriver.Instance, error) {
	if input.NewInstanceID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "new database id is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	snap, ok := m.snapshots.Get(input.SnapshotID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "backup %q not found", input.SnapshotID)
	}

	// NewInstanceID can be either bare ("db1") or composite ("server/db1").
	// In bare form the snapshot's source server is reused.
	server, dbName := splitInstanceKey(input.NewInstanceID)

	if server == "" {
		// Pull source server from snapshot key.
		srv, _ := splitInstanceKey(snap.InstanceID)
		server = srv
	}

	if _, exists := m.clusters.Get(server); !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "Azure SQL server %q not found", server)
	}

	key := instanceKey(server, dbName)
	if _, exists := m.instances.Get(key); exists {
		return nil, cerrors.Newf(cerrors.AlreadyExists,
			"database %q already exists on server %q", dbName, server)
	}

	sku := input.InstanceClass
	if sku == "" {
		sku = defaultSKU
	}

	now := m.opts.Clock.Now().UTC()

	inst := rdsdriver.Instance{
		ID:               dbName,
		ARN:              serverDatabaseResourceID(m.opts.Region, server, dbName),
		Engine:           snap.Engine,
		EngineVersion:    snap.EngineVersion,
		InstanceClass:    sku,
		AllocatedStorage: snap.AllocatedStorage,
		StorageType:      defaultStorageType,
		Endpoint:         server + ".database.windows.net",
		Port:             defaultPort,
		State:            rdsdriver.StateAvailable,
		ClusterID:        server,
		CreatedAt:        now,
		Tags:             copyTags(input.Tags),
	}

	m.instances.Set(key, inst)

	cluster, ok := m.clusters.Get(server)
	if ok {
		cluster.Members = append(cluster.Members, dbName)
		m.clusters.Set(server, cluster)
	}

	// A restore provisions a fresh database, so it settles creating → available
	// like a create under AsyncSettle; a no-op when settle is off.
	m.instSettle.Begin(instanceKey(server, dbName), rdsdriver.StateCreating,
		m.opts.Clock.Now(), m.opts.SettleDuration(settle.DefaultAzureDBSettle))

	m.emitDatabaseMetrics(ctx, server, dbName, cpuMetricRunning, dtuRunning)

	out := cloneInstance(inst)
	out.State = m.settleInstState(server, dbName, out.State)

	return &out, nil
}

// CreateClusterSnapshot is unsupported on Azure SQL.
func (*Mock) CreateClusterSnapshot(
	_ context.Context, _ rdsdriver.ClusterSnapshotConfig,
) (*rdsdriver.ClusterSnapshot, error) {
	return nil, cerrors.New(cerrors.InvalidArgument,
		"Azure SQL does not support server-level snapshots; backups are per-database")
}

// DescribeClusterSnapshots returns an empty list: Azure SQL has none.
func (*Mock) DescribeClusterSnapshots(
	_ context.Context, _ []string, _ string,
) ([]rdsdriver.ClusterSnapshot, error) {
	return []rdsdriver.ClusterSnapshot{}, nil
}

// DeleteClusterSnapshot is unsupported on Azure SQL.
func (*Mock) DeleteClusterSnapshot(_ context.Context, _ string) error {
	return cerrors.New(cerrors.InvalidArgument, "Azure SQL does not support server-level snapshots")
}

// RestoreClusterFromSnapshot is unsupported on Azure SQL.
func (*Mock) RestoreClusterFromSnapshot(
	_ context.Context, _ rdsdriver.RestoreClusterInput,
) (*rdsdriver.Cluster, error) {
	return nil, cerrors.New(cerrors.InvalidArgument,
		"Azure SQL does not support server-level snapshot restore")
}

const (
	reasonExternalAdministratorLoginSameAsSQLAdmin        = "ExternalAdministratorLoginSameAsSqlAdmin"
	reasonExternalAdministratorPrincipalType              = "ExternalAdministratorPrincipalType"
	reasonInvalidExternalAdministratorLogin               = "InvalidExternalAdministratorLogin"
	reasonInvalidExternalAdministratorSid                 = "InvalidExternalAdministratorSid"
	reasonInvalidParameterValue                           = "InvalidParameterValue"
	reasonInvalidPrimaryIdentity                          = "InvalidPrimaryIdentityId"
	reasonInvalidServerAzureADAdminDeleteOperation        = "InvalidServerAzureADAdminDeleteOperation"
	reasonInvalidSKUName                                  = "InvalidSkuName"
	reasonMissingExternalAdministratorWithAzureADOnlyAuth = "MissingExternalAdministratorWithAadOnlyAuth"

	enumNone      = "None"
	enumEnabled   = "Enabled"
	enumDisabled  = "Disabled"
	skuBasic      = "BASIC"
	skuStandard   = "STANDARD"
	skuPremium    = "PREMIUM"
	skuElastic    = "ELASTICPOOL"
	skuFree       = "FREE"
	skuPrefixGP   = "GP"
	skuPrefixBC   = "BC"
	skuPrefixHS   = "HS"
	skuPrefixDW   = "DW"
	skuS0         = "S0"
	skuS1         = "S1"
	skuS2         = "S2"
	skuS3         = "S3"
	skuS4         = "S4"
	skuS6         = "S6"
	skuS7         = "S7"
	skuS9         = "S9"
	skuS12        = "S12"
	skuP1         = "P1"
	skuP2         = "P2"
	skuP4         = "P4"
	skuP6         = "P6"
	skuP11        = "P11"
	skuP15        = "P15"
	serverlessTag = "S"

	vCoreFamilyNameParts         = 2
	vCoreEmbeddedParts           = 3
	vCoreServerlessEmbeddedParts = 4
	vCoreFamilyFsv2              = "Fsv2"
	vCoreFamilyDC                = "DC"
	vCoreFamilyGen4              = "Gen4"
	vCoreFamilyM                 = "M"
	vCoreFamily8IM               = "8IM"
	vCoreFamilyPRMS              = "PRMS"
	vCoreFamilyMOPRMS            = "MOPRMS"
)

// validateServerCreate enforces the fields Azure requires only for a fresh
// logical-server create. Update requests may omit them.
func validateServerCreate(cfg *rdsdriver.ClusterConfig) error {
	if cfg.Location == "" {
		return invalidSQLParameter("location is required")
	}

	if err := validateServerAdministrators(cfg); err != nil {
		return err
	}

	return validateServerEnums(
		cfg.MinimalTLSVersion,
		cfg.PublicNetworkAccess,
		cfg.RestrictOutboundNetworkAccess,
	)
}

func validateServerAdministrators(cfg *rdsdriver.ClusterConfig) error {
	if err := validateServerCredentials(cfg); err != nil {
		return err
	}

	if err := validateAzureADAdministrator(cfg.AzureADAdministrator); err != nil {
		return err
	}

	return validateExternalAdministratorLogin(cfg)
}

func validateServerCredentials(cfg *rdsdriver.ClusterConfig) error {
	if cfg.AzureADOnlyAuthentication {
		if cfg.AzureADAdministrator == nil {
			return invalidSQLReason(
				reasonMissingExternalAdministratorWithAzureADOnlyAuth,
				"administrators is required when azureADOnlyAuthentication is true",
			)
		}

		return nil
	}

	if cfg.MasterUsername == "" {
		return invalidSQLParameter("administratorLogin is required")
	}

	if cfg.MasterUserPassword == "" {
		return invalidSQLParameter("administratorLoginPassword is required")
	}

	return nil
}

func validateExternalAdministratorLogin(cfg *rdsdriver.ClusterConfig) error {
	admin := cfg.AzureADAdministrator
	if admin == nil {
		return nil
	}

	sqlAdmin := cfg.MasterUsername
	if sqlAdmin == "" {
		sqlAdmin = generatedAzureSQLLogin(cfg.Scope.Subscription, cfg.Scope.ResourceGroup, cfg.ID)
	}

	if strings.EqualFold(admin.Login, sqlAdmin) {
		return invalidSQLReason(
			reasonExternalAdministratorLoginSameAsSQLAdmin,
			"administrators.login must differ from administratorLogin",
		)
	}

	return nil
}

func validateAzureADAdministrator(admin *rdsdriver.AzureADAdministrator) error {
	if admin == nil {
		return nil
	}

	switch {
	case admin.Login == "":
		return invalidSQLReason(reasonInvalidExternalAdministratorLogin, "administrators.login is required")
	case admin.SID == "":
		return invalidSQLReason(reasonInvalidExternalAdministratorSid, "administrators.sid is required")
	}

	switch admin.AdministratorType {
	case "", "ActiveDirectory":
	default:
		return invalidSQLParameter("invalid administrators.administratorType: " + admin.AdministratorType)
	}

	switch admin.PrincipalType {
	case "", "User", "Group", "Application":
	default:
		return invalidSQLReason(
			reasonExternalAdministratorPrincipalType,
			"administrators.principalType must be User, Group, or Application",
		)
	}

	return nil
}

func generatedAzureSQLLogin(subscription, resourceGroup, server string) string {
	seed := strings.Join([]string{subscription, resourceGroup, server}, "/")
	suffix := strings.ReplaceAll(idgen.SyntheticGUID(seed), "-", "")

	return "CloudSA" + suffix
}

// validateServerEnums accepts empty values (the request omitted the field) and
// rejects any supplied value outside the Microsoft.Sql enums.
func validateServerEnums(tls, publicNetworkAccess, restrictOutbound string) error {
	switch {
	case tls != "" && !validMinimalTLSVersion(tls):
		return invalidSQLParameter("invalid minimalTlsVersion: " + tls)
	case publicNetworkAccess != "" && !validPublicNetworkAccess(publicNetworkAccess):
		return invalidSQLParameter("invalid publicNetworkAccess: " + publicNetworkAccess)
	case restrictOutbound != "" && !validRestrictOutboundNetworkAccess(restrictOutbound):
		return invalidSQLParameter("invalid restrictOutboundNetworkAccess: " + restrictOutbound)
	default:
		return nil
	}
}

func validMinimalTLSVersion(value string) bool {
	switch value {
	case enumNone, "1.0", "1.1", "1.2", "1.3":
		return true
	default:
		return false
	}
}

func validPublicNetworkAccess(value string) bool {
	switch value {
	case enumEnabled, enumDisabled, "SecuredByPerimeter":
		return true
	default:
		return false
	}
}

func validRestrictOutboundNetworkAccess(value string) bool {
	return value == enumEnabled || value == enumDisabled
}

// validateDatabaseConfig checks the Azure SQL database enums and service
// objective on both create and update. Empty optional values are valid: create
// fills defaults, while update preserves the stored value.
func validateDatabaseConfig(cfg *rdsdriver.DatabaseConfig) error {
	switch {
	case !validDatabaseSKU(cfg.SKUName, cfg.SKUFamily, cfg.SKUCapacity):
		return invalidSKUName(cfg.SKUName)
	case !validCreateMode(cfg.CreateMode):
		return invalidSQLParameter("invalid createMode: " + cfg.CreateMode)
	case cfg.ReadScale != "" && cfg.ReadScale != enumEnabled && cfg.ReadScale != enumDisabled:
		return invalidSQLParameter("invalid readScale: " + cfg.ReadScale)
	default:
		return validateDatabaseIdentity(cfg.Identity)
	}
}

// validDatabaseSKU recognizes the Azure SQL database service objectives the
// mock accepts: the DTU Basic/Standard/Premium series, the elastic-pool
// objective, the free offer, vCore names carrying a positive capacity either
// embedded or supplied separately (including tier-only GP/BC/HS with separate
// family and capacity), and the DWU names. Matching is case-insensitive.
func validDatabaseSKU(name, family string, capacity int) bool {
	normalized := strings.ToUpper(name)

	switch normalized {
	case "", skuBasic, skuStandard, skuPremium, skuElastic, skuFree,
		skuS0, skuS1, skuS2, skuS3, skuS4, skuS6, skuS7, skuS9, skuS12,
		skuP1, skuP2, skuP4, skuP6, skuP11, skuP15:
		return true
	}

	if strings.HasPrefix(normalized, skuPrefixDW) {
		return validDataWarehouseSKU(normalized[len(skuPrefixDW):])
	}

	return validVCoreSKU(normalized, family, capacity)
}

// validDataWarehouseSKU accepts only the documented Gen2 DWU service
// objectives. Azure rejects arbitrary capacities and names without the "c"
// suffix such as DW100.
func validDataWarehouseSKU(suffix string) bool {
	switch suffix {
	case "100C", "200C", "300C", "400C", "500C",
		"1000C", "1500C", "2000C", "2500C", "3000C",
		"5000C", "6000C", "7500C", "10000C", "15000C", "30000C":
		return true
	default:
		return false
	}
}

// validVCoreSKU accepts the exact split GP_Gen5 / GP_S_Gen5 forms, which carry
// capacity in sku.capacity; the tier-only GP/BC/HS form with separate family
// and capacity; and embedded GP_Gen5_2 / GP_S_Gen5_2 forms. The tier, optional
// serverless marker, and hardware family must be a supported Azure SQL
// combination. name is already uppercased by the caller.
func validVCoreSKU(name, family string, capacity int) bool {
	parts := strings.Split(name, "_")

	switch len(parts) {
	case 1:
		return validVCoreForm(parts[0], family, "", capacity, false)
	case vCoreFamilyNameParts:
		return validVCoreForm(parts[0], parts[1], "", capacity, false)
	case vCoreEmbeddedParts:
		if parts[1] == serverlessTag {
			return validVCoreForm(parts[0], parts[2], "", capacity, true)
		}

		return validVCoreForm(parts[0], parts[1], parts[2], 0, false)
	case vCoreServerlessEmbeddedParts:
		return parts[1] == serverlessTag && validVCoreForm(parts[0], parts[2], parts[3], 0, true)
	default:
		return false
	}
}

func validVCoreForm(prefix, family, embedded string, capacity int, serverless bool) bool {
	if embedded != "" {
		return validEmbeddedCapacity(embedded) &&
			validVCoreFamily(prefix, canonicalVCoreFamily(family), serverless)
	}

	return capacity > 0 && validVCoreFamily(prefix, canonicalVCoreFamily(family), serverless)
}

// canonicalVCoreFamily maps any casing of a hardware family segment to the
// canonical spelling used by validVCoreFamily.
func canonicalVCoreFamily(family string) string {
	switch strings.ToUpper(family) {
	case "GEN4":
		return vCoreFamilyGen4
	case "GEN5":
		return capabilityFamilyGen5
	case "FSV2":
		return vCoreFamilyFsv2
	case "DC":
		return vCoreFamilyDC
	case "M":
		return vCoreFamilyM
	case "8IM":
		return vCoreFamily8IM
	case "PRMS":
		return vCoreFamilyPRMS
	case "MOPRMS":
		return vCoreFamilyMOPRMS
	default:
		return family
	}
}

func validEmbeddedCapacity(digits string) bool {
	capacity, ok := parseSKUCapacity(digits)

	return ok && capacity > 0
}

func validVCoreFamily(prefix, family string, serverless bool) bool {
	switch prefix {
	case skuPrefixGP:
		switch family {
		case capabilityFamilyGen5, vCoreFamilyGen4:
			return true
		case vCoreFamilyFsv2:
			return !serverless
		case vCoreFamilyDC:
			return !serverless
		default:
			return false
		}
	case skuPrefixBC:
		switch family {
		case capabilityFamilyGen5, vCoreFamilyGen4, vCoreFamilyFsv2, vCoreFamilyDC, vCoreFamilyM:
			return !serverless
		default:
			return false
		}
	case skuPrefixHS:
		switch family {
		case capabilityFamilyGen5, vCoreFamilyGen4, vCoreFamily8IM:
			return true
		case vCoreFamilyDC, vCoreFamilyPRMS, vCoreFamilyMOPRMS:
			return !serverless
		default:
			return false
		}
	default:
		return false
	}
}

func parseSKUCapacity(value string) (int, bool) {
	if !isDigits(value) || (len(value) > 1 && value[0] == '0') {
		return 0, false
	}

	capacity, err := strconv.Atoi(value)

	return capacity, err == nil
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}

	for i := range len(value) {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}

	return true
}

func validCreateMode(mode string) bool {
	switch mode {
	case "",
		"Copy",
		"Default",
		"OnlineSecondary",
		"PointInTimeRestore",
		"Recovery",
		"Restore",
		"RestoreExternalBackup",
		"RestoreExternalBackupSecondary",
		"RestoreLongTermRetentionBackup",
		"Secondary":
		return true
	default:
		return false
	}
}

func validateDatabaseIdentity(identity *azureidentity.Identity) error {
	if identity == nil {
		return nil
	}

	switch identity.Type {
	case "", enumNone, "UserAssigned":
		return nil
	default:
		return invalidSQLParameter("invalid database identity type: " + identity.Type)
	}
}

func validPrimaryUserAssignedIdentity(identity *azureidentity.Identity, primary string) bool {
	if identity == nil {
		return false
	}

	for id, value := range identity.UserAssigned {
		if value != nil && strings.EqualFold(id, primary) {
			return true
		}
	}

	return false
}

func invalidSQLParameter(message string) error {
	return invalidSQLReason(reasonInvalidParameterValue, message)
}

func invalidSQLReason(reason, message string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, reason, message)
}

func invalidSKUName(name string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidSKUName, "invalid sku.name: "+name)
}

func splitInstanceKey(id string) (server, database string) {
	for i, ch := range id {
		if ch == '/' {
			return id[:i], id[i+1:]
		}
	}

	return "", id
}

func removeString(slice []string, target string) []string {
	for i, v := range slice {
		if v == target {
			return append(slice[:i], slice[i+1:]...)
		}
	}

	return slice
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
