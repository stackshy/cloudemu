// Package elasticache provides an in-memory mock implementation of AWS ElastiCache.
package elasticache

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	cacheengine "github.com/stackshy/cloudemu/v2/services/cache/cacheengine"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	defaultRedisPort     = 6379
	defaultMemcachedPort = 11211
)

// resolvePort returns the requested port, or the engine default when unset:
// Memcached listens on 11211, Redis/Valkey on 6379.
func resolvePort(engine string, port int) int {
	if port != 0 {
		return port
	}

	if engine == engineMemcached {
		return defaultMemcachedPort
	}

	return defaultRedisPort
}

// clusterEndpoint builds the synthetic host:port a client connects to. Memcached
// exposes a single configuration endpoint whose host carries the ".cfg" segment
// real AWS uses; Redis/Valkey use a plain per-cluster host.
func clusterEndpoint(name, region, engine string, port int) string {
	if engine == engineMemcached {
		return fmt.Sprintf("%s.cfg.%s.cache.amazonaws.com:%d", name, region, port)
	}

	return fmt.Sprintf("%s.%s.cache.amazonaws.com:%d", name, region, port)
}

// Compile-time check that Mock implements driver.Cache.
var _ driver.Cache = (*Mock)(nil)

type cacheItem struct {
	Value     []byte
	ExpiresAt time.Time
	HasTTL    bool
}

// cacheData is one stored cache cluster. It is never edited in place:
// writers go through editCache. items locks itself and is shared by clones.
type cacheData struct {
	info  driver.CacheInfo
	items *memstore.Store[cacheItem] //clonegen:share
}

// Defaults applied when a caller omits them, shared by cache clusters and
// replication groups so the two cannot drift apart.
const (
	defaultEngine   = "redis"
	engineMemcached = "memcached"
	defaultNodeType = "cache.t3.micro"
	statusAvailable = "available"
	// statusCreating and statusModifying are the real ElastiCache transient
	// states a cluster/replication group reports (under AsyncSettle) on create and
	// modify before settling to available.
	statusCreating  = "creating"
	statusModifying = "modifying"
	// statusDeleting is what a cluster or replication group reports from its
	// delete call until it is gone.
	statusDeleting = "deleting"

	defaultRedisVersion     = "7.1"
	defaultMemcachedVersion = "1.6.22"

	// maxMemcachedNodes is the ElastiCache ceiling on Memcached nodes per cluster;
	// Redis/Valkey clusters must have exactly one node.
	maxMemcachedNodes = 40
)

// validateNodeCount enforces the per-engine NumCacheNodes limits real
// ElastiCache applies: Memcached allows 1-40 nodes, while Redis/Valkey clusters
// must have exactly 1 (a larger count is InvalidParameterValue, not silently
// accepted).
func validateNodeCount(engine string, numNodes int) error {
	if numNodes < 1 {
		return errors.New(errors.InvalidArgument, "NumCacheNodes must be at least 1")
	}

	if engine == engineMemcached {
		if numNodes > maxMemcachedNodes {
			return errors.Newf(errors.InvalidArgument,
				"NumCacheNodes must be between 1 and %d for Memcached", maxMemcachedNodes)
		}

		return nil
	}

	if numNodes > 1 {
		return errors.Newf(errors.InvalidArgument,
			"NumCacheNodes must be 1 for engine %q", engine)
	}

	return nil
}

// normalizeNodeCount defaults an unset (zero) node count to 1 and validates it
// against the engine's limits. The wire layer rejects an explicit 0.
func normalizeNodeCount(engine string, requested int) (int, error) {
	n := requested
	if n == 0 {
		n = 1
	}

	if err := validateNodeCount(engine, n); err != nil {
		return 0, err
	}

	return n, nil
}

// requireSubnetGroup rejects a create that names a cache subnet group which does
// not exist, matching real ElastiCache (CacheSubnetGroupNotFoundFault) rather
// than silently accepting a typo (mirrors RDS CreateDBInstance's DBSubnetGroup
// check). An empty name places the cluster in the default subnet group.
func (m *Mock) requireSubnetGroup(name string) error {
	if name != "" && !m.subnetGroups.Has(name) {
		return subnetGroupNotFound(name)
	}

	return nil
}

