// Package redshift provides an in-memory mock of AWS Redshift. It implements
// relationaldb/driver.RelationalDB so the same backend serves both the
// typed Go API and the SDK-compat HTTP layer.
//
// Redshift's primary unit is the cluster. There is no separate "instance"
// resource. Instance-level operations therefore return InvalidArgument with a
// hint to use the cluster ops; cluster lifecycle (Create/Modify/Delete/Reboot)
// and cluster snapshot/restore are first-class. The mock emits CloudWatch-shaped
// AWS/Redshift metrics on cluster lifecycle transitions to mirror real Redshift.
package redshift

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/relationaldb/dbengine"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	defaultEngine   = "redshift"
	defaultPort     = 5439
	singleNodeCount = 1
	// defaultDatabaseName is the initial database Redshift creates when
	// CreateCluster omits DBName (AWS: "a database named dev was created by
	// default"). DescribeClusters returns it for the life of the cluster.
	defaultDatabaseName = "dev"
	// defaultMaintenanceWindow is a deterministic weekly UTC window used when
	// CreateCluster omits PreferredMaintenanceWindow (real Redshift assigns a
	// random one). Terraform's preferred_maintenance_window is computed, so any
	// stable valid window is drift-free.
	defaultMaintenanceWindow = "sat:05:30-sat:06:00"
	// defaultKMSKeyAlias is the account-default Redshift KMS key real AWS fills in
	// when a cluster is created encrypted without an explicit KmsKeyId.
	defaultKMSKeyAlias = "alias/aws/redshift"
	// defaultParameterGroupName is the parameter group a cluster is associated
	// with when CreateCluster names none. Real Redshift always attaches one (the
	// family default), and clients rely on it: terraform's aws_redshift_cluster
	// reads ClusterParameterGroups[0] unconditionally and panics on an empty list.
	defaultParameterGroupName = "default.redshift-1.0"
	// defaultMaintenanceTrack is the maintenance track a cluster runs on when
	// CreateCluster omits MaintenanceTrackName; terraform's
	// maintenance_track_name defaults to the same value, so an unset one never
	// drifts.
	defaultMaintenanceTrack  = "current"
	snapshotBackupSizeMB     = 100.0
	cpuUtilizationRunning    = 25.0
	databaseConnectionsRun   = 5.0
	readIOPSRunning          = 10.0
	writeIOPSRunning         = 5.0
	networkReceiveThroughput = 1024.0
)

// errInstanceOpsUnsupported is the canonical error returned for instance-level
// operations, which Redshift does not model.
var errInstanceOpsUnsupported = cerrors.New(cerrors.InvalidArgument,
	"Redshift uses clusters; use cluster operations instead of instance operations")

var (
	_ rdbdriver.RelationalDB               = (*Mock)(nil)
	_ rdbdriver.RedshiftCredentials        = (*Mock)(nil)
	_ rdbdriver.RedshiftEventSubscriptions = (*Mock)(nil)
	_ rdbdriver.RedshiftGroups             = (*Mock)(nil)
	_ rdbdriver.RedshiftPauser             = (*Mock)(nil)
	_ rdbdriver.RedshiftIAMRoles           = (*Mock)(nil)
	_ rdbdriver.RedshiftSnapshotModifier   = (*Mock)(nil)
	_ rdbdriver.RedshiftTagger             = (*Mock)(nil)
	_ rdbdriver.RedshiftResizer            = (*Mock)(nil)
	_ rdbdriver.RedshiftLogging            = (*Mock)(nil)
	_ rdbdriver.RedshiftEvents             = (*Mock)(nil)
	_ rdbdriver.RedshiftSecurityGroups     = (*Mock)(nil)
	_ rdbdriver.RedshiftCatalog            = (*Mock)(nil)
	_ rdbdriver.RedshiftReservedNodes      = (*Mock)(nil)
	_ rdbdriver.RedshiftScheduledActions   = (*Mock)(nil)
)

// Mock is the in-memory AWS Redshift implementation.
type Mock struct {
	mu sync.RWMutex

	// engineOps holds a cluster while its real database is created,
	// changed or removed, so no engine call runs under mu.
	engineOps idempotency.Keys

	clusters         *memstore.Store[rdbdriver.Cluster]
	clusterSnapshots *memstore.Store[rdbdriver.ClusterSnapshot]
	parameterGroups  *memstore.Store[rdbdriver.RedshiftParameterGroup]
	subnetGroups     *memstore.Store[rdbdriver.RedshiftSubnetGroup]
	eventSubs        *memstore.Store[rdbdriver.RedshiftEventSubscription]
	logging          *memstore.Store[rdbdriver.RedshiftLoggingStatus] // cluster id -> audit logging, only while enabled
	securityGroups   *memstore.Store[rdbdriver.RedshiftSecurityGroup]
	reservedNodes    *memstore.Store[rdbdriver.RedshiftReservedNode]
	scheduledActions *memstore.Store[rdbdriver.RedshiftScheduledAction]
	tagsByARN        map[string]map[string]string // ResourceName (ARN) -> tags

	events eventState

	// engineDatabases holds what a cluster's real database was made with, by
	// cluster id, to make it again after a restore.
	engineDatabases *memstore.Store[engineDatabase]

	// clusterSettle overlays a transient creating/modifying window (keyed by
	// cluster id) over a cluster's stored "available" state so create/modify report
	// the real Redshift intermediate state before settling. It is a no-op unless
	// config.Options.AsyncSettle is set (SettleDuration returns 0 → inactive window
	// → historical synchronous behavior). The Set has its own lock.
	clusterSettle *settle.Set

	opts           *config.Options
	monitoring     mondriver.Monitoring
	subnetResolver SubnetResolver
	topics         TopicLookup
	buckets        BucketLookup
}

// New creates a new AWS Redshift mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		clusters:         memstore.New[rdbdriver.Cluster](),
		clusterSnapshots: memstore.New[rdbdriver.ClusterSnapshot](),
		parameterGroups:  memstore.New[rdbdriver.RedshiftParameterGroup](),
		subnetGroups:     memstore.New[rdbdriver.RedshiftSubnetGroup](),
		eventSubs:        memstore.New[rdbdriver.RedshiftEventSubscription](),
		logging:          memstore.New[rdbdriver.RedshiftLoggingStatus](),
		securityGroups:   newSecurityGroupStore(),
		reservedNodes:    memstore.New[rdbdriver.RedshiftReservedNode](),
		scheduledActions: memstore.New[rdbdriver.RedshiftScheduledAction](),
		engineDatabases:  memstore.New[engineDatabase](),
		clusterSettle:    settle.NewSet(),
		opts:             opts,
	}
}

