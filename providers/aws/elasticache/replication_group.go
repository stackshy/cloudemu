package elasticache

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	cacheengine "github.com/stackshy/cloudemu/v2/services/cache/cacheengine"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// CreateReplicationGroup creates a replication group.
//
// A duplicate id reports ReplicationGroupAlreadyExists: callers re-running a
// provision treat that specific code as "already there, carry on", so folding
// it into a generic error would turn a safe re-run into a hard failure.
//
// The id is reserved under mu while the request is validated, the optional real
// engine is provisioned with no lock held, and the group is committed under mu.
func (m *Mock) CreateReplicationGroup(
	ctx context.Context, cfg cachedriver.ReplicationGroupConfig,
) (*cachedriver.ReplicationGroup, error) {
	if err := m.checkSecurityGroups(ctx, cfg.SecurityGroupIDs); err != nil {
		return nil, err
	}

	rg, err := m.reserveReplicationGroup(ctx, &cfg)
	if err != nil {
		return nil, err
	}

	// Opt-in: back the primary with a real Redis server, replacing the synthetic
	// hostname with the host:port a client connects to. Routes through the same
	// cacheengine helper the cache-cluster path uses so the two cannot drift.
	if err = m.provisionPrimaryEndpoint(ctx, &rg); err != nil {
		m.mu.Lock()
		delete(m.rgRes, rg.ID)
		m.mu.Unlock()

		return nil, err
	}

	out := m.commitReplicationGroup(&rg)
	m.emitMemberMetrics(out, nil)

	return out, nil
}

// reserveReplicationGroup validates a create under mu, builds the group, and
// reserves its id in the creating state.
func (m *Mock) reserveReplicationGroup(
	ctx context.Context, cfg *cachedriver.ReplicationGroupConfig,
) (cachedriver.ReplicationGroup, error) {
	if cfg.ID == "" {
		return cachedriver.ReplicationGroup{}, cerrors.New(cerrors.InvalidArgument, "ReplicationGroupId is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, reserved := m.rgRes[cfg.ID]; reserved || m.replicationGroups.Has(cfg.ID) {
		return cachedriver.ReplicationGroup{}, rgAlreadyExists(cfg.ID)
	}

	rg, err := m.buildReplicationGroup(ctx, cfg)
	if err != nil {
		return cachedriver.ReplicationGroup{}, err
	}

	// Each member is a describable cache cluster, so a member id already used by
	// a cluster (stored or reserved) is a CacheClusterAlreadyExists, as in AWS.
	for _, member := range rg.MemberClusters {
		if _, reserved := m.cacheRes[member]; reserved || m.caches.Has(member) {
			return cachedriver.ReplicationGroup{}, cacheAlreadyExists(member)
		}
	}

	m.rgRes[cfg.ID] = &reservation[cachedriver.ReplicationGroup]{state: statusCreating, record: rg}

	return rg, nil
}

// commitReplicationGroup stores a provisioned group and drops its reservation.
func (m *Mock) commitReplicationGroup(rg *cachedriver.ReplicationGroup) *cachedriver.ReplicationGroup {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.rgRes, rg.ID)
	m.replicationGroups.Set(rg.ID, *rg)
	m.recordGroupCreated(rg)

	// Under AsyncSettle a fresh group reports creating until the window elapses
	// (CreateReplicationGroup → creating → available); a no-op when settle is off.
	m.rgSettle.Begin(rg.ID, statusCreating, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultCacheSettle))

	result := cloneReplicationGroup(rg)
	result.Status = m.settleRGStatus(rg.ID, result.Status)

	return &result
}

// cloneReplicationGroup copies a group so callers cannot alias its stored
// member list.
func cloneReplicationGroup(rg *cachedriver.ReplicationGroup) cachedriver.ReplicationGroup {
	out := *rg
	out.MemberClusters = append([]string(nil), rg.MemberClusters...)
	out.LogDeliveryConfigurations = append([]cachedriver.LogDeliveryConfiguration(nil), rg.LogDeliveryConfigurations...)
	out.SecurityGroupIDs = slices.Clone(rg.SecurityGroupIDs)
	out.UserGroupIDs = slices.Clone(rg.UserGroupIDs)
	out.NodeGroups = cloneNodeGroups(rg.NodeGroups)

	return out
}