// cloneTags returns an independent copy of the supplied tag map, never nil, so a
// cache's Tags field is always a usable (possibly empty) map. maps.Clone would
// propagate a nil source through as nil, breaking that invariant.
func cloneTags(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

// boolOrDefault returns *p when p is non-nil, otherwise def. It resolves an
// optional wire flag (nil = caller omitted it) to a concrete stored value.
func boolOrDefault(p *bool, def bool) bool {
	if p != nil {
		return *p
	}

	return def
}

// cacheARN builds an ElastiCache cluster ARN in the given region.
func (m *Mock) cacheARN(region, name string) string {
	return "arn:aws:elasticache:" + region + ":" + m.opts.AccountID + ":cluster:" + name
}

// arnRegion returns the region field of an ElastiCache ARN
// (arn:aws:elasticache:<region>:<account>:<type>:<name>), or fallback when the
// ARN is malformed. A replication group's stored ARN is the source of truth for
// the region of a cache cluster retained from it.
func arnRegion(arn, fallback string) string {
	const regionField, minFields = 3, 6

	parts := strings.Split(arn, ":")
	if len(parts) < minFields || parts[regionField] == "" {
		return fallback
	}

	return parts[regionField]
}

// defaultEngineVersion returns the ElastiCache default engine version for an
// engine, matching what real ElastiCache assigns when the caller omits it.
func defaultEngineVersion(engine string) string {
	if engine == engineMemcached {
		return defaultMemcachedVersion
	}

	return defaultRedisVersion
}

// reservation holds an id whose resource is mid-way through a real-engine
// provision (state creating) or deprovision (state deleting). The id cannot be
// reused until the engine call returns, and Describe reports record with that
// status, the way a real resource in those states is still visible.
type reservation[T any] struct {
	state  string
	record T
}

// Mock is an in-memory mock implementation of the AWS ElastiCache service.
//
// Lock order: mu, then a settle set's lock. A settle lock is only taken while
// holding mu or no lock at all, never the reverse. The settle sets compute
// state from the clock on read and never call back, so nothing re-enters mu.
// No lock is held across a call to another service (monitoring, the VPC subnet
// resolver) or to the real cache engine.
type Mock struct {
	// mu guards the control-plane stores and the reservations below, so every
	// check-then-act (duplicate checks, parent validation, in-use scans,
	// cascades, Snapshot/Restore) is atomic. The per-cache key/value stores
	// (cacheData.items) are data plane and rely on memstore's own locking.
	mu       sync.Mutex
	cacheRes map[string]*reservation[driver.CacheInfo]
	rgRes    map[string]*reservation[driver.ReplicationGroup]

	caches            *memstore.Store[*cacheData]
	subnetGroups      *memstore.Store[driver.SubnetGroup]
	replicationGroups *memstore.Store[driver.ReplicationGroup]
	parameterGroups   *memstore.Store[ParameterGroup]
	snapshots         *memstore.Store[driver.Snapshot]
	subnetResolver    SubnetResolver
	sgResolver        SecurityGroupResolver
	opts              *config.Options
	monitoring        mondriver.Monitoring

	// cacheSettle / rgSettle overlay a transient creating/modifying window over a
	// cache cluster's / replication group's stored "available" status so
	// create/modify report the real ElastiCache intermediate state before
	// settling. Both are no-ops unless config.Options.AsyncSettle is set
	// (SettleDuration returns 0 → inactive window → historical synchronous
	// behavior). Each Set carries its own lock.
	cacheSettle *settle.Set
	rgSettle    *settle.Set

	// tagsByARN, events and failovers are guarded by mu like the stores above.
	tagsByARN map[string]map[string]string
	events    []driver.Event
	failovers []time.Time

	users            *memstore.Store[driver.User]
	userGroups       *memstore.Store[driver.UserGroup]
	serverless       *memstore.Store[driver.ServerlessCache]
	serverlessSnaps  *memstore.Store[driver.ServerlessCacheSnapshot]
	serverlessSettle *settle.Set
}

// ParameterGroup is an ElastiCache cache parameter group, a named, engine-family
// set of engine parameters. The emulator stores its identity plus any user
// overrides (name→value) applied via ModifyCacheParameterGroup, so IaC that
// creates a group, sets `parameter { … }` blocks, and reads them back on refresh
// converges. The engine-family defaults themselves are synthesized on demand
// (see defaultCacheParameters); Overrides holds only the parameters the user has
// changed from their default.
type ParameterGroup struct {
	Name        string
	Family      string
	Description string
	Overrides   map[string]string
}

// New creates a new ElastiCache mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		caches:            memstore.New[*cacheData](),
		subnetGroups:      memstore.New[driver.SubnetGroup](),
		replicationGroups: memstore.New[driver.ReplicationGroup](),
		parameterGroups:   memstore.New[ParameterGroup](),
		snapshots:         memstore.New[driver.Snapshot](),
		cacheSettle:       settle.NewSet(),
		rgSettle:          settle.NewSet(),
		cacheRes:          make(map[string]*reservation[driver.CacheInfo]),
		rgRes:             make(map[string]*reservation[driver.ReplicationGroup]),
		tagsByARN:         make(map[string]map[string]string),
		users:             newUserStore(),
		userGroups:        memstore.New[driver.UserGroup](),
		serverless:        memstore.New[driver.ServerlessCache](),
		serverlessSnaps:   memstore.New[driver.ServerlessCacheSnapshot](),
		serverlessSettle:  settle.NewSet(),
		opts:              opts,
	}
}