// settleClusterState overlays a cluster's settle window (keyed by id) onto its
// stored terminal state: the transient value while the window is active and
// unelapsed, otherwise final. Absent window → final.
func (m *Mock) settleClusterState(id, final string) string {
	return m.clusterSettle.State(id, m.opts.Clock.Now(), final)
}

// CreateClusterParameterGroup registers a redshift cluster parameter group.
func (m *Mock) CreateClusterParameterGroup(
	ctx context.Context, name, family, description string, tags map[string]string,
) (*rdbdriver.RedshiftParameterGroup, error) {
	defer m.flushEvents(ctx)

	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "parameter group name is required")
	}

	if err := validateTags(nil, tags); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.parameterGroups.Has(name) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "parameter group %q already exists", name)
	}

	pg := rdbdriver.RedshiftParameterGroup{
		Name:        name,
		Family:      family,
		Description: description,
		Parameters:  defaultRedshiftParameters(),
	}
	m.parameterGroups.Set(name, pg)
	m.setTagsLocked(m.parameterGroupARN(name), tags)
	pg.Tags = m.tagsLocked(m.parameterGroupARN(name))
	m.recordEvent(evParameterGroupCreated, name, name)

	return &pg, nil
}

// ModifyClusterParameterGroup applies parameter overrides to a group. Each
// modified parameter's Source becomes "user". An unknown parameter name is an
// InvalidArgument (mapped to InvalidParameterValue), matching real Redshift's
// rejection of parameters not in the group's family.
func (m *Mock) ModifyClusterParameterGroup(
	ctx context.Context, name string, params []rdbdriver.Parameter,
) (*rdbdriver.RedshiftParameterGroup, error) {
	defer m.flushEvents(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	old := make([]string, len(params))

	pg, err := m.editParameterGroup(name, func(pg *rdbdriver.RedshiftParameterGroup) error {
		if pg.Parameters == nil {
			pg.Parameters = defaultRedshiftParameters()
		}

		// Validate every parameter before applying any, so a bad entry never
		// leaves earlier ones half-applied.
		for i := range params {
			if _, known := pg.Parameters[params[i].Name]; !known {
				return cerrors.Newf(cerrors.InvalidArgument,
					"could not find parameter with name: %s", params[i].Name)
			}
		}

		for i := range params {
			cur := pg.Parameters[params[i].Name]
			old[i] = cur.Value
			cur.Value = params[i].Value
			cur.Source = "user"
			pg.Parameters[params[i].Name] = cur
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	for i := range params {
		m.recordEvent(evParameterUpdated, name, params[i].Name, old[i], params[i].Value)
	}

	m.recordEvent(evParameterGroupUpdated, name, name)

	return pg, nil
}

// editParameterGroup runs fn on a clone of the named group under the store's
// lock, stores the clone when fn succeeds and returns it. The caller holds
// m.mu.
func (m *Mock) editParameterGroup(
	name string, fn func(*rdbdriver.RedshiftParameterGroup) error,
) (*rdbdriver.RedshiftParameterGroup, error) {
	var out rdbdriver.RedshiftParameterGroup

	found, err := m.parameterGroups.Mutate(name, func(pg *rdbdriver.RedshiftParameterGroup) error {
		if err := fn(pg); err != nil {
			return err
		}

		out = pg.Clone()

		return nil
	})
	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "parameter group %q not found", name)
	}

	if err != nil {
		return nil, err
	}

	return &out, nil
}

// DescribeClusterParameters returns the parameters of a group, sorted by name.
func (m *Mock) DescribeClusterParameters(_ context.Context, name string) ([]rdbdriver.Parameter, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pg, ok := m.parameterGroups.Get(name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "parameter group %q not found", name)
	}

	params := pg.Parameters
	if params == nil {
		params = defaultRedshiftParameters()
	}

	names := make([]string, 0, len(params))
	for n := range params {
		names = append(names, n)
	}

	sort.Strings(names)

	out := make([]rdbdriver.Parameter, 0, len(names))
	for _, n := range names {
		out = append(out, params[n])
	}

	return out, nil
}

// ResetClusterParameterGroup restores parameters to their engine defaults,
// the named ones, or all of them when resetAll is set.
func (m *Mock) ResetClusterParameterGroup(
	ctx context.Context, name string, paramNames []string, resetAll bool,
) (*rdbdriver.RedshiftParameterGroup, error) {
	defer m.flushEvents(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	defaults := defaultRedshiftParameters()

	pg, err := m.editParameterGroup(name, func(pg *rdbdriver.RedshiftParameterGroup) error {
		if resetAll {
			pg.Parameters = defaults

			return nil
		}

		if pg.Parameters == nil {
			pg.Parameters = defaultRedshiftParameters()
		}

		for _, n := range paramNames {
			if def, known := defaults[n]; known {
				pg.Parameters[n] = def
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	m.recordEvent(evParameterGroupUpdated, name, name)

	return pg, nil
}

// DescribeClusterParameterGroups returns the named parameter groups, or all of
// them when names is empty. An unknown name is a NotFound error, matching AWS.
func (m *Mock) DescribeClusterParameterGroups(_ context.Context, names []string) ([]rdbdriver.RedshiftParameterGroup, error) {
	out, err := getNamed(m.parameterGroups, names, "parameter group")
	if err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for i := range out {
		out[i].Tags = m.tagsLocked(m.parameterGroupARN(out[i].Name))
	}

	return out, nil
}

// DeleteClusterParameterGroup removes a redshift cluster parameter group. Real
// Redshift refuses while any cluster still references the group
// (InvalidClusterParameterGroupStateFault); deleting it out from under a live
// cluster would strand that cluster's configuration. The in-use scan and the
// delete run under one lock so a concurrent CreateCluster cannot slip a
// referencing cluster in between them.
func (m *Mock) DeleteClusterParameterGroup(ctx context.Context, name string) error {
	defer m.flushEvents(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	if user, ok := m.clusterParameterGroupInUseBy(name); ok {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"cluster parameter group %q is in use by cluster %q", name, user)
	}

	if !m.parameterGroups.Delete(name) {
		return cerrors.Newf(cerrors.NotFound, "parameter group %q not found", name)
	}

	delete(m.tagsByARN, m.parameterGroupARN(name))
	m.recordEvent(evParameterGroupDeleted, name, name)

	return nil
}

// clusterParameterGroupInUseBy names a cluster still referencing the given
// parameter group, if any. Callers must hold m.mu.
func (m *Mock) clusterParameterGroupInUseBy(name string) (string, bool) {
	clusters := m.clusters.All()
	for id := range clusters {
		if clusters[id].DBClusterParameterGroupName == name {
			return id, true
		}
	}

	return "", false
}

// CreateClusterSubnetGroup registers a redshift cluster subnet group.
func (m *Mock) CreateClusterSubnetGroup(
	ctx context.Context, name, description string, subnetIDs []string, tags map[string]string,
) (*rdbdriver.RedshiftSubnetGroup, error) {
	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "subnet group name is required")
	}

	if err := validateTags(nil, tags); err != nil {
		return nil, err
	}

	// Resolve subnets before taking the lock: it calls into the VPC mock.
	vpcID, subnets, err := m.resolveSubnets(ctx, subnetIDs)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.subnetGroups.Has(name) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "subnet group %q already exists", name)
	}

	sg := rdbdriver.RedshiftSubnetGroup{
		Name:        name,
		Description: description,
		SubnetIDs:   append([]string(nil), subnetIDs...),
		VPCID:       vpcID,
		Subnets:     subnets,
	}
	m.subnetGroups.Set(name, sg)
	m.setTagsLocked(m.subnetGroupARN(name), tags)
	sg.Tags = m.tagsLocked(m.subnetGroupARN(name))

	return &sg, nil
}

// DescribeClusterSubnetGroups returns the named subnet groups, or all of them
// when names is empty. An unknown name is a NotFound error, matching AWS.
func (m *Mock) DescribeClusterSubnetGroups(_ context.Context, names []string) ([]rdbdriver.RedshiftSubnetGroup, error) {
	out, err := getNamed(m.subnetGroups, names, "subnet group")
	if err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for i := range out {
		out[i].Tags = m.tagsLocked(m.subnetGroupARN(out[i].Name))
	}

	return out, nil
}

// DeleteClusterSubnetGroup removes a redshift cluster subnet group. Real
// Redshift refuses while any cluster is still placed in the group
// (ClusterSubnetGroupInUseFault); deleting it out from under a live cluster
// would strand that cluster in a group that no longer exists. The in-use scan
// and the delete run under one lock so a concurrent CreateCluster cannot slip a
// referencing cluster in between them.
func (m *Mock) DeleteClusterSubnetGroup(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if user, ok := m.clusterSubnetGroupInUseBy(name); ok {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"cluster subnet group %q is in use by cluster %q", name, user)
	}

	if !m.subnetGroups.Delete(name) {
		return cerrors.Newf(cerrors.NotFound, "subnet group %q not found", name)
	}

	delete(m.tagsByARN, m.subnetGroupARN(name))

	return nil
}

// clusterSubnetGroupInUseBy names a cluster still placed in the given subnet
// group, if any. Callers must hold m.mu.
func (m *Mock) clusterSubnetGroupInUseBy(name string) (string, bool) {
	clusters := m.clusters.All()
	for id := range clusters {
		if clusters[id].SubnetGroupName == name {
			return id, true
		}
	}

	return "", false
}

// SetMonitoring wires a CloudWatch-style backend for auto-metric emission.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitClusterMetrics(ctx context.Context, clusterID string, cpu, conns, readIOPS, writeIOPS, netRx float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	dims := map[string]string{"ClusterIdentifier": clusterID}

	data := []mondriver.MetricDatum{
		{Namespace: "AWS/Redshift", MetricName: "CPUUtilization", Value: cpu, Unit: "Percent", Dimensions: dims, Timestamp: now},
		{
			Namespace: "AWS/Redshift", MetricName: "DatabaseConnections", Value: conns,
			Unit: "Count", Dimensions: dims, Timestamp: now,
		},
		{Namespace: "AWS/Redshift", MetricName: "ReadIOPS", Value: readIOPS, Unit: "Count/Second", Dimensions: dims, Timestamp: now},
		{Namespace: "AWS/Redshift", MetricName: "WriteIOPS", Value: writeIOPS, Unit: "Count/Second", Dimensions: dims, Timestamp: now},
		{
			Namespace: "AWS/Redshift", MetricName: "NetworkReceiveThroughput", Value: netRx,
			Unit: "Bytes/Second", Dimensions: dims, Timestamp: now,
		},
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

// emitRunningMetrics publishes the sample of a cluster that is up.
func (m *Mock) emitRunningMetrics(ctx context.Context, clusterID string) {
	m.emitClusterMetrics(ctx, clusterID, cpuUtilizationRunning, databaseConnectionsRun,
		readIOPSRunning, writeIOPSRunning, networkReceiveThroughput)
}

func endpointFor(id string) string {
	return fmt.Sprintf("%s.redshift.amazonaws.com", id)
}

func clusterARN(region, accountID, id string) string {
	return idgen.AWSARN("redshift", region, accountID, "cluster:"+id)
}

// clusterSnapshotARN names both the snapshot and the cluster it was taken from.
func clusterSnapshotARN(region, accountID, clusterID, id string) string {
	return idgen.AWSARN("redshift", region, accountID, "snapshot:"+clusterID+"/"+id)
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

// CreateInstance is unsupported in Redshift.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (*Mock) CreateInstance(_ context.Context, _ rdbdriver.InstanceConfig) (*rdbdriver.Instance, error) {
	return nil, errInstanceOpsUnsupported
}

// DescribeInstances is unsupported in Redshift.
func (*Mock) DescribeInstances(_ context.Context, _ []string) ([]rdbdriver.Instance, error) {
	return nil, errInstanceOpsUnsupported
}

// ModifyInstance is unsupported in Redshift.
func (*Mock) ModifyInstance(
	_ context.Context, _ string, _ rdbdriver.ModifyInstanceInput,
) (*rdbdriver.Instance, error) {
	return nil, errInstanceOpsUnsupported
}

// DeleteInstance is unsupported in Redshift.
func (*Mock) DeleteInstance(_ context.Context, _ string) error {
	return errInstanceOpsUnsupported
}

// StartInstance is unsupported in Redshift.
func (*Mock) StartInstance(_ context.Context, _ string) error {
	return errInstanceOpsUnsupported
}

// StopInstance is unsupported in Redshift.
func (*Mock) StopInstance(_ context.Context, _ string) error {
	return errInstanceOpsUnsupported
}

// RebootInstance delegates to RebootCluster. Redshift only has clusters, so a
// "reboot instance" call against a Redshift cluster ID is interpreted as a
// cluster reboot.
func (m *Mock) RebootInstance(ctx context.Context, id string) error {
	return m.RebootCluster(ctx, id)
}

// CreateCluster creates a new Redshift cluster. When a real DatabaseEngine is
// wired in, Redshift (a Postgres-wire service) is backed by the shared Postgres
// engine keyed by the cluster ID, and the synthetic endpoint is overridden with
// the real host:port a client connects to.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) CreateCluster(ctx context.Context, cfg rdbdriver.ClusterConfig) (*rdbdriver.Cluster, error) {
	defer m.flushEvents(ctx)

	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "ClusterIdentifier is required")
	}

	if err := validateTags(nil, cfg.Tags); err != nil {
		return nil, err
	}

	if err := validateMasterPassword(cfg.MasterUserPassword); err != nil {
		return nil, err
	}

	release := m.engineOps.HoldKeys(ctx, cfg.ID)
	defer release()

	cluster, err := m.reserveCluster(cfg)
	if err != nil {
		return nil, err
	}

	// Engine wired in: provision the real database WITHOUT the lock, then write the
	// reachable host:port back onto the stored row under a re-acquired lock.
	if m.opts.DatabaseEngine != nil {
		if err := m.provisionEngine(ctx, &cluster, cfg); err != nil {
			m.rollbackCluster(cfg.ID)

			return nil, err
		}

		m.finalizeCluster(cluster.ID, cluster.Endpoint, cluster.Port)
	}

	// Under AsyncSettle a fresh cluster reports creating until the window elapses,
	// matching real Redshift (CreateCluster → creating → available). With the
	// default (AsyncSettle off) SettleDuration is 0 → inactive window → available
	// immediately, so nothing changes for existing callers.
	window := m.opts.SettleDuration(settle.DefaultClusterSettle)
	m.clusterSettle.Begin(cfg.ID, rdbdriver.StateCreating, m.opts.Clock.Now(), window)
	m.recordEventAfter(window, evClusterCreated, cfg.ID, cfg.ID)

	release()
	m.emitRunningMetrics(ctx, cfg.ID)

	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.readClusterLocked(cluster), nil
}

