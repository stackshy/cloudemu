package gke

import (
	"context"

	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// NodeGroups is the Compute Engine side of a node pool: the managed instance
// groups that run its nodes, one in each of its zones.
type NodeGroups interface {
	GetInstanceGroupManagerGCP(ctx context.Context, project, zone, name string) (*computedriver.GCPInstanceGroupManager, error)
	UpsertInstanceGroupManagerGCP(ctx context.Context, igm computedriver.GCPInstanceGroupManager) error
	DeleteInstanceGroupManagerGCP(ctx context.Context, project, zone, name string) error
}

// SetNodeGroups wires the compute service, where a new node pool gets its
// managed instance groups.
//
//cloudemu:nointercept wiring between services, no operation
func (m *Mock) SetNodeGroups(groups NodeGroups) {
	m.nodeGroups = groups
}

// createNodeGroups creates the managed instance groups of new pools before the
// pools are stored, and returns the function that removes those it made. When
// one cannot be created it removes them itself, so a refused create leaves
// nothing behind. It calls Compute Engine, so the caller holds no lock.
func (m *Mock) createNodeGroups(ctx context.Context, pools []gkedriver.NodePool) (func(), error) {
	if m.nodeGroups == nil {
		return func() {}, nil
	}

	project := scope.ProjectOr(ctx, m.opts.ProjectID)

	var made []computedriver.GCPInstanceGroupManager

	undo := func() {
		for i := range made {
			_ = m.nodeGroups.DeleteInstanceGroupManagerGCP(ctx, project, made[i].Zone, made[i].Name)
		}
	}

	for i := range pools {
		np := &pools[i]
		name := gkedriver.InstanceGroupName(np.Location, np.ClusterName, np.Name)

		for _, zone := range np.Zones() {
			_, missing := m.nodeGroups.GetInstanceGroupManagerGCP(ctx, project, zone, name)
			igm := computedriver.GCPInstanceGroupManager{
				Project:          project,
				Name:             name,
				Zone:             zone,
				TargetSize:       int(np.NodeCount),
				BaseInstanceName: np.BaseInstanceName(),
			}

			if err := m.nodeGroups.UpsertInstanceGroupManagerGCP(ctx, igm); err != nil {
				undo()

				return nil, err
			}

			if missing != nil {
				made = append(made, igm)
			}
		}
	}

	return undo, nil
}
