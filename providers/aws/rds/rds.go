// Package rds provides an in-memory mock of AWS RDS (and Aurora). It
// implements relationaldb/driver.RelationalDB so the same backend serves both
// the typed Go API and the SDK-compat HTTP layer.
//
// The mock manages instance/cluster lifecycle, snapshot/restore, and emits
// CloudWatch-shaped metrics on lifecycle transitions so consumers can assert
// on monitoring side-effects exactly as they would in real AWS.
package rds

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	dbengine "github.com/stackshy/cloudemu/v2/services/relationaldb/dbengine"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	defaultPort          = 3306
	defaultPortPostgres  = 5432
	defaultPortNeptune   = 8182
	defaultPortDocDB     = 27017
	defaultStorage       = 20
	defaultStorageType   = "gp2"
	defaultInstanceClass = "db.t3.micro"
	cpuMetricRunning     = 25.0
	connectionsRunning   = 5.0
	cpuMetricStopped     = 0.0
)

// Defaults RDS applies to a new DBInstance/DBCluster that real AWS reports on
// read even when the caller did not set them.
const (
	defaultBackupRetention   = 1
	defaultCACertIdentifier  = "rds-ca-rsa2048-g1"
	defaultBackupWindow      = "07:00-07:30" //nolint:gosec // a maintenance-window time range, not a credential.
	defaultMaintenanceWindow = "sun:05:00-sun:05:30"
	defaultEngineMode        = "provisioned"
	auroraAllocatedStorage   = 1
	resourceIDLen            = 20
	// defaultKMSKeyAlias is the account-default RDS KMS key real AWS fills in
	// when StorageEncrypted is set but no KmsKeyId is supplied.
	defaultKMSKeyAlias = "alias/aws/rds"
)

// Metric namespaces for engines that share the RDS wire protocol but emit
// CloudWatch metrics under their own service namespace in real AWS.
const (
	namespaceRDS     = "AWS/RDS"
	namespaceNeptune = "AWS/Neptune"
	namespaceDocDB   = "AWS/DocDB"
)

// engineNeptune and engineDocDB are the Engine values the AWS SDKs send for
// Amazon Neptune and Amazon DocumentDB. Both share the RDS query-protocol
// wire surface, so the same handler serves all three; only the port and the
// CloudWatch metric namespace differ by engine.
const (
	engineNeptune = "neptune"
	engineDocDB   = "docdb"
)

var _ rdsdriver.RelationalDB = (*Mock)(nil)

// clusterCred remembers an Aurora cluster's master credentials so a member
// instance (which carries none of its own) can be backed by the cluster's
// shared real database. The emulator enforces no auth, so this is local state,
// not a secret store; it is never logged.
type clusterCred struct {
	user string
	pass string
}

// Mock is the in-memory AWS RDS implementation.
type Mock struct {
	mu sync.RWMutex

	// engineOps holds an instance or cluster while its real database is created,
	// changed or removed, so no engine call runs under mu.
	engineOps idempotency.Keys

	instances          *memstore.Store[rdsdriver.Instance]
	clusters           *memstore.Store[rdsdriver.Cluster]
	snapshots          *memstore.Store[rdsdriver.Snapshot]
	clusterSnapshots   *memstore.Store[rdsdriver.ClusterSnapshot]
	subnetGroups       *memstore.Store[rdsdriver.SubnetGroup]
	paramGroups        *memstore.Store[rdsdriver.ParameterGroup]
	clusterParamGroups *memstore.Store[rdsdriver.ClusterParameterGroup]
	optionGroups       *memstore.Store[rdsdriver.OptionGroup]
	proxies            *memstore.Store[rdsdriver.DBProxy]
	eventSubs          *memstore.Store[rdsdriver.EventSubscription]
	clusterEndpoints   *memstore.Store[rdsdriver.ClusterEndpoint]
	globalClusters     *memstore.Store[rdsdriver.GlobalCluster]

	// clusterCreds remembers each Aurora cluster's master credentials (guarded by
	// mu) so its member instances can provision the cluster's shared database.
	clusterCreds map[string]clusterCred

	// groupTags holds the tags for parameter/option/subnet groups, keyed by ARN
	// (guarded by mu). Those resources are taggable in real AWS but carry no tag
	// field on their records, so the tagging layer tracks them here rather than
	// answering 404 for a valid group ARN.
	groupTags map[string]map[string]string

	// rootPasswords remembers each standalone instance's master password (guarded
	// by mu) so a snapshot restore can re-provision a reachable database with the
	// original credentials, and a password rotation can be replayed. The emulator
	// enforces no auth, so this is local state, not a secret store; it is never
	// logged.
	rootPasswords map[string]string

	// engineDBNames is the name of an instance's real database in the engine
	// where it is not its DBName (guarded by mu): an instance made from another
	// one reports that one's DBName and has a database of its own.
	engineDBNames map[string]string

	// instSettle / snapSettle overlay a "creating"/"rebooting" window over an
	// instance's or snapshot's stored (available) State on the Describe surface,
	// keyed by id. They live beside the stores rather than on the shared
	// rdsdriver structs (which Azure flexible-server/SQL also use), keeping
	// settling AWS-internal. Each settle.Set carries its own lock; absent =
	// report the stored State directly.
	instSettle *settle.Set
	snapSettle *settle.Set

	// events is the RDS event timeline and its pending subscription
	// notifications (own lock; see events_log.go).
	events eventState

	// lastSample is when each instance last published its AWS/RDS metrics, so
	// Tick does not double-count a lifecycle emission (guarded by sampleMu,
	// transient and not persisted: the first Tick after a restore re-samples).
	sampleMu   sync.Mutex
	lastSample map[string]time.Time

	// pendingModSchedule holds window apply timestamps for deferred PendingModifiedValues.
	// pendingMaint holds AWS-scheduled PendingMaintenanceActions (separate from user modifications).
	pendingModSchedule map[string]*pendingModEntry
	pendingMaint       map[string]*pendingMaintenanceEntry

	opts           *config.Options
	subnetResolver SubnetResolver
	monitoring     mondriver.Monitoring
}

// New creates a new AWS RDS mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		instances:          memstore.New[rdsdriver.Instance](),
		clusters:           memstore.New[rdsdriver.Cluster](),
		snapshots:          memstore.New[rdsdriver.Snapshot](),
		clusterSnapshots:   memstore.New[rdsdriver.ClusterSnapshot](),
		subnetGroups:       memstore.New[rdsdriver.SubnetGroup](),
		paramGroups:        memstore.New[rdsdriver.ParameterGroup](),
		clusterParamGroups: memstore.New[rdsdriver.ClusterParameterGroup](),
		optionGroups:       memstore.New[rdsdriver.OptionGroup](),
		proxies:            memstore.New[rdsdriver.DBProxy](),
		eventSubs:          memstore.New[rdsdriver.EventSubscription](),
		clusterEndpoints:   memstore.New[rdsdriver.ClusterEndpoint](),
		globalClusters:     memstore.New[rdsdriver.GlobalCluster](),
		clusterCreds:       map[string]clusterCred{},
		groupTags:          map[string]map[string]string{},
		rootPasswords:      map[string]string{},
		engineDBNames:      map[string]string{},
		pendingModSchedule: map[string]*pendingModEntry{},
		pendingMaint:       map[string]*pendingMaintenanceEntry{},
		instSettle:         settle.NewSet(),
		snapSettle:         settle.NewSet(),
		lastSample:         map[string]time.Time{},
		opts:               opts,
	}
}

// settleInstanceState overlays the instance's settle window (if any) onto its
// stored final state.
func (m *Mock) settleInstanceState(id, final string) string {
	return m.instSettle.State(id, m.opts.Clock.Now(), final)
}

// settleSnapshotState overlays the snapshot's settle window (if any) onto its
// stored final state.
func (m *Mock) settleSnapshotState(id, final string) string {
	return m.snapSettle.State(id, m.opts.Clock.Now(), final)
}

// SetMonitoring wires a CloudWatch-style backend for auto-metric emission.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitInstanceMetrics(ctx context.Context, instanceID, engine string, cpu, connections float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()

	m.sampleMu.Lock()
	m.lastSample[instanceID] = now
	m.sampleMu.Unlock()

	data := instanceMetricData(instanceID, engine, cpu, connections, now)

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

// instanceMetricData builds the documented AWS/RDS instance metrics for one
// sample at now.
func instanceMetricData(instanceID, engine string, cpu, connections float64, now time.Time) []mondriver.MetricDatum {
	dims := map[string]string{"DBInstanceIdentifier": instanceID}
	ns := namespaceFor(engine)

	// Latency and network throughput track whether the instance is serving
	// traffic; cpu is 0 only when the instance is stopped.
	running := cpu > 0

	var readLatency, writeLatency, rxThroughput, txThroughput float64
	if running {
		readLatency, writeLatency = 0.001, 0.002
		rxThroughput, txThroughput = 1<<20, 1<<19
	}

	return []mondriver.MetricDatum{
		{Namespace: ns, MetricName: "CPUUtilization", Value: cpu, Unit: "Percent", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "DatabaseConnections", Value: connections, Unit: "Count", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "FreeableMemory", Value: 1 << 30, Unit: "Bytes", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "FreeStorageSpace", Value: 10 << 30, Unit: "Bytes", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "ReadIOPS", Value: 10, Unit: "Count/Second", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "WriteIOPS", Value: 5, Unit: "Count/Second", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "ReadLatency", Value: readLatency, Unit: "Seconds", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "WriteLatency", Value: writeLatency, Unit: "Seconds", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "NetworkReceiveThroughput", Value: rxThroughput, Unit: "Bytes/Second", Dimensions: dims, Timestamp: now},
		{Namespace: ns, MetricName: "NetworkTransmitThroughput", Value: txThroughput, Unit: "Bytes/Second", Dimensions: dims, Timestamp: now},
	}
}

func defaultPortFor(engine string) int {
	switch engine {
	case "postgres", "aurora-postgresql":
		return defaultPortPostgres
	case engineNeptune:
		return defaultPortNeptune
	case engineDocDB:
		return defaultPortDocDB
	default:
		return defaultPort
	}
}