// reserveCluster builds the cluster with its synthetic endpoint and stores it
// under the provider lock, returning the reserved row.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) reserveCluster(cfg rdbdriver.ClusterConfig) (rdbdriver.Cluster, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cluster, err := m.buildClusterLocked(&cfg)
	if err != nil {
		return rdbdriver.Cluster{}, err
	}

	m.clusters.Set(cfg.ID, cluster)
	m.setTagsLocked(cluster.ARN, cfg.Tags)

	return cluster, nil
}

// checkClusterRefsLocked checks that the ID is free and that the resources the
// new cluster names exist. The caller holds m.mu.
func (m *Mock) checkClusterRefsLocked(cfg *rdbdriver.ClusterConfig) error {
	if _, ok := m.clusters.Get(cfg.ID); ok {
		return cerrors.Newf(cerrors.AlreadyExists, "Redshift cluster %q already exists", cfg.ID)
	}

	// A referenced subnet group must exist, matching real Redshift's
	// ClusterSubnetGroupNotFoundFault (the handler maps "subnet group" NotFound
	// to that code); otherwise IaC ordering mistakes are silently masked.
	if cfg.SubnetGroupName != "" && !m.subnetGroups.Has(cfg.SubnetGroupName) {
		return cerrors.Newf(cerrors.NotFound,
			"cluster subnet group %q not found", cfg.SubnetGroupName)
	}

	return m.requireSecurityGroupsLocked(cfg.ClusterSecurityGroups)
}

