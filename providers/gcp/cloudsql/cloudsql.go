// Package cloudsql provides an in-memory mock of GCP Cloud SQL. It
// implements relationaldb/driver.RelationalDB so the same backend serves both
// the typed Go API and the SDK-compat HTTP layer.
//
// Cloud SQL has no Aurora-style cluster concept: the cluster methods on the
// driver interface return InvalidArgument. Instances and snapshots (a.k.a.
// "backup runs" in Cloud SQL terminology) are fully supported, as is
// restore-from-backup.
package cloudsql

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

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
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	defaultPortMySQL     = 3306
	defaultPortPostgres  = 5432
	defaultPortSQLServer = 1433
	defaultStorage       = 10
	defaultStorageType   = "PD_SSD"
	defaultTier          = "db-f1-micro"
	defaultRegion        = "us-central1"
	cpuMetricRunning     = 0.25 // GCP reports CPU as a fraction between 0.0 and 1.0.
	cpuMetricStopped     = 0.0
	connRunning          = 5.0
	// syntheticPrivateIP is the ipAddresses[].ipAddress reported when no real
	// database engine backs the instance, preserving the historical behavior of
	// always surfacing an IP. When an engine is wired in, dbengine.Provision
	// overrides Endpoint with the real reachable host.
	syntheticPrivateIP = "10.0.0.1"
)

var _ rdsdriver.RelationalDB = (*Mock)(nil)

var _ rdsdriver.BackupRestorer = (*Mock)(nil)

var _ rdsdriver.InstanceBackups = (*Mock)(nil)

var _ rdsdriver.ReplicaReplication = (*Mock)(nil)

// Mock is the in-memory GCP Cloud SQL implementation.
type Mock struct {
	mu sync.RWMutex

	// engineOps holds an instance name while its real database is created,
	// changed or removed, so no engine call runs under mu. The key is the name
	// alone: projects share one engine, and a create must not pick a database
	// name while another project is still provisioning or dropping it.
	engineOps idempotency.Keys

	// instances and snapshots are keyed "project/id": both ids are unique
	// inside one project only.
	instances *memstore.Store[rdsdriver.Instance]
	snapshots *memstore.Store[rdsdriver.Snapshot]

	// child resources keyed "project/instance/name" (sslCerts keyed
	// "project/instance/sha1", users as described on userKey)
	databases *memstore.Store[rdsdriver.Database]
	users     *memstore.Store[rdsdriver.User]
	sslCerts  *memstore.Store[rdsdriver.SslCert]

	// backupSeq gives auto-generated backup-run IDs a deterministic,
	// collision-free suffix (guarded by mu).
	backupSeq int64

	// instSettle overlays a transient PENDING_CREATE / MAINTENANCE window over an
	// instance's stored RUNNABLE state so create/modify/restart report the real
	// GCP intermediate state before settling. It is a no-op unless
	// config.Options.AsyncSettle is set (SettleDuration returns 0 → inactive
	// window → the historical synchronous behavior). The Set carries its own lock.
	instSettle *settle.Set

	// rootPasswords remembers each instance's master password (guarded by mu,
	// keyed "project/id") so
	// a clone can re-provision its own database against a configured
	// DatabaseEngine. The emulator enforces no auth, so this is local state, not
	// a secret store; it is never logged.
	rootPasswords map[string]string

	// leftovers maps an instance name whose database the engine failed to drop
	// to the key of the deleted instance, so another project does not get that
	// database (guarded by mu). It is not saved: a restored state starts with
	// an empty engine.
	leftovers map[string]string

	opts       *config.Options
	monitoring mondriver.Monitoring
}

// New creates a new Cloud SQL mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		instances:     memstore.New[rdsdriver.Instance](),
		snapshots:     memstore.New[rdsdriver.Snapshot](),
		databases:     memstore.New[rdsdriver.Database](),
		users:         memstore.New[rdsdriver.User](),
		sslCerts:      memstore.New[rdsdriver.SslCert](),
		rootPasswords: map[string]string{},
		leftovers:     map[string]string{},
		instSettle:    settle.NewSet(),
		opts:          opts,
	}
}

// project returns the project the request addressed, or the configured
// default project when nothing was stamped.
func (m *Mock) project(ctx context.Context) string {
	return scope.ProjectOr(ctx, m.opts.ProjectID)
}

// defaultRegion is the region of an instance created without one: the region the
// emulator was configured with, or Cloud SQL's own default when it was left at
// config.DefaultRegion, which is an AWS region name.
func (m *Mock) defaultRegion() string {
	if m.opts.Region == "" || m.opts.Region == config.DefaultRegion {
		return defaultRegion
	}

	return m.opts.Region
}

// key builds the store key of an instance or backup run in the project ctx
// addresses.
func (m *Mock) key(ctx context.Context, id string) string {
	return scope.Key(m.project(ctx), id)
}

// valuesWithPrefix returns the values whose key starts with prefix, in key order.
func valuesWithPrefix[T any](store *memstore.Store[T], prefix string) []T {
	found := store.Filter(func(key string, _ T) bool { return strings.HasPrefix(key, prefix) })

	keys := make([]string, 0, len(found))
	for key := range found {
		keys = append(keys, key)
	}

	slices.Sort(keys)

	out := make([]T, 0, len(found))
	for _, key := range keys {
		out = append(out, found[key])
	}

	return out
}

const (
	// maxDatabaseNameLen is PostgreSQL's NAMEDATALEN - 1 identifier limit
	// (strictly below MySQL's 64-byte limit as well).
	maxDatabaseNameLen = 63
	projectHashLen     = 8
)