// buildReplicationGroup applies the restore seed and defaults to a create
// request and validates it against its parents. The caller holds mu.
func (m *Mock) buildReplicationGroup(
	ctx context.Context, cfg *cachedriver.ReplicationGroupConfig,
) (cachedriver.ReplicationGroup, error) {
	// A restore (SnapshotName set) seeds the unset config fields from the
	// snapshot before defaults are applied.
	if err := m.seedReplicationGroupRestore(cfg); err != nil {
		return cachedriver.ReplicationGroup{}, err
	}

	engine := cfg.Engine
	if engine == "" {
		engine = defaultEngine
	}

	if err := m.validateReplicationGroupCreate(cfg, engine); err != nil {
		return cachedriver.ReplicationGroup{}, err
	}

	mode, err := resolveClusterMode(cfg)
	if err != nil {
		return cachedriver.ReplicationGroup{}, err
	}

	plans, err := planShards(cfg, mode)
	if err != nil {
		return cachedriver.ReplicationGroup{}, err
	}

	if ferr := validateFailoverAndMultiAZ(cfg, plans, mode == clusterModeEnabled); ferr != nil {
		return cachedriver.ReplicationGroup{}, ferr
	}

	rg := m.assembleReplicationGroup(regionctx.RegionOr(ctx, m.opts.Region), cfg, engine, mode, plans)

	if len(rg.MemberClusters) > maxClusterNodes {
		return cachedriver.ReplicationGroup{}, newFault(cerrors.InvalidArgument, FaultNodeQuotaForClusterExceeded,
			"the requested node count (%d) exceeds the limit of %d nodes per cluster", len(rg.MemberClusters), maxClusterNodes)
	}

	return rg, nil
}

// validateReplicationGroupCreate checks the create inputs that do not depend on
// the shard layout. The caller holds mu.
func (m *Mock) validateReplicationGroupCreate(cfg *cachedriver.ReplicationGroupConfig, engine string) error {
	if err := validateEngine(engine, true); err != nil {
		return err
	}

	if err := validateReplicationNodeCount(cfg.NumCacheNodes); err != nil {
		return err
	}

	if err := m.requireParameterGroup(cfg.ParameterGroupName); err != nil {
		return err
	}

	if err := validateRGSettings(cfg); err != nil {
		return err
	}

	return m.requireUserGroups(cfg.UserGroupIDs, engine, cfg.TransitEncryptionEnabled)
}