// orDefault returns v, or def when v is the zero value.
func orDefault[T comparable](v, def T) T {
	var zero T
	if v == zero {
		return def
	}

	return v
}

// buildClusterLocked checks cfg and returns the new cluster row with the
// defaults filled in. It does not store it. The caller holds m.mu.
func (m *Mock) buildClusterLocked(cfg *rdbdriver.ClusterConfig) (rdbdriver.Cluster, error) {
	if err := m.checkClusterRefsLocked(cfg); err != nil {
		return rdbdriver.Cluster{}, err
	}

	manualRetention := manualRetentionIndefinite

	if cfg.ManualSnapshotRetentionPeriod != nil {
		manualRetention = *cfg.ManualSnapshotRetentionPeriod
		if err := validateManualRetention(manualRetention); err != nil {
			return rdbdriver.Cluster{}, err
		}
	}

	iamRoles, err := normalizeCreateRoles(cfg.IAMRoles, cfg.DefaultIAMRoleARN)
	if err != nil {
		return rdbdriver.Cluster{}, err
	}

	cluster := rdbdriver.Cluster{
		IAMRoles:                         iamRoles,
		DefaultIAMRoleARN:                cfg.DefaultIAMRoleARN,
		ID:                               cfg.ID,
		ARN:                              clusterARN(m.opts.Region, m.opts.AccountID, cfg.ID),
		Engine:                           orDefault(cfg.Engine, defaultEngine),
		EngineVersion:                    cfg.EngineVersion,
		MasterUsername:                   cfg.MasterUsername,
		DatabaseName:                     orDefault(cfg.DatabaseName, defaultDatabaseName),
		Endpoint:                         endpointFor(cfg.ID),
		Port:                             orDefault(cfg.Port, defaultPort),
		State:                            rdbdriver.StateAvailable,
		VPCSecurityGroups:                append([]string(nil), cfg.VPCSecurityGroups...),
		ClusterSecurityGroups:            append([]string(nil), cfg.ClusterSecurityGroups...),
		SubnetGroupName:                  cfg.SubnetGroupName,
		DBClusterParameterGroupName:      orDefault(cfg.DBClusterParameterGroupName, defaultParameterGroupName),
		NodeType:                         cfg.NodeType,
		NumberOfNodes:                    orDefault(cfg.NumberOfNodes, singleNodeCount),
		Encrypted:                        cfg.Encrypted,
		KmsKeyID:                         resolveKMSKeyID(cfg.Encrypted, cfg.KmsKeyID),
		PubliclyAccessible:               cfg.PubliclyAccessible,
		AvailabilityZone:                 cfg.AvailabilityZone,
		AutomatedSnapshotRetentionPeriod: cfg.AutomatedSnapshotRetentionPeriod,
		ManualSnapshotRetentionPeriod:    manualRetention,
		PreferredMaintenanceWindow:       orDefault(cfg.PreferredMaintenanceWindow, defaultMaintenanceWindow),
		AllowVersionUpgrade:              cfg.AllowVersionUpgrade == nil || *cfg.AllowVersionUpgrade,
		MaintenanceTrackName:             orDefault(cfg.MaintenanceTrackName, defaultMaintenanceTrack),
		ElasticIP:                        cfg.ElasticIP,
		CreatedAt:                        m.opts.Clock.Now().UTC(),
	}

	return cluster, nil
}