// settleCacheStatus overlays a cache cluster's settle window (keyed by name)
// onto its stored terminal status.
func (m *Mock) settleCacheStatus(name, final string) string {
	return m.cacheSettle.State(name, m.opts.Clock.Now(), final)
}

// settleRGStatus overlays a replication group's settle window (keyed by id)
// onto its stored terminal status.
func (m *Mock) settleRGStatus(id, final string) string {
	return m.rgSettle.State(id, m.opts.Clock.Now(), final)
}

// CreateCache creates a new ElastiCache cluster.
//
// The id is reserved under mu while the request is validated, the optional
// real engine is provisioned with no lock held, and the cluster is committed
// under mu again. A concurrent create of the same id sees the reservation and
// reports CacheClusterAlreadyExists.
//
//nolint:gocritic // cfg is passed by value to match the driver.Cache signature.
func (m *Mock) CreateCache(ctx context.Context, cfg driver.CacheConfig) (*driver.CacheInfo, error) {
	if err := m.checkSecurityGroups(ctx, cfg.SecurityGroupIDs); err != nil {
		return nil, err
	}

	info, err := m.reserveCache(ctx, &cfg)
	if err != nil {
		return nil, err
	}

	// Opt-in: back the cache with a real server, replacing the synthetic
	// endpoint with the real host:port a client connects to.
	if err = cacheengine.Provision(ctx, m.opts.CacheEngine, &info); err != nil {
		m.mu.Lock()
		delete(m.cacheRes, info.Name)
		m.mu.Unlock()

		return nil, err
	}

	out := m.commitCache(&info)
	m.emitClusterMetrics(info.Name, true)

	return out, nil
}

// cacheIDTaken reports whether name is already used by a cluster, a pending
// reservation, or a replication-group member node. The caller holds mu.
func (m *Mock) cacheIDTaken(name string) bool {
	if m.caches.Has(name) {
		return true
	}

	if _, reserved := m.cacheRes[name]; reserved {
		return true
	}

	// A replication group's member nodes ("<groupId>-001", …) are describable as
	// single-node cache clusters without being backed by m.caches, so guard the
	// same id space here. Real ElastiCache rejects a create colliding with a
	// member id with CacheClusterAlreadyExists.
	if _, member := m.lookupMember(name); member {
		return true
	}

	// A replication group still being created or deleted owns its member ids
	// too, or a cluster named "<groupId>-001" could slip in and collide with the
	// member once the group commits.
	for _, r := range m.rgRes {
		if slices.Contains(r.record.MemberClusters, name) {
			return true
		}
	}

	return false
}

// reserveCache validates a create under mu, builds the cluster record, and
// reserves its id in the creating state.
func (m *Mock) reserveCache(ctx context.Context, cfg *driver.CacheConfig) (driver.CacheInfo, error) {
	if cfg.Name == "" {
		return driver.CacheInfo{}, errors.New(errors.InvalidArgument, "cache name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.cacheIDTaken(cfg.Name) {
		return driver.CacheInfo{}, cacheAlreadyExists(cfg.Name)
	}

	info, err := m.buildCacheInfo(ctx, cfg)
	if err != nil {
		return driver.CacheInfo{}, err
	}

	m.cacheRes[cfg.Name] = &reservation[driver.CacheInfo]{state: statusCreating, record: info}

	return info, nil
}

// commitCache stores a provisioned cluster and drops its reservation.
func (m *Mock) commitCache(info *driver.CacheInfo) *driver.CacheInfo {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.cacheRes, info.Name)
	m.recordClusterCreated(info.Name, m.clusterAZ(info.ARN), info.NumCacheNodes)

	m.caches.Set(info.Name, &cacheData{info: *info, items: memstore.New[cacheItem]()})
	m.seedTags(info.ARN, info.Tags)

	// Under AsyncSettle a fresh cluster reports creating until the window elapses,
	// matching real ElastiCache (CreateCacheCluster → creating → available). With
	// the default (AsyncSettle off) SettleDuration is 0 → inactive window →
	// available immediately, so nothing changes for existing callers.
	m.cacheSettle.Begin(info.Name, statusCreating, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultCacheSettle))

	result := *info
	result.Tags = cloneTags(info.Tags)
	result.Status = m.settleCacheStatus(info.Name, result.Status)

	return &result
}