// assembleReplicationGroup builds the group record from a validated create.
func (m *Mock) assembleReplicationGroup(
	region string, cfg *cachedriver.ReplicationGroupConfig, engine, mode string, plans []shardPlan,
) cachedriver.ReplicationGroup {
	nodeType := cfg.NodeType
	if nodeType == "" {
		nodeType = defaultNodeType
	}

	engineVersion := cfg.EngineVersion
	if engineVersion == "" {
		engineVersion = defaultEngineVersion(engine)
	}

	clustered := mode == clusterModeEnabled
	rg := cachedriver.ReplicationGroup{
		ID:            cfg.ID,
		Description:   cfg.Description,
		Status:        statusAvailable,
		Engine:        engine,
		EngineVersion: engineVersion,
		NodeType:      nodeType,
		// Callers read the primary endpoint to build a connection string; a
		// group without one is indistinguishable from a broken provision.
		PrimaryAddress: fmt.Sprintf("%s.%s.cache.amazonaws.com", cfg.ID, region),
		PrimaryPort:    defaultRedisPort,
		// The reader endpoint lets clients scale reads across the replicas.
		ReaderAddress:      fmt.Sprintf("%s-ro.%s.cache.amazonaws.com", cfg.ID, region),
		ReaderPort:         defaultRedisPort,
		AutomaticFailover:  failoverStatus(cfg.AutomaticFailoverEnabled),
		MultiAZ:            failoverStatus(cfg.MultiAZEnabled),
		ClusterMode:        mode,
		ClusterEnabled:     clustered,
		NodeGroups:         buildNodeGroups(cfg.ID, region, clustered, plans),
		SubnetGroupName:    cfg.SubnetGroupName,
		ParameterGroupName: cfg.ParameterGroupName,
		ARN:                "arn:aws:elasticache:" + region + ":" + m.opts.AccountID + ":replicationgroup:" + cfg.ID,

		AtRestEncryptionEnabled:   cfg.AtRestEncryptionEnabled,
		TransitEncryptionEnabled:  cfg.TransitEncryptionEnabled,
		AuthTokenEnabled:          cfg.AuthTokenEnabled,
		KmsKeyID:                  cfg.KmsKeyID,
		SnapshotRetentionLimit:    cfg.SnapshotRetentionLimit,
		SnapshotWindow:            cfg.SnapshotWindow,
		LogDeliveryConfigurations: applyLogDelivery(nil, cfg.LogDelivery),
		SecurityGroupIDs:          slices.Clone(cfg.SecurityGroupIDs),
		UserGroupIDs:              slices.Clone(cfg.UserGroupIDs),
	}

	if clustered {
		// A cluster-mode-enabled group is reached through its configuration
		// endpoint; its shards expose no primary/reader endpoint.
		rg.ConfigurationAddress = fmt.Sprintf("clustercfg.%s.%s.cache.amazonaws.com", cfg.ID, region)
		rg.ConfigurationPort = defaultRedisPort
		rg.PrimaryAddress, rg.ReaderAddress, rg.PrimaryPort, rg.ReaderPort = "", "", 0, 0
	}

	syncShape(&rg)

	return rg
}

// maxClusterNodes is the per-replication-group node ceiling of ElastiCache.
const maxClusterNodes = 500

// validateFailoverAndMultiAZ applies the failover and Multi-AZ preconditions:
// automatic failover needs a replica to fail over to (cluster mode enabled may
// run with none), and Multi-AZ needs failover and a replica in every shard.
func validateFailoverAndMultiAZ(cfg *cachedriver.ReplicationGroupConfig, plans []shardPlan, clustered bool) error {
	minReplicas := plans[0].replicas
	for i := range plans {
		minReplicas = min(minReplicas, plans[i].replicas)
	}

	if cfg.AutomaticFailoverEnabled && !clustered && minReplicas < 1 {
		return invalidCombination("Automatic failover requires at least 2 cache clusters (NumCacheClusters)")
	}

	if cfg.MultiAZEnabled {
		if !cfg.AutomaticFailoverEnabled {
			return invalidCombination("Multi-AZ requires automatic failover to be enabled")
		}

		if minReplicas < 1 {
			return invalidCombination("Multi-AZ requires at least one replica in every node group")
		}
	}

	return nil
}

// failoverStatus maps the requested AutomaticFailoverEnabled flag to the
// "enabled"/"disabled" status ElastiCache reports on Describe.
func failoverStatus(enabled bool) string {
	if enabled {
		return "enabled"
	}

	return "disabled"
}

// provisionPrimaryEndpoint backs the replication group's primary with the
// configured cache engine (if any), overriding the synthetic primary endpoint
// with the real host:port a Redis client connects to. It is a no-op when no
// engine is configured or the engine is not Redis-family.
func (m *Mock) provisionPrimaryEndpoint(ctx context.Context, rg *cachedriver.ReplicationGroup) error {
	if rg.ClusterEnabled {
		return m.provisionConfigurationEndpoint(ctx, rg)
	}

	info := cachedriver.CacheInfo{
		Name:     rg.ID,
		Engine:   rg.Engine,
		Endpoint: net.JoinHostPort(rg.PrimaryAddress, strconv.Itoa(rg.PrimaryPort)),
	}

	if err := cacheengine.Provision(ctx, m.opts.CacheEngine, &info); err != nil {
		return err
	}

	host, port, err := splitEndpoint(info.Endpoint)
	if err != nil {
		return err
	}

	rg.PrimaryAddress = host
	rg.PrimaryPort = port

	return nil
}