// namespaceFor returns the CloudWatch metric namespace for the given engine.
// Neptune and DocumentDB share the RDS wire protocol but real AWS emits their
// metrics under engine-specific namespaces, so we mirror that behavior.
func namespaceFor(engine string) string {
	switch engine {
	case engineNeptune:
		return namespaceNeptune
	case engineDocDB:
		return namespaceDocDB
	default:
		return namespaceRDS
	}
}

func endpointFor(id, region, kind string) string {
	return fmt.Sprintf("%s.%s.%s.rds.amazonaws.com", id, kind, region)
}

func instanceARN(region, accountID, id string) string {
	return idgen.AWSARN("rds", region, accountID, "db:"+id)
}

// arnRegion returns the region field of an RDS ARN
// (arn:aws:rds:<region>:<account>:<type>:<id>), or fallback when the ARN is
// malformed. A source resource's stored ARN is the source of truth for the
// region of a resource derived from it (a snapshot, a renamed instance), so the
// two always share a region.
func arnRegion(arn, fallback string) string {
	const regionField, minFields = 3, 6

	parts := strings.Split(arn, ":")
	if len(parts) < minFields || parts[regionField] == "" {
		return fallback
	}

	return parts[regionField]
}

// resourceID derives a stable, region-unique RDS resource id (e.g.
// "db-ABCDEF...", "cluster-ABCDEF...") from a prefix and the resource id. Real
// AWS assigns an opaque immutable id; a deterministic hash keeps it stable
// across Describe calls without persisting a random value.
func resourceID(prefix, id string) string {
	sum := sha256.Sum256([]byte(id))
	return prefix + strings.ToUpper(hex.EncodeToString(sum[:])[:resourceIDLen])
}

func clusterARN(region, accountID, id string) string {
	return idgen.AWSARN("rds", region, accountID, "cluster:"+id)
}

// availabilityZones synthesizes the three AZ names AWS spreads an Aurora
// cluster across (region + a/b/c), matching the DBCluster AvailabilityZones
// array real RDS returns.
func availabilityZones(region string) []string {
	if region == "" {
		return nil
	}

	return []string{region + "a", region + "b", region + "c"}
}

func snapshotARN(region, accountID, id string) string {
	return idgen.AWSARN("rds", region, accountID, "snapshot:"+id)
}

func clusterSnapshotARN(region, accountID, id string) string {
	return idgen.AWSARN("rds", region, accountID, "cluster-snapshot:"+id)
}

// cloneSlice returns a shallow copy of s (nil for empty), so a slice returned
// by a Describe call never aliases the store's backing array. A caller
// mutating the result can't corrupt internal state.
func cloneSlice[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}

	return append([]T(nil), s...)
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

// createPlan carries what the engine provision needs after the provider lock is
// released. For a cluster member it holds the cluster's shared engine key and
// credentials (a member carries none of its own); for a standalone instance it
// is the zero value and the instance's own cfg is used.
type createPlan struct {
	clusterMember bool
	engine        string
	dbName        string
	username      string
	password      string
}

// instanceOp and clusterOp are the engineOps keys of an instance and of a
// cluster, whose identifiers are separate namespaces.
func instanceOp(id string) string { return "db/" + id }
func clusterOp(id string) string  { return "cluster/" + id }

// CreateInstance creates a new database instance. The in-memory row is reserved
// under the provider lock, then the (potentially slow, cold-start) engine
// provisioning runs WITHOUT the lock so concurrent reads are never blocked, and
// only the resulting reachable host:port is written back under the lock.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) CreateInstance(ctx context.Context, cfg rdsdriver.InstanceConfig) (*rdsdriver.Instance, error) {

	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "DBInstanceIdentifier is required")
	}

	if cfg.Engine == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "Engine is required")
	}

	if err := validateEngine(cfg.Engine); err != nil {
		return nil, err
	}

	if err := validateInstanceClass(cfg.InstanceClass); err != nil {
		return nil, err
	}

	if err := validateBackupRetentionPeriod(cfg.BackupRetentionPeriod); err != nil {
		return nil, err
	}

	if err := validateWindowPair(cfg.PreferredBackupWindow, cfg.PreferredMaintenanceWindow, cfg.ClusterID == ""); err != nil {
		return nil, err
	}

	// A member is backed by its cluster's shared database.
	keys := []string{instanceOp(cfg.ID)}
	if cfg.ClusterID != "" {
		keys = append(keys, clusterOp(cfg.ClusterID))
	}

	release := m.engineOps.HoldKeys(ctx, keys...)
	defer release()

	inst, plan, err := m.reserveInstance(cfg)
	if err != nil {
		return nil, err
	}

	if err := m.runCreateProvision(ctx, &inst, &cfg, plan); err != nil {
		m.rollbackReserved(cfg.ID, cfg.ClusterID)
		return nil, err
	}

	out, err := m.finalizeInstance(cfg.ID, cfg.ClusterID, inst, plan)
	if err != nil {
		if !plan.clusterMember {
			dbengine.Release(ctx, m.opts.DatabaseEngine, &inst, m.opts.EngineTeardownFailed)
		}

		return nil, err
	}

	release()
	m.emitInstanceMetrics(ctx, cfg.ID, cfg.Engine, cpuMetricRunning, connectionsRunning)

	m.recordEvent(ctx, evInstanceCreated, out.ID, out.ARN)

	if out.BackupRetentionPeriod > 0 {
		m.recordEvent(ctx, evBackupStarted, out.ID, out.ARN)
		m.recordEvent(ctx, evBackupFinished, out.ID, out.ARN)
	}

	m.mu.RLock()
	out.State = m.settleInstanceState(cfg.ID, out.State)
	m.mu.RUnlock()

	return &out, nil
}

// reserveInstance validates, builds the instance with its synthetic endpoint,
// stores it (and, for a member, joins the cluster) under the lock, and returns
// the provisioning plan snapshotted while the lock is held.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) reserveInstance(cfg rdsdriver.InstanceConfig) (rdsdriver.Instance, createPlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.instances.Get(cfg.ID); ok {
		return rdsdriver.Instance{}, createPlan{}, cerrors.Newf(cerrors.AlreadyExists, "DB instance %q already exists", cfg.ID)
	}

	if cfg.ClusterID != "" {
		cluster, ok := m.clusters.Get(cfg.ClusterID)
		if !ok {
			return rdsdriver.Instance{}, createPlan{}, cerrors.Newf(cerrors.NotFound, "DB cluster %q not found", cfg.ClusterID)
		}

		if cfg.PreferredMaintenanceWindow != "" {
			if err := validateWindowsNoOverlap(
				cluster.PreferredBackupWindow, normalizeMaintenanceWindow(cfg.PreferredMaintenanceWindow),
			); err != nil {
				return rdsdriver.Instance{}, createPlan{}, err
			}
		}
	}

	inst := m.newInstance(cfg)

	if err := checkGroupFamily(cfg.DBParameterGroupName, inst.Engine, inst.EngineVersion,
		groupTargetInstance, m.instanceGroupFamily); err != nil {
		return rdsdriver.Instance{}, createPlan{}, err
	}

	m.instances.Set(cfg.ID, inst)
	m.rootPasswords[cfg.ID] = cfg.MasterUserPassword
	m.instSettle.Begin(cfg.ID, rdsdriver.StateCreating, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultDBInstanceSettle))

	if cfg.ClusterID != "" {
		cluster, _ := m.clusters.Get(cfg.ClusterID)
		cluster.Members = append(cluster.Members, cfg.ID)
		m.clusters.Set(cfg.ClusterID, cluster)
	}

	return inst, m.planProvision(cfg), nil
}

// newInstance builds the instance record with defaulted fields and the synthetic
// endpoint. The caller holds the lock.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) newInstance(cfg rdsdriver.InstanceConfig) rdsdriver.Instance {
	port := cfg.Port
	if port == 0 {
		port = defaultPortFor(cfg.Engine)
	}

	storage := cfg.AllocatedStorage
	if storage == 0 {
		storage = defaultStorage
	}

	storageType := cfg.StorageType
	if storageType == "" {
		storageType = defaultStorageType
	}

	instanceClass := cfg.InstanceClass
	if instanceClass == "" {
		instanceClass = defaultInstanceClass
	}

	engineVersion := m.instanceEngineVersion(&cfg)

	// Real RDS assigns the account-default DB parameter group ("default.<family>")
	// and places the instance in an Availability Zone when the caller supplies
	// neither, and reports both back on every Describe. Default them here so an
	// SDK/CLI caller reading DBParameterGroups / AvailabilityZone sees what real
	// RDS returns rather than an empty element.
	paramGroup := cfg.DBParameterGroupName
	if paramGroup == "" {
		paramGroup = defaultParameterGroupName(cfg.Engine, engineVersion)
	}

	// BackupRetentionPeriod is NOT defaulted here: unlike AllocatedStorage/
	// StorageType/InstanceClass above, 0 is a meaningful explicit value (it
	// disables automated backups). The wire layer, which can see whether the
	// caller supplied the parameter at all, applies the AWS default (1) before
	// this field is set, mirroring AutoMinorVersionUpgrade below. A direct Go
	// library caller who wants the default must set it explicitly.
	backupWindow, maintenanceWindow := m.resolveInstanceCreateWindowsLocked(cfg)

	region := m.opts.Region

	return rdsdriver.Instance{
		ID:                         cfg.ID,
		ARN:                        instanceARN(region, m.opts.AccountID, cfg.ID),
		Engine:                     cfg.Engine,
		EngineVersion:              engineVersion,
		InstanceClass:              instanceClass,
		AllocatedStorage:           storage,
		StorageType:                storageType,
		MasterUsername:             cfg.MasterUsername,
		DBName:                     cfg.DBName,
		Endpoint:                   endpointFor(cfg.ID, region, "abcd1234"),
		Port:                       port,
		State:                      rdsdriver.StateAvailable,
		MultiAZ:                    cfg.MultiAZ,
		PubliclyAccessible:         cfg.PubliclyAccessible,
		VPCSecurityGroups:          append([]string(nil), cfg.VPCSecurityGroups...),
		SubnetGroupName:            cfg.SubnetGroupName,
		DBParameterGroupName:       paramGroup,
		OptionGroupName:            cfg.OptionGroupName,
		ClusterID:                  cfg.ClusterID,
		AvailabilityZone:           defaultAvailabilityZone(cfg.AvailabilityZone, cfg.MultiAZ, region),
		DbiResourceID:              resourceID("db-", cfg.ID),
		BackupRetentionPeriod:      cfg.BackupRetentionPeriod,
		PreferredBackupWindow:      backupWindow,
		PreferredMaintenanceWindow: maintenanceWindow,
		CACertificateIdentifier:    defaultCACertIdentifier,
		AutoMinorVersionUpgrade:    cfg.AutoMinorVersionUpgrade,
		StorageEncrypted:           cfg.StorageEncrypted,
		KmsKeyID:                   resolveKMSKeyID(cfg.StorageEncrypted, cfg.KmsKeyID),
		DeletionProtection:         cfg.DeletionProtection,
		CopyTagsToSnapshot:         cfg.CopyTagsToSnapshot,
		EnabledLogExports:          cloneSlice(cfg.EnabledLogExports),
		CreatedAt:                  m.opts.Clock.Now().UTC(),
		Tags:                       copyTags(cfg.Tags),
	}
}