// qualifiedDatabase names the physical database of an instance whose plain name
// another project already uses on the shared DatabaseEngine. It appends a short
// hash of the project (and id when truncated) so the name stays within
// PostgreSQL's 63-byte identifier limit.
func qualifiedDatabase(project, id string) string {
	sum := sha256.Sum256([]byte(project + "/" + id))
	prefixLen := maxDatabaseNameLen - 1 - projectHashLen

	if len(id) > prefixLen {
		id = id[:prefixLen]
	}

	return id + "_" + hex.EncodeToString(sum[:projectHashLen/2])
}

// assignDatabaseLocked gives inst a physical database of its own when an engine
// is configured and another project has an instance of the same name, or left a
// database of that name behind: the engine tells instances apart by name only.
// The caller holds the lock.
func (m *Mock) assignDatabaseLocked(ctx context.Context, inst *rdsdriver.Instance) {
	if m.opts.DatabaseEngine == nil {
		return
	}

	own := m.key(ctx, inst.ID)

	taken := m.instances.Any(func(key string, other rdsdriver.Instance) bool {
		return other.ID == inst.ID && key != own
	})
	if left, ok := m.leftovers[inst.ID]; taken || (ok && left != own) {
		inst.DBName = qualifiedDatabase(m.project(ctx), inst.ID)
	}
}

// engineID returns the id inst's database is known by on the DatabaseEngine.
func (m *Mock) engineID(ctx context.Context, inst *rdsdriver.Instance) string {
	if inst.DBName == qualifiedDatabase(m.project(ctx), inst.ID) {
		return inst.DBName
	}

	return inst.ID
}

// settleState overlays the instance's settle window (if any) onto its stored
// terminal state: the transient state while the window is active and unelapsed,
// otherwise final. Absent window → final.
func (m *Mock) settleState(key, final string) string {
	return m.instSettle.State(key, m.opts.Clock.Now(), final)
}

// SetMonitoring wires a Cloud Monitoring backend for auto-metric emission.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// Cloud SQL emits utilization-style metrics on the
// cloudsql.googleapis.com namespace. The metric type strings come straight
// from the GCP metric explorer.
func (m *Mock) emitInstanceMetrics(ctx context.Context, instanceID string, cpuFrac, connections float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	dims := map[string]string{"database_id": m.project(ctx) + ":" + instanceID}

	data := []mondriver.MetricDatum{
		{Namespace: "cloudsql.googleapis.com", MetricName: "database/cpu/utilization",
			Value: cpuFrac, Unit: "1", Dimensions: dims, Timestamp: now},
		{Namespace: "cloudsql.googleapis.com", MetricName: "database/network/connections",
			Value: connections, Unit: "1", Dimensions: dims, Timestamp: now},
		{Namespace: "cloudsql.googleapis.com", MetricName: "database/memory/utilization",
			Value: 0.4, Unit: "1", Dimensions: dims, Timestamp: now},
		{Namespace: "cloudsql.googleapis.com", MetricName: "database/disk/read_ops_count",
			Value: 10, Unit: "1", Dimensions: dims, Timestamp: now},
		{Namespace: "cloudsql.googleapis.com", MetricName: "database/disk/write_ops_count",
			Value: 5, Unit: "1", Dimensions: dims, Timestamp: now},
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

func defaultPortFor(engine string) int {
	switch {
	case dbengine.IsPostgresFamily(engine):
		return defaultPortPostgres
	case strings.HasPrefix(strings.ToUpper(engine), "SQLSERVER"):
		return defaultPortSQLServer
	default:
		return defaultPortMySQL
	}
}

func instanceConnectionName(project, region, id string) string {
	return fmt.Sprintf("%s:%s:%s", project, region, id)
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

func cloneStrings(s []string) []string {
	if len(s) == 0 {
		return nil
	}

	return append([]string(nil), s...)
}

// cloneInstance / cloneSnapshot deep-copy the slice/map fields so a returned
// value never aliases the memstore: a caller mutating its result (or a
// concurrent reader) can't corrupt the store or trigger a concurrent-map
// read/write panic. Callers own the returned copy.
//
//nolint:gocritic // value copy is intentional: the result must not alias the store.
func cloneInstance(inst rdsdriver.Instance) rdsdriver.Instance {
	inst.Tags = copyTags(inst.Tags)
	inst.VPCSecurityGroups = cloneStrings(inst.VPCSecurityGroups)
	inst.ReadReplicaTargets = cloneStrings(inst.ReadReplicaTargets)
	inst.ServerCaCert = serverCaCertFor(&inst)

	return inst
}

//nolint:gocritic // value copy is intentional: the result must not alias the store.
func cloneSnapshot(s rdsdriver.Snapshot) rdsdriver.Snapshot {
	s.Tags = copyTags(s.Tags)

	return s
}

// CreateInstance creates a new Cloud SQL instance. The in-memory row is reserved
// under the provider lock, then the (potentially slow, cold-start) engine
// provisioning runs WITHOUT the lock so concurrent reads are never blocked, and
// only the resulting reachable host:port is written back under the lock.
//
//cloudemu:operation sqladmin
//nolint:gocritic // cfg matches the driver signature.
func (m *Mock) CreateInstance(ctx context.Context, cfg rdsdriver.InstanceConfig) (*rdsdriver.Instance, error) {
	if cfg.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "instance name is required")
	}

	if cfg.Engine == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "databaseVersion is required")
	}

	cfg.Engine = normalizeDatabaseVersion(cfg.Engine)

	if err := validateInstanceConfig(m.project(ctx), &cfg); err != nil {
		return nil, err
	}

	// A replica also holds its primary, which cannot be deleted meanwhile.
	keys := []string{cfg.ID}
	if cfg.MasterInstanceName != "" {
		keys = append(keys, cfg.MasterInstanceName)
	}

	release := m.engineOps.HoldKeys(ctx, keys...)
	defer release()

	inst, err := m.reserveInstance(ctx, cfg)
	if err != nil {
		return nil, err
	}

	engineCfg := cfg
	engineCfg.ID, engineCfg.DBName = m.engineID(ctx, &inst), inst.DBName

	if err := dbengine.Provision(ctx, m.opts.DatabaseEngine, &inst, &engineCfg); err != nil {
		m.rollbackReserved(ctx, &inst)
		return nil, err
	}

	key := m.key(ctx, cfg.ID)
	out := m.finalizeInstance(key, inst)

	// Under AsyncSettle a fresh instance reports PENDING_CREATE until the window
	// elapses, matching real Cloud SQL (instances.insert → PENDING_CREATE →
	// RUNNABLE). With the default (AsyncSettle off) SettleDuration is 0 → the
	// window is inactive → the returned/observed state stays RUNNABLE immediately.
	m.instSettle.Begin(key, rdsdriver.StateCreating, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultCloudSQLSettle))

	out.State = m.settleState(key, out.State)

	release()
	m.emitInstanceMetrics(ctx, cfg.ID, cpuMetricRunning, connRunning)

	return &out, nil
}