// provisionConfigurationEndpoint backs a cluster-mode-enabled group's
// configuration endpoint with the configured engine (a single server serves all
// shards).
func (m *Mock) provisionConfigurationEndpoint(ctx context.Context, rg *cachedriver.ReplicationGroup) error {
	info := cachedriver.CacheInfo{
		Name:     rg.ID,
		Engine:   rg.Engine,
		Endpoint: net.JoinHostPort(rg.ConfigurationAddress, strconv.Itoa(rg.ConfigurationPort)),
	}

	if err := cacheengine.Provision(ctx, m.opts.CacheEngine, &info); err != nil {
		return err
	}

	host, port, err := splitEndpoint(info.Endpoint)
	if err != nil {
		return err
	}

	rg.ConfigurationAddress = host
	rg.ConfigurationPort = port

	return nil
}

// splitEndpoint parses a "host:port" cache endpoint into its parts.
func splitEndpoint(endpoint string) (host string, port int, err error) {
	host, portStr, err := net.SplitHostPort(endpoint)
	if err != nil {
		return "", 0, cerrors.Newf(cerrors.Internal, "parse cache endpoint %q: %v", endpoint, err)
	}

	port, err = strconv.Atoi(portStr)
	if err != nil {
		return "", 0, cerrors.Newf(cerrors.Internal, "parse cache port %q: %v", portStr, err)
	}

	return host, port, nil
}

// DescribeReplicationGroups returns the named groups, or all when none given.
// A group whose real engine is still being provisioned or torn down is reported
// with status creating or deleting.
func (m *Mock) DescribeReplicationGroups(
	_ context.Context, ids []string,
) ([]cachedriver.ReplicationGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(ids) == 0 {
		stored := m.replicationGroups.SortedValues()
		out := make([]cachedriver.ReplicationGroup, 0, len(stored)+len(m.rgRes))

		for i := range stored {
			rg := cloneReplicationGroup(&stored[i])
			rg.Status = m.settleRGStatus(rg.ID, rg.Status)
			out = append(out, rg)
		}

		for _, r := range m.rgRes {
			rg := cloneReplicationGroup(&r.record)
			rg.Status = r.state
			out = append(out, rg)
		}

		slices.SortFunc(out, func(a, b cachedriver.ReplicationGroup) int { return strings.Compare(a.ID, b.ID) })

		return out, nil
	}

	out := make([]cachedriver.ReplicationGroup, 0, len(ids))

	for _, id := range ids {
		rg, err := m.describeReplicationGroup(id)
		if err != nil {
			return nil, err
		}

		out = append(out, rg)
	}

	return out, nil
}

// describeReplicationGroup reads one group, falling back to a pending
// reservation. The caller holds mu.
func (m *Mock) describeReplicationGroup(id string) (cachedriver.ReplicationGroup, error) {
	if rg, ok := m.replicationGroups.Get(id); ok {
		out := cloneReplicationGroup(&rg)
		out.Status = m.settleRGStatus(id, out.Status)

		return out, nil
	}

	if r, reserved := m.rgRes[id]; reserved {
		out := cloneReplicationGroup(&r.record)
		out.Status = r.state

		return out, nil
	}

	return cachedriver.ReplicationGroup{}, rgNotFound(id)
}

// mutableReplicationGroup returns the stored group a mutating call targets. A
// group that is still being created or is being deleted reports
// InvalidReplicationGroupState, not ReplicationGroupNotFoundFault. The caller
// holds mu.
func (m *Mock) mutableReplicationGroup(id string) (cachedriver.ReplicationGroup, error) {
	if rg, ok := m.replicationGroups.Get(id); ok {
		return rg, nil
	}

	if r, reserved := m.rgRes[id]; reserved {
		return cachedriver.ReplicationGroup{}, rgInvalidState(id, r.state)
	}

	return cachedriver.ReplicationGroup{}, rgNotFound(id)
}