// instanceEngineVersion resolves a new instance's engine version: the requested
// one, else (for an Aurora cluster member) the cluster's version, which the
// cluster owns, else the engine's default version. The caller holds m.mu.
func (m *Mock) instanceEngineVersion(cfg *rdsdriver.InstanceConfig) string {
	if cfg.EngineVersion != "" {
		return cfg.EngineVersion
	}

	if cfg.ClusterID != "" {
		if cluster, ok := m.clusters.Get(cfg.ClusterID); ok && cluster.EngineVersion != "" {
			return cluster.EngineVersion
		}
	}

	return defaultEngineVersion(cfg.Engine)
}

// defaultParameterGroupName returns the DB parameter group real RDS assigns to
// an instance whose caller supplied none: "default." + the parameter-group
// family of the engine VERSION (e.g. postgres 15.4 -> "default.postgres15"). When
// the version is unknown or unparseable it falls back to the engine's modeled
// family; an unknown engine has no default group, matching real RDS which only
// auto-assigns one for a recognized engine.
func defaultParameterGroupName(engine, version string) string {
	if family := familyForVersion(engine, version); family != "" {
		return defaultGroupPrefix + family
	}

	family := engineFamily[engine]
	if family == "" {
		return ""
	}

	return defaultGroupPrefix + family
}

// defaultAvailabilityZone returns the AZ real RDS reports for an instance. A
// single-AZ instance is placed in one AZ (the caller's choice, else the first
// AZ in the region); a Multi-AZ instance spans AZs with an RDS-chosen primary,
// which is left unset here. region+"a" mirrors the AZ naming availabilityZones()
// uses for Aurora clusters.
func defaultAvailabilityZone(az string, multiAZ bool, region string) string {
	if az != "" {
		return az
	}

	if multiAZ || region == "" {
		return ""
	}

	return region + "a"
}

// resolveKMSKeyID mirrors real RDS: when storage is encrypted and the caller
// supplied no KmsKeyId, the account's default RDS key is filled in; an explicit
// key always wins, and an unencrypted resource carries no key.
func resolveKMSKeyID(encrypted bool, kmsKeyID string) string {
	if !encrypted {
		return ""
	}

	if kmsKeyID == "" {
		return defaultKMSKeyAlias
	}

	return kmsKeyID
}

// planProvision snapshots, under the caller's lock, what runCreateProvision needs
// once the lock is released. An Aurora cluster member is backed by the cluster's
// shared database (keyed and named by the cluster ID) using the cluster's own
// credentials; a member whose cluster has no engine-backable family, or when no
// engine is wired in, provisions nothing and keeps its synthetic endpoint.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) planProvision(cfg rdsdriver.InstanceConfig) createPlan {
	if cfg.ClusterID == "" {
		return createPlan{}
	}

	cluster, ok := m.clusters.Get(cfg.ClusterID)
	if !ok || m.opts.DatabaseEngine == nil ||
		(!dbengine.IsPostgresFamily(cluster.Engine) && !dbengine.IsMySQLFamily(cluster.Engine)) {
		return createPlan{}
	}

	creds := m.clusterCreds[cfg.ClusterID]

	return createPlan{
		clusterMember: true,
		engine:        cluster.Engine,
		dbName:        cfg.ClusterID,
		username:      creds.user,
		password:      creds.pass,
	}
}

// runCreateProvision backs the instance with the real engine WITHOUT holding the
// provider lock, mutating the caller's local copy's endpoint/port.
func (m *Mock) runCreateProvision(
	ctx context.Context, inst *rdsdriver.Instance, cfg *rdsdriver.InstanceConfig, plan createPlan,
) error {
	if plan.clusterMember {
		memberCfg := rdsdriver.InstanceConfig{
			ID:                 plan.dbName,
			Engine:             plan.engine,
			DBName:             plan.dbName,
			MasterUsername:     plan.username,
			MasterUserPassword: plan.password,
		}

		return dbengine.Provision(ctx, m.opts.DatabaseEngine, inst, &memberCfg)
	}

	return dbengine.Provision(ctx, m.opts.DatabaseEngine, inst, cfg)
}

// finalizeInstance writes the engine's reachable host:port back onto the reserved
// row (and, for a provisioned member, points the cluster endpoints at it) under
// the lock, returning the finalized instance. It fails when the row is gone: a
// restore replaced the state during the engine call.
//
//nolint:gocritic // inst is finalized and returned by value on purpose.
func (m *Mock) finalizeInstance(id, clusterID string, inst rdsdriver.Instance, plan createPlan) (rdsdriver.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, ok := m.instances.Get(id)
	if !ok {
		return inst, cerrors.Newf(cerrors.Unavailable, "DB instance %q was removed by a restore while it was created", id)
	}

	stored.Endpoint = inst.Endpoint
	stored.Port = inst.Port
	m.instances.Set(id, stored)
	inst = stored

	if plan.clusterMember {
		if cluster, ok := m.clusters.Get(clusterID); ok {
			cluster.Endpoint = inst.Endpoint
			cluster.ReaderEndpoint = inst.Endpoint
			cluster.Port = inst.Port
			m.clusters.Set(clusterID, cluster)
		}
	}

	return inst, nil
}

// rollbackReserved undoes reserveInstance when provisioning fails: it removes the
// reserved row, its remembered password, and any cluster membership.
func (m *Mock) rollbackReserved(id, clusterID string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.instances.Delete(id)
	delete(m.rootPasswords, id)

	if clusterID != "" {
		if cluster, ok := m.clusters.Get(clusterID); ok {
			cluster.Members = removeString(cluster.Members, id)
			m.clusters.Set(clusterID, cluster)
		}
	}
}

// DescribeInstances returns all instances if ids is empty, else only matching ones.
func (m *Mock) DescribeInstances(_ context.Context, ids []string) ([]rdsdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(ids) == 0 {
		all := m.instances.All()
		out := make([]rdsdriver.Instance, 0, len(all))

		//nolint:gocritic // map values are large structs but we need a flat slice for the API.
		for _, v := range all {
			c := v.Clone()
			c.State = m.settleInstanceState(c.ID, c.State)
			out = append(out, c)
		}

		return out, nil
	}

	out := make([]rdsdriver.Instance, 0, len(ids))

	for _, id := range ids {
		inst, ok := m.instances.Get(id)
		if !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "DB instance %q not found", id)
		}

		c := inst.Clone()
		c.State = m.settleInstanceState(c.ID, c.State)
		out = append(out, c)
	}

	return out, nil
}

func (m *Mock) validateModifyInstanceLocked(
	id string, inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput,
) error {
	// Reject an invalid DBInstanceClass before applying it, mirroring
	// CreateInstance. An empty class leaves the current one untouched.
	if err := validateInstanceClass(input.InstanceClass); err != nil {
		return err
	}

	if err := m.validateInstanceVersion(inst, input); err != nil {
		return err
	}

	if err := m.checkModifyInstanceGroup(inst, input); err != nil {
		return err
	}

	if err := validateModifyBackupRetention(inst, input); err != nil {
		return err
	}

	if err := m.validateModifyInstanceWindowsLocked(inst, input); err != nil {
		return err
	}

	if renameRequested(id, input) {
		if _, exists := m.instances.Get(input.NewInstanceID); exists {
			return cerrors.Newf(cerrors.AlreadyExists, "DB instance %q already exists", input.NewInstanceID)
		}
	}

	return nil
}

// validateModifyInstanceWindowsLocked validates maintenance/backup window syntax
// and non-overlap. For an Aurora cluster member, automated backups are owned by
// the cluster (RDS ModifyDBInstance PreferredBackupWindow does not apply to
// Aurora instances), so maintenance windows compare against the cluster's
// PreferredBackupWindow instead of the member's unused default.
func (m *Mock) validateModifyInstanceWindowsLocked(
	inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput,
) error {
	curBackup := inst.PreferredBackupWindow
	reqBackup := input.PreferredBackupWindow

	if inst.ClusterID != "" {
		if err := validateBackupWindow(reqBackup); err != nil {
			return err
		}

		reqBackup = ""

		if cl, ok := m.clusters.Get(inst.ClusterID); ok {
			curBackup = cl.PreferredBackupWindow
		}
	}

	return validateModifyWindows(
		curBackup, inst.PreferredMaintenanceWindow,
		reqBackup, input.PreferredMaintenanceWindow,
	)
}

//nolint:gocritic // cfg matches the instance builder signature.
func (m *Mock) resolveInstanceCreateWindowsLocked(cfg rdsdriver.InstanceConfig) (backupWindow, maintenanceWindow string) {
	backupWindow, maintenanceWindow = resolveCreateWindows(
		cfg.PreferredBackupWindow, cfg.PreferredMaintenanceWindow,
	)
	if cfg.ClusterID == "" || cfg.PreferredMaintenanceWindow != "" {
		return backupWindow, maintenanceWindow
	}

	if cluster, ok := m.clusters.Get(cfg.ClusterID); ok && cluster.PreferredBackupWindow != "" {
		maintenanceWindow = pickNonOverlappingMaintWindow(cluster.PreferredBackupWindow)
	}

	return backupWindow, maintenanceWindow
}

