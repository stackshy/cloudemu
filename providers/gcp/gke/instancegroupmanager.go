package gke

import (
	"context"
	"slices"

	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// NodeGroups is the Compute Engine side of a node pool: the managed instance
// groups that run its nodes, one in each of its zones.
type NodeGroups interface {
	// HasNodeGroupGCP reports whether a group a node pool made is stored.
	HasNodeGroupGCP(project, zone, name string) bool
	UpsertInstanceGroupManagerGCP(ctx context.Context, igm computedriver.GCPInstanceGroupManager) error
	DeleteNodeGroupGCP(ctx context.Context, project, zone, name string) error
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
			_ = m.nodeGroups.DeleteNodeGroupGCP(ctx, project, made[i].Zone, made[i].Name)
		}
	}

	for i := range pools {
		np := &pools[i]
		name := gkedriver.InstanceGroupName(np.Location, np.ClusterName, np.Name)

		for _, zone := range np.Zones() {
			had := m.nodeGroups.HasNodeGroupGCP(project, zone, name)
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

			if !had {
				made = append(made, igm)
			}
		}
	}

	return undo, nil
}

// holdGroupSync holds the cluster's key for a change that moves or removes the
// instance groups of its pools, and returns its release.
func (m *Mock) holdGroupSync(ctx context.Context, location, cluster string) func() {
	return m.groupSyncs.HoldKeys(ctx, clusterKey(location, cluster))
}

// awaitGroupSync waits for a running change of the cluster's instance groups,
// so a create does not make a group that a delete of the same name is removing.
func (m *Mock) awaitGroupSync(ctx context.Context, location, cluster string) {
	m.holdGroupSync(ctx, location, cluster)()
}

// syncNodeGroups upserts the pool's instance group in each zone it runs in, with
// the pool's node count as the target size. It calls Compute Engine, so the
// caller holds no lock.
func (m *Mock) syncNodeGroups(ctx context.Context, np *gkedriver.NodePool) error {
	project := scope.ProjectOr(ctx, m.opts.ProjectID)
	name := gkedriver.InstanceGroupName(np.Location, np.ClusterName, np.Name)

	for _, zone := range np.Zones() {
		err := m.nodeGroups.UpsertInstanceGroupManagerGCP(ctx, computedriver.GCPInstanceGroupManager{
			Project:          project,
			Name:             name,
			Zone:             zone,
			TargetSize:       int(np.NodeCount),
			BaseInstanceName: np.BaseInstanceName(),
		})
		if err != nil {
			return err
		}
	}

	return nil
}

// removeNodeGroups deletes the pool's instance group from each of zones. A group
// no node pool made, though it has the name, stays. The caller holds no lock.
func (m *Mock) removeNodeGroups(ctx context.Context, np *gkedriver.NodePool, zones []string) {
	if m.nodeGroups == nil {
		return
	}

	project := scope.ProjectOr(ctx, m.opts.ProjectID)
	name := gkedriver.InstanceGroupName(np.Location, np.ClusterName, np.Name)

	for _, zone := range zones {
		if m.nodeGroups.HasNodeGroupGCP(project, zone, name) {
			_ = m.nodeGroups.DeleteNodeGroupGCP(ctx, project, zone, name)
		}
	}
}

// poolsOf returns the pools of the cluster.
func (m *Mock) poolsOf(location, cluster string) []gkedriver.NodePool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.poolsWithLocked(location, cluster, nil, nil)
}

// withGroupsResynced runs a change that may move the cluster's pools and then
// brings their instance groups in line: those of zones that left are removed,
// the others upserted. A group that cannot be made fails the call after the
// change is stored.
func (m *Mock) withGroupsResynced(
	ctx context.Context, location, cluster string, change func() (*gkedriver.Operation, error),
) (*gkedriver.Operation, error) {
	if m.nodeGroups == nil {
		return change()
	}

	release := m.holdGroupSync(ctx, location, cluster)
	defer release()

	before := map[string][]string{}
	stored := m.poolsOf(location, cluster)

	for i := range stored {
		before[stored[i].Name] = stored[i].Zones()
	}

	op, err := change()
	if err != nil {
		return nil, err
	}

	// A pool that cannot be synced does not keep the old zones of the others.
	var failed error

	pools := m.poolsOf(location, cluster)
	for i := range pools {
		now := pools[i].Zones()
		gone := slices.DeleteFunc(before[pools[i].Name], func(z string) bool { return slices.Contains(now, z) })

		m.removeNodeGroups(ctx, &pools[i], gone)

		if err := m.syncNodeGroups(ctx, &pools[i]); err != nil && failed == nil {
			failed = err
		}
	}

	if failed != nil {
		return nil, failed
	}

	return op, nil
}
