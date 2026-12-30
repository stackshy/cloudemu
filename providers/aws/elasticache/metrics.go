package elasticache

import (
	"context"
	"time"

	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	metricNamespace = "AWS/ElastiCache"

	dimCacheClusterID = "CacheClusterId"
	dimCacheNodeID    = "CacheNodeId"

	metricBackfillPoints = 5
	seriesPerMetric      = 2
	metricInterval       = time.Minute

	unitCount   = "Count"
	unitPercent = "Percent"
	unitBytes   = "Bytes"
	unitSeconds = "Seconds"
)

// nodeMetric is one AWS/ElastiCache metric a cache node publishes.
type nodeMetric struct {
	name        string
	unit        string
	running     float64
	replicaOnly bool
}

// nodeMetrics is the per-node metric set emitted on create and lifecycle calls.
// Values are plausible idle-node readings; a stopped (deleted) node reads zero.
//
//nolint:gochecknoglobals // static metric catalog with illustrative readings
var nodeMetrics = []nodeMetric{
	{name: "CPUUtilization", unit: unitPercent, running: 2.5},
	{name: "EngineCPUUtilization", unit: unitPercent, running: 1.2},
	{name: "CurrConnections", unit: unitCount, running: 5},
	{name: "CacheHits", unit: unitCount, running: 0},
	{name: "CacheMisses", unit: unitCount, running: 0},
	{name: "Evictions", unit: unitCount, running: 0},
	{name: "BytesUsedForCache", unit: unitBytes, running: 1048576},
	{name: "NetworkBytesIn", unit: unitBytes, running: 1024},
	{name: "NetworkBytesOut", unit: unitBytes, running: 512},
	{name: "ReplicationLag", unit: unitSeconds, running: 0.05, replicaOnly: true},
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// nodeDims are the dimensions ElastiCache publishes a node's metrics under.
func nodeDims(clusterID, nodeID string) map[string]string {
	return map[string]string{dimCacheClusterID: clusterID, dimCacheNodeID: nodeID}
}

// clusterDims is the CacheClusterId-only series. The docs show metrics queried
// by CacheClusterId plus CacheNodeId but do not say whether a cluster-level
// series exists, so it is published too: alarms and dashboards that filter on
// CacheClusterId alone keep matching.
func clusterDims(clusterID string) map[string]string {
	return map[string]string{dimCacheClusterID: clusterID}
}

// putNodeMetrics publishes a node's metric set: backfilled points ending now
// when running, otherwise a single zero reading. No lock may be held.
func (m *Mock) putNodeMetrics(ctx context.Context, clusterID, nodeID string, replica, running bool) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	points := 1

	if running {
		points = metricBackfillPoints
	}

	data := make([]mondriver.MetricDatum, 0, len(nodeMetrics)*points*seriesPerMetric)

	for _, nm := range nodeMetrics {
		if nm.replicaOnly && !replica {
			continue
		}

		val := 0.0
		if running {
			val = nm.running
		}

		for i := range points {
			ts := now.Add(-time.Duration(points-1-i) * metricInterval)

			for _, dims := range []map[string]string{nodeDims(clusterID, nodeID), clusterDims(clusterID)} {
				data = append(data, mondriver.MetricDatum{
					Namespace: metricNamespace, MetricName: nm.name, Value: val, Unit: nm.unit, Dimensions: dims, Timestamp: ts,
				})
			}
		}
	}

	_ = m.monitoring.PutMetricData(ctx, data)
}

// emitClusterMetrics publishes a standalone cache cluster's metrics.
func (m *Mock) emitClusterMetrics(ctx context.Context, name string, running bool) {
	m.putNodeMetrics(ctx, name, firstNodeID, false, running)
}

// emitMemberMetrics publishes running metrics for the named member clusters of
// a replication group; replicas also publish ReplicationLag.
func (m *Mock) emitMemberMetrics(ctx context.Context, rg *cachedriver.ReplicationGroup, ids []string) {
	m.emitMembers(ctx, rg, ids, true)
}

func (m *Mock) emitMembers(ctx context.Context, rg *cachedriver.ReplicationGroup, ids []string, running bool) {
	for i := range rg.NodeGroups {
		for _, mem := range rg.NodeGroups[i].Members {
			if ids == nil || containsString(ids, mem.ClusterID) {
				m.putNodeMetrics(ctx, mem.ClusterID, mem.NodeID, mem.Role == roleReplica, running)
			}
		}
	}
}

func containsString(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}

	return false
}

// emitDataMetric publishes a data-plane counter for a standalone cluster's node.
func (m *Mock) emitDataMetric(ctx context.Context, name string, value float64, cluster string) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{
		{Namespace: metricNamespace, MetricName: name, Value: value, Unit: unitCount, Dimensions: nodeDims(cluster, firstNodeID), Timestamp: now},
		{Namespace: metricNamespace, MetricName: name, Value: value, Unit: unitCount, Dimensions: clusterDims(cluster), Timestamp: now},
	})
}