// readClusterLocked returns the copy a read hands out: the settled state, live
// tags, and no slice shared with the stored row. The
// caller holds m.mu.
//
//nolint:gocritic // takes a value on purpose: it returns an independent copy.
func (m *Mock) readClusterLocked(cluster rdbdriver.Cluster) *rdbdriver.Cluster {
	cluster.State = m.settleClusterState(cluster.ID, cluster.State)
	cluster.Tags = m.tagsLocked(cluster.ARN)
	cluster.VPCSecurityGroups = cloneStrings(cluster.VPCSecurityGroups)
	cluster.ClusterSecurityGroups = cloneStrings(cluster.ClusterSecurityGroups)
	cluster.IAMRoles = cloneStrings(cluster.IAMRoles)

	return &cluster
}

// finalizeCluster writes the engine's reachable endpoint back onto the stored
// cluster row under a re-acquired lock.
func (m *Mock) finalizeCluster(id, endpoint string, port int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cluster, ok := m.clusters.Get(id)
	if !ok {
		return
	}

	cluster.Endpoint = endpoint
	cluster.Port = port
	m.clusters.Set(id, cluster)
}

// rollbackCluster removes the reserved cluster when the engine provision fails.
func (m *Mock) rollbackCluster(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cluster, ok := m.clusters.Get(id); ok {
		delete(m.tagsByARN, cluster.ARN)
	}

	m.clusters.Delete(id)
}

// provisionEngine backs the cluster with the wired real database engine, keyed
// and named by the cluster ID, and overrides the synthetic endpoint with the
// real host:port. It is a no-op when no engine is wired in. Redshift routes to
// the Postgres engine because it speaks the Postgres wire protocol.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) provisionEngine(ctx context.Context, cluster *rdbdriver.Cluster, cfg rdbdriver.ClusterConfig) error {
	if m.opts.DatabaseEngine == nil {
		return nil
	}

	dbName := cfg.DatabaseName
	if dbName == "" {
		dbName = cfg.ID
	}

	shared := rdbdriver.Instance{ID: cfg.ID, Engine: cluster.Engine}
	sharedCfg := rdbdriver.InstanceConfig{
		ID:                 cfg.ID,
		Engine:             cluster.Engine,
		DBName:             dbName,
		MasterUsername:     cfg.MasterUsername,
		MasterUserPassword: cfg.MasterUserPassword,
	}

	if err := dbengine.Provision(ctx, m.opts.DatabaseEngine, &shared, &sharedCfg); err != nil {
		return err
	}

	m.engineDatabases.Set(cfg.ID, engineDatabase{Name: dbName, Password: cfg.MasterUserPassword})

	if shared.Endpoint != "" {
		cluster.Endpoint = shared.Endpoint
		cluster.Port = shared.Port
	}

	return nil
}

// DescribeClusters returns all clusters if ids is empty, else only matching ones.
func (m *Mock) DescribeClusters(_ context.Context, ids []string) ([]rdbdriver.Cluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(ids) == 0 {
		all := m.clusters.All()
		out := make([]rdbdriver.Cluster, 0, len(all))

		//nolint:gocritic // map values are large structs but we need a flat slice for the API.
		for _, v := range all {
			out = append(out, *m.readClusterLocked(v))
		}

		return out, nil
	}

	out := make([]rdbdriver.Cluster, 0, len(ids))

	for _, id := range ids {
		cluster, ok := m.clusters.Get(id)
		if !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "Redshift cluster %q not found", id)
		}

		out = append(out, *m.readClusterLocked(cluster))
	}

	return out, nil
}

// rotatePassword sets a new master password on the real database backing the
// cluster, if any, after validation and before anything is stored, so a failed
// rotation leaves the cluster row untouched. The caller holds the cluster's
// engine key and not mu: the engine can take seconds.
func (m *Mock) rotatePassword(ctx context.Context, id string, input *rdbdriver.ModifyInstanceInput) error {
	if input.MasterUserPassword == "" {
		return nil
	}

	cluster, err := m.checkModify(id, input)
	if err != nil {
		return err
	}

	inst := rdbdriver.Instance{ID: cluster.ID, Engine: cluster.Engine, DBName: cluster.DatabaseName, MasterUsername: cluster.MasterUsername}

	if err := dbengine.RotatePassword(ctx, m.opts.DatabaseEngine, &inst, input.MasterUserPassword); err != nil {
		return err
	}

	m.engineDatabases.Update(id, func(db engineDatabase) engineDatabase {
		db.Password = input.MasterUserPassword

		return db
	})

	return nil
}

// checkModify returns the cluster input may be applied to.
func (m *Mock) checkModify(id string, input *rdbdriver.ModifyInstanceInput) (*rdbdriver.Cluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.checkModifyLocked(id, input)
}

// checkModifyLocked is checkModify for callers that hold m.mu.
func (m *Mock) checkModifyLocked(id string, input *rdbdriver.ModifyInstanceInput) (*rdbdriver.Cluster, error) {
	cluster, err := m.availableClusterLocked(id)
	if err != nil {
		return nil, err
	}

	return &cluster, m.validateModifyTarget(&cluster, input)
}

