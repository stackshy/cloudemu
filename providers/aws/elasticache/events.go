package elasticache

import (
	"context"
	"fmt"
	"slices"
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

// DescribeEvents returns the events matching the filter, oldest first. AWS-only;
// the wire handler reaches it by type assertion.
func (m *Mock) DescribeEvents(_ context.Context, filter *cachedriver.EventFilter) ([]cachedriver.Event, error) {
	f := *filter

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

// Event messages as ElastiCache prints them in DescribeEvents. The cluster and
// node messages are the sample output in "Viewing ElastiCache events"; the
// replication group ones are the describe-events CLI example; shutdown/restarted
// are the CacheNodesRebooted messages in "Event Notifications and Amazon SNS".
const (
	msgClusterCreated  = "Cache cluster created"
	msgNodeAdded       = "Added cache node %s in availability zone %s"
	msgNodeRemoved     = "Removed cache node %s in availability zone %s"
	msgNodesIncreasing = "Increasing number of requested nodes"
	msgNodesFinished   = "Finished modifying number of nodes from %d to %d"
	msgNodeShutdown    = "Cache node %s shutdown"
	msgNodeRestarted   = "Cache node %s restarted"
	msgRGCreated       = "Replication group %s created"
	msgRGDeleted       = "Replication group %s deleted"
	msgRGAutoFailover  = "Automatic failover has been turned on for replication group %s"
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

// recordClusterCreated logs a new cluster and one node-added event per node.
// The caller holds mu.
func (m *Mock) recordClusterCreated(id, zone string, nodes int) {
	m.recordEvent(sourceCacheCluster, id, msgClusterCreated)

	for i := 1; i <= max(nodes, 1); i++ {
		m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodeAdded, cacheNodeID(i), zone))
	}
}

// recordNodeCountChange logs a Memcached node-count change: the request, each
// node added or removed, and the summary. The caller holds mu.
func (m *Mock) recordNodeCountChange(id, zone string, before, after int) {
	if before == after {
		return
	}

	if after > before {
		m.recordEvent(sourceCacheCluster, id, msgNodesIncreasing)

		for i := before + 1; i <= after; i++ {
			m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodeAdded, cacheNodeID(i), zone))
		}
	} else {
		for i := before; i > after; i-- {
			m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodeRemoved, cacheNodeID(i), zone))
		}
	}

	m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodesFinished, before, after))
}

// recordReboot logs the shutdown/restarted pair for each rebooted node. The
// caller holds mu.
func (m *Mock) recordReboot(id string, nodes []string) {
	for _, n := range nodes {
		m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodeShutdown, n))
		m.recordEvent(sourceCacheCluster, id, fmt.Sprintf(msgNodeRestarted, n))
	}
}

// rebootNodes resolves CacheNodeIdsToReboot against a cluster of count nodes:
// every node when none are named, else the named ones, which must exist.
func rebootNodes(count int, ids []string) ([]string, error) {
	all := make([]string, 0, max(count, 1))
	for i := 1; i <= max(count, 1); i++ {
		all = append(all, cacheNodeID(i))
	}

	if len(ids) == 0 {
		return all, nil
	}

	for _, id := range ids {
		if !slices.Contains(all, id) {
			return nil, newFault(cerrors.InvalidArgument, FaultInvalidParameterValue, "Cache node %s does not exist", id)
		}
	}

	return ids, nil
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