func validateModifyBackupRetention(inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) error {
	if !input.BackupRetentionPeriodSet && input.BackupRetentionPeriod == 0 {
		return nil
	}

	if err := validateBackupRetentionPeriod(input.BackupRetentionPeriod); err != nil {
		return err
	}

	if input.BackupRetentionPeriodSet && input.BackupRetentionPeriod == 0 && len(inst.ReadReplicaTargets) > 0 {
		return rdsdriver.NewParameterCombinationError(
			"Cannot disable automated backups on a DB instance that has read replicas.",
		)
	}

	return nil
}

// ModifyInstance applies the supplied changes.
//
//nolint:gocritic // input matches the driver interface signature.
func (m *Mock) ModifyInstance(
	ctx context.Context, id string, input rdsdriver.ModifyInstanceInput,
) (*rdsdriver.Instance, error) {

	keys := []string{instanceOp(id)}
	if renameRequested(id, &input) {
		keys = append(keys, instanceOp(input.NewInstanceID))
	}

	release := m.engineOps.HoldKeys(ctx, keys...)
	defer release()

	// MasterUserPassword applies as soon as possible regardless of ApplyImmediately.
	if err := m.rotateEnginePassword(ctx, id, &input); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	stored, ok := m.instances.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "DB instance %q not found", id)
	}

	// Edit a private copy: the stored value is shared with readers.
	inst := stored.Clone()

	if err := m.validateModifyInstanceLocked(id, &inst, &input); err != nil {
		return nil, err
	}

	before := inst

	applyModifyInstanceInMemory(&inst, &input)
	applyImmediateMods(&inst, &input)

	// Persist and schedule only after every validation and engine step succeeds.
	if renameRequested(id, &input) {
		renamed, err := m.renameInstance(id, input.NewInstanceID, inst)
		if err != nil {
			return renamed, err
		}

		m.syncInstancePendingMaintLocked(renamed, input.PreferredMaintenanceWindow != "")
		m.recordModifyEvents(ctx, &before, renamed, &input)
		out := renamed.Clone()

		return &out, nil
	}

	m.instances.Set(id, inst)
	m.syncInstancePendingMaintLocked(&inst, input.PreferredMaintenanceWindow != "")
	m.recordModifyEvents(ctx, &before, &inst, &input)

	out := inst.Clone()

	return &out, nil
}

// applyModifyInstanceInMemory merges deferrable changes onto inst in memory:
// when ApplyImmediately is true it flushes any prior pending values and applies
// input; otherwise it records deferrable changes into PendingModifiedValues
// while applying non-zero -> non-zero BackupRetentionPeriod changes now.
func applyModifyInstanceInMemory(inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) {
	if input.ApplyImmediately {
		applyPendingInstanceInMemory(inst)
		applyDeferrableMods(inst, input)
		inst.PendingModifiedValues = nil

		return
	}

	inst.PendingModifiedValues = mergeInstancePendingModifiedValues(inst.PendingModifiedValues, inst, input)

	if hasBackupRetention(input) && !isZeroBoundaryBackupChange(inst.BackupRetentionPeriod, input.BackupRetentionPeriod) {
		inst.BackupRetentionPeriod = input.BackupRetentionPeriod
	}
}

func (m *Mock) syncInstancePendingMaintLocked(inst *rdsdriver.Instance, windowChanged bool) {
	if inst.PendingModifiedValues == nil {
		m.clearPendingModScheduleLocked(inst.ARN)
		return
	}

	m.schedulePendingModLocked(
		inst.ARN, inst.ID, maintKindInstance, inst.PreferredMaintenanceWindow, windowChanged,
	)
}

// validateInstanceVersion applies the engine-version change rules. A member of
// a cluster takes its version from the cluster, so changing it here is rejected.
func (m *Mock) validateInstanceVersion(inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) error {
	if input.EngineVersion == "" || input.EngineVersion == inst.EngineVersion {
		return nil
	}

	if inst.ClusterID != "" {
		return rdsdriver.NewParameterCombinationError("Cannot modify the engine version of DB instance " + inst.ID +
			" because it is a member of DB cluster " + inst.ClusterID + "; modify the DB cluster instead.")
	}

	check := upgradeCheck{
		engine: inst.Engine, current: inst.EngineVersion, next: input.EngineVersion,
		allowMajor: input.AllowMajorVersionUpgrade, currentGroup: inst.DBParameterGroupName,
		newGroup: input.DBParameterGroupName, lookupFamily: m.instanceGroupFamily, kind: "DB instance",
	}

	return check.validate()
}

// renameRequested reports whether the input asks to rename the instance to a
// different identifier.
func renameRequested(id string, input *rdsdriver.ModifyInstanceInput) bool {
	return input.NewInstanceID != "" && input.NewInstanceID != id
}

// applyDeferrableMods applies the class/storage/version/MultiAZ changes real RDS
// defers to the maintenance window unless ApplyImmediately is set.
func applyDeferrableMods(inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) {
	if input.InstanceClass != "" {
		inst.InstanceClass = input.InstanceClass
	}

	if input.AllocatedStorage > 0 {
		inst.AllocatedStorage = input.AllocatedStorage
	}

	if input.EngineVersion != "" {
		if g := upgradedDefaultGroup(inst.Engine, inst.EngineVersion, input.EngineVersion, inst.DBParameterGroupName); g != "" {
			inst.DBParameterGroupName = g
		}

		inst.EngineVersion = input.EngineVersion
	}

	if input.MultiAZ != nil {
		inst.MultiAZ = *input.MultiAZ
	}

	if input.StorageType != "" {
		inst.StorageType = input.StorageType
	}

	if hasBackupRetention(input) {
		inst.BackupRetentionPeriod = input.BackupRetentionPeriod
	}

	if input.Iops > 0 {
		inst.Iops = input.Iops
	}
}

func applyCommonWindowAndTagMods(
	backupWin, maintWin *string, delProt *bool, curTags map[string]string, input *rdsdriver.ModifyInstanceInput,
) map[string]string {
	if input.PreferredBackupWindow != "" {
		*backupWin = input.PreferredBackupWindow
	}

	if input.PreferredMaintenanceWindow != "" {
		*maintWin = normalizeMaintenanceWindow(input.PreferredMaintenanceWindow)
	}

	if input.DeletionProtection != nil {
		*delProt = *input.DeletionProtection
	}

	if input.Tags != nil {
		return copyTags(input.Tags)
	}

	return curTags
}

// modifiedLogExports returns the exported log types after input's changes.
func modifiedLogExports(cur []string, input *rdsdriver.ModifyInstanceInput) []string {
	if len(input.EnableLogExports) == 0 && len(input.DisableLogExports) == 0 {
		return cur
	}

	out := make([]string, 0, len(cur)+len(input.EnableLogExports))

	for _, name := range slices.Concat(cur, input.EnableLogExports) {
		if !slices.Contains(input.DisableLogExports, name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}

	return out
}

// snapshotTags are the tags of a new snapshot of inst: the caller's, on top of
// the instance's own when it copies them to its snapshots.
func snapshotTags(inst *rdsdriver.Instance, tags map[string]string) map[string]string {
	if !inst.CopyTagsToSnapshot || len(inst.Tags) == 0 {
		return copyTags(tags)
	}

	out := copyTags(inst.Tags)
	maps.Copy(out, tags)

	return out
}

// applyImmediateMods applies the attributes real RDS honors right away on
// ModifyDBInstance regardless of ApplyImmediately: parameter/option groups,
// backup/maintenance windows, deletion protection and tags.
func applyImmediateMods(inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) {
	if input.DBParameterGroupName != "" {
		inst.DBParameterGroupName = input.DBParameterGroupName
	}

	if input.OptionGroupName != "" {
		inst.OptionGroupName = input.OptionGroupName
	}

	if input.AutoMinorVersionUpgrade != nil {
		inst.AutoMinorVersionUpgrade = *input.AutoMinorVersionUpgrade
	}

	if input.CopyTagsToSnapshot != nil {
		inst.CopyTagsToSnapshot = *input.CopyTagsToSnapshot
	}

	inst.EnabledLogExports = modifiedLogExports(inst.EnabledLogExports, input)

	inst.Tags = applyCommonWindowAndTagMods(
		&inst.PreferredBackupWindow, &inst.PreferredMaintenanceWindow,
		&inst.DeletionProtection, inst.Tags, input,
	)
}

// pendingStr/pendingInt/pendingBool return the requested value only when it is
// set and differs from the current one, so a no-op change is omitted from
// PendingModifiedValues (matching real RDS).
func pendingStr(cur, req string) string {
	if req != "" && req != cur {
		return req
	}

	return ""
}

func pendingInt(cur, req int) int {
	if req > 0 && req != cur {
		return req
	}

	return 0
}

func pendingBool(cur bool, req *bool) *bool {
	if req != nil && *req != cur {
		v := *req

		return &v
	}

	return nil
}

// renameInstance re-keys an instance to newID under the caller's write lock:
// it rewrites the ARN, moves the remembered root password, updates the
// membership in any owning cluster, and fixes any replica source/target
// back-references so nothing dangles. It returns AlreadyExists if newID is
// taken.
//
//nolint:gocritic // inst is finalized and returned by value on purpose.
func (m *Mock) renameInstance(oldID, newID string, inst rdsdriver.Instance) (*rdsdriver.Instance, error) {
	if _, ok := m.instances.Get(newID); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "DB instance %q already exists", newID)
	}

	oldARN := inst.ARN
	inst.ID = newID
	inst.ARN = instanceARN(arnRegion(inst.ARN, m.opts.Region), m.opts.AccountID, newID)

	m.instances.Delete(oldID)
	m.instances.Set(newID, inst)
	m.movePendingMaintOnRenameLocked(oldARN, newID, inst.ARN)

	if pw, ok := m.rootPasswords[oldID]; ok {
		delete(m.rootPasswords, oldID)
		m.rootPasswords[newID] = pw
	}

	if name, ok := m.engineDBNames[oldID]; ok {
		delete(m.engineDBNames, oldID)
		m.engineDBNames[newID] = name
	}

	if inst.ClusterID != "" {
		if cluster, ok := m.clusters.Get(inst.ClusterID); ok {
			cluster.Members = renameString(cluster.Members, oldID, newID)
			m.clusters.Set(inst.ClusterID, cluster)
		}
	}

	if inst.ReadReplicaSource != "" {
		if src, ok := m.instances.Get(inst.ReadReplicaSource); ok {
			src.ReadReplicaTargets = renameString(src.ReadReplicaTargets, oldID, newID)
			m.instances.Set(src.ID, src)
		}
	}

	for _, target := range inst.ReadReplicaTargets {
		if rep, ok := m.instances.Get(target); ok {
			rep.ReadReplicaSource = newID
			m.instances.Set(target, rep)
		}
	}

	out := inst

	return &out, nil
}