// reserveInstance builds the instance with its synthetic IP, links any replica
// relationship, and stores it under the lock, returning a copy for provisioning.
//
//nolint:gocritic // cfg matches the driver signature.
func (m *Mock) reserveInstance(ctx context.Context, cfg rdsdriver.InstanceConfig) (rdsdriver.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.key(ctx, cfg.ID)

	if _, ok := m.instances.Get(key); ok {
		return rdsdriver.Instance{}, cerrors.Newf(cerrors.AlreadyExists, "Cloud SQL instance %q already exists", cfg.ID)
	}

	inst := m.newInstance(ctx, cfg)
	m.assignDatabaseLocked(ctx, &inst)

	if cfg.MasterInstanceName != "" {
		if err := m.linkReplica(ctx, &inst, cfg.MasterInstanceName); err != nil {
			return rdsdriver.Instance{}, err
		}
	}

	m.instances.Set(key, inst)
	m.rootPasswords[key] = cfg.MasterUserPassword

	return inst, nil
}

// newInstance builds the instance record with defaulted fields and the synthetic
// IP. The caller holds the lock.
//
//nolint:gocritic // cfg matches the driver signature.
func (m *Mock) newInstance(ctx context.Context, cfg rdsdriver.InstanceConfig) rdsdriver.Instance {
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

	tier := cfg.InstanceClass
	if tier == "" {
		tier = defaultTier
	}

	region := cfg.AvailabilityZone
	if region == "" {
		region = m.defaultRegion()
	}

	// storageAutoResize defaults to true on a real Cloud SQL instance; an omitted
	// (nil) request field resolves to that default so a Get always reports it.
	autoResize := true
	if cfg.GCPStorageAutoResize != nil {
		autoResize = *cfg.GCPStorageAutoResize
	}

	return rdsdriver.Instance{
		ID:               cfg.ID,
		ARN:              idgen.GCPID(m.project(ctx), "instances", cfg.ID),
		Engine:           cfg.Engine,
		EngineVersion:    cfg.EngineVersion,
		InstanceClass:    tier,
		AllocatedStorage: storage,
		StorageType:      storageType,
		MasterUsername:   cfg.MasterUsername,
		DBName:           cfg.DBName,
		// ConnectionName carries the "project:region:id" identifier; Endpoint
		// carries the reachable host reported as the PRIMARY ipAddress. Without a
		// real engine this is a synthetic IP; dbengine.Provision overrides it with
		// the real host:port when one is wired in.
		ConnectionName:       instanceConnectionName(m.project(ctx), region, cfg.ID),
		Endpoint:             syntheticPrivateIP,
		Port:                 port,
		State:                rdsdriver.StateAvailable,
		MultiAZ:              cfg.MultiAZ,
		DeletionProtection:   cfg.DeletionProtection,
		PubliclyAccessible:   cfg.PubliclyAccessible,
		VPCSecurityGroups:    append([]string(nil), cfg.VPCSecurityGroups...),
		SubnetGroupName:      cfg.SubnetGroupName,
		AvailabilityZone:     region,
		CreatedAt:            m.opts.Clock.Now().UTC(),
		Tags:                 copyTags(cfg.Tags),
		GCPDatabaseFlags:     cfg.GCPDatabaseFlags,
		GCPBackupConfig:      cfg.GCPBackupConfig,
		GCPIPConfig:          cfg.GCPIPConfig,
		GCPSettingsExtra:     cfg.GCPSettingsExtra,
		GCPStorageAutoResize: autoResize,
		GCPSettingsVersion:   initialSettingsVersion,
	}
}

// finalizeInstance writes the engine's reachable host:port back onto the reserved
// row under the lock and returns the finalized instance copy.
//
//nolint:gocritic // inst is finalized and returned by value on purpose.
func (m *Mock) finalizeInstance(key string, inst rdsdriver.Instance) rdsdriver.Instance {
	m.mu.Lock()
	defer m.mu.Unlock()

	if stored, ok := m.instances.Get(key); ok {
		stored.Endpoint = inst.Endpoint
		stored.Port = inst.Port
		m.instances.Set(key, stored)
		inst = stored
	}

	return cloneInstance(inst)
}