// ModifyReplicationGroup changes the node count of an existing group.
func (m *Mock) ModifyReplicationGroup(
	_ context.Context, id string, numCacheNodes int,
) (*cachedriver.ReplicationGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rg, err := m.mutableReplicationGroup(id)
	if err != nil {
		return nil, err
	}

	if err := validateReplicationNodeCount(numCacheNodes); err != nil {
		return nil, err
	}

	rg = cloneReplicationGroup(&rg)

	if numCacheNodes > 0 {
		if rg.ClusterEnabled {
			return nil, invalidCombination("the node count of a cluster mode enabled replication group " +
				"changes through ModifyReplicationGroupShardConfiguration and Increase/DecreaseReplicaCount")
		}

		if len(rg.NodeGroups) > 0 {
			m.resizeGroup(&rg, numCacheNodes)
		}
	}

	m.replicationGroups.Set(id, rg)

	// Under AsyncSettle a modified group briefly reports modifying before settling
	// back to available; a no-op when settle is off.
	m.rgSettle.Begin(id, statusModifying, m.opts.Clock.Now(),
		m.opts.SettleDuration(settle.DefaultCacheModifySettle))

	result := cloneReplicationGroup(&rg)
	result.Status = m.settleRGStatus(id, result.Status)

	return &result, nil
}

// resizeGroup sets the node count of a cluster-mode-disabled group's only shard
// and logs the member clusters it adds or removes. The caller holds mu.
func (m *Mock) resizeGroup(rg *cachedriver.ReplicationGroup, numCacheNodes int) {
	before := slices.Clone(rg.NodeGroups[0].Members)

	resizeReplicas(rg, &rg.NodeGroups[0], numCacheNodes-1, nil, arnRegion(rg.ARN, m.opts.Region))
	syncShape(rg)

	after := rg.NodeGroups[0].Members
	if len(after) == len(before) {
		return
	}

	m.recordMemberChanges(membersNotIn(after, before), membersNotIn(before, after))
	m.recordEvent(sourceReplicationGroup, rg.ID, fmt.Sprintf(msgNodesFinished, len(before), len(after)))
}

// ModifyReplicationGroupDescription replaces a replication group's
// description. AWS-only; the wire handler reaches it by type assertion.
func (m *Mock) ModifyReplicationGroupDescription(
	_ context.Context, id, description string,
) (*cachedriver.ReplicationGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rg, err := m.mutableReplicationGroup(id)
	if err != nil {
		return nil, err
	}

	rg.Description = description
	m.replicationGroups.Set(id, rg)

	result := cloneReplicationGroup(&rg)
	result.Status = m.settleRGStatus(id, result.Status)

	return &result, nil
}

// ModifyReplicationGroupParameterGroup points a replication group at another
// cache parameter group, which must exist. AWS-only; the wire handler reaches it
// by type assertion.
func (m *Mock) ModifyReplicationGroupParameterGroup(
	_ context.Context, id, name string,
) (*cachedriver.ReplicationGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rg, err := m.mutableReplicationGroup(id)
	if err != nil {
		return nil, err
	}

	if err := m.requireParameterGroup(name); err != nil {
		return nil, err
	}

	rg.ParameterGroupName = name
	m.replicationGroups.Set(id, rg)

	result := cloneReplicationGroup(&rg)
	result.Status = m.settleRGStatus(id, result.Status)

	return &result, nil
}