// ModifyCluster applies only the fields present in input, preserving every
// attribute the request omitted (a field-level merge matching real Redshift
// ModifyCluster semantics).
//
//nolint:gocritic // hugeParam: signature fixed by driver.RelationalDB (by-value input, shared across RDS/Aurora/Azure/GCP).
func (m *Mock) ModifyCluster(
	ctx context.Context, id string, input rdbdriver.ModifyInstanceInput,
) (*rdbdriver.Cluster, error) {
	defer m.flushEvents(ctx)

	if err := validateModifyInput(&input); err != nil {
		return nil, err
	}

	release := m.engineOps.HoldKeys(ctx, id)
	defer release()

	if err := m.rotatePassword(ctx, id, &input); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	checked, err := m.checkModifyLocked(id, &input)
	if err != nil {
		return nil, err
	}

	cluster := *checked
	before := cluster

	applyClusterModify(&cluster, &input)

	if input.NewClusterID != "" && input.NewClusterID != id {
		m.renameClusterLocked(&cluster, input.NewClusterID)
	}

	m.clusters.Set(cluster.ID, cluster)

	if input.Tags != nil {
		m.replaceTagsLocked(cluster.ARN, input.Tags)
	}

	// Under AsyncSettle a modified cluster briefly reports modifying, or resizing
	// when its nodes changed, before settling back to available; a no-op when
	// settle is off.
	transient := rdbdriver.StateModifying
	if nodesChanged(&before, &cluster) {
		transient = clusterStateResizing
	}

	m.clusterSettle.Begin(cluster.ID, transient, m.opts.Clock.Now(), m.opts.SettleDuration(settle.DefaultWarehouseResize))
	m.recordModifyEventsLocked(ctx, &before, &cluster, &input)

	return m.readClusterLocked(cluster), nil
}

// applyClusterModify applies only the non-empty/non-nil fields of input onto
// cluster; every omitted field keeps its prior stored value.
func applyClusterModify(cluster *rdbdriver.Cluster, input *rdbdriver.ModifyInstanceInput) {
	if input.EngineVersion != "" {
		cluster.EngineVersion = input.EngineVersion
	}

	applyResize(cluster, input)

	if input.PreferredMaintenanceWindow != "" {
		cluster.PreferredMaintenanceWindow = input.PreferredMaintenanceWindow
	}

	// Retention is a pointer so a modify that sets it to 0 (disable automated
	// snapshots) is distinguished from a modify that leaves it unchanged.
	if input.AutomatedSnapshotRetentionPeriod != nil {
		cluster.AutomatedSnapshotRetentionPeriod = *input.AutomatedSnapshotRetentionPeriod
	}

	if input.DBClusterParameterGroupName != "" {
		cluster.DBClusterParameterGroupName = input.DBClusterParameterGroupName
	}

	if input.VPCSecurityGroups != nil {
		cluster.VPCSecurityGroups = append([]string(nil), input.VPCSecurityGroups...)
	}

	if input.ClusterSecurityGroups != nil {
		cluster.ClusterSecurityGroups = append([]string(nil), input.ClusterSecurityGroups...)
	}

	if input.ManualSnapshotRetentionPeriod != nil {
		cluster.ManualSnapshotRetentionPeriod = *input.ManualSnapshotRetentionPeriod
	}

	cluster.Port = orDefault(input.Port, cluster.Port)

	applyClusterModifyFlags(cluster, input)
}

// applyClusterModifyFlags merges the boolean/string attributes ModifyCluster
// exposes beyond resize/retention/security-groups: AllowVersionUpgrade,
// PubliclyAccessible, Encrypted, MaintenanceTrackName, ElasticIP.
func applyClusterModifyFlags(cluster *rdbdriver.Cluster, input *rdbdriver.ModifyInstanceInput) {
	if input.AllowVersionUpgrade != nil {
		cluster.AllowVersionUpgrade = *input.AllowVersionUpgrade
	}

	if input.PubliclyAccessible != nil {
		cluster.PubliclyAccessible = *input.PubliclyAccessible
	}

	applyEncryption(cluster, input)

	if input.MaintenanceTrackName != "" {
		cluster.MaintenanceTrackName = input.MaintenanceTrackName
	}

	if input.ElasticIP != "" {
		cluster.ElasticIP = input.ElasticIP
	}
}

// applyResize applies a Redshift ModifyCluster resize (NodeType / NumberOfNodes
// / ClusterType) onto the cluster. A "single-node" ClusterType forces one node;
// otherwise a positive NumberOfNodes is applied. Zero / empty inputs mean "no
// change", so RDS/Aurora modifications (which never set these) are unaffected.
func applyResize(cluster *rdbdriver.Cluster, input *rdbdriver.ModifyInstanceInput) {
	if input.NodeType != "" {
		cluster.NodeType = input.NodeType
	}

	switch input.ClusterType {
	case clusterTypeSingleNode:
		cluster.NumberOfNodes = singleNodeCount
	case clusterTypeMultiNode:
		if input.NumberOfNodes > 0 {
			cluster.NumberOfNodes = input.NumberOfNodes
		}
	default:
		if input.NumberOfNodes > 0 {
			cluster.NumberOfNodes = input.NumberOfNodes
		}
	}
}

// DeleteCluster removes a cluster and tears down the real database backing it,
// if any.
func (m *Mock) DeleteCluster(ctx context.Context, id string) error {
	defer m.flushEvents(ctx)

	return m.deleteCluster(ctx, id, "was not")
}

// deleteCluster removes the cluster. savedText is "was" or "was not": whether a
// final snapshot was saved. The engine Deprovision runs WITHOUT the provider
// lock held.
func (m *Mock) deleteCluster(ctx context.Context, id, savedText string) error {
	release := m.engineOps.HoldKeys(ctx, id)
	defer release()

	m.mu.Lock()

	cluster, ok := m.clusters.Get(id)
	if !ok {
		m.mu.Unlock()

		return errClusterNotFound(id)
	}

	m.clusters.Delete(id)
	m.engineDatabases.Delete(id)
	m.logging.Delete(id)
	delete(m.tagsByARN, cluster.ARN)
	m.clusterSettle.Clear(id)
	m.dropFutureEvents(id)
	m.recordEvent(evClusterDeleted, id, id, savedText)
	m.mu.Unlock()

	inst := rdbdriver.Instance{ID: id, Engine: cluster.Engine}
	dbengine.Release(ctx, m.opts.DatabaseEngine, &inst, m.opts.EngineTeardownFailed)

	return nil
}

