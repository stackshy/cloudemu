package redshift

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// ResizeClusterInput is the ResizeCluster input. An empty field keeps the
// cluster's current value.
type ResizeClusterInput struct {
	ClusterID     string
	ClusterType   string
	NodeType      string
	NumberOfNodes int
	// Classic asks for a classic resize instead of an elastic one. Nil means it
	// was not given, which is an elastic resize.
	Classic *bool `json:",omitempty"`
}

// clusterStateResizing is what a cluster reports while its nodes change.
const clusterStateResizing = "resizing"

// ResizeCluster changes the node type or node count of an available cluster.
func (m *Mock) ResizeCluster(ctx context.Context, in ResizeClusterInput) (*rdbdriver.Cluster, error) {
	defer m.flushEvents(ctx)

	if err := validateResize(&in); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cluster, err := m.availableClusterLocked(in.ClusterID)
	if err != nil {
		return nil, err
	}

	change := rdbdriver.ModifyInstanceInput{NodeType: in.NodeType, NumberOfNodes: in.NumberOfNodes, ClusterType: in.ClusterType}
	if err := checkResize(&cluster, &change); err != nil {
		return nil, err
	}

	applyResize(&cluster, &change)
	m.clusters.Set(cluster.ID, cluster)

	window := m.opts.SettleDuration(settle.DefaultWarehouseResize)
	m.clusterSettle.Begin(cluster.ID, clusterStateResizing, m.opts.Clock.Now(), window)
	m.resizedLocked(cluster.ID, in.Classic != nil && *in.Classic, window)

	return m.readClusterLocked(cluster), nil
}

// resizedLocked records the events of a resize that takes window, and emits
// the cluster's metrics. The caller holds m.mu.
func (m *Mock) resizedLocked(id string, classic bool, window time.Duration) {
	if classic {
		started := m.opts.Clock.Now().UTC().Format(eventTimeLayout)
		m.recordEvent(evResizeStarted, id, id)
		m.recordEventAfter(window, evResizeDone, id, id, started, window.Hours())
	} else {
		m.recordEvent(evElasticResizeStarted, id, id)
		m.recordEventAfter(window, evElasticResizeDone, id, id)
	}

	m.emitRunningMetrics(id)
}

func validateResize(in *ResizeClusterInput) error {
	if in.ClusterID == "" {
		return cerrors.New(cerrors.InvalidArgument, "ClusterIdentifier is required")
	}

	if in.NodeType == "" && in.NumberOfNodes == 0 && in.ClusterType == "" {
		return rdbdriver.NewParameterCombinationError("specify at least one of NodeType, NumberOfNodes or ClusterType")
	}

	return validateClusterSize(in.ClusterType, in.NumberOfNodes)
}

// validateClusterSize checks a requested cluster type and node count against
// each other. Zero values were not given.
func validateClusterSize(clusterType string, nodes int) error {
	if nodes < 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid NumberOfNodes %d", nodes)
	}

	switch clusterType {
	case "":
		return nil
	case clusterTypeMultiNode:
		if nodes == singleNodeCount {
			return errMultiNodeCount()
		}

		return nil
	case clusterTypeSingleNode:
		if nodes > singleNodeCount {
			return rdbdriver.NewParameterCombinationError("a single-node cluster cannot have more than one node")
		}

		return nil
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "invalid ClusterType %q", clusterType)
	}
}

func errMultiNodeCount() error {
	return rdbdriver.NewParameterCombinationError("a multi-node cluster needs NumberOfNodes of at least 2")
}

func nodesChanged(before, after *rdbdriver.Cluster) bool {
	return before.NodeType != after.NodeType || before.NumberOfNodes != after.NumberOfNodes
}

// checkResize checks the node type and count a cluster would have after change.
// A cluster already on a node type that can no longer be ordered, such as ds2,
// can still change its node count or move to a current type.
func checkResize(cluster *rdbdriver.Cluster, change *rdbdriver.ModifyInstanceInput) error {
	after := *cluster
	applyResize(&after, change)

	if change.ClusterType == clusterTypeMultiNode && after.NumberOfNodes <= singleNodeCount {
		return errMultiNodeCount()
	}

	if !nodesChanged(cluster, &after) {
		return nil
	}

	node, ok := findNodeType(after.NodeType)
	if !ok {
		if after.NodeType != cluster.NodeType {
			return newFault(cerrors.InvalidArgument, "UnsupportedOptionFault", "node type %q is not supported", after.NodeType)
		}

		node = nodeTypeInfo{singleNode: true, maxNodes: maxNodesPerCluster}
	}

	if after.NumberOfNodes <= singleNodeCount && !node.singleNode {
		return newFault(cerrors.InvalidArgument, "UnsupportedOptionFault",
			"node type %q needs at least 2 nodes", after.NodeType)
	}

	if after.NumberOfNodes > node.maxNodes {
		return newFault(cerrors.InvalidArgument, "NumberOfNodesPerClusterLimitExceeded",
			"a cluster with node type %q can have at most %d nodes", after.NodeType, node.maxNodes)
	}

	return nil
}