func (m *Mock) movePendingMaintOnRenameLocked(oldARN, newID, newARN string) {
	if entry, ok := m.pendingModSchedule[oldARN]; ok {
		delete(m.pendingModSchedule, oldARN)

		entry.ResourceARN = newARN
		entry.ResourceID = newID
		m.pendingModSchedule[newARN] = entry
	}

	if entry, ok := m.pendingMaint[oldARN]; ok {
		delete(m.pendingMaint, oldARN)

		entry.ResourceARN = newARN
		entry.ResourceID = newID
		m.pendingMaint[newARN] = entry
	}
}

// rotateEnginePassword re-runs the engine role upsert so a new master password
// authenticates. A cluster member shares the cluster-owned database whose
// password is managed at the cluster scope, so instance-level rotation applies
// only to standalone instances; an empty password is a no-op. It runs once
// input is known to be valid. The caller holds the instance's engine key and
// not mu: the engine can take seconds.
func (m *Mock) rotateEnginePassword(ctx context.Context, id string, input *rdsdriver.ModifyInstanceInput) error {
	if input.MasterUserPassword == "" {
		return nil
	}

	inst, err := m.checkModifyInstance(id, input)
	if err != nil || inst.ClusterID != "" {
		return err
	}

	m.mu.RLock()
	inst.DBName = cmp.Or(m.engineDBNames[id], inst.DBName)
	m.mu.RUnlock()

	if err := dbengine.RotatePassword(ctx, m.opts.DatabaseEngine, inst, input.MasterUserPassword); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.rootPasswords[id] = input.MasterUserPassword

	return nil
}

// checkModifyInstance returns a copy of the instance input may be applied to.
func (m *Mock) checkModifyInstance(id string, input *rdsdriver.ModifyInstanceInput) (*rdsdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	stored, ok := m.instances.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "DB instance %q not found", id)
	}

	inst := stored.Clone()

	return &inst, m.validateModifyInstanceLocked(id, &inst, input)
}

// DeleteInstance removes an instance.
func (m *Mock) DeleteInstance(ctx context.Context, id string) error {

	release := m.engineOps.HoldKeys(ctx, instanceOp(id))
	defer release()

	inst, ok := m.instances.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "DB instance %q not found", id)
	}

	if inst.DeletionProtection {
		return errProtectedInstance()
	}

	// Real AWS refuses to delete a source that still has read replicas; the
	// replicas would otherwise be orphaned with a dangling ReadReplicaSource.
	if len(inst.ReadReplicaTargets) > 0 {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"DB instance %q has read replicas %v; promote or delete them first", id, inst.ReadReplicaTargets)
	}

	m.mu.Lock()

	if inst.ClusterID != "" {
		cluster, ok := m.clusters.Get(inst.ClusterID)
		if ok {
			cluster.Members = removeString(cluster.Members, id)
			m.clusters.Set(inst.ClusterID, cluster)
		}
	}

	// If this instance is itself a replica, detach it from its source so the
	// source no longer lists a replica that has gone.
	if inst.ReadReplicaSource != "" {
		if src, ok := m.instances.Get(inst.ReadReplicaSource); ok {
			src.ReadReplicaTargets = removeString(src.ReadReplicaTargets, id)
			m.instances.Set(src.ID, src)
		}
	}

	m.instances.Delete(id)
	delete(m.rootPasswords, id)
	delete(m.engineDBNames, id)
	m.clearPendingResourceLocked(inst.ARN)
	m.instSettle.Clear(id)
	m.recordEvent(ctx, evInstanceDeleted, id, inst.ARN)
	m.mu.Unlock()

	// Tear down the real database backing the instance, if any. A cluster member
	// shares the cluster-owned database (keyed by the cluster, not the member), so
	// it is left for DeleteCluster to tear down once. Deleting one member must
	// not drop a database its siblings still use.
	if inst.ClusterID == "" {
		dbengine.Release(ctx, m.opts.DatabaseEngine, &inst, m.opts.EngineTeardownFailed)
	}

	return nil
}

// StartInstance moves a stopped instance back to available.
func (m *Mock) StartInstance(ctx context.Context, id string) error {
	return m.transitionInstance(ctx, id, rdsdriver.StateStopped, rdsdriver.StateAvailable,
		cpuMetricRunning, connectionsRunning, "start", evInstanceStarted)
}

// StopInstance moves an available instance to stopped.
func (m *Mock) StopInstance(ctx context.Context, id string) error {
	return m.transitionInstance(ctx, id, rdsdriver.StateAvailable, rdsdriver.StateStopped, cpuMetricStopped, 0, "stop", evInstanceStopped)
}

// RebootInstance cycles an instance through rebooting → available.
func (m *Mock) RebootInstance(ctx context.Context, id string) error {

	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "DB instance %q not found", id)
	}

	if inst.State != rdsdriver.StateAvailable {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"DB instance %q is in state %q; reboot requires %q", id, inst.State, rdsdriver.StateAvailable)
	}

	inst.State = rdsdriver.StateAvailable
	m.instances.Set(id, inst)
	// The logical state stays available; a fresh "rebooting" window makes Describe
	// report the available->rebooting->available transient dip under AsyncSettle.
	m.instSettle.Begin(id, rdsdriver.StateRebooting, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultDBRebootSettle))

	m.emitInstanceMetrics(ctx, id, inst.Engine, cpuMetricRunning, connectionsRunning)
	m.recordEvent(ctx, evInstanceRestarted, id, inst.ARN)

	return nil
}

func (m *Mock) transitionInstance(ctx context.Context, id, from, to string, cpu, conns float64, verb, eventID string) error {

	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "DB instance %q not found", id)
	}

	if inst.State == to {
		return nil // idempotent
	}

	if inst.State != from {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"DB instance %q is in state %q; %s requires %q", id, inst.State, verb, from)
	}

	inst.State = to
	m.instances.Set(id, inst)
	// A lifecycle transition (start/stop) supersedes any post-create settle
	// window so the instance reports its new state, not a stale "creating".
	m.instSettle.Clear(id)

	m.emitInstanceMetrics(ctx, id, inst.Engine, cpu, conns)
	m.recordEvent(ctx, eventID, id, inst.ARN)

	return nil
}

// CreateCluster creates an Aurora-style cluster.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) CreateCluster(ctx context.Context, cfg rdsdriver.ClusterConfig) (*rdsdriver.Cluster, error) {

	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "DBClusterIdentifier is required")
	}

	if cfg.Engine == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "Engine is required")
	}

	if err := validateWindowPair(cfg.PreferredBackupWindow, cfg.PreferredMaintenanceWindow, true); err != nil {
		return nil, err
	}

	if err := validateBackupRetentionPeriod(cfg.BackupRetentionPeriod); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.clusters.Get(cfg.ID); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "DB cluster %q already exists", cfg.ID)
	}

	cluster := m.buildCluster(cfg)

	if err := checkGroupFamily(cluster.DBClusterParameterGroupName, cluster.Engine, cluster.EngineVersion,
		groupTargetCluster, m.clusterGroupFamily); err != nil {
		return nil, err
	}

	m.clusters.Set(cfg.ID, cluster)
	m.clusterCreds[cfg.ID] = clusterCred{user: cfg.MasterUsername, pass: cfg.MasterUserPassword}
	m.recordEvent(ctx, evClusterCreated, cfg.ID, cluster.ARN)

	out := cluster

	return &out, nil
}

//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) buildCluster(cfg rdsdriver.ClusterConfig) rdsdriver.Cluster {
	port := cmp.Or(cfg.Port, defaultPortFor(cfg.Engine))
	engineMode := cmp.Or(cfg.EngineMode, defaultEngineMode)
	allocatedStorage := cmp.Or(cfg.AllocatedStorage, auroraAllocatedStorage)
	backupRetention := cmp.Or(cfg.BackupRetentionPeriod, defaultBackupRetention)
	backupWindow, maintenanceWindow := resolveCreateWindows(
		cfg.PreferredBackupWindow, cfg.PreferredMaintenanceWindow,
	)

	// Real RDS assigns the engine's default version when EngineVersion is
	// omitted and reports it on the cluster.
	engineVersion := cmp.Or(cfg.EngineVersion, defaultEngineVersion(cfg.Engine))

	clusterGroup := cfg.DBClusterParameterGroupName
	if clusterGroup == "" {
		clusterGroup = defaultParameterGroupName(cfg.Engine, engineVersion)
	}

	region := m.opts.Region

	return rdsdriver.Cluster{
		ID:                               cfg.ID,
		ARN:                              clusterARN(region, m.opts.AccountID, cfg.ID),
		Engine:                           cfg.Engine,
		EngineVersion:                    engineVersion,
		MasterUsername:                   cfg.MasterUsername,
		DatabaseName:                     cfg.DatabaseName,
		Endpoint:                         endpointFor(cfg.ID, region, "cluster"),
		ReaderEndpoint:                   endpointFor(cfg.ID, region, "cluster-ro"),
		Port:                             port,
		State:                            rdsdriver.StateAvailable,
		VPCSecurityGroups:                append([]string(nil), cfg.VPCSecurityGroups...),
		SubnetGroupName:                  cfg.SubnetGroupName,
		DBClusterParameterGroupName:      clusterGroup,
		BackupRetentionPeriod:            backupRetention,
		PreferredBackupWindow:            backupWindow,
		PreferredMaintenanceWindow:       maintenanceWindow,
		EngineMode:                       engineMode,
		DBClusterResourceID:              resourceID("cluster-", cfg.ID),
		AllocatedStorage:                 allocatedStorage,
		StorageEncrypted:                 cfg.StorageEncrypted,
		KmsKeyID:                         resolveKMSKeyID(cfg.StorageEncrypted, cfg.KmsKeyID),
		DeletionProtection:               cfg.DeletionProtection,
		IAMDatabaseAuthenticationEnabled: cfg.IAMDatabaseAuthenticationEnabled,
		AvailabilityZones:                availabilityZones(region),
		CreatedAt:                        m.opts.Clock.Now().UTC(),
		Tags:                             copyTags(cfg.Tags),
	}
}