// rollbackReserved undoes reserveInstance when provisioning fails: it removes the
// reserved row, its remembered password, and any replica links it created.
func (m *Mock) rollbackReserved(ctx context.Context, inst *rdsdriver.Instance) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.key(ctx, inst.ID)
	m.instances.Delete(key)
	delete(m.rootPasswords, key)
	m.unlinkReplicas(ctx, inst)
}

// linkReplica marks inst as a read replica of masterName and records it on the
// master's replica list. A replica runs the databaseVersion of its primary. The
// caller holds the write lock.
func (m *Mock) linkReplica(ctx context.Context, inst *rdsdriver.Instance, masterName string) error {
	masterKey := m.key(ctx, masterName)

	master, ok := m.instances.Get(masterKey)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "master instance %q not found", masterName)
	}

	if inst.Engine != master.Engine {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid request: Invalid value for databaseVersion: %q. A read replica must have the databaseVersion of its primary instance %q (%s).",
			inst.Engine, masterName, master.Engine)
	}

	inst.ReadReplicaSource = masterName
	master.ReadReplicaTargets = append(append([]string(nil), master.ReadReplicaTargets...), inst.ID)
	m.instances.Set(masterKey, master)

	return nil
}

// DescribeInstances returns the instances of the project ctx addresses: all of
// them if ids is empty, else only matching ones. scope.AllProjects lists
// every project.
func (m *Mock) DescribeInstances(ctx context.Context, ids []string) ([]rdsdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(ids) == 0 {
		all := m.instances.All()
		out := make([]rdsdriver.Instance, 0, len(all))

		every, want := scope.IsAllProjects(ctx), m.project(ctx)

		//nolint:gocritic // map values are large structs; copy is unavoidable when materializing the result slice.
		for key, v := range all {
			if p, _, _ := scope.Split(key); !every && p != want {
				continue
			}

			c := cloneInstance(v)
			c.State = m.settleState(key, c.State)
			out = append(out, c)
		}

		return out, nil
	}

	out := make([]rdsdriver.Instance, 0, len(ids))

	for _, id := range ids {
		key := m.key(ctx, id)

		inst, ok := m.instances.Get(key)
		if !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
		}

		c := cloneInstance(inst)
		c.State = m.settleState(key, c.State)
		out = append(out, c)
	}

	return out, nil
}

// ModifyInstance applies the supplied changes.
//
//cloudemu:operation sqladmin
//nolint:gocritic // input matches the driver interface signature.
func (m *Mock) ModifyInstance(
	ctx context.Context, id string, input rdsdriver.ModifyInstanceInput,
) (*rdsdriver.Instance, error) {
	key := m.key(ctx, id)

	release := m.engineOps.HoldKeys(ctx, id)
	defer release()

	if err := m.rotateRootPassword(ctx, id, &input); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	if err := m.checkModifyLocked(ctx, &inst, &input); err != nil {
		return nil, err
	}

	if input.InstanceClass != "" {
		inst.InstanceClass = input.InstanceClass
	}

	if input.AllocatedStorage > 0 {
		inst.AllocatedStorage = input.AllocatedStorage
	}

	if input.StorageType != "" {
		inst.StorageType = input.StorageType
	}

	if input.DeletionProtection != nil {
		inst.DeletionProtection = *input.DeletionProtection
	}

	if input.EngineVersion != "" {
		// Cloud SQL's databaseVersion is stored in Engine (that is the field
		// toSQLInstance renders as databaseVersion), so a patched databaseVersion
		// must land there to be visible on the next Get.
		inst.Engine = input.EngineVersion
	}

	if input.MultiAZ != nil {
		inst.MultiAZ = *input.MultiAZ
	}

	applyGCPSettings(&inst, &input)

	if input.Tags != nil {
		inst.Tags = copyTags(input.Tags)
	}

	inst.GCPSettingsVersion = max(inst.GCPSettingsVersion, initialSettingsVersion) + 1

	m.instances.Set(key, inst)

	// checkModifyLocked accepted the activationPolicy, so the transition cannot
	// fail here.
	if err := m.applyActivationLocked(ctx, id, input.GCPActivationPolicy); err != nil {
		return nil, err
	}

	inst, _ = m.instances.Get(key)

	// Under AsyncSettle a patched instance briefly reports MAINTENANCE (via the
	// StateModifying → MAINTENANCE wire mapping) before settling back to RUNNABLE.
	// Default off → SettleDuration 0 → inactive window → RUNNABLE immediately.
	m.instSettle.Begin(key, rdsdriver.StateModifying, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultCloudSQLSettle))

	out := cloneInstance(inst)
	out.State = m.settleState(key, out.State)

	return &out, nil
}

// rotateRootPassword sets a new root password on the real database backing the
// instance, if any, so the new credential authenticates, once the whole patch
// is known to be valid. A patch without a password is a no-op. The caller holds
// the instance's engine key and not mu: the engine can take seconds.
func (m *Mock) rotateRootPassword(ctx context.Context, id string, input *rdsdriver.ModifyInstanceInput) error {
	if input.MasterUserPassword == "" {
		return nil
	}

	inst, err := m.checkModify(ctx, id, input)
	if err != nil {
		return err
	}

	backing := *inst
	backing.ID = m.engineID(ctx, inst)

	if err := dbengine.RotatePassword(ctx, m.opts.DatabaseEngine, &backing, input.MasterUserPassword); err != nil {
		return err
	}

	key := m.key(ctx, id)

	m.mu.Lock()
	defer m.mu.Unlock()

	if cur, ok := m.instances.Get(key); ok {
		cur.Endpoint, cur.Port = backing.Endpoint, backing.Port
		m.instances.Set(key, cur)
	}

	m.rootPasswords[key] = input.MasterUserPassword

	return nil
}

