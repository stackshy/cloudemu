package elasticache

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// ElastiCache event source types, as DescribeEvents spells them.
const (
	sourceCacheCluster       = "cache-cluster"
	sourceReplicationGroup   = "replication-group"
	sourceSubnetGroup        = "cache-subnet-group"
	sourceParameterGroup     = "cache-parameter-group"
	sourceServerlessCache    = "serverless-cache"
	sourceServerlessSnapshot = "serverless-cache-snapshot"
	sourceUser               = "user"
	sourceUserGroup          = "user-group"

	// eventRetention is how long ElastiCache keeps events (14 days); maxEvents
	// bounds the in-memory log.
	eventRetention = 14 * 24 * time.Hour
	maxEvents      = 5000

	defaultEventWindow = time.Hour
)

// recordEvent appends an event to the log. The caller holds mu.
func (m *Mock) recordEvent(sourceType, sourceID, message string) {
	m.events = append(m.events, cachedriver.Event{
		SourceID: sourceID, SourceType: sourceType, Message: message, Date: m.opts.Clock.Now().UTC(),
	})

	if len(m.events) > maxEvents {
		m.events = slices.Delete(m.events, 0, len(m.events)-maxEvents)
	}
}

// eventSourceTypes are the SourceType values ElastiCache accepts.
var eventSourceTypes = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"cache-cluster":             {},
	"cache-parameter-group":     {},
	"cache-security-group":      {},
	"cache-subnet-group":        {},
	"replication-group":         {},
	"serverless-cache":          {},
	"serverless-cache-snapshot": {},
	"user":                      {},
	"user-group":                {},
}

// DescribeEvents returns the events matching the filter, oldest first. AWS-only;
// the wire handler reaches it by type assertion.
func (m *Mock) DescribeEvents(_ context.Context, filter *cachedriver.EventFilter) ([]cachedriver.Event, error) {
	f := *filter

	if _, ok := eventSourceTypes[f.SourceType]; !ok && f.SourceType != "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "Invalid value for SourceType: "+f.SourceType)
	}

	if !f.Start.IsZero() && !f.End.IsZero() && f.Start.After(f.End) {
		return nil, invalidValue("StartTime must be before EndTime")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.opts.Clock.Now()
	cutoff := now.Add(-eventRetention)

	switch {
	case f.Window > 0:
		f.Start = now.Add(-f.Window)
	case f.Start.IsZero():
		f.Start = now.Add(-defaultEventWindow)
	}

	out := make([]cachedriver.Event, 0, len(m.events))

	for i := range m.events {
		if eventMatches(&m.events[i], &f, cutoff) {
			out = append(out, m.events[i])
		}
	}

	return out, nil
}

// eventMatches reports whether e is within retention and passes the filter.
func eventMatches(e *cachedriver.Event, f *cachedriver.EventFilter, cutoff time.Time) bool {
	switch {
	case e.Date.Before(cutoff):
		return false
	case f.SourceType != "" && e.SourceType != f.SourceType:
		return false
	case f.SourceID != "" && e.SourceID != f.SourceID:
		return false
	case !f.Start.IsZero() && e.Date.Before(f.Start):
		return false
	case !f.End.IsZero() && e.Date.After(f.End):
		return false
	}

	return true
}

// Event messages. Documented ones, as ElastiCache prints them in
// DescribeEvents:
//   - cluster created, node added, increasing and finished modifying: the
//     sample output in "Viewing ElastiCache events" (Memcached);
//   - replication group created and automatic failover: the describe-events
//     CLI example;
//   - node shutdown/restarted: the Memcached messages of CacheNodesRebooted in
//     "Event Notifications and Amazon SNS". Redis and Valkey reboots use the
//     same text here; AWS documents no separate wording for them.
//
// The rest have no published text and are the emulator's own wording, written
// to match the documented ones: node removed, replication group deleted and
// snapshot succeeded.
const (
	msgClusterCreated  = "Cache cluster created"
	msgNodeAdded       = "Added cache node %s in availability zone %s"
	msgNodesIncreasing = "Increasing number of requested nodes"
	msgNodesFinished   = "Finished modifying number of nodes from %d to %d"
	msgNodeShutdown    = "Cache node %s shutdown"
	msgNodeRestarted   = "Cache node %s restarted"
	msgRGCreated       = "Replication group %s created"
	msgRGAutoFailover  = "Automatic failover has been turned on for replication group %s"

	msgNodeRemoved     = "Removed cache node %s in availability zone %s"
	msgRGDeleted       = "Replication group %s deleted"
	msgSnapshotCluster = "Snapshot succeeded for snapshot with ID '%s' of cache cluster with ID '%s'"
	msgSnapshotRG      = "Snapshot succeeded for snapshot with ID '%s' of replication group with ID '%s'"
)