// DescribeClusters returns all clusters if ids is empty, else only matching ones.
func (m *Mock) DescribeClusters(_ context.Context, ids []string) ([]rdsdriver.Cluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(ids) == 0 {
		all := m.clusters.All()
		out := make([]rdsdriver.Cluster, 0, len(all))

		//nolint:gocritic // map values are large structs but we need a flat slice for the API.
		for _, v := range all {
			out = append(out, v.Clone())
		}

		return out, nil
	}

	out := make([]rdsdriver.Cluster, 0, len(ids))

	for _, id := range ids {
		cluster, ok := m.clusters.Get(id)
		if !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "DB cluster %q not found", id)
		}

		out = append(out, cluster.Clone())
	}

	return out, nil
}

// applyClusterModify overlays the immediate ModifyDBCluster fields onto the
// stored cluster. EngineVersion changes are handled separately so they respect
// ApplyImmediately.
//
//nolint:gocritic // input matches the driver interface signature.
func applyClusterModify(cluster *rdsdriver.Cluster, input rdsdriver.ModifyInstanceInput) {
	if input.DBClusterParameterGroupName != "" {
		cluster.DBClusterParameterGroupName = input.DBClusterParameterGroupName
	}

	if input.BackupRetentionPeriod > 0 {
		cluster.BackupRetentionPeriod = input.BackupRetentionPeriod
	}

	if input.IAMDatabaseAuthenticationEnabled != nil {
		cluster.IAMDatabaseAuthenticationEnabled = *input.IAMDatabaseAuthenticationEnabled
	}

	cluster.Tags = applyCommonWindowAndTagMods(
		&cluster.PreferredBackupWindow, &cluster.PreferredMaintenanceWindow,
		&cluster.DeletionProtection, cluster.Tags, &input,
	)
}

// ModifyCluster applies changes.
//
//nolint:gocritic // input matches the driver interface signature.
func (m *Mock) ModifyCluster(
	ctx context.Context, id string, input rdsdriver.ModifyInstanceInput,
) (*rdsdriver.Cluster, error) {
	release := m.engineOps.HoldKeys(ctx, clusterOp(id))
	defer release()

	// An Aurora cluster owns the shared database, so its master password is
	// rotated at the cluster scope (instance-level rotation skips members). Rotate
	// the shared engine role so the new credential AWS reports authenticates.
	if err := m.rotateClusterPassword(ctx, id, &input); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	stored, ok := m.clusters.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "DB cluster %q not found", id)
	}

	// Edit a private copy: the stored value is shared with readers.
	cluster := stored.Clone()

	if err := m.checkModifyClusterLocked(&cluster, &input); err != nil {
		return nil, err
	}

	oldVersion := cluster.EngineVersion

	applyClusterModify(&cluster, input)
	m.applyModifyClusterVersionLocked(&cluster, oldVersion, &input)

	m.clusters.Set(id, cluster)

	out := cluster.Clone()

	return &out, nil
}

// checkModifyClusterLocked reports why input cannot be applied to cluster.
func (m *Mock) checkModifyClusterLocked(cluster *rdsdriver.Cluster, input *rdsdriver.ModifyInstanceInput) error {
	check := upgradeCheck{
		engine: cluster.Engine, current: cluster.EngineVersion, next: input.EngineVersion,
		allowMajor: input.AllowMajorVersionUpgrade, currentGroup: cluster.DBClusterParameterGroupName,
		newGroup: input.DBClusterParameterGroupName, lookupFamily: m.clusterGroupFamily, kind: "DB cluster",
	}
	if err := check.validate(); err != nil {
		return err
	}

	if err := validateModifyWindows(
		cluster.PreferredBackupWindow, cluster.PreferredMaintenanceWindow,
		input.PreferredBackupWindow, input.PreferredMaintenanceWindow,
	); err != nil {
		return err
	}

	if input.BackupRetentionPeriodSet || input.BackupRetentionPeriod != 0 {
		if err := validateBackupRetentionPeriod(input.BackupRetentionPeriod); err != nil {
			return err
		}
	}

	return m.checkModifyClusterGroup(cluster, input)
}

func (m *Mock) applyModifyClusterVersionLocked(
	cluster *rdsdriver.Cluster, oldVersion string, input *rdsdriver.ModifyInstanceInput,
) {
	if input.ApplyImmediately {
		target := input.EngineVersion
		if target == "" && cluster.PendingModifiedValues != nil {
			target = cluster.PendingModifiedValues.EngineVersion
		}

		if target != "" && target != oldVersion {
			if g := upgradedDefaultGroup(cluster.Engine, oldVersion, target,
				cluster.DBClusterParameterGroupName); g != "" && input.DBClusterParameterGroupName == "" {
				cluster.DBClusterParameterGroupName = g
			}

			cluster.EngineVersion = target
			m.propagateClusterVersion(cluster, oldVersion, target)
		}

		cluster.PendingModifiedValues = nil
		m.clearPendingModScheduleLocked(cluster.ARN)

		return
	}

	cluster.PendingModifiedValues = mergeClusterPendingModifiedValues(cluster.PendingModifiedValues, cluster, input)
	if cluster.PendingModifiedValues == nil {
		m.clearPendingModScheduleLocked(cluster.ARN)
		return
	}

	m.schedulePendingModLocked(
		cluster.ARN, cluster.ID, maintKindCluster, cluster.PreferredMaintenanceWindow,
		input.PreferredMaintenanceWindow != "",
	)
}

// propagateClusterVersion moves every member instance to the cluster's new
// engine version (and its default parameter group when the family changes).
func (m *Mock) propagateClusterVersion(cluster *rdsdriver.Cluster, oldVersion, newVersion string) {
	if newVersion == "" || newVersion == oldVersion {
		return
	}

	for _, memberID := range cluster.Members {
		inst, ok := m.instances.Get(memberID)
		if !ok {
			continue
		}

		if g := upgradedDefaultGroup(inst.Engine, oldVersion, newVersion, inst.DBParameterGroupName); g != "" {
			inst.DBParameterGroupName = g
		}

		inst.EngineVersion = newVersion
		m.instances.Set(memberID, inst)
	}
}

// rotateClusterPassword re-runs the shared engine role upsert for an Aurora
// cluster's cluster-scoped master password. An empty password is a no-op. It
// runs once input is known to be valid. The caller holds the cluster's engine
// key and not mu: the engine can take seconds.
func (m *Mock) rotateClusterPassword(ctx context.Context, id string, input *rdsdriver.ModifyInstanceInput) error {
	if input.MasterUserPassword == "" {
		return nil
	}

	shared, err := m.checkModifyCluster(id, input)
	if err != nil {
		return err
	}

	if err := dbengine.RotatePassword(ctx, m.opts.DatabaseEngine, shared, input.MasterUserPassword); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.clusterCreds[id] = clusterCred{user: shared.MasterUsername, pass: input.MasterUserPassword}

	return nil
}

// checkModifyCluster returns the shared database of the cluster input may be
// applied to.
func (m *Mock) checkModifyCluster(id string, input *rdsdriver.ModifyInstanceInput) (*rdsdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cluster, ok := m.clusters.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "DB cluster %q not found", id)
	}

	if err := m.checkModifyClusterLocked(&cluster, input); err != nil {
		return nil, err
	}

	return &rdsdriver.Instance{ID: id, Engine: cluster.Engine, MasterUsername: m.clusterCreds[id].user}, nil
}

// DeleteCluster removes a cluster (only if it has no members).
func (m *Mock) DeleteCluster(ctx context.Context, id string) error {
	release := m.engineOps.HoldKeys(ctx, clusterOp(id))
	defer release()

	cluster, ok := m.clusters.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "DB cluster %q not found", id)
	}

	if cluster.DeletionProtection {
		return errProtectedCluster()
	}

	if len(cluster.Members) > 0 {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"DB cluster %q still has %d member instance(s); delete them first", id, len(cluster.Members))
	}

	m.mu.Lock()
	m.clusters.Delete(id)
	delete(m.clusterCreds, id)
	m.clearPendingResourceLocked(cluster.ARN)
	m.mu.Unlock()

	// Tear down the cluster's shared real database (provisioned by its members
	// under the cluster's own engine key), if any.
	shared := rdsdriver.Instance{ID: id, Engine: cluster.Engine}
	dbengine.Release(ctx, m.opts.DatabaseEngine, &shared, m.opts.EngineTeardownFailed)

	return nil
}

// StartCluster moves a stopped cluster to available.
func (m *Mock) StartCluster(_ context.Context, id string) error {
	return m.transitionCluster(id, rdsdriver.StateStopped, rdsdriver.StateAvailable, "start")
}

// StopCluster moves an available cluster to stopped.
func (m *Mock) StopCluster(_ context.Context, id string) error {
	return m.transitionCluster(id, rdsdriver.StateAvailable, rdsdriver.StateStopped, "stop")
}

func (m *Mock) transitionCluster(id, from, to, verb string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cluster, ok := m.clusters.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "DB cluster %q not found", id)
	}

	if cluster.State == to {
		return nil
	}

	if cluster.State != from {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"DB cluster %q is in state %q; %s requires %q", id, cluster.State, verb, from)
	}

	cluster.State = to
	m.clusters.Set(id, cluster)

	return nil
}

