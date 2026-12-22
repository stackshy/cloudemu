package elasticache

import (
	"context"
	"fmt"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

var _ cachedriver.ShardManager = (*Mock)(nil)

const (
	// failoverLimit is the TestFailover budget: node groups per rolling 24h.
	failoverLimit  = 15
	failoverWindow = 24 * time.Hour
)

// availableGroup returns a private copy of the stored group a mutating call
// targets, requiring it to be available (not creating/modifying/deleting). The
// caller holds mu.
func (m *Mock) availableGroup(id string) (cachedriver.ReplicationGroup, error) {
	rg, err := m.mutableReplicationGroup(id)
	if err != nil {
		return rg, err
	}

	if st := m.settleRGStatus(id, rg.Status); st != statusAvailable {
		return rg, rgInvalidState(id, st)
	}

	return cloneReplicationGroup(&rg), nil
}

// commitGroupChange stores a modified group and starts its modifying window,
// returning the caller-facing view. The caller holds mu.
func (m *Mock) commitGroupChange(rg *cachedriver.ReplicationGroup) *cachedriver.ReplicationGroup {
	syncShape(rg)
	m.replicationGroups.Set(rg.ID, *rg)
	m.rgSettle.Begin(rg.ID, statusModifying, m.opts.Clock.Now(), m.opts.SettleDuration(settle.DefaultCacheModifySettle))

	out := cloneReplicationGroup(rg)
	out.Status = m.settleRGStatus(rg.ID, out.Status)

	return &out
}

// ModifyReplicationGroupShardConfiguration scales a cluster-mode-enabled group
// in or out, or rebalances its keyspace.
func (m *Mock) ModifyReplicationGroupShardConfiguration(
	_ context.Context, id string, ch *cachedriver.ShardConfigChange,
) (*cachedriver.ReplicationGroup, error) {
	m.mu.Lock()

	rg, err := m.availableGroup(id)
	if err != nil {
		m.mu.Unlock()

		return nil, err
	}

	before := len(rg.NodeGroups)

	added, err := m.applyShardChange(&rg, ch)
	if err != nil {
		m.mu.Unlock()

		return nil, err
	}

	if len(rg.MemberClusters) > 0 && len(flattenMembers(rg.NodeGroups)) > maxClusterNodes {
		m.mu.Unlock()

		return nil, newFault(cerrors.InvalidArgument, FaultNodeQuotaForClusterExceeded,
			"the requested node count exceeds the limit of %d nodes per cluster", maxClusterNodes)
	}

	out := m.commitGroupChange(&rg)

	change := fmt.Sprintf("number of node groups from %d to %d", before, len(rg.NodeGroups))
	m.recordEvent(sourceReplicationGroup, id, "Modifying "+change)
	m.recordEvent(sourceReplicationGroup, id, "Finished modifying "+change)
	m.mu.Unlock()

	m.emitMemberMetrics(out, added)

	return out, nil
}

// applyShardChange validates and applies a shard change to rg, returning the
// ids of the member clusters it added.
func (m *Mock) applyShardChange(rg *cachedriver.ReplicationGroup, ch *cachedriver.ShardConfigChange) ([]string, error) {
	if !rg.ClusterEnabled {
		return nil, invalidCombination("ModifyReplicationGroupShardConfiguration applies only to cluster mode enabled replication groups")
	}

	switch {
	case ch.NodeGroupCount < 1:
		return nil, invalidValue("NodeGroupCount must be at least 1")
	case ch.NodeGroupCount > maxNodeGroups:
		return nil, newFault(cerrors.InvalidArgument, FaultNodeGroupsQuotaExceeded,
			"NodeGroupCount must be at most %d", maxNodeGroups)
	}

	cur := len(rg.NodeGroups)
	region := arnRegion(rg.ARN, m.opts.Region)

	var added []string

	switch {
	case ch.NodeGroupCount > cur:
		var err error
		if added, err = scaleOut(rg, ch, region); err != nil {
			return nil, err
		}
	case ch.NodeGroupCount < cur:
		if err := scaleIn(rg, ch); err != nil {
			return nil, err
		}
	default:
		if err := requireRebalance(rg, ch); err != nil {
			return nil, err
		}
	}

	assignSlots(rg)

	return added, nil
}

// scaleOut adds shards, each with as many replicas as the existing ones.
func scaleOut(rg *cachedriver.ReplicationGroup, ch *cachedriver.ShardConfigChange, region string) ([]string, error) {
	if len(ch.ToRemove) > 0 || len(ch.ToRetain) > 0 {
		return nil, invalidCombination("NodeGroupsToRemove and NodeGroupsToRetain apply only when reducing the node group count")
	}

	for _, rc := range ch.Resharding {
		if rc.NodeGroupID != "" && !validNodeGroupID(rc.NodeGroupID) {
			return nil, invalidValue("Invalid NodeGroupId in ReshardingConfiguration: %s", rc.NodeGroupID)
		}
	}

	replicas := len(rg.NodeGroups[0].Members) - 1

	var added []string

	for n := 0; len(rg.NodeGroups) < ch.NodeGroupCount; n++ {
		ngID := lowestFreeNodeGroupID(rg)
		plan := shardPlan{id: ngID, replicas: replicas}

		for _, rc := range ch.Resharding {
			if padNodeGroupID(orDefault(rc.NodeGroupID, ngID)) == ngID {
				plan.primaryAZ = firstOr(rc.AZs, "")
				plan.replicaAZs = rc.AZs[min(1, len(rc.AZs)):]
			}
		}

		ng := buildNodeGroups(rg.ID, region, true, []shardPlan{plan})[0]
		rg.NodeGroups = append(rg.NodeGroups, ng)

		for _, mem := range ng.Members {
			added = append(added, mem.ClusterID)
		}
	}

	return added, nil
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

func firstOr(in []string, def string) string {
	if len(in) == 0 {
		return def
	}

	return in[0]
}

func lowestFreeNodeGroupID(rg *cachedriver.ReplicationGroup) string {
	for i := 1; ; i++ {
		id := fmt.Sprintf("%04d", i)
		if findNodeGroup(rg, id) < 0 {
			return id
		}
	}
}

// scaleIn removes the shards named by NodeGroupsToRemove, or every shard not in
// NodeGroupsToRetain.
func scaleIn(rg *cachedriver.ReplicationGroup, ch *cachedriver.ShardConfigChange) error {
	if len(ch.Resharding) > 0 {
		return invalidCombination("ReshardingConfiguration applies only when increasing the node group count")
	}

	if (len(ch.ToRemove) == 0) == (len(ch.ToRetain) == 0) {
		return invalidCombination("exactly one of NodeGroupsToRemove or NodeGroupsToRetain is required when reducing the node group count")
	}

	listed, err := resolveShardIDs(rg, append(slices.Clone(ch.ToRemove), ch.ToRetain...))
	if err != nil {
		return err
	}

	remove := listed
	if len(ch.ToRetain) > 0 {
		remove = nil

		for i := range rg.NodeGroups {
			if !slices.Contains(listed, rg.NodeGroups[i].ID) {
				remove = append(remove, rg.NodeGroups[i].ID)
			}
		}
	}

	if len(rg.NodeGroups)-len(remove) != ch.NodeGroupCount {
		return invalidValue("the node groups to remove or retain do not leave NodeGroupCount (%d) node groups", ch.NodeGroupCount)
	}

	rg.NodeGroups = slices.DeleteFunc(rg.NodeGroups, func(g cachedriver.NodeGroup) bool { return slices.Contains(remove, g.ID) })

	return nil
}

// resolveShardIDs pads and de-duplicates shard ids, requiring each to exist.
func resolveShardIDs(rg *cachedriver.ReplicationGroup, ids []string) ([]string, error) {
	out := make([]string, 0, len(ids))

	for _, raw := range ids {
		if !validNodeGroupID(raw) {
			return nil, invalidValue("Invalid node group id: %s", raw)
		}

		id := padNodeGroupID(raw)
		if findNodeGroup(rg, id) < 0 {
			return nil, invalidValue("node group %s does not exist in replication group %s", id, rg.ID)
		}

		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}

	return out, nil
}

// requireRebalance accepts a same-count request only as a rebalance of an
// unbalanced keyspace.
func requireRebalance(rg *cachedriver.ReplicationGroup, ch *cachedriver.ShardConfigChange) error {
	if len(ch.ToRemove) > 0 || len(ch.ToRetain) > 0 || len(ch.Resharding) > 0 {
		return invalidCombination("node group removal, retention and resharding configuration require a changed NodeGroupCount")
	}

	sorted := slices.Clone(rg.NodeGroups)
	slices.SortFunc(sorted, func(a, b cachedriver.NodeGroup) int { return compareIDs(a.ID, b.ID) })

	want := evenSlots(len(sorted))
	for i := range sorted {
		if sorted[i].Slots != want[i] {
			return nil
		}
	}

	return invalidValue("the keyspace of replication group %s is already balanced", rg.ID)
}

func compareIDs(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

// assignSlots orders the shards by id and spreads the keyspace evenly.
func assignSlots(rg *cachedriver.ReplicationGroup) {
	slices.SortFunc(rg.NodeGroups, func(a, b cachedriver.NodeGroup) int { return compareIDs(a.ID, b.ID) })

	slots := evenSlots(len(rg.NodeGroups))
	for i := range rg.NodeGroups {
		rg.NodeGroups[i].Slots = slots[i]
	}
}

// SetReplicaCount implements IncreaseReplicaCount / DecreaseReplicaCount.
func (m *Mock) SetReplicaCount(
	_ context.Context, id string, ch *cachedriver.ReplicaCountChange,
) (*cachedriver.ReplicationGroup, error) {
	m.mu.Lock()

	rg, err := m.availableGroup(id)
	if err != nil {
		m.mu.Unlock()

		return nil, err
	}

	before := len(rg.MemberClusters)

	added, removed, err := m.applyReplicaChange(&rg, ch)
	if err != nil {
		m.mu.Unlock()

		return nil, err
	}

	for _, r := range removed {
		m.recordEvent(sourceCacheCluster, r.ClusterID, "Removed cache node "+r.NodeID+" in availability zone "+r.AvailabilityZone)
	}

	for _, a := range added {
		m.recordEvent(sourceCacheCluster, a.ClusterID, "Added cache node "+a.NodeID+" in availability zone "+a.AvailabilityZone)
	}

	out := m.commitGroupChange(&rg)
	m.recordEvent(sourceReplicationGroup, id,
		fmt.Sprintf("Finished modifying number of nodes from %d to %d", before, len(out.MemberClusters)))
	m.mu.Unlock()

	ids := make([]string, 0, len(added))
	for _, a := range added {
		ids = append(ids, a.ClusterID)
	}

	m.emitMemberMetrics(out, ids)

	return out, nil
}

// applyReplicaChange validates and applies a replica-count change, returning
// the members added and removed.
func (m *Mock) applyReplicaChange(
	rg *cachedriver.ReplicationGroup, ch *cachedriver.ReplicaCountChange,
) (added, removed []cachedriver.NodeGroupMember, err error) {
	if verr := validateReplicaRequest(rg, ch); verr != nil {
		return nil, nil, verr
	}

	targets, err := replicaTargets(rg, ch)
	if err != nil {
		return nil, nil, err
	}

	region := arnRegion(rg.ARN, m.opts.Region)

	for _, t := range targets {
		ng := &rg.NodeGroups[t.idx]
		before := slices.Clone(ng.Members)

		if len(t.remove) > 0 {
			ng.Members = slices.DeleteFunc(ng.Members, func(mem cachedriver.NodeGroupMember) bool {
				return slices.Contains(t.remove, mem.ClusterID)
			})
		} else {
			resizeReplicas(rg, ng, t.want, t.azs, region)
		}

		added = append(added, membersNotIn(ng.Members, before)...)
		removed = append(removed, membersNotIn(before, ng.Members)...)
	}

	if len(flattenMembers(rg.NodeGroups)) > maxClusterNodes {
		return nil, nil, newFault(cerrors.InvalidArgument, FaultNodeQuotaForClusterExceeded,
			"the requested node count exceeds the limit of %d nodes per cluster", maxClusterNodes)
	}

	return added, removed, nil
}

func membersNotIn(a, b []cachedriver.NodeGroupMember) []cachedriver.NodeGroupMember {
	var out []cachedriver.NodeGroupMember

	for _, x := range a {
		if !slices.ContainsFunc(b, func(y cachedriver.NodeGroupMember) bool { return y.ClusterID == x.ClusterID }) {
			out = append(out, x)
		}
	}

	return out
}

func validateReplicaRequest(rg *cachedriver.ReplicationGroup, ch *cachedriver.ReplicaCountChange) error {
	if ch.NewReplicaCount != nil && len(ch.PerShard) > 0 {
		return invalidCombination("NewReplicaCount cannot be combined with ReplicaConfiguration")
	}

	if ch.NewReplicaCount == nil && len(ch.PerShard) == 0 && len(ch.ReplicasToRemove) == 0 {
		return invalidCombination("NewReplicaCount or ReplicaConfiguration is required")
	}

	if len(ch.ReplicasToRemove) > 0 && ch.Increase {
		return invalidCombination("ReplicasToRemove applies only to DecreaseReplicaCount")
	}

	if len(ch.PerShard) > 0 && !rg.ClusterEnabled {
		return invalidCombination("ReplicaConfiguration applies only to cluster mode enabled replication groups")
	}

	return nil
}

// replicaTarget is one shard to resize.
type replicaTarget struct {
	idx    int
	want   int
	azs    []string
	remove []string
}

// replicaTargets resolves the shards a request touches and validates each
// shard's new replica count against its current one.
func replicaTargets(rg *cachedriver.ReplicationGroup, ch *cachedriver.ReplicaCountChange) ([]replicaTarget, error) {
	var targets []replicaTarget

	switch {
	case len(ch.PerShard) > 0:
		for _, ps := range ch.PerShard {
			i := findNodeGroup(rg, padNodeGroupID(ps.NodeGroupID))
			if !validNodeGroupID(ps.NodeGroupID) || i < 0 {
				return nil, newFault(cerrors.NotFound, FaultNodeGroupNotFound, "node group %q not found", ps.NodeGroupID)
			}

			targets = append(targets, replicaTarget{idx: i, want: ps.NewReplicaCount, azs: ps.AZs})
		}
	case len(ch.ReplicasToRemove) > 0:
		var err error
		if targets, err = removalTargets(rg, ch); err != nil {
			return nil, err
		}
	default:
		for i := range rg.NodeGroups {
			targets = append(targets, replicaTarget{idx: i, want: *ch.NewReplicaCount})
		}
	}

	for _, t := range targets {
		if err := checkReplicaTarget(rg, ch, &t); err != nil {
			return nil, err
		}
	}

	return targets, nil
}

// removalTargets groups ReplicasToRemove by shard.
func removalTargets(rg *cachedriver.ReplicationGroup, ch *cachedriver.ReplicaCountChange) ([]replicaTarget, error) {
	byShard := map[int]*replicaTarget{}

	var order []int

	for _, cid := range ch.ReplicasToRemove {
		idx, mem := findMember(rg, cid)
		if mem == nil {
			return nil, invalidValue("node %s is not a member of replication group %s", cid, rg.ID)
		}

		if mem.Role != roleReplica {
			return nil, invalidValue("node %s is the primary and cannot be removed as a replica", cid)
		}

		t := byShard[idx]
		if t == nil {
			t = &replicaTarget{idx: idx, want: len(rg.NodeGroups[idx].Members) - 1}
			byShard[idx] = t

			order = append(order, idx)
		}

		t.remove = append(t.remove, cid)
		t.want--
	}

	out := make([]replicaTarget, 0, len(order))

	for _, i := range order {
		if ch.NewReplicaCount != nil && *ch.NewReplicaCount != byShard[i].want {
			return nil, invalidCombination("NewReplicaCount does not match the replicas left after ReplicasToRemove")
		}

		out = append(out, *byShard[i])
	}

	return out, nil
}

// findMember returns the shard index and member with the given cluster id.
func findMember(rg *cachedriver.ReplicationGroup, clusterID string) (int, *cachedriver.NodeGroupMember) {
	for i := range rg.NodeGroups {
		for j := range rg.NodeGroups[i].Members {
			if rg.NodeGroups[i].Members[j].ClusterID == clusterID {
				return i, &rg.NodeGroups[i].Members[j]
			}
		}
	}

	return -1, nil
}

func checkReplicaTarget(rg *cachedriver.ReplicationGroup, ch *cachedriver.ReplicaCountChange, t *replicaTarget) error {
	cur := len(rg.NodeGroups[t.idx].Members) - 1

	switch {
	case t.want < 0 || t.want > maxReplicasPerShard:
		return invalidValue("NewReplicaCount must be between 0 and %d", maxReplicasPerShard)
	case t.want == cur:
		return newFault(cerrors.FailedPrecondition, FaultNoOperation, "the replica count is already %d", cur)
	case ch.Increase:
		return checkIncrease(t.want, cur)
	default:
		return checkDecrease(rg, t.want, cur)
	}
}

func checkIncrease(want, cur int) error {
	if want < cur {
		return invalidValue("NewReplicaCount (%d) must be greater than the current replica count (%d)", want, cur)
	}

	return nil
}

func checkDecrease(rg *cachedriver.ReplicationGroup, want, cur int) error {
	switch {
	case want > cur:
		return invalidValue("NewReplicaCount (%d) must be less than the current replica count (%d)", want, cur)
	case !rg.ClusterEnabled && rg.MultiAZ == statusEnabled && want < 1:
		return invalidValue("NewReplicaCount must be at least 1 when Multi-AZ is enabled")
	}

	return nil
}

// TestFailover promotes a replica of the shard to primary and demotes the old
// primary, as ElastiCache's TestFailover does.
func (m *Mock) TestFailover(_ context.Context, id, nodeGroupID string) (*cachedriver.ReplicationGroup, error) {
	if !validNodeGroupID(nodeGroupID) {
		return nil, invalidValue("Invalid NodeGroupId: %s", nodeGroupID)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rg, err := m.availableGroup(id)
	if err != nil {
		return nil, err
	}

	idx := findNodeGroup(&rg, padNodeGroupID(nodeGroupID))
	if idx < 0 {
		return nil, newFault(cerrors.NotFound, FaultNodeGroupNotFound, "node group %q not found in replication group %q", nodeGroupID, id)
	}

	if rg.AutomaticFailover != statusEnabled || len(rg.NodeGroups[idx].Members) < 2 {
		return nil, invalidCombination("TestFailover requires automatic failover and at least one replica in the node group")
	}

	if ferr := m.takeFailoverSlot(); ferr != nil {
		return nil, ferr
	}

	ng := &rg.NodeGroups[idx]
	oldPrimary, newPrimary := promoteReplica(ng)

	m.recordEvent(sourceReplicationGroup, id, "Test Failover API called for node group "+ng.ID)
	m.recordEvent(sourceCacheCluster, oldPrimary, "Failover from primary node "+oldPrimary+" to replica node "+newPrimary+" completed")
	m.recordEvent(sourceReplicationGroup, id, "Failover from primary node "+oldPrimary+" to replica node "+newPrimary+" completed")
	m.recordEvent(sourceCacheCluster, oldPrimary, "Recovering cache nodes "+firstNodeID)
	m.recordEvent(sourceCacheCluster, oldPrimary, "Finished recovery for cache nodes "+firstNodeID)

	return m.commitGroupChange(&rg), nil
}

const statusEnabled = "enabled"

// takeFailoverSlot enforces the 15 node groups per rolling 24 hours budget.
// The caller holds mu.
func (m *Mock) takeFailoverSlot() error {
	now := m.opts.Clock.Now()
	m.failovers = slices.DeleteFunc(m.failovers, func(t time.Time) bool { return now.Sub(t) >= failoverWindow })

	if len(m.failovers) >= failoverLimit {
		return newFault(cerrors.Throttled, FaultAPICallRateExceeded,
			"TestFailover is limited to %d node groups per rolling 24 hours", failoverLimit)
	}

	m.failovers = append(m.failovers, now)

	return nil
}

// promoteReplica swaps the primary with the first replica and returns their
// cluster ids (old primary, new primary).
func promoteReplica(ng *cachedriver.NodeGroup) (oldPrimary, newPrimary string) {
	pi := slices.IndexFunc(ng.Members, func(mem cachedriver.NodeGroupMember) bool { return mem.Role == rolePrimary })
	ri := slices.IndexFunc(ng.Members, func(mem cachedriver.NodeGroupMember) bool { return mem.Role == roleReplica })

	ng.Members[pi].Role = roleReplica
	ng.Members[ri].Role = rolePrimary

	return ng.Members[pi].ClusterID, ng.Members[ri].ClusterID
}