// checkModify returns the instance input may be applied to.
func (m *Mock) checkModify(ctx context.Context, id string, input *rdsdriver.ModifyInstanceInput) (*rdsdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, ok := m.instances.Get(m.key(ctx, id))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	return &inst, m.checkModifyLocked(ctx, &inst, input)
}

// applyGCPSettings merges the Cloud SQL settings sub-object blobs from a Patch
// onto the instance; an empty blob means "no change" (patch merges).
func applyGCPSettings(inst *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput) {
	if input.GCPDatabaseFlags != "" {
		inst.GCPDatabaseFlags = input.GCPDatabaseFlags
	}

	if input.GCPBackupConfig != "" {
		inst.GCPBackupConfig = input.GCPBackupConfig
	}

	if input.GCPIPConfig != "" {
		inst.GCPIPConfig = input.GCPIPConfig
	}

	if input.GCPSettingsExtra != "" {
		if input.GCPSettingsExtraMerge {
			inst.GCPSettingsExtra = mergeSettingsExtra(inst.GCPSettingsExtra, input.GCPSettingsExtra)
		} else {
			inst.GCPSettingsExtra = input.GCPSettingsExtra
		}
	}

	if input.GCPStorageAutoResize != nil {
		inst.GCPStorageAutoResize = *input.GCPStorageAutoResize
	}
}

// mergeSettingsExtra overlays the incoming Cloud SQL settings extra-blob onto the
// stored one so a PATCH naming one unmodeled sub-field leaves the siblings it
// omits intact (incoming keys win per-key). Both blobs are already stripped of
// modeled and server-managed keys by the wire layer, so no such key is
// reintroduced. The result is serialized with sorted keys (json.Marshal of a
// map) for determinism; a missing stored blob or a malformed blob falls back to
// the incoming value.
func mergeSettingsExtra(stored, incoming string) string {
	if stored == "" {
		return incoming
	}

	var base, patch map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stored), &base); err != nil {
		return incoming
	}

	if err := json.Unmarshal([]byte(incoming), &patch); err != nil {
		return incoming
	}

	for k, v := range patch {
		base[k] = v
	}

	out, err := json.Marshal(base)
	if err != nil {
		return incoming
	}

	return string(out)
}

// DeleteInstance removes an instance, unlinks it from any replica relationship,
// and cascades to its children.
//
//cloudemu:operation sqladmin
func (m *Mock) DeleteInstance(ctx context.Context, id string) error {
	key := m.key(ctx, id)

	release := m.engineOps.HoldKeys(ctx, id)
	defer release()

	inst, err := m.checkDelete(ctx, id)
	if err != nil {
		return err
	}

	m.mu.Lock()

	// The instance may have been changed since the check.
	if cur, ok := m.instances.Get(key); ok {
		inst = &cur
	}

	m.instances.Delete(key)
	delete(m.rootPasswords, key)
	m.instSettle.Clear(key)
	m.unlinkReplicas(ctx, inst)
	m.deleteChildren(key)
	m.mu.Unlock()

	// Tear down the real database backing the instance, if any.
	backing := *inst
	backing.ID = m.engineID(ctx, inst)
	m.releaseDatabase(ctx, key, &backing)

	return nil
}