// buildCacheInfo applies the restore seed and defaults to a create request and
// validates it against its parents. The caller holds mu.
func (m *Mock) buildCacheInfo(ctx context.Context, cfg *driver.CacheConfig) (driver.CacheInfo, error) {
	// A restore (SnapshotName set) seeds the unset config fields from the
	// snapshot before defaults are applied, so the new cluster reproduces the
	// source's engine/version/node-type/count/port.
	if err := m.seedCacheRestore(cfg); err != nil {
		return driver.CacheInfo{}, err
	}

	engine := cfg.Engine
	if engine == "" {
		engine = defaultEngine
	}

	if err := validateEngine(engine, false); err != nil {
		return driver.CacheInfo{}, err
	}

	numNodes, err := normalizeNodeCount(engine, cfg.NumCacheNodes)
	if err != nil {
		return driver.CacheInfo{}, err
	}

	if err := validateClusterSettings(engine, &cfg.SnapshotRetentionLimit, &cfg.SnapshotWindow,
		&cfg.PreferredMaintenanceWindow); err != nil {
		return driver.CacheInfo{}, err
	}

	if err := m.requireSubnetGroup(cfg.SubnetGroupName); err != nil {
		return driver.CacheInfo{}, err
	}

	if err := m.requireParameterGroup(cfg.ParameterGroupName); err != nil {
		return driver.CacheInfo{}, err
	}

	nodeType := cfg.NodeType
	if nodeType == "" {
		nodeType = defaultNodeType
	}

	engineVersion := cfg.EngineVersion
	if engineVersion == "" {
		engineVersion = defaultEngineVersion(engine)
	}

	region := regionctx.RegionOr(ctx, m.opts.Region)

	return driver.CacheInfo{
		Name:                    cfg.Name,
		Scope:                   cfg.Scope,
		NodeType:                nodeType,
		Engine:                  engine,
		EngineVersion:           engineVersion,
		Status:                  statusAvailable,
		Endpoint:                clusterEndpoint(cfg.Name, region, engine, resolvePort(engine, cfg.Port)),
		ARN:                     m.cacheARN(region, cfg.Name),
		CreatedAt:               m.opts.Clock.Now().UTC().Format(time.RFC3339),
		Tags:                    cloneTags(cfg.Tags),
		NumCacheNodes:           numNodes,
		SubnetGroupName:         cfg.SubnetGroupName,
		ParameterGroupName:      cfg.ParameterGroupName,
		AutoMinorVersionUpgrade: boolOrDefault(cfg.AutoMinorVersionUpgrade, true),

		SecurityGroupIDs:           slices.Clone(cfg.SecurityGroupIDs),
		SnapshotRetentionLimit:     cfg.SnapshotRetentionLimit,
		SnapshotWindow:             clusterSnapshotWindow(engine, cfg.SnapshotWindow),
		PreferredMaintenanceWindow: normalizeMaintenanceWindow(cfg.PreferredMaintenanceWindow),
	}, nil
}

// mutableCache returns the stored cluster a mutating call targets. A cluster
// that is still being created or is being deleted reports
// InvalidCacheClusterState, not CacheClusterNotFound: in AWS it exists in that
// state. The caller holds mu.
func (m *Mock) mutableCache(name string) (*cacheData, error) {
	if cd, ok := m.caches.Get(name); ok {
		return cd, nil
	}

	if r, reserved := m.cacheRes[name]; reserved {
		return nil, cacheInvalidState(name, r.state)
	}

	return nil, cacheNotFound(name)
}

// editCache runs fn on a clone of the named cache cluster's info under the
// store's lock, stores the clone and returns the new info.
func (m *Mock) editCache(name string, fn func(*driver.CacheInfo)) (driver.CacheInfo, error) {
	var out driver.CacheInfo

	found, _ := m.caches.Mutate(name, func(p **cacheData) error {
		fn(&(*p).info)
		out = (*p).info

		return nil
	})
	if !found {
		return out, cacheNotFound(name)
	}

	return out, nil
}

