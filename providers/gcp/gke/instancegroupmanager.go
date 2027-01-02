package gke

import (
	"cmp"
	"context"
	"slices"

	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
)

// NodeGroups is the Compute Engine side of a node pool: the managed instance
// groups that run its nodes, one in each of its zones.
type NodeGroups interface {
	RestoreNodeGroupsGCP(pools map[string]*gkedriver.NodePool) map[string]string
	SwapNodeGroupGCP(ctx context.Context, group *computedriver.GCPInstanceGroupManager) (func(), error)
	DeleteNodeGroupGCP(ctx context.Context, project, zone, name string) error
}

// SetNodeGroups wires the compute service, where a new node pool gets its
// managed instance groups.
//
//cloudemu:nointercept wiring between services, no operation
func (m *Mock) SetNodeGroups(groups NodeGroups) {
	m.nodeGroups = groups
}

// RebuildReferences reconnects pools to their groups after both services load.
// When the project is recorded, Compute's ownership flag is authoritative:
// a direct Compute caller may have replaced the group's manager.
//
//cloudemu:nointercept restoring references, no operation
func (m *Mock) RebuildReferences(context.Context) error {
	if m.nodeGroups == nil {
		return nil
	}

	pools := m.nodePools.SortedValues()
	missing := make(map[string]*gkedriver.NodePool)

	for i := range pools {
		np := &pools[i]
		if np.GroupProject == "" {
			missing[gkedriver.InstanceGroupName(np.Location, np.ClusterName, np.Name)] = np
		}
	}

	if len(missing) == 0 {
		return nil
	}

	projects := m.nodeGroups.RestoreNodeGroupsGCP(missing)

	for name, np := range missing {
		key := nodePoolKey(np.Location, np.ClusterName, np.Name)
		project := cmp.Or(projects[name], m.opts.ProjectID)
		m.nodePools.Update(key, func(pool gkedriver.NodePool) gkedriver.NodePool {
			pool.GroupProject = project

			return pool
		})
	}

	return nil
}

// groupsFor uses the server's Compute service when supplied, leaving the
// provider's default wiring intact for direct Go calls.
func (m *Mock) groupsFor(ctx context.Context) NodeGroups {
	if groups, ok := gkedriver.ComputeFrom(ctx).(NodeGroups); ok {
		return groups
	}

	return m.nodeGroups
}

// createNodeGroups prepares all zones before storing the pools. If any zone
// refuses, it removes new groups and restores the previous sizes of existing
// ones. The caller can also undo the writes if the pool cannot be stored.
func (m *Mock) createNodeGroups(ctx context.Context, pools []gkedriver.NodePool) (func(), error) {
	groups := m.groupsFor(ctx)
	if groups == nil {
		return func() {}, nil
	}

	var changes []func()

	undo := func() {
		for _, revert := range slices.Backward(changes) {
			revert()
		}
	}

	for i := range pools {
		np := &pools[i]
		name := gkedriver.InstanceGroupName(np.Location, np.ClusterName, np.Name)

		for _, zone := range np.Zones() {
			revert, err := groups.SwapNodeGroupGCP(ctx, &computedriver.GCPInstanceGroupManager{
				Project:          np.GroupProject,
				Name:             name,
				Zone:             zone,
				TargetSize:       int(np.NodeCount),
				BaseInstanceName: np.BaseInstanceName(),
			})
			if err != nil {
				undo()

				return nil, err
			}

			changes = append(changes, revert)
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

// removeNodeGroups deletes the pool's instance group from each of zones. A group
// no node pool made, though it has the name, stays. The caller holds no lock.
func (m *Mock) removeNodeGroups(ctx context.Context, np *gkedriver.NodePool, zones []string) {
	groups := m.groupsFor(ctx)
	if groups == nil {
		return
	}

	name := gkedriver.InstanceGroupName(np.Location, np.ClusterName, np.Name)

	for _, zone := range zones {
		_ = groups.DeleteNodeGroupGCP(ctx, np.GroupProject, zone, name)
	}
}

// poolsOf returns the selected pool, or all pools for a cluster-wide change.
func (m *Mock) poolsOf(location, cluster, pool string) []gkedriver.NodePool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if pool == "" {
		return m.poolsWithLocked(location, cluster, nil, nil)
	}

	np, ok := m.nodePools.Get(nodePoolKey(location, cluster, pool))
	if !ok {
		return nil
	}

	return []gkedriver.NodePool{np}
}

// withGroupsResynced prepares the groups for the proposed pool changes before
// committing a GKE operation. Old zones stay in use until the change succeeds.
func (m *Mock) withGroupsResynced(
	ctx context.Context, location, cluster, pool string, plan func(*gkedriver.NodePool), change func() (*gkedriver.Operation, error),
) (*gkedriver.Operation, error) {
	if m.groupsFor(ctx) == nil {
		return change()
	}

	pools := m.poolsOf(location, cluster, pool)
	before := make([][]string, len(pools))

	for i := range pools {
		before[i] = pools[i].Zones()
		plan(&pools[i])
	}

	undo, err := m.createNodeGroups(ctx, pools)
	if err != nil {
		return nil, err
	}

	op, err := change()
	if err != nil {
		undo()

		return nil, err
	}

	for i := range pools {
		now := pools[i].Zones()
		gone := slices.DeleteFunc(before[i], func(z string) bool { return slices.Contains(now, z) })

		m.removeNodeGroups(ctx, &pools[i], gone)
	}

	return op, nil
}

func movePools(locations []string) func(*gkedriver.NodePool) {
	return func(np *gkedriver.NodePool) {
		if len(locations) > 0 {
			np.Locations = locations
		}
	}
}