// CreateSnapshot snapshots an instance.
func (m *Mock) CreateSnapshot(ctx context.Context, cfg rdsdriver.SnapshotConfig) (*rdsdriver.Snapshot, error) {

	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "DBSnapshotIdentifier is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(cfg.InstanceID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "DB instance %q not found", cfg.InstanceID)
	}

	if _, ok := m.snapshots.Get(cfg.ID); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "DB snapshot %q already exists", cfg.ID)
	}

	snap := rdsdriver.Snapshot{
		ID:               cfg.ID,
		ARN:              snapshotARN(arnRegion(inst.ARN, m.opts.Region), m.opts.AccountID, cfg.ID),
		InstanceID:       cfg.InstanceID,
		Engine:           inst.Engine,
		EngineVersion:    inst.EngineVersion,
		AllocatedStorage: inst.AllocatedStorage,
		State:            rdsdriver.SnapshotAvailable,
		CreatedAt:        m.opts.Clock.Now().UTC(),
		Tags:             snapshotTags(&inst, cfg.Tags),
		// Captured so the snapshot is a self-contained restore point that
		// survives the source instance being deleted.
		MasterUsername: inst.MasterUsername,
		DBName:         inst.DBName,
		Port:           inst.Port,
		InstanceClass:  inst.InstanceClass,
		StorageType:    inst.StorageType,
		Iops:           inst.Iops,
		Encrypted:      inst.StorageEncrypted,
		KmsKeyID:       inst.KmsKeyID,
	}

	now := m.opts.Clock.Now()
	m.snapshots.Set(cfg.ID, snap)
	m.snapSettle.Begin(cfg.ID, rdsdriver.SnapshotCreating, now,
		m.opts.SettleDuration(settle.DefaultDBSnapshotSettle))
	// The source instance briefly reports "backing-up" while the snapshot settles,
	// matching real RDS; its logical state stays available.
	m.instSettle.Begin(cfg.InstanceID, rdsdriver.StateBackingUp, now,
		m.opts.SettleDuration(settle.DefaultDBSnapshotSettle))
	m.recordEvent(ctx, evSnapshotCreating, cfg.ID, snap.ARN)
	m.recordEvent(ctx, evSnapshotCreated, cfg.ID, snap.ARN)

	out := snap
	out.State = m.settleSnapshotState(cfg.ID, out.State)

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

		snap.Tags = copyTags(snap.Tags)
		snap.State = m.settleSnapshotState(snap.ID, snap.State)
		out = append(out, snap)
	}

	if len(ids) > 0 && len(out) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "DB snapshot %q not found", ids[0])
	}

	return out, nil
}

// DeleteSnapshot removes an instance snapshot.
func (m *Mock) DeleteSnapshot(ctx context.Context, id string) error {

	m.mu.Lock()
	defer m.mu.Unlock()

	snap, ok := m.snapshots.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "DB snapshot %q not found", id)
	}

	m.snapshots.Delete(id)
	m.snapSettle.Clear(id)
	m.recordEvent(ctx, evSnapshotDeleted, id, snap.ARN)

	return nil
}

// RestoreInstanceFromSnapshot creates a new instance from a snapshot and backs
// it with a real database (when an engine is wired in) so the restored endpoint
// is reachable, not a synthetic host that resolves to nothing.
//
//nolint:gocritic // input matches the driver interface signature.
func (m *Mock) RestoreInstanceFromSnapshot(
	ctx context.Context, input rdsdriver.RestoreInstanceInput,
) (*rdsdriver.Instance, error) {

	if input.NewInstanceID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "DBInstanceIdentifier is required")
	}

	release := m.engineOps.HoldKeys(ctx, instanceOp(input.NewInstanceID))
	defer release()

	inst, cfg, err := m.planInstanceRestore(&input)
	if err != nil {
		return nil, err
	}

	if err := m.createRestored(ctx, inst, cfg); err != nil {
		return nil, err
	}

	release()
	m.emitInstanceMetrics(ctx, inst.ID, inst.Engine, cpuMetricRunning, connectionsRunning)
	m.recordEvent(ctx, evRestoredFromSnapshot, inst.ID, inst.ARN, input.SnapshotID)

	return inst, nil
}

// createRestored provisions the real database of an instance restored from
// another one, if an engine is wired, and stores the instance. The database is
// the instance's OWN (keyed by the new id, so it never aliases the source). The
// caller holds the new instance's engine key.
func (m *Mock) createRestored(ctx context.Context, inst *rdsdriver.Instance, cfg *rdsdriver.InstanceConfig) error {
	if err := dbengine.Provision(ctx, m.opts.DatabaseEngine, inst, cfg); err != nil {
		return err
	}

	m.mu.Lock()
	m.instances.Set(inst.ID, *inst)
	m.rootPasswords[inst.ID] = cfg.MasterUserPassword
	m.engineDBNames[inst.ID] = inst.ID
	m.mu.Unlock()

	return nil
}

// planInstanceRestore builds the instance a snapshot restore creates and the
// engine request that backs it.
func (m *Mock) planInstanceRestore(
	input *rdsdriver.RestoreInstanceInput,
) (*rdsdriver.Instance, *rdsdriver.InstanceConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap, ok := m.snapshots.Get(input.SnapshotID)
	if !ok {
		return nil, nil, cerrors.Newf(cerrors.NotFound, "DB snapshot %q not found", input.SnapshotID)
	}

	if _, ok := m.instances.Get(input.NewInstanceID); ok {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "DB instance %q already exists", input.NewInstanceID)
	}

	defaults := restoreAttrsFromSnapshot(&snap, input)

	password := m.rootPasswords[snap.InstanceID]

	region := m.opts.Region
	inst := &rdsdriver.Instance{
		ID:                         input.NewInstanceID,
		ARN:                        instanceARN(region, m.opts.AccountID, input.NewInstanceID),
		Engine:                     snap.Engine,
		EngineVersion:              snap.EngineVersion,
		InstanceClass:              defaults.instanceClass,
		AllocatedStorage:           snap.AllocatedStorage,
		StorageType:                defaults.storageType,
		Iops:                       defaults.iops,
		StorageEncrypted:           snap.Encrypted,
		KmsKeyID:                   snap.KmsKeyID,
		MasterUsername:             defaults.username,
		DBName:                     defaults.dbName,
		Endpoint:                   endpointFor(input.NewInstanceID, region, "abcd1234"),
		Port:                       defaults.port,
		State:                      rdsdriver.StateAvailable,
		DbiResourceID:              resourceID("db-", input.NewInstanceID),
		BackupRetentionPeriod:      defaultBackupRetention,
		PreferredBackupWindow:      defaultBackupWindow,
		PreferredMaintenanceWindow: defaultMaintenanceWindow,
		CACertificateIdentifier:    defaultCACertIdentifier,
		AutoMinorVersionUpgrade:    input.AutoMinorVersionUpgrade,
		MultiAZ:                    input.MultiAZ,
		PubliclyAccessible:         input.PubliclyAccessible,
		DeletionProtection:         input.DeletionProtection,
		SubnetGroupName:            input.SubnetGroupName,
		DBParameterGroupName:       defaultParameterGroupName(snap.Engine, snap.EngineVersion),
		AvailabilityZone:           defaultAvailabilityZone("", input.MultiAZ, region),
		CreatedAt:                  m.opts.Clock.Now().UTC(),
		Tags:                       copyTags(input.Tags),
	}

	return inst, &rdsdriver.InstanceConfig{
		ID:                 input.NewInstanceID,
		Engine:             snap.Engine,
		MasterUsername:     defaults.username,
		MasterUserPassword: password,
	}, nil
}

// restoreDefaults holds the per-instance attributes a snapshot restore
// resolves: the caller's request override wins, else the snapshot's own
// captured value, else an engine/global default.
type restoreDefaults struct {
	username      string
	dbName        string
	port          int
	instanceClass string
	storageType   string
	iops          int
}

// restoreAttrsFromSnapshot resolves the master login, DBName, port,
// instance class, storage type, and IOPS for an instance being restored from
// snap: what the caller gives, else the snapshot's own captured metadata,
// never the live source instance. This matches real RDS: a snapshot is a
// self-contained point-in-time image, so a restore reflects the source's
// shape AT SNAPSHOT TIME even if the source instance has since been deleted
// or modified, e.g. the RestoreDBInstanceFromDBSnapshot docs default
// DBInstanceClass to "the same DBInstanceClass as the original DB instance"
// and Iops to "the IOPS value ... taken from the backup" when omitted.
// What the snapshot leaves empty takes the engine/global defaults. Fields
// explicitly set on input always win.
func restoreAttrsFromSnapshot(snap *rdsdriver.Snapshot, input *rdsdriver.RestoreInstanceInput) restoreDefaults {
	d := restoreDefaults{
		username:      snap.MasterUsername,
		dbName:        snap.DBName,
		port:          input.Port,
		instanceClass: input.InstanceClass,
		storageType:   input.StorageType,
		iops:          input.Iops,
	}

	d.fillFromSnapshot(snap)
	d.fillDefaults(snap.Engine)

	return d
}

// fillFromSnapshot backfills any still-zero-valued field from the snapshot's
// own captured metadata.
func (d *restoreDefaults) fillFromSnapshot(snap *rdsdriver.Snapshot) {
	if d.port == 0 {
		d.port = snap.Port
	}

	if d.instanceClass == "" {
		d.instanceClass = snap.InstanceClass
	}

	if d.storageType == "" {
		d.storageType = snap.StorageType
	}

	if d.iops == 0 {
		d.iops = snap.Iops
	}
}

// fillDefaults backfills any still-zero-valued field with the emulator's
// engine/global defaults, the last resort after the snapshot's own values.
func (d *restoreDefaults) fillDefaults(engine string) {
	if d.port == 0 {
		d.port = defaultPortFor(engine)
	}

	if d.instanceClass == "" {
		d.instanceClass = defaultInstanceClass
	}

	if d.storageType == "" {
		d.storageType = defaultStorageType
	}
}