// releaseDatabase drops the database of the deleted instance stored under key.
// A database under the bare instance name that the engine fails to drop is
// remembered, so another project does not open it.
func (m *Mock) releaseDatabase(ctx context.Context, key string, backing *rdsdriver.Instance) {
	_, name, _ := scope.Split(key)
	dropped := true

	dbengine.Release(ctx, m.opts.DatabaseEngine, backing, func(id string, err error) {
		dropped = false

		m.opts.EngineTeardownFailed(id, err)
	})

	if backing.ID != name {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if dropped {
		delete(m.leftovers, name)
	} else {
		m.leftovers[name] = key
	}
}

// checkDelete returns the instance called id, or why it cannot be deleted.
func (m *Mock) checkDelete(ctx context.Context, id string) (*rdsdriver.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := m.key(ctx, id)

	inst, ok := m.instances.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	// Deletion protection blocks the delete until the guard is cleared, matching
	// real Cloud SQL (settings.deletionProtectionEnabled).
	if inst.DeletionProtection {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q has deletion protection enabled", id)
	}

	// A primary with live read replicas cannot be deleted; real Cloud SQL rejects
	// the delete until every replica is promoted or removed first, rather than
	// silently orphaning them.
	if reps := m.liveReplicas(ctx, &inst); len(reps) > 0 {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q cannot be deleted because it has read replicas %v; delete or promote them first", id, reps)
	}

	return &inst, nil
}

// unlinkReplicas keeps the replica graph consistent when inst is removed: a
// deleted replica is dropped from its master's target list, and a deleted
// master's replicas have their source pointer cleared, so no surviving
// instance advertises a link to one that no longer exists. The caller holds the
// write lock.
func (m *Mock) unlinkReplicas(ctx context.Context, inst *rdsdriver.Instance) {
	if inst.ReadReplicaSource != "" {
		masterKey := m.key(ctx, inst.ReadReplicaSource)
		if master, ok := m.instances.Get(masterKey); ok {
			master.ReadReplicaTargets = removeStr(master.ReadReplicaTargets, inst.ID)
			m.instances.Set(masterKey, master)
		}
	}

	for _, replicaID := range inst.ReadReplicaTargets {
		replicaKey := m.key(ctx, replicaID)
		if replica, ok := m.instances.Get(replicaKey); ok {
			replica.ReadReplicaSource = ""
			m.instances.Set(replicaKey, replica)
		}
	}
}

// deleteChildren removes the databases, users and SSL certs belonging to
// the instance stored at instanceKey. The caller already holds the write lock.
func (m *Mock) deleteChildren(instanceKey string) {
	prefix := childKey(instanceKey, "")

	for key := range m.databases.All() {
		if strings.HasPrefix(key, prefix) {
			m.databases.Delete(key)
		}
	}

	for key := range m.users.All() {
		if strings.HasPrefix(key, prefix) {
			m.users.Delete(key)
		}
	}

	for key := range m.sslCerts.All() {
		if strings.HasPrefix(key, prefix) {
			m.sslCerts.Delete(key)
		}
	}
}

// StartInstance moves a stopped instance back to runnable. In Cloud SQL this
// corresponds to setting settings.activationPolicy=ALWAYS.
//
//cloudemu:operation sqladmin
func (m *Mock) StartInstance(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.transitionInstanceLocked(ctx, id, rdsdriver.StateStopped, rdsdriver.StateAvailable, cpuMetricRunning, connRunning, "start")
}

// StopInstance moves a runnable instance to stopped. In Cloud SQL this
// corresponds to setting settings.activationPolicy=NEVER. Real Cloud SQL refuses
// to stop an instance that is a read replica, or a primary that still has read
// replicas: the guard and transition run under one lock so a replica cannot be
// attached in the window between the check and the state change.
//
//cloudemu:operation sqladmin
func (m *Mock) StopInstance(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(m.key(ctx, id))
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	if err := m.stopGuardLocked(ctx, &inst); err != nil {
		return err
	}

	return m.transitionInstanceLocked(ctx, id, rdsdriver.StateAvailable, rdsdriver.StateStopped, cpuMetricStopped, 0, "stop")
}

// liveReplicas returns the ids of inst's read replicas that still exist in the
// store. The caller holds the lock. ReadReplicaTargets is kept in sync by
// linkReplica / unlinkReplicas / PromoteReplica, but filtering to rows that are
// still present keeps the guard correct even if a stale id ever lingered.
func (m *Mock) liveReplicas(ctx context.Context, inst *rdsdriver.Instance) []string {
	if len(inst.ReadReplicaTargets) == 0 {
		return nil
	}

	live := make([]string, 0, len(inst.ReadReplicaTargets))

	for _, replicaID := range inst.ReadReplicaTargets {
		if _, ok := m.instances.Get(m.key(ctx, replicaID)); ok {
			live = append(live, replicaID)
		}
	}

	return live
}

// RebootInstance cycles an instance through rebooting. In Cloud SQL this
// corresponds to the :restart endpoint.
//
//cloudemu:operation sqladmin
func (m *Mock) RebootInstance(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.key(ctx, id)

	inst, ok := m.instances.Get(key)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	if inst.State != rdsdriver.StateAvailable {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q is in state %q; restart requires %q", id, inst.State, rdsdriver.StateAvailable)
	}

	m.instances.Set(key, inst)

	// A restart briefly reports MAINTENANCE (StateRebooting → MAINTENANCE) before
	// settling back to RUNNABLE under AsyncSettle; a no-op when settle is off.
	m.instSettle.Begin(key, rdsdriver.StateRebooting, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultDBRebootSettle))

	m.emitInstanceMetrics(ctx, id, cpuMetricRunning, connRunning)

	return nil
}

// transitionInstanceLocked performs a guarded state transition (idempotent when
// the instance is already in the target state). The caller holds the write lock.
func (m *Mock) transitionInstanceLocked(
	ctx context.Context, id, from, to string, cpu, conns float64, verb string,
) error {
	key := m.key(ctx, id)

	inst, ok := m.instances.Get(key)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	if inst.State == to {
		return nil // idempotent
	}

	if inst.State != from {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Cloud SQL instance %q is in state %q; %s requires %q", id, inst.State, verb, from)
	}

	inst.State = to
	m.instances.Set(key, inst)

	// A start/stop transition supersedes any post-create settle window, so the
	// new terminal state (RUNNABLE / SUSPENDED) is observed immediately.
	m.instSettle.Clear(key)

	m.emitInstanceMetrics(ctx, id, cpu, conns)

	return nil
}

// CreateCluster is unsupported on Cloud SQL: it has no Aurora-style cluster.
//
//nolint:gocritic // signature matches the driver interface.
func (*Mock) CreateCluster(_ context.Context, _ rdsdriver.ClusterConfig) (*rdsdriver.Cluster, error) {
	return nil, cerrors.New(cerrors.InvalidArgument,
		"Cloud SQL does not support Aurora-style clusters; use replicas instead")
}

// DescribeClusters returns an empty list: Cloud SQL has no clusters.
func (*Mock) DescribeClusters(_ context.Context, _ []string) ([]rdsdriver.Cluster, error) {
	return []rdsdriver.Cluster{}, nil
}