// StartCluster resumes a paused cluster. Starting an available one is a no-op.
func (m *Mock) StartCluster(ctx context.Context, id string) error {
	_, err := m.resumeCluster(ctx, id, transitionIdempotent)

	return err
}

// StopCluster pauses an available cluster: Redshift has no stopped state.
// Stopping a paused one is a no-op.
func (m *Mock) StopCluster(ctx context.Context, id string) error {
	_, err := m.pauseCluster(ctx, id, transitionIdempotent)

	return err
}

// RebootCluster cycles an available cluster: emits running-value metrics and
// leaves it available.
func (m *Mock) RebootCluster(ctx context.Context, id string) error {
	defer m.flushEvents(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.availableClusterLocked(id); err != nil {
		return err
	}

	m.emitRunningMetrics(ctx, id)
	m.recordEvent(evClusterRebooted, id, id)

	return nil
}

// clusterStatePaused is the Redshift-only lifecycle state a paused cluster
// reports. PauseCluster/ResumeCluster move a cluster between available and
// paused; the emulator applies the transition immediately (no pausing/resuming
// intermediate).
const clusterStatePaused = "paused"

// PauseCluster suspends an available cluster (available → paused). It is part
// of the optional driver.RedshiftPauser surface, discovered by the wire
// handler via type assertion.
func (m *Mock) PauseCluster(ctx context.Context, id string) (*rdbdriver.Cluster, error) {
	return m.pauseCluster(ctx, id, transitionStrict)
}

// ResumeCluster resumes a paused cluster (paused → available).
func (m *Mock) ResumeCluster(ctx context.Context, id string) (*rdbdriver.Cluster, error) {
	return m.resumeCluster(ctx, id, transitionStrict)
}

func (m *Mock) pauseCluster(ctx context.Context, id string, mode transitionMode) (*rdbdriver.Cluster, error) {
	defer m.flushEvents(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	changed, err := m.transitionClusterLocked(id, rdbdriver.StateAvailable, clusterStatePaused, "pause", mode)
	if err != nil {
		return nil, err
	}

	if changed {
		m.emitClusterMetrics(ctx, id, 0, 0, 0, 0, 0)
		m.recordEvent(evPauseStarted, id, id)
		m.recordEvent(evPauseDone, id, id)
	}

	cluster, _ := m.clusters.Get(id)

	return m.readClusterLocked(cluster), nil
}

// resumeCluster records no event: the AWS event reference has none for a
// resume.
func (m *Mock) resumeCluster(ctx context.Context, id string, mode transitionMode) (*rdbdriver.Cluster, error) {
	defer m.flushEvents(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	changed, err := m.transitionClusterLocked(id, clusterStatePaused, rdbdriver.StateAvailable, "resume", mode)
	if err != nil {
		return nil, err
	}

	if changed {
		m.emitRunningMetrics(ctx, id)
	}

	cluster, _ := m.clusters.Get(id)

	return m.readClusterLocked(cluster), nil
}

// transitionMode selects how transitionCluster treats a cluster that is
// already at the target state.
type transitionMode int

const (
	// transitionIdempotent treats "already at target" as success (portable
	// StartCluster/StopCluster semantics).
	transitionIdempotent transitionMode = iota
	// transitionStrict requires the cluster to be in the source state, as AWS
	// does for PauseCluster (requires available) and ResumeCluster (requires
	// paused): resuming an available cluster is an InvalidClusterState fault.
	transitionStrict
)

// transitionClusterLocked moves a cluster from one state to another and reports
// whether it changed anything. The caller holds m.mu.
func (m *Mock) transitionClusterLocked(id, from, to, verb string, mode transitionMode) (bool, error) {
	cluster, ok := m.clusters.Get(id)
	if !ok {
		return false, errClusterNotFound(id)
	}

	current := cluster.State
	if mode == transitionStrict {
		// Pause/Resume check the observed state, so a cluster still creating or
		// modifying (AsyncSettle) is rejected like real Redshift does.
		current = m.settleClusterState(id, cluster.State)
	}

	if current == to && mode == transitionIdempotent {
		return false, nil
	}

	if current != from {
		return false, cerrors.Newf(cerrors.FailedPrecondition,
			"Redshift cluster %q is in state %q; %s requires %q", id, current, verb, from)
	}

	cluster.State = to
	m.clusters.Set(id, cluster)
	// An explicit lifecycle transition (start/stop/pause/resume) supersedes any
	// still-active create/modify settle window, so drop it.
	m.clusterSettle.Clear(id)

	return true, nil
}

// CreateSnapshot is unsupported: Redshift only has cluster snapshots.
func (*Mock) CreateSnapshot(_ context.Context, _ rdbdriver.SnapshotConfig) (*rdbdriver.Snapshot, error) {
	return nil, errInstanceOpsUnsupported
}

// DescribeSnapshots is unsupported in Redshift.
func (*Mock) DescribeSnapshots(_ context.Context, _ []string, _ string) ([]rdbdriver.Snapshot, error) {
	return nil, errInstanceOpsUnsupported
}

// DeleteSnapshot is unsupported in Redshift.
func (*Mock) DeleteSnapshot(_ context.Context, _ string) error {
	return errInstanceOpsUnsupported
}

// RestoreInstanceFromSnapshot is unsupported in Redshift.
func (*Mock) RestoreInstanceFromSnapshot(
	_ context.Context, _ rdbdriver.RestoreInstanceInput,
) (*rdbdriver.Instance, error) {
	return nil, errInstanceOpsUnsupported
}

// CreateClusterSnapshot snapshots an available Redshift cluster.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) CreateClusterSnapshot(
	ctx context.Context, cfg rdbdriver.ClusterSnapshotConfig,
) (*rdbdriver.ClusterSnapshot, error) {
	defer m.flushEvents(ctx)

	snap, err := m.createClusterSnapshot(&cfg, false)
	if err != nil {
		return nil, err
	}

	m.recordEvent(evSnapshotStarted, snap.ID, snap.ID, snap.ClusterID)
	m.recordEvent(evSnapshotDone, snap.ID, snap.ID, snap.ClusterID)

	return snap, nil
}

// createClusterSnapshot stores a manual snapshot. final is set for the snapshot
// of a cluster being deleted, which can be paused; any other needs an available
// cluster.
func (m *Mock) createClusterSnapshot(cfg *rdbdriver.ClusterSnapshotConfig, final bool) (*rdbdriver.ClusterSnapshot, error) {
	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "SnapshotIdentifier is required")
	}

	if err := validateTags(nil, cfg.Tags); err != nil {
		return nil, err
	}

	if cfg.ManualSnapshotRetentionPeriod != nil {
		if err := validateManualRetention(*cfg.ManualSnapshotRetentionPeriod); err != nil {
			return nil, err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cluster, err := m.availableClusterLocked(cfg.ClusterID)
	if err != nil && (!final || !cerrors.IsFailedPrecondition(err)) {
		return nil, err
	}

	if _, ok := m.clusterSnapshots.Get(cfg.ID); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "Redshift cluster snapshot %q already exists", cfg.ID)
	}

	// Without its own period a snapshot takes the cluster's default.
	retention := cluster.ManualSnapshotRetentionPeriod
	if cfg.ManualSnapshotRetentionPeriod != nil {
		retention = *cfg.ManualSnapshotRetentionPeriod
	}

	snap := rdbdriver.ClusterSnapshot{
		ID:                            cfg.ID,
		ARN:                           clusterSnapshotARN(m.opts.Region, m.opts.AccountID, cfg.ClusterID, cfg.ID),
		ClusterID:                     cfg.ClusterID,
		Engine:                        cluster.Engine,
		EngineVersion:                 cluster.EngineVersion,
		State:                         rdbdriver.SnapshotAvailable,
		NodeType:                      cluster.NodeType,
		NumberOfNodes:                 cluster.NumberOfNodes,
		Encrypted:                     cluster.Encrypted,
		KmsKeyID:                      cluster.KmsKeyID,
		TotalBackupSizeInMegaBytes:    snapshotBackupSizeMB,
		MasterUsername:                cluster.MasterUsername,
		DatabaseName:                  cluster.DatabaseName,
		CreatedAt:                     m.opts.Clock.Now().UTC(),
		ManualSnapshotRetentionPeriod: retention,
		SourceSettings: &rdbdriver.RedshiftSnapshotSettings{
			Port:                             cluster.Port,
			AutomatedSnapshotRetentionPeriod: cluster.AutomatedSnapshotRetentionPeriod,
			PreferredMaintenanceWindow:       cluster.PreferredMaintenanceWindow,
			MaintenanceTrackName:             cluster.MaintenanceTrackName,
		},
	}

	m.clusterSnapshots.Set(cfg.ID, snap)
	m.setTagsLocked(snap.ARN, cfg.Tags)

	out := m.readSnapshotLocked(snap)

	return &out, nil
}