// ModifyCache updates the mutable fields (node type, engine version, node
// count) of an existing cache cluster (ElastiCache ModifyCacheCluster). Empty or
// zero fields leave the corresponding attribute unchanged. A NumCacheNodes
// change is re-validated against the cluster's engine (Memcached scales 1-40;
// Redis/Valkey stays at 1).
//
//nolint:gocritic // cfg is passed by value to match the cacheModifier interface.
func (m *Mock) ModifyCache(ctx context.Context, cfg driver.ModifyCacheConfig) (*driver.CacheInfo, error) {
	if err := m.checkSecurityGroups(ctx, cfg.SecurityGroupIDs); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cd, err := m.mutableCache(cfg.Name)
	if err != nil {
		return nil, err
	}

	if cfg.NumCacheNodes != 0 {
		if err := validateNodeCount(cd.info.Engine, cfg.NumCacheNodes); err != nil {
			return nil, err
		}
	}

	if err := validateClusterSettings(cd.info.Engine, cfg.SnapshotRetentionLimit, cfg.SnapshotWindow,
		cfg.PreferredMaintenanceWindow); err != nil {
		return nil, err
	}

	change, err := planNodeChange(nodeIDsOf(&cd.info), cfg.NumCacheNodes, cfg.CacheNodeIDsToRemove)
	if err != nil {
		return nil, err
	}

	nodesChanged := len(change.added)+len(change.removed) > 0

	info, err := m.editCache(cfg.Name, func(info *driver.CacheInfo) {
		applyCacheModify(info, &cfg)

		if nodesChanged {
			info.CacheNodeIDs = change.next
		}
	})
	if err != nil {
		return nil, err
	}

	if nodesChanged {
		m.recordNodeCountChange(cfg.Name, m.clusterAZ(info.ARN), &change)
	}

	// Under AsyncSettle a modified cluster briefly reports modifying before
	// settling back to available (ModifyCacheCluster → modifying → available); a
	// no-op when settle is off.
	m.cacheSettle.Begin(cfg.Name, statusModifying, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultCacheModifySettle))

	result := info
	result.Tags = cloneTags(info.Tags)
	result.Status = m.settleCacheStatus(cfg.Name, result.Status)

	return &result, nil
}

// applyCacheModify copies the non-empty fields of a modify request onto info.
func applyCacheModify(info *driver.CacheInfo, cfg *driver.ModifyCacheConfig) {
	if cfg.NodeType != "" {
		info.NodeType = cfg.NodeType
	}

	if cfg.EngineVersion != "" {
		info.EngineVersion = cfg.EngineVersion
	}

	if cfg.NumCacheNodes > 0 {
		info.NumCacheNodes = cfg.NumCacheNodes
	}

	if cfg.AutoMinorVersionUpgrade != nil {
		info.AutoMinorVersionUpgrade = *cfg.AutoMinorVersionUpgrade
	}

	if len(cfg.SecurityGroupIDs) > 0 {
		info.SecurityGroupIDs = slices.Clone(cfg.SecurityGroupIDs)
	}

	if cfg.SnapshotRetentionLimit != nil {
		info.SnapshotRetentionLimit = *cfg.SnapshotRetentionLimit
	}

	if cfg.SnapshotWindow != nil && *cfg.SnapshotWindow != "" {
		info.SnapshotWindow = *cfg.SnapshotWindow
	}

	if cfg.PreferredMaintenanceWindow != nil && *cfg.PreferredMaintenanceWindow != "" {
		info.PreferredMaintenanceWindow = normalizeMaintenanceWindow(*cfg.PreferredMaintenanceWindow)
	}
}

// RebootCache reboots a cache cluster (ElastiCache RebootCacheCluster), the
// path real deployments use to apply pending parameter-group changes. The
// cluster stays available in the emulator; a reboot metric is emitted to mirror
// the lifecycle event, after mu is released since monitoring is another service.
//
// nodeIDs are the CacheNodeIdsToReboot; none reboots every node, which keeps
// the original two-argument call working. Duplicates are ignored and an id the
// cluster does not have is an InvalidParameterValue.
func (m *Mock) RebootCache(_ context.Context, name string, nodeIDs ...string) (*driver.CacheInfo, error) {
	m.mu.Lock()

	cd, err := m.mutableCache(name)
	if err != nil {
		m.mu.Unlock()

		return nil, err
	}

	nodes, err := rebootNodes(nodeIDsOf(&cd.info), nodeIDs)
	if err != nil {
		m.mu.Unlock()

		return nil, err
	}

	result := cd.info
	result.Tags = cloneTags(cd.info.Tags)

	m.recordReboot(name, nodes)
	m.mu.Unlock()

	m.emitClusterMetrics(name, true)

	return &result, nil
}

