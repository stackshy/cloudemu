package gke

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
)

// GKE's published size limits, see
// https://cloud.google.com/kubernetes-engine/quotas.
const (
	maxNodesPerPoolZone     = 1000
	maxTPUNodesPerPoolZone  = 2000
	maxNodesPerCluster      = 65000
	maxNodesPerAutopilot    = 5000
	tpuMachineFamilyPrefix  = "ct"
	nodeCountFieldPrefix    = "Invalid value for field "
	clusterNodeLimitMessage = "Cluster would have %d nodes, which is over the limit of %d nodes per cluster."
)

// poolZoneLimit is the most nodes a pool of machineType may run in one zone.
func poolZoneLimit(machineType string) int64 {
	if strings.HasPrefix(machineType, tpuMachineFamilyPrefix) {
		return maxTPUNodesPerPoolZone
	}

	return maxNodesPerPoolZone
}

// checkPoolZoneCount rejects a per-zone node count over the pool limit.
func checkPoolZoneCount(field, machineType string, n int64) error {
	if limit := poolZoneLimit(machineType); n > limit {
		return cerrors.Newf(cerrors.InvalidArgument,
			nodeCountFieldPrefix+"'%s': %d. A node pool can have at most %d nodes per zone.", field, n, limit)
	}

	return nil
}

// checkClusterTotal rejects a cluster whose pools add up to more nodes than GKE
// allows. pools are the cluster's pools as they would be after the change.
func checkClusterTotal(autopilot *gkedriver.Autopilot, pools []gkedriver.NodePool) error {
	limit := int64(maxNodesPerCluster)
	if autopilot != nil && autopilot.Enabled {
		limit = maxNodesPerAutopilot
	}

	var total int64
	for i := range pools {
		total += pools[i].NodeCount * int64(len(pools[i].Zones()))
	}

	if total > limit {
		return cerrors.Newf(cerrors.InvalidArgument, clusterNodeLimitMessage, total, limit)
	}

	return nil
}

// poolsWithLocked returns the cluster's pools with change applied to each and,
// when added is non-nil, that pool appended. Caller holds m.mu.
func (m *Mock) poolsWithLocked(location, cluster string, added *gkedriver.NodePool, change func(*gkedriver.NodePool)) []gkedriver.NodePool {
	prefix := location + "/" + cluster + "/"

	var out []gkedriver.NodePool

	for _, k := range sortedKeys(m.nodePools) {
		np, ok := m.nodePools.Get(k)
		if !ok || !hasPrefix(k, prefix) {
			continue
		}

		if change != nil {
			change(&np)
		}

		out = append(out, np)
	}

	if added != nil {
		out = append(out, *added)
	}

	return out
}

// checkResizeLocked checks the limits for the cluster after change is applied to
// its pools. Caller holds m.mu.
func (m *Mock) checkResizeLocked(location, cluster string, change func(*gkedriver.NodePool)) error {
	c, ok := m.clusters.Get(clusterKey(location, cluster))
	if !ok {
		return nil
	}

	pools := m.poolsWithLocked(location, cluster, nil, change)
	for i := range pools {
		if err := checkPoolZoneCount("node_count", pools[i].MachineType, pools[i].NodeCount); err != nil {
			return err
		}
	}

	return checkClusterTotal(c.Autopilot, pools)
}