// DescribeClusterSnapshots returns cluster snapshots filtered by ids and/or cluster.
func (m *Mock) DescribeClusterSnapshots(
	_ context.Context, ids []string, clusterID string,
) ([]rdbdriver.ClusterSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	all := m.clusterSnapshots.All()
	idSet := stringSet(ids)

	out := make([]rdbdriver.ClusterSnapshot, 0, len(all))

	//nolint:gocritic // map values are sized for accuracy; copy is unavoidable when materializing the result slice.
	for _, snap := range all {
		if clusterID != "" && snap.ClusterID != clusterID {
			continue
		}

		if len(idSet) > 0 {
			if _, ok := idSet[snap.ID]; !ok {
				continue
			}
		}

		out = append(out, m.readSnapshotLocked(snap))
	}

	return out, nil
}

// DeleteClusterSnapshot removes a cluster snapshot.
func (m *Mock) DeleteClusterSnapshot(ctx context.Context, id string) error {
	defer m.flushEvents(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	snap, ok := m.clusterSnapshots.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "Redshift cluster snapshot %q not found", id)
	}

	m.removeSnapshotLocked(id)
	m.recordEvent(evSnapshotDeleted, id, id, snap.ClusterID)

	return nil
}

// removeSnapshotLocked drops a snapshot and its tags. The caller holds m.mu.
func (m *Mock) removeSnapshotLocked(id string) {
	if snap, ok := m.clusterSnapshots.Get(id); ok {
		m.clusterSnapshots.Delete(id)
		delete(m.tagsByARN, snap.ARN)
	}
}

// resolveKMSKeyID mirrors real Redshift: an encrypted cluster created without an
// explicit KmsKeyId gets the account's default key; an explicit key always wins,
// and an unencrypted cluster carries no key.
func resolveKMSKeyID(encrypted bool, kmsKeyID string) string {
	if !encrypted {
		return ""
	}

	if kmsKeyID == "" {
		return defaultKMSKeyAlias
	}

	return kmsKeyID
}

// getNamed returns the named records, or all of them sorted by name when names
// is empty. An unknown name is a NotFound error, matching AWS.
func getNamed[T any](store *memstore.Store[T], names []string, kind string) ([]T, error) {
	if len(names) == 0 {
		return store.SortedValues(), nil
	}

	out := make([]T, 0, len(names))

	for _, name := range names {
		v, ok := store.Get(name)
		if !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, name)
		}

		out = append(out, v)
	}

	return out, nil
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

var _ rdbdriver.FinalSnapshotClusters = (*Mock)(nil)

// DeleteClusterWithSnapshot takes the final snapshot of a cluster and deletes
// it. A refused delete leaves no snapshot.
func (m *Mock) DeleteClusterWithSnapshot(ctx context.Context, id string, final rdbdriver.FinalSnapshot) error {
	switch {
	case !m.clusters.Has(id):
		return cerrors.Newf(cerrors.NotFound, "Redshift cluster %q not found", id)
	case final.Skip:
		return m.DeleteCluster(ctx, id)
	case final.ID == "":
		return cerrors.NewReason(cerrors.InvalidArgument, "InvalidParameterCombination",
			"FinalClusterSnapshotIdentifier is required unless SkipFinalClusterSnapshot is true")
	}

	defer m.flushEvents(ctx)

	if _, err := m.createClusterSnapshot(&rdbdriver.ClusterSnapshotConfig{
		ID: final.ID, ClusterID: id, ManualSnapshotRetentionPeriod: final.RetentionPeriod,
	}, true); err != nil {
		return err
	}

	if err := m.deleteCluster(ctx, id, "was"); err != nil {
		m.mu.Lock()
		m.removeSnapshotLocked(final.ID)
		m.mu.Unlock()

		return err
	}

	m.recordEvent(evFinalSnapshotStarted, final.ID, final.ID, id)
	m.recordEvent(evFinalSnapshotDone, final.ID, final.ID, id)

	return nil
}