// DeleteCache deletes an ElastiCache cluster by name.
//
// The cluster is removed under mu and its id is held in the deleting state
// until the real engine (if any) has been torn down, so a create of the same id
// cannot provision the engine slot while the old one is still stopping. If the
// teardown fails the cluster is put back, as it was never deleted.
func (m *Mock) DeleteCache(ctx context.Context, name string) error {
	m.mu.Lock()

	cd, err := m.mutableCache(name)
	if err != nil {
		m.mu.Unlock()

		return err
	}

	m.caches.Delete(name)
	m.cacheSettle.Clear(name)

	last := cd.info
	last.Status = statusDeleting
	m.cacheRes[name] = &reservation[driver.CacheInfo]{state: statusDeleting, record: last}
	m.mu.Unlock()

	// Tear down the real cache server backing the instance, if any.
	derr := cacheengine.Deprovision(ctx, m.opts.CacheEngine, &cd.info)

	m.mu.Lock()
	delete(m.cacheRes, name)

	if derr != nil {
		m.caches.Set(name, cd)
		m.mu.Unlock()

		return derr
	}

	delete(m.tagsByARN, cd.info.ARN)
	m.recordEvent(sourceCacheCluster, name, "Cache cluster deleted")
	m.mu.Unlock()

	// Monitoring is another service, so the stopped-node readings go out with mu
	// released.
	m.emitClusterMetrics(name, false)

	return nil
}

// GetCache retrieves information about an ElastiCache cluster.
//
// A cluster whose real engine is still being provisioned or torn down is
// reported with status creating or deleting. A name that is not a standalone
// cluster may still be a member node of a replication group ("<groupId>-001",
// …); real ElastiCache describes those as single-node cache clusters, so fall
// back to synthesizing the member from its group before reporting not-found.
// IaC that manages a replication group reads each member back this way.
func (m *Mock) GetCache(_ context.Context, name string) (*driver.CacheInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cd, ok := m.caches.Get(name); ok {
		result := cd.info
		result.Tags = cloneTags(cd.info.Tags)
		result.Status = m.settleCacheStatus(name, result.Status)

		return &result, nil
	}

	if r, reserved := m.cacheRes[name]; reserved {
		result := r.record
		result.Tags = cloneTags(r.record.Tags)
		result.Status = r.state

		return &result, nil
	}

	if info, found := m.lookupMember(name); found {
		return &info, nil
	}

	return nil, cacheNotFound(name)
}

// lookupMember returns the synthesized cache-cluster view of a replication-group
// member node named memberID, together with whether any group owns it. Members
// are derived from their group on the fly rather than stored, so the view stays
// consistent as the group is modified or deleted.
func (m *Mock) lookupMember(memberID string) (driver.CacheInfo, bool) {
	groups := m.replicationGroups.SortedValues()
	for i := range groups {
		if slices.Contains(groups[i].MemberClusters, memberID) {
			return m.memberCacheInfo(&groups[i], memberID), true
		}
	}

	return driver.CacheInfo{}, false
}

// memberCacheInfo synthesizes the CacheCluster view of a replication-group
// member node. It carries the group's engine/version/node-type, its own per-node
// endpoint, and a back-reference to the group, matching how real ElastiCache
// exposes a replication group's members through DescribeCacheClusters.
func (m *Mock) memberCacheInfo(rg *driver.ReplicationGroup, memberID string) driver.CacheInfo {
	region := arnRegion(rg.ARN, m.opts.Region)

	engine := rg.Engine
	if engine == "" {
		engine = defaultEngine
	}

	engineVersion := rg.EngineVersion
	if engineVersion == "" {
		engineVersion = defaultEngineVersion(engine)
	}

	port := rg.PrimaryPort
	if port == 0 {
		port = defaultRedisPort
	}

	return driver.CacheInfo{
		Name:                    memberID,
		NodeType:                rg.NodeType,
		Engine:                  engine,
		EngineVersion:           engineVersion,
		Status:                  m.settleRGStatus(rg.ID, rg.Status),
		Endpoint:                clusterEndpoint(memberID, region, engine, port),
		ARN:                     m.cacheARN(region, memberID),
		NumCacheNodes:           1,
		SubnetGroupName:         rg.SubnetGroupName,
		ParameterGroupName:      rg.ParameterGroupName,
		ReplicationGroupID:      rg.ID,
		AutoMinorVersionUpgrade: true,

		AtRestEncryptionEnabled:  rg.AtRestEncryptionEnabled,
		TransitEncryptionEnabled: rg.TransitEncryptionEnabled,
		AuthTokenEnabled:         rg.AuthTokenEnabled,

		SnapshotRetentionLimit:     rg.SnapshotRetentionLimit,
		SnapshotWindow:             clusterSnapshotWindow(engine, rg.SnapshotWindow),
		PreferredMaintenanceWindow: defaultMaintenanceWindow,
		SecurityGroupIDs:           slices.Clone(rg.SecurityGroupIDs),
	}
}