// ModifyCluster is unsupported on Cloud SQL.
//
//nolint:gocritic // input matches the driver interface signature.
func (*Mock) ModifyCluster(
	_ context.Context, _ string, _ rdsdriver.ModifyInstanceInput,
) (*rdsdriver.Cluster, error) {
	return nil, cerrors.New(cerrors.InvalidArgument, "Cloud SQL does not support clusters")
}

// DeleteCluster is unsupported on Cloud SQL.
func (*Mock) DeleteCluster(_ context.Context, _ string) error {
	return cerrors.New(cerrors.InvalidArgument, "Cloud SQL does not support clusters")
}

// StartCluster is unsupported on Cloud SQL.
func (*Mock) StartCluster(_ context.Context, _ string) error {
	return cerrors.New(cerrors.InvalidArgument, "Cloud SQL does not support clusters")
}

// StopCluster is unsupported on Cloud SQL.
func (*Mock) StopCluster(_ context.Context, _ string) error {
	return cerrors.New(cerrors.InvalidArgument, "Cloud SQL does not support clusters")
}

// CreateSnapshot creates a backup run for an instance. Cloud SQL calls
// these "backup runs"; the portable API exposes them as snapshots.
//
//cloudemu:operation sqladmin
func (m *Mock) CreateSnapshot(ctx context.Context, cfg rdsdriver.SnapshotConfig) (*rdsdriver.Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(m.key(ctx, cfg.InstanceID))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", cfg.InstanceID)
	}

	// Cloud SQL generates the backup-run ID server-side; derive one
	// deterministically from the clock and a monotonic counter when the caller
	// omits it, so tests stay reproducible under a fake clock.
	id := cfg.ID
	if id == "" {
		m.backupSeq++
		id = fmt.Sprintf("%d", m.opts.Clock.Now().UnixNano()+m.backupSeq)
	}

	key := m.key(ctx, id)
	if _, ok := m.snapshots.Get(key); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "backup run %q already exists", id)
	}

	snap := rdsdriver.Snapshot{
		ID:               id,
		ARN:              idgen.GCPID(m.project(ctx), "instances/"+cfg.InstanceID+"/backupRuns", id),
		InstanceID:       cfg.InstanceID,
		Engine:           inst.Engine,
		EngineVersion:    inst.EngineVersion,
		AllocatedStorage: inst.AllocatedStorage,
		State:            rdsdriver.SnapshotAvailable,
		CreatedAt:        m.opts.Clock.Now().UTC(),
		Tags:             copyTags(cfg.Tags),
	}

	m.snapshots.Set(key, snap)

	out := cloneSnapshot(snap)

	return &out, nil
}

// DescribeSnapshots returns the snapshots of the project ctx addresses,
// filtered by ids and/or instance.
func (m *Mock) DescribeSnapshots(
	ctx context.Context, ids []string, instanceID string,
) ([]rdsdriver.Snapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// In key order, not map order, which is random: BackupRuns.list must return a
	// deterministic order like every other Cloud SQL list verb.
	all := valuesWithPrefix(m.snapshots, m.key(ctx, ""))
	idSet := stringSet(ids)

	out := make([]rdsdriver.Snapshot, 0, len(all))

	//nolint:gocritic // materializing the result slice requires copying each value; pointers/indexing would leak store internals.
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

	if len(ids) == 1 && len(out) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "backup run %s not found", ids[0])
	}

	return out, nil
}

// DeleteSnapshot removes a backup run.
func (m *Mock) DeleteSnapshot(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.snapshots.Delete(m.key(ctx, id)) {
		return cerrors.Newf(cerrors.NotFound, "backup run %q not found", id)
	}

	return nil
}

// DeleteBackupRun removes the backup run backupRunID of the instance.
//
//cloudemu:operation sqladmin
func (m *Mock) DeleteBackupRun(ctx context.Context, instanceID, backupRunID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := m.key(ctx, backupRunID)
	if snap, ok := m.snapshots.Get(key); !ok || snap.InstanceID != instanceID {
		return cerrors.Newf(cerrors.NotFound, "backup run %q not found", backupRunID)
	}

	m.snapshots.Delete(key)

	return nil
}

// RestoreInstanceFromSnapshot creates a new instance from a backup run and backs
// it with a real database (when an engine is wired in) so the restored instance's
// reported IP is reachable, not a synthetic host that resolves to nothing.
//
//cloudemu:operation sqladmin
func (m *Mock) RestoreInstanceFromSnapshot(
	ctx context.Context, input rdsdriver.RestoreInstanceInput,
) (*rdsdriver.Instance, error) {
	if input.NewInstanceID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "new instance id is required")
	}

	release := m.engineOps.HoldKeys(ctx, input.NewInstanceID)
	defer release()

	inst, cfg, err := m.planRestore(ctx, &input)
	if err != nil {
		return nil, err
	}

	out, err := m.createFrom(ctx, &inst, &cfg, nil)
	if err != nil {
		return nil, err
	}

	release()
	m.emitInstanceMetrics(ctx, out.ID, cpuMetricRunning, connRunning)

	return out, nil
}

// createFrom provisions the real database of an instance made from another
// one, if an engine is wired, and stores the instance. link, when not nil, runs
// under mu right after. The caller holds the new instance's engine key.
func (m *Mock) createFrom(
	ctx context.Context, inst *rdsdriver.Instance, cfg *rdsdriver.InstanceConfig, link func(),
) (*rdsdriver.Instance, error) {
	if err := dbengine.Provision(ctx, m.opts.DatabaseEngine, inst, cfg); err != nil {
		return nil, err
	}

	key := m.key(ctx, inst.ID)

	m.mu.Lock()
	m.instances.Set(key, *inst)
	m.rootPasswords[key] = cfg.MasterUserPassword

	if link != nil {
		link()
	}

	m.mu.Unlock()

	out := cloneInstance(*inst)

	return &out, nil
}

