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

	applyResize(&cluster, &rdbdriver.ModifyInstanceInput{
		NodeType: in.NodeType, NumberOfNodes: in.NumberOfNodes, ClusterType: in.ClusterType,
	})
	m.clusters.Set(cluster.ID, cluster)

	window := m.opts.SettleDuration(settle.DefaultWarehouseResize)
	m.clusterSettle.Begin(cluster.ID, rdbdriver.StateModifying, m.opts.Clock.Now(), window)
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

	if in.NumberOfNodes < 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid NumberOfNodes %d", in.NumberOfNodes)
	}

	switch in.ClusterType {
	case "", clusterTypeMultiNode:
		return nil
	case clusterTypeSingleNode:
		if in.NumberOfNodes > singleNodeCount {
			return rdbdriver.NewParameterCombinationError("a single-node cluster cannot have more than one node")
		}

		return nil
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "invalid ClusterType %q", in.ClusterType)
	}
}