// ListCaches lists all ElastiCache clusters. Replication-group member nodes are
// included as individual single-node cache clusters, matching real ElastiCache
// (DescribeCacheClusters returns them alongside standalone clusters). The result
// is sorted by cluster id so the wire order is deterministic (no map-iteration
// randomness) and matches the id-ordered listing AWS returns. A cluster whose
// real engine is still being provisioned or torn down is listed with status
// creating or deleting, as AWS lists a cluster in those states.
func (m *Mock) ListCaches(_ context.Context, filter scope.Scope) ([]driver.CacheInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	all := m.caches.SortedValues()

	caches := make([]driver.CacheInfo, 0, len(all)+len(m.cacheRes))

	for _, cd := range all {
		if !cd.info.Scope.Matches(filter) {
			continue
		}

		info := cd.info
		info.Tags = cloneTags(cd.info.Tags)
		info.Status = m.settleCacheStatus(info.Name, info.Status)
		caches = append(caches, info)
	}

	for _, r := range m.cacheRes {
		if !r.record.Scope.Matches(filter) {
			continue
		}

		info := r.record
		info.Tags = cloneTags(r.record.Tags)
		info.Status = r.state
		caches = append(caches, info)
	}

	groups := m.replicationGroups.SortedValues()
	for i := range groups {
		for _, memberID := range groups[i].MemberClusters {
			member := m.memberCacheInfo(&groups[i], memberID)
			if !member.Scope.Matches(filter) {
				continue
			}

			caches = append(caches, member)
		}
	}

	slices.SortFunc(caches, func(a, b driver.CacheInfo) int {
		return strings.Compare(a.Name, b.Name)
	})

	return caches, nil
}

// UpdateCache replaces the mutable fields of an existing cache, ARM
// CreateOrUpdate-on-existing semantics (node type and tags come from the
// request; identity, endpoint, and CreatedAt are preserved).
func (m *Mock) UpdateCache(_ context.Context, cfg driver.CacheConfig) (*driver.CacheInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.mutableCache(cfg.Name); err != nil {
		return nil, err
	}

	info, err := m.editCache(cfg.Name, func(info *driver.CacheInfo) {
		if cfg.NodeType != "" {
			info.NodeType = cfg.NodeType
		}

		if cfg.Tags != nil {
			info.Tags = maps.Clone(cfg.Tags)
		}

		if !cfg.Scope.IsZero() {
			info.Scope = cfg.Scope
		}
	})
	if err != nil {
		return nil, err
	}

	m.cacheSettle.Begin(cfg.Name, statusModifying, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultCacheModifySettle))

	result := info
	result.Tags = cloneTags(info.Tags)
	result.Status = m.settleCacheStatus(cfg.Name, result.Status)

	return &result, nil
}

// Set stores a value in the cache with an optional TTL.
func (m *Mock) Set(_ context.Context, cacheName, key string, value []byte, ttl time.Duration) error {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	data := make([]byte, len(value))
	copy(data, value)

	item := cacheItem{
		Value: data,
	}

	if ttl > 0 {
		item.ExpiresAt = m.opts.Clock.Now().Add(ttl)
		item.HasTTL = true
	}

	cd.items.Set(key, item)

	m.emitDataMetric("CurrItems", float64(cd.items.Len()), cacheName)

	return nil
}