// DeleteReplicationGroup deletes a replication group. When
// opts.FinalSnapshotIdentifier is set it first takes a final snapshot of the
// group (which then shows up in DescribeSnapshots, as real ElastiCache does).
// When opts.RetainPrimaryCluster is set the primary node group is kept as a
// standalone cache cluster instead of being torn down.
//
// Otherwise the group is removed under mu and its id is held in the deleting
// state until the real engine (if any) has been torn down. If the teardown
// fails the group is put back, as it was never deleted.
func (m *Mock) DeleteReplicationGroup(
	ctx context.Context, id string, opts cachedriver.DeleteReplicationGroupOptions,
) error {
	rg, err := m.deleteReplicationGroup(ctx, id, opts)
	if err != nil {
		return err
	}

	m.mu.Lock()
	m.recordEvent(sourceReplicationGroup, id, fmt.Sprintf(msgRGDeleted, id))
	m.mu.Unlock()

	retained := ""
	if opts.RetainPrimaryCluster {
		retained = id
	}

	for i := range rg.NodeGroups {
		for _, mem := range rg.NodeGroups[i].Members {
			if mem.ClusterID != retained {
				m.putNodeMetrics(mem.ClusterID, mem.NodeID, mem.Role == roleReplica, false)
			}
		}
	}

	return nil
}

func (m *Mock) deleteReplicationGroup(
	ctx context.Context, id string, opts cachedriver.DeleteReplicationGroupOptions,
) (cachedriver.ReplicationGroup, error) {
	m.mu.Lock()

	rg, err := m.mutableReplicationGroup(id)
	if err != nil {
		m.mu.Unlock()

		return rg, err
	}

	if opts.RetainPrimaryCluster && rg.ClusterEnabled {
		m.mu.Unlock()

		return rg, invalidCombination("RetainPrimaryCluster is not supported for cluster mode enabled replication groups")
	}

	if opts.FinalSnapshotIdentifier != "" {
		if _, err := m.createSnapshotLocked(ctx, cachedriver.SnapshotConfig{
			SnapshotName:       opts.FinalSnapshotIdentifier,
			ReplicationGroupID: id,
		}); err != nil {
			m.mu.Unlock()

			return rg, err
		}
	}

	m.replicationGroups.Delete(id)
	m.rgSettle.Clear(id)

	if opts.RetainPrimaryCluster {
		m.retainPrimaryCluster(&rg)
		m.mu.Unlock()

		return rg, nil
	}

	last := cloneReplicationGroup(&rg)
	last.Status = statusDeleting
	m.rgRes[id] = &reservation[cachedriver.ReplicationGroup]{state: statusDeleting, record: last}
	m.mu.Unlock()

	info := cachedriver.CacheInfo{Name: rg.ID, Engine: rg.Engine}
	derr := cacheengine.Deprovision(ctx, m.opts.CacheEngine, &info)

	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.rgRes, id)

	if derr != nil {
		m.replicationGroups.Set(id, rg)

		return rg, derr
	}

	return rg, nil
}

// retainPrimaryCluster keeps the primary node group of a deleted replication
// group as a standalone cache cluster, so DescribeCacheClusters still returns
// it. The backing engine (if any) is handed over untouched. The caller holds mu.
func (m *Mock) retainPrimaryCluster(rg *cachedriver.ReplicationGroup) {
	if m.caches.Has(rg.ID) || m.cacheRes[rg.ID] != nil {
		return
	}

	info := cachedriver.CacheInfo{
		Name:                    rg.ID,
		NodeType:                rg.NodeType,
		Engine:                  rg.Engine,
		EngineVersion:           rg.EngineVersion,
		Status:                  statusAvailable,
		Endpoint:                net.JoinHostPort(rg.PrimaryAddress, strconv.Itoa(rg.PrimaryPort)),
		ARN:                     m.cacheARN(arnRegion(rg.ARN, m.opts.Region), rg.ID),
		CreatedAt:               m.opts.Clock.Now().UTC().Format(time.RFC3339),
		NumCacheNodes:           1,
		SubnetGroupName:         rg.SubnetGroupName,
		AutoMinorVersionUpgrade: true,
	}

	m.caches.Set(rg.ID, &cacheData{info: info, items: memstore.New[cacheItem]()})
}