// cacheNodeID formats a 1-based node number the way ElastiCache names nodes.
func cacheNodeID(n int) string { return fmt.Sprintf("%04d", n) }

// clusterAZ is the zone the emulator places a standalone cluster's nodes in: the
// first zone of its region, matching CustomerAvailabilityZone on the wire.
func (m *Mock) clusterAZ(arn string) string {
	return az(arnRegion(arn, m.opts.Region), 0)
}

// nodeIDsOf returns a cluster's node ids: the stored ones after a resize, else
// "0001".."NNNN".
func nodeIDsOf(info *cachedriver.CacheInfo) []string {
	count := max(info.NumCacheNodes, 1)
	if len(info.CacheNodeIDs) == count {
		return slices.Clone(info.CacheNodeIDs)
	}

	ids := make([]string, 0, count)
	for i := 1; i <= count; i++ {
		ids = append(ids, cacheNodeID(i))
	}

	return ids
}

// nodeChange is the outcome of a node-count change: the ids afterwards and the
// ids added and removed, in the order they were logged.
type nodeChange struct {
	next, added, removed []string
	before, after        int
}

// planNodeChange applies NumCacheNodes and CacheNodeIdsToRemove to the current
// node ids. Per the ModifyCacheCluster reference, ids to remove are only valid
// when NumCacheNodes is below the current count and their number must match the
// difference; each must be a node of the cluster. Without ids a scale-down
// drops the highest-numbered nodes. A scale-up numbers new nodes after the
// highest id in use.
func planNodeChange(current []string, want int, remove []string) (nodeChange, error) {
	ch := nodeChange{next: current, before: len(current), after: len(current)}

	if len(remove) > 0 && (want == 0 || want >= len(current)) {
		return ch, invalidParamValue("CacheNodeIdsToRemove is only valid when NumCacheNodes is less than the current number of nodes")
	}

	if want == 0 || want == len(current) {
		return ch, nil
	}

	ch.after = want

	if want > len(current) {
		ch.added = newNodeIDs(current, want-len(current))
		ch.next = append(slices.Clone(current), ch.added...)

		return ch, nil
	}

	removed, err := nodesToRemove(current, len(current)-want, remove)
	if err != nil {
		return ch, err
	}

	ch.removed = removed
	ch.next = slices.DeleteFunc(slices.Clone(current), func(id string) bool { return slices.Contains(removed, id) })

	return ch, nil
}

// nodesToRemove checks CacheNodeIdsToRemove, or picks the highest-numbered
// nodes when none are given.
func nodesToRemove(current []string, n int, ids []string) ([]string, error) {
	if len(ids) == 0 {
		out := slices.Clone(current[len(current)-n:])
		slices.Reverse(out)

		return out, nil
	}

	if len(ids) != n {
		return nil, invalidParamValue("CacheNodeIdsToRemove has %d ids; removing %d nodes needs exactly %d", len(ids), n, n)
	}

	for i, id := range ids {
		if !slices.Contains(current, id) {
			return nil, invalidParamValue("Cache node %s does not exist", id)
		}

		if slices.Contains(ids[:i], id) {
			return nil, invalidParamValue("Cache node %s is listed more than once", id)
		}
	}

	return slices.Clone(ids), nil
}

// newNodeIDs returns n ids numbered after the highest id in current.
func newNodeIDs(current []string, n int) []string {
	highest := 0

	for _, id := range current {
		if v, err := strconv.Atoi(id); err == nil && v > highest {
			highest = v
		}
	}

	out := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		out = append(out, cacheNodeID(highest+i))
	}

	return out
}