// Get retrieves a value from the cache.
func (m *Mock) Get(_ context.Context, cacheName, key string) (*driver.Item, error) {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	item, ok := cd.items.Get(key)
	if !ok {
		m.emitDataMetric("CacheMisses", 1, cacheName)

		return nil, errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	// Check TTL expiry.
	now := m.opts.Clock.Now()
	if item.HasTTL && now.After(item.ExpiresAt) {
		cd.items.Delete(key)
		m.emitDataMetric("CacheMisses", 1, cacheName)

		return nil, errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	m.emitDataMetric("CacheHits", 1, cacheName)

	data := make([]byte, len(item.Value))
	copy(data, item.Value)

	result := &driver.Item{
		Key:   key,
		Value: data,
	}

	if item.HasTTL {
		result.TTL = item.ExpiresAt.Sub(now)
		result.ExpiresAt = item.ExpiresAt
	}

	return result, nil
}

// Delete removes a value from the cache.
func (m *Mock) Delete(_ context.Context, cacheName, key string) error {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	if !cd.items.Delete(key) {
		return errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	m.emitDataMetric("CurrItems", float64(cd.items.Len()), cacheName)

	return nil
}

// Keys returns all keys matching the given pattern in the cache.
// Supports "*" as a wildcard. Empty pattern returns all keys.
func (m *Mock) Keys(_ context.Context, cacheName, pattern string) ([]string, error) {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	now := m.opts.Clock.Now()
	allKeys := cd.items.Keys()

	var matched []string

	for _, key := range allKeys {
		item, ok := cd.items.Get(key)
		if !ok {
			continue
		}

		// Skip expired keys.
		if item.HasTTL && now.After(item.ExpiresAt) {
			cd.items.Delete(key)

			continue
		}

		if matchPattern(pattern, key) {
			matched = append(matched, key)
		}
	}

	if matched == nil {
		matched = []string{}
	}

	return matched, nil
}

// FlushAll removes all items from the cache.
func (m *Mock) FlushAll(_ context.Context, cacheName string) error {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	cd.items.Clear()

	return nil
}

// Expire sets a TTL on an existing key.
func (m *Mock) Expire(_ context.Context, cacheName, key string, ttl time.Duration) error {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	item, ok := cd.items.Get(key)
	if !ok || (item.HasTTL && m.opts.Clock.Now().After(item.ExpiresAt)) {
		return errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	item.HasTTL = true
	item.ExpiresAt = m.opts.Clock.Now().Add(ttl)
	cd.items.Set(key, item)

	return nil
}

// GetTTL returns the remaining TTL for a key. Returns -1 if the key has no TTL.
func (m *Mock) GetTTL(_ context.Context, cacheName, key string) (time.Duration, error) {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return 0, errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	item, ok := cd.items.Get(key)
	if !ok || (item.HasTTL && m.opts.Clock.Now().After(item.ExpiresAt)) {
		return 0, errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	if !item.HasTTL {
		return -1, nil
	}

	return item.ExpiresAt.Sub(m.opts.Clock.Now()), nil
}

// Persist removes the TTL from a key, making it persistent.
func (m *Mock) Persist(_ context.Context, cacheName, key string) error {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	item, ok := cd.items.Get(key)
	if !ok || (item.HasTTL && m.opts.Clock.Now().After(item.ExpiresAt)) {
		return errors.Newf(errors.NotFound, "key %q not found in cache %q", key, cacheName)
	}

	item.HasTTL = false
	item.ExpiresAt = time.Time{}
	cd.items.Set(key, item)

	return nil
}

// Incr atomically increments the integer value of a key by 1.
func (m *Mock) Incr(ctx context.Context, cacheName, key string) (int64, error) {
	return m.IncrBy(ctx, cacheName, key, 1)
}

// IncrBy atomically increments the integer value of a key by delta.
func (m *Mock) IncrBy(_ context.Context, cacheName, key string, delta int64) (int64, error) {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return 0, errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	newVal, err := applyDelta(cd, key, delta, m.opts.Clock.Now())
	if err != nil {
		return 0, err
	}

	return newVal, nil
}

// Decr atomically decrements the integer value of a key by 1.
func (m *Mock) Decr(ctx context.Context, cacheName, key string) (int64, error) {
	return m.DecrBy(ctx, cacheName, key, 1)
}

// DecrBy atomically decrements the integer value of a key by delta.
func (m *Mock) DecrBy(_ context.Context, cacheName, key string, delta int64) (int64, error) {
	cd, ok := m.caches.Get(cacheName)
	if !ok {
		return 0, errors.Newf(errors.NotFound, "cache %q not found", cacheName)
	}

	newVal, err := applyDelta(cd, key, -delta, m.opts.Clock.Now())
	if err != nil {
		return 0, err
	}

	return newVal, nil
}

func applyDelta(cd *cacheData, key string, delta int64, now time.Time) (int64, error) {
	item, ok := cd.items.Get(key)

	var current int64

	if ok && (!item.HasTTL || !now.After(item.ExpiresAt)) {
		val, err := strconv.ParseInt(string(item.Value), 10, 64)
		if err != nil {
			return 0, errors.New(errors.InvalidArgument, "value is not an integer")
		}

		current = val
	}

	newVal := current + delta
	newItem := cacheItem{
		Value: []byte(strconv.FormatInt(newVal, 10)),
	}

	if ok && item.HasTTL && !now.After(item.ExpiresAt) {
		newItem.HasTTL = true
		newItem.ExpiresAt = item.ExpiresAt
	}

	cd.items.Set(key, newItem)

	return newVal, nil
}

// matchPattern matches a key against a glob-like pattern.
// Supports full glob syntax including middle wildcards like "user:*:session".
func matchPattern(pattern, key string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}

	matched, err := path.Match(pattern, key)
	if err != nil {
		return false
	}

	return matched
}