// CreateClusterSnapshot snapshots a cluster.
//
//nolint:gocritic // cfg matches the driver interface signature.
func (m *Mock) CreateClusterSnapshot(
	ctx context.Context, cfg rdsdriver.ClusterSnapshotConfig,
) (*rdsdriver.ClusterSnapshot, error) {

	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "DBClusterSnapshotIdentifier is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cluster, ok := m.clusters.Get(cfg.ClusterID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "DB cluster %q not found", cfg.ClusterID)
	}

	if _, ok := m.clusterSnapshots.Get(cfg.ID); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "DB cluster snapshot %q already exists", cfg.ID)
	}

	snap := rdsdriver.ClusterSnapshot{
		ID:            cfg.ID,
		ARN:           clusterSnapshotARN(arnRegion(cluster.ARN, m.opts.Region), m.opts.AccountID, cfg.ID),
		ClusterID:     cfg.ClusterID,
		Engine:        cluster.Engine,
		EngineVersion: cluster.EngineVersion,
		State:         rdsdriver.SnapshotAvailable,
		CreatedAt:     m.opts.Clock.Now().UTC(),
		Tags:          copyTags(cfg.Tags),
		// Captured so the snapshot is a self-contained restore point: without
		// it, RestoreClusterFromSnapshot would leave the restored cluster with
		// the Go zero value instead of the source's actual shape.
		AllocatedStorage: cluster.AllocatedStorage,
		EngineMode:       cluster.EngineMode,
		Encrypted:        cluster.StorageEncrypted,
		KmsKeyID:         cluster.KmsKeyID,
	}

	m.clusterSnapshots.Set(cfg.ID, snap)
	m.recordEvent(ctx, evClusterSnapshotCreate, cfg.ID, snap.ARN)
	m.recordEvent(ctx, evClusterSnapshotCreated, cfg.ID, snap.ARN)

	out := snap

	return &out, nil
}

// DescribeClusterSnapshots returns cluster snapshots filtered by ids and/or cluster.
func (m *Mock) DescribeClusterSnapshots(
	_ context.Context, ids []string, clusterID string,
) ([]rdsdriver.ClusterSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	all := m.clusterSnapshots.All()
	idSet := stringSet(ids)

	out := make([]rdsdriver.ClusterSnapshot, 0, len(all))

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

		snap.Tags = copyTags(snap.Tags)
		out = append(out, snap)
	}

	return out, nil
}

// DeleteClusterSnapshot removes a cluster snapshot.
func (m *Mock) DeleteClusterSnapshot(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.clusterSnapshots.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "DB cluster snapshot %q not found", id)
	}

	return nil
}

// RestoreClusterFromSnapshot creates a new cluster from a cluster snapshot and
// provisions its shared real database (when an engine is wired in) so the
// reported endpoints, and any members added later, reach a real database.
func (m *Mock) RestoreClusterFromSnapshot(
	ctx context.Context, input rdsdriver.RestoreClusterInput,
) (*rdsdriver.Cluster, error) {
	if input.NewClusterID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "DBClusterIdentifier is required")
	}

	release := m.engineOps.HoldKeys(ctx, clusterOp(input.NewClusterID))
	defer release()

	cluster, creds, err := m.planClusterRestore(input)
	if err != nil {
		return nil, err
	}

	return m.createRestoredCluster(ctx, cluster, creds)
}

// createRestoredCluster provisions the shared real database of a cluster made
// from another one, if an engine is wired, and stores the cluster. The database
// is keyed and named by the new cluster id (an Aurora cluster's members share
// ONE database). A no-engine or non-backable family keeps the synthetic
// endpoints untouched. The caller holds the new cluster's engine key.
func (m *Mock) createRestoredCluster(ctx context.Context, cluster *rdsdriver.Cluster, creds clusterCred) (*rdsdriver.Cluster, error) {
	shared := rdsdriver.Instance{ID: cluster.ID, Engine: cluster.Engine}
	cfg := rdsdriver.InstanceConfig{
		ID:                 cluster.ID,
		Engine:             cluster.Engine,
		DBName:             cluster.ID,
		MasterUsername:     creds.user,
		MasterUserPassword: creds.pass,
	}

	if err := dbengine.Provision(ctx, m.opts.DatabaseEngine, &shared, &cfg); err != nil {
		return nil, err
	}

	if shared.Endpoint != "" {
		cluster.Endpoint = shared.Endpoint
		cluster.ReaderEndpoint = shared.Endpoint
		cluster.Port = shared.Port
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.clusters.Set(cluster.ID, *cluster)
	m.clusterCreds[cluster.ID] = creds

	return cluster, nil
}

// planClusterRestore builds the cluster a snapshot restore creates, with the
// master credentials of the source.
func (m *Mock) planClusterRestore(input rdsdriver.RestoreClusterInput) (*rdsdriver.Cluster, clusterCred, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap, ok := m.clusterSnapshots.Get(input.SnapshotID)
	if !ok {
		return nil, clusterCred{}, cerrors.Newf(cerrors.NotFound, "DB cluster snapshot %q not found", input.SnapshotID)
	}

	if _, ok := m.clusters.Get(input.NewClusterID); ok {
		return nil, clusterCred{}, cerrors.Newf(cerrors.AlreadyExists, "DB cluster %q already exists", input.NewClusterID)
	}

	// Inherit the source cluster's master credentials so the restored shared
	// database is reachable and future members provision consistently.
	creds := m.clusterCreds[snap.ClusterID]

	region := m.opts.Region

	return &rdsdriver.Cluster{
		ID:                  input.NewClusterID,
		ARN:                 clusterARN(region, m.opts.AccountID, input.NewClusterID),
		Engine:              snap.Engine,
		EngineVersion:       snap.EngineVersion,
		MasterUsername:      creds.user,
		Endpoint:            endpointFor(input.NewClusterID, region, "cluster"),
		ReaderEndpoint:      endpointFor(input.NewClusterID, region, "cluster-ro"),
		Port:                defaultPortFor(snap.Engine),
		State:               rdsdriver.StateAvailable,
		AllocatedStorage:    snap.AllocatedStorage,
		EngineMode:          snap.EngineMode,
		StorageEncrypted:    snap.Encrypted,
		KmsKeyID:            snap.KmsKeyID,
		DBClusterResourceID: resourceID("cluster-", input.NewClusterID),
		AvailabilityZones:   availabilityZones(region),
		CreatedAt:           m.opts.Clock.Now().UTC(),
		Tags:                copyTags(input.Tags),
	}, creds, nil
}

// removeString returns a NEW slice with target removed. It never mutates the
// input's backing array, so a slice previously handed out by a Describe call
// is never corrupted by a later membership change.
func removeString(slice []string, target string) []string {
	out := make([]string, 0, len(slice))

	for _, v := range slice {
		if v != target {
			out = append(out, v)
		}
	}

	return out
}

// renameString returns a NEW slice with every occurrence of oldVal replaced by
// newVal, never mutating the input's backing array.
func renameString(slice []string, oldVal, newVal string) []string {
	out := make([]string, len(slice))

	for i, v := range slice {
		if v == oldVal {
			out[i] = newVal
		} else {
			out[i] = v
		}
	}

	return out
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

var (
	_ rdsdriver.FinalSnapshotInstances = (*Mock)(nil)
	_ rdsdriver.FinalSnapshotClusters  = (*Mock)(nil)
)

const (
	reasonParameterCombination = "InvalidParameterCombination"
	msgFinalSnapshotID         = "FinalDBSnapshotIdentifier is required unless SkipFinalSnapshot is true"
)

func errProtectedInstance() error {
	return cerrors.NewReason(cerrors.InvalidArgument, reasonParameterCombination,
		"Cannot delete protected DB Instance, please disable deletion protection and try again.")
}

func errProtectedCluster() error {
	return cerrors.NewReason(cerrors.InvalidArgument, reasonParameterCombination,
		"Cannot delete protected DB Cluster, please disable deletion protection and try again.")
}

// DeleteInstanceWithSnapshot takes the final snapshot of a standalone instance
// and deletes it. A cluster member has none: DeleteClusterWithSnapshot takes
// the snapshot of the cluster.
func (m *Mock) DeleteInstanceWithSnapshot(ctx context.Context, id string, final rdsdriver.FinalSnapshot) error {
	inst, ok := m.instances.Get(id)

	switch {
	case !ok:
		return cerrors.Newf(cerrors.NotFound, "DB instance %q not found", id)
	case inst.DeletionProtection:
		return errProtectedInstance()
	case inst.ClusterID != "" || final.Skip:
		return m.DeleteInstance(ctx, id)
	case final.ID == "":
		return cerrors.NewReason(cerrors.InvalidArgument, reasonParameterCombination, msgFinalSnapshotID)
	}

	if _, err := m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: final.ID, InstanceID: id}); err != nil {
		return err
	}

	// Live read replicas or a change since the check can still refuse the
	// delete. The snapshot goes with it, as RDS checks before it takes one.
	if err := m.DeleteInstance(ctx, id); err != nil {
		_ = m.DeleteSnapshot(ctx, final.ID)

		return err
	}

	return nil
}

// DeleteClusterWithSnapshot takes the final snapshot of a cluster and deletes
// it.
func (m *Mock) DeleteClusterWithSnapshot(ctx context.Context, id string, final rdsdriver.FinalSnapshot) error {
	cluster, ok := m.clusters.Get(id)

	switch {
	case !ok:
		return cerrors.Newf(cerrors.NotFound, "DB cluster %q not found", id)
	case cluster.DeletionProtection:
		return errProtectedCluster()
	case final.Skip:
		return m.DeleteCluster(ctx, id)
	case final.ID == "":
		return cerrors.NewReason(cerrors.InvalidArgument, reasonParameterCombination, msgFinalSnapshotID)
	}

	if _, err := m.CreateClusterSnapshot(ctx, rdsdriver.ClusterSnapshotConfig{ID: final.ID, ClusterID: id}); err != nil {
		return err
	}

	if err := m.DeleteCluster(ctx, id); err != nil {
		_ = m.DeleteClusterSnapshot(ctx, final.ID)

		return err
	}

	return nil
}