func invalidParamValue(format string, args ...any) error {
	return newFault(cerrors.InvalidArgument, cachedriver.FaultInvalidParameterValue, format, args...)
}

// recordClusterCreated logs a new cluster and one node-added event per node.
// The caller holds mu.
func (m *Mock) recordClusterCreated(id, zone string, nodes int) {
	m.recordEvent(sourceCacheCluster, id, msgClusterCreated)

	for i := 1; i <= max(nodes, 1); i++ {
		m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodeAdded, cacheNodeID(i), zone))
	}
}

// recordNodeCountChange logs a Memcached node-count change: the request, each
// node added or removed by id, and the summary. The caller holds mu.
func (m *Mock) recordNodeCountChange(id, zone string, ch *nodeChange) {
	if len(ch.added) > 0 {
		m.recordEvent(sourceCacheCluster, id, msgNodesIncreasing)
	}

	for _, n := range ch.added {
		m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodeAdded, n, zone))
	}

	for _, n := range ch.removed {
		m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodeRemoved, n, zone))
	}

	m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodesFinished, ch.before, ch.after))
}

// recordReboot logs the shutdown/restarted pair for each rebooted node. The
// caller holds mu.
func (m *Mock) recordReboot(id string, nodes []string) {
	for _, n := range nodes {
		m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodeShutdown, n))
		m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodeRestarted, n))
	}
}

// rebootNodes resolves CacheNodeIdsToReboot against the cluster's nodes: every
// node when none are named, else the named ones once each, which must exist.
func rebootNodes(all, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return all, nil
	}

	out := make([]string, 0, len(ids))

	for _, id := range ids {
		if !slices.Contains(all, id) {
			return nil, invalidParamValue("Cache node %s does not exist", id)
		}

		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}

	return out, nil
}

// recordGroupCreated logs a new replication group and each member cluster with
// its node in the member's zone. The caller holds mu.
func (m *Mock) recordGroupCreated(rg *cachedriver.ReplicationGroup) {
	m.recordEvent(sourceReplicationGroup, rg.ID, fmt.Sprintf(msgRGCreated, rg.ID))

	if rg.AutomaticFailover == failoverStatus(true) {
		m.recordEvent(sourceReplicationGroup, rg.ID, fmt.Sprintf(msgRGAutoFailover, rg.ID))
	}

	m.recordMemberChanges(m.groupMembers(rg), nil)
}

// recordMemberChanges logs member clusters added to or removed from a group.
// The caller holds mu.
func (m *Mock) recordMemberChanges(added, removed []cachedriver.NodeGroupMember) {
	for _, r := range removed {
		m.recordEvent(sourceCacheCluster, r.ClusterID, fmt.Sprintf(msgNodeRemoved, r.NodeID, r.AvailabilityZone))
	}

	for _, a := range added {
		m.recordClusterCreated(a.ClusterID, a.AvailabilityZone, 1)
	}
}

// recordSnapshot logs a finished snapshot against its source. The caller holds mu.
func (m *Mock) recordSnapshot(snap *cachedriver.Snapshot) {
	if snap.ReplicationGroupID != "" {
		m.recordEvent(sourceReplicationGroup, snap.ReplicationGroupID,
			fmt.Sprintf(msgSnapshotRG, snap.Name, snap.ReplicationGroupID))

		return
	}

	m.recordEvent(sourceCacheCluster, snap.CacheClusterID, fmt.Sprintf(msgSnapshotCluster, snap.Name, snap.CacheClusterID))
}

// groupMembers lists every member of a group's shards, in shard order.
func (m *Mock) groupMembers(rg *cachedriver.ReplicationGroup) []cachedriver.NodeGroupMember {
	var out []cachedriver.NodeGroupMember
	for i := range rg.NodeGroups {
		out = append(out, rg.NodeGroups[i].Members...)
	}

	if len(out) == 0 {
		region := arnRegion(rg.ARN, m.opts.Region)
		for i, id := range rg.MemberClusters {
			out = append(out, cachedriver.NodeGroupMember{ClusterID: id, NodeID: firstNodeID, AvailabilityZone: az(region, i)})
		}
	}

	return out
}