// planRestore builds the instance a backup restore creates and the engine
// request that backs it.
func (m *Mock) planRestore(
	ctx context.Context, input *rdsdriver.RestoreInstanceInput,
) (rdsdriver.Instance, rdsdriver.InstanceConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	fail := func(err error) (rdsdriver.Instance, rdsdriver.InstanceConfig, error) {
		return rdsdriver.Instance{}, rdsdriver.InstanceConfig{}, err
	}

	snap, ok := m.snapshots.Get(m.key(ctx, input.SnapshotID))
	if !ok {
		return fail(cerrors.Newf(cerrors.NotFound, "backup run %q not found", input.SnapshotID))
	}

	key := m.key(ctx, input.NewInstanceID)
	if _, ok := m.instances.Get(key); ok {
		return fail(cerrors.Newf(cerrors.AlreadyExists, "Cloud SQL instance %q already exists", input.NewInstanceID))
	}

	tier := input.InstanceClass
	if tier == "" {
		tier = defaultTier
	}

	// Inherit the source instance's master login so the restored database is
	// reachable with the same credentials; fall back to engine defaults when the
	// source is gone.
	var username string

	srcKey := m.key(ctx, snap.InstanceID)
	if src, ok := m.instances.Get(srcKey); ok {
		username = src.MasterUsername
	}

	password := m.rootPasswords[srcKey]

	region := m.defaultRegion()

	inst := rdsdriver.Instance{
		ID:                   input.NewInstanceID,
		ARN:                  idgen.GCPID(m.project(ctx), "instances", input.NewInstanceID),
		Engine:               snap.Engine,
		EngineVersion:        snap.EngineVersion,
		InstanceClass:        tier,
		AllocatedStorage:     snap.AllocatedStorage,
		StorageType:          defaultStorageType,
		MasterUsername:       username,
		ConnectionName:       instanceConnectionName(m.project(ctx), region, input.NewInstanceID),
		Endpoint:             syntheticPrivateIP,
		Port:                 defaultPortFor(snap.Engine),
		State:                rdsdriver.StateAvailable,
		AvailabilityZone:     region,
		CreatedAt:            m.opts.Clock.Now().UTC(),
		Tags:                 copyTags(input.Tags),
		GCPStorageAutoResize: true,
	}

	// The restored instance gets its OWN database (keyed by the new id, so it
	// never aliases the source) through the same engine path CreateInstance uses.
	m.assignDatabaseLocked(ctx, &inst)

	return inst, rdsdriver.InstanceConfig{
		ID:                 m.engineID(ctx, &inst),
		Engine:             snap.Engine,
		DBName:             inst.DBName,
		MasterUsername:     username,
		MasterUserPassword: password,
	}, nil
}

// RestoreBackup restores a backup run in place onto an existing instance,
// matching Cloud SQL's restoreBackup semantics: the target instance must
// already exist and its engine/version/storage are overwritten from the
// backup. Unlike RestoreInstanceFromSnapshot it never provisions a new
// instance. backupRunID may be qualified as "project/id" to restore a backup
// run of another project.
//
//cloudemu:operation sqladmin
func (m *Mock) RestoreBackup(
	ctx context.Context, targetInstanceID, backupRunID string,
) (*rdsdriver.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	snapKey := backupRunID
	if _, _, qualified := scope.Split(backupRunID); !qualified {
		snapKey = m.key(ctx, backupRunID)
	}

	snap, ok := m.snapshots.Get(snapKey)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "backup run %q not found", backupRunID)
	}

	key := m.key(ctx, targetInstanceID)

	inst, ok := m.instances.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", targetInstanceID)
	}

	inst.Engine = snap.Engine
	inst.EngineVersion = snap.EngineVersion
	inst.AllocatedStorage = snap.AllocatedStorage
	inst.State = rdsdriver.StateAvailable

	m.instances.Set(key, inst)
	m.emitInstanceMetrics(ctx, targetInstanceID, cpuMetricRunning, connRunning)

	out := cloneInstance(inst)

	return &out, nil
}

// CreateClusterSnapshot is unsupported on Cloud SQL.
func (*Mock) CreateClusterSnapshot(
	_ context.Context, _ rdsdriver.ClusterSnapshotConfig,
) (*rdsdriver.ClusterSnapshot, error) {
	return nil, cerrors.New(cerrors.InvalidArgument, "Cloud SQL does not support cluster snapshots")
}

// DescribeClusterSnapshots returns an empty list: Cloud SQL has no clusters.
func (*Mock) DescribeClusterSnapshots(
	_ context.Context, _ []string, _ string,
) ([]rdsdriver.ClusterSnapshot, error) {
	return []rdsdriver.ClusterSnapshot{}, nil
}

// DeleteClusterSnapshot is unsupported on Cloud SQL.
func (*Mock) DeleteClusterSnapshot(_ context.Context, _ string) error {
	return cerrors.New(cerrors.InvalidArgument, "Cloud SQL does not support cluster snapshots")
}

// RestoreClusterFromSnapshot is unsupported on Cloud SQL.
func (*Mock) RestoreClusterFromSnapshot(
	_ context.Context, _ rdsdriver.RestoreClusterInput,
) (*rdsdriver.Cluster, error) {
	return nil, cerrors.New(cerrors.InvalidArgument, "Cloud SQL does not support clusters")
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
