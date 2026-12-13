package elasticache

import (
	"context"
	"fmt"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/eventlog"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// DescribeEvents limits from the ElastiCache API reference
// (https://docs.aws.amazon.com/AmazonElastiCache/latest/APIReference/API_DescribeEvents.html):
// Duration is in minutes, MaxRecords is 20..100 (default 100), and events are
// kept for 14 days.
const (
	maxEventLog        = 1000
	eventRetention     = 14 * 24 * time.Hour
	defaultEventWindow = 60
	maxEventDuration   = 20160
	minEventRecords    = 20
	maxEventRecords    = 100
	eventMarkerPrefix  = "ecev:"

	sourceTypeCacheCluster = "cache-cluster"
)

// Event messages. Only messages the AWS ElastiCache documentation prints
// verbatim for DescribeEvents are recorded; the remaining source types have no
// citable message and record nothing.
//
//   - sample DescribeEvents output, "Viewing ElastiCache events":
//     https://docs.aws.amazon.com/AmazonElastiCache/latest/dg/ECEvents.Viewing.html
//     ("Cache cluster created", "Added cache node 0001 in availability zone ...",
//     "Increasing number of requested nodes", "Finished modifying number of nodes
//     from 1 to 3")
//   - "ElastiCache:CacheNodesRebooted" row (Memcached messages), "Event
//     Notifications and Amazon SNS":
//     https://docs.aws.amazon.com/AmazonElastiCache/latest/dg/ElastiCacheSNS.html
const (
	msgClusterCreated  = "Cache cluster created"
	msgNodeAdded       = "Added cache node %s in availability zone %s"
	msgNodesIncreasing = "Increasing number of requested nodes"
	msgNodesFinished   = "Finished modifying number of nodes from %d to %d"
	msgNodeShutdown    = "Cache node %s shutdown"
	msgNodeRestarted   = "Cache node %s restarted"
)

func newEventLog() *eventlog.Log[driver.Event] {
	return eventlog.New(eventlog.Config{
		Cap:                  maxEventLog,
		Retention:            eventRetention,
		DefaultWindowMinutes: defaultEventWindow,
		MaxDurationMinutes:   maxEventDuration,
		MinRecords:           minEventRecords,
		MaxRecords:           maxEventRecords,
		DefaultRecords:       maxEventRecords,
		MarkerPrefix:         eventMarkerPrefix,
	}, func(e *driver.Event) time.Time { return e.Date })
}

func (m *Mock) recordClusterEventf(id, format string, args ...any) {
	m.events.Append(driver.Event{
		SourceIdentifier: id,
		SourceType:       sourceTypeCacheCluster,
		Message:          fmt.Sprintf(format, args...),
		Date:             m.opts.Clock.Now().UTC(),
	})
}

// nodeAZ is the zone the emulator reports for a cluster's nodes: the first AZ of
// its region, as the wire layer shows in CustomerAvailabilityZone.
func (m *Mock) nodeAZ(arn string) string {
	return arnRegion(arn, m.opts.Region) + "a"
}

func nodeID(n int) string { return fmt.Sprintf("%04d", n) }

// recordCreateEvents records a new cluster's creation and one node-added event
// per node. It takes no provider lock.
func (m *Mock) recordCreateEvents(info *driver.CacheInfo) {
	m.recordClusterCreated(info.Name, info.ARN, info.NumCacheNodes)
}

func (m *Mock) recordClusterCreated(name, arn string, nodes int) {
	m.recordClusterEventf(name, msgClusterCreated)

	az := m.nodeAZ(arn)
	for i := 1; i <= max(nodes, 1); i++ {
		m.recordClusterEventf(name, msgNodeAdded, nodeID(i), az)
	}
}

// recordModifyEvents records a Memcached node-count increase. A decrease has no
// documented message, so it records nothing.
func (m *Mock) recordModifyEvents(name, arn, engine string, before, after int) {
	if engine != engineMemcached || after <= before {
		return
	}

	m.recordClusterEventf(name, msgNodesIncreasing)

	az := m.nodeAZ(arn)
	for i := before + 1; i <= after; i++ {
		m.recordClusterEventf(name, msgNodeAdded, nodeID(i), az)
	}

	m.recordClusterEventf(name, msgNodesFinished, before, after)
}

// recordRebootEvents records the shutdown/restart pair per node of a Memcached
// cluster; the documentation gives these messages for Memcached only.
func (m *Mock) recordRebootEvents(info *driver.CacheInfo) {
	if info.Engine != engineMemcached {
		return
	}

	for i := 1; i <= max(info.NumCacheNodes, 1); i++ {
		m.recordClusterEventf(info.Name, msgNodeShutdown, nodeID(i))
		m.recordClusterEventf(info.Name, msgNodeRestarted, nodeID(i))
	}
}

// DescribeEvents returns the events matching the filters, oldest first. The
// window defaults to the past 60 minutes; an explicit StartTime overrides
// Duration, and nothing older than 14 days is returned. SourceIdentifier
// requires SourceType.
//
//nolint:gocritic // in matches the driver interface signature.
func (m *Mock) DescribeEvents(_ context.Context, in driver.DescribeEventsInput) ([]driver.Event, string, error) {
	if in.SourceIdentifier != "" && in.SourceType == "" {
		return nil, "", newFault(cerrors.InvalidArgument, FaultInvalidParameterCombination,
			"SourceType must be supplied when SourceIdentifier is supplied.")
	}

	q := eventlog.Query{
		StartTime: in.StartTime, EndTime: in.EndTime, Duration: in.Duration,
		MaxRecords: in.MaxRecords, Marker: in.Marker,
	}

	return m.events.Query(m.opts.Clock.Now(), &q, func(e *driver.Event) bool {
		return (in.SourceType == "" || e.SourceType == in.SourceType) &&
			(in.SourceIdentifier == "" || e.SourceIdentifier == in.SourceIdentifier)
	}, func(e driver.Event) driver.Event { return e })
}

// recordMemberCreateEvents records creation of each member node of a new
// replication group; members are single-node cache clusters in the event log.
func (m *Mock) recordMemberCreateEvents(rg *driver.ReplicationGroup) {
	for _, id := range rg.MemberClusters {
		m.recordClusterCreated(id, rg.ARN, 1)
	}
}
