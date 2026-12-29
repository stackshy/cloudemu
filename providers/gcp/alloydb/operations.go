package alloydb

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	verbCreate   = "create"
	verbUpdate   = "update"
	verbDelete   = "delete"
	verbPromote  = "promote"
	verbRestore  = "restore"
	verbFailover = "failover"
	verbRestart  = "restart"
)

// The describe functions of the methods marked //cloudemu:operation. An
// operation is in the location the request addressed. A library call has none:
// its operation is in the location of the resource, or in the default region
// when the call deleted a cluster or a backup.

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createClusterOperation(ctx context.Context, _ rdsdriver.ClusterConfig, out *rdsdriver.Cluster) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, verbCreate, out)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createAlloyDBClusterOperation(
	ctx context.Context, _ rdsdriver.AlloyDBClusterConfig, out *rdsdriver.Cluster,
) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, verbCreate, out)
}

func (m *Mock) createSecondaryClusterOperation(
	ctx context.Context, _ rdsdriver.SecondaryClusterConfig, out *rdsdriver.Cluster,
) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, verbCreate, out)
}

func (m *Mock) promoteClusterOperation(ctx context.Context, _ string, out *rdsdriver.Cluster) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, verbPromote, out)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) modifyClusterOperation(
	ctx context.Context, _ string, _ rdsdriver.ModifyInstanceInput, out *rdsdriver.Cluster,
) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, verbUpdate, out)
}

func (m *Mock) restoreClusterFromSnapshotOperation(
	ctx context.Context, _ rdsdriver.RestoreClusterInput, out *rdsdriver.Cluster,
) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, verbRestore, out)
}

func (m *Mock) deleteClusterOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.operation(ctx, verbDelete, m.opts.Region, "/clusters/"+id, nil)
}

func (m *Mock) deleteAlloyDBClusterOperation(ctx context.Context, id string, _ bool) (opdriver.Start, bool) {
	return m.deleteClusterOperation(ctx, id)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createInstanceOperation(ctx context.Context, _ rdsdriver.InstanceConfig, out *rdsdriver.Instance) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, verbCreate, out)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createAlloyDBInstanceOperation(
	ctx context.Context, _ rdsdriver.AlloyDBInstanceConfig, out *rdsdriver.Instance,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, verbCreate, out)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) modifyInstanceOperation(
	ctx context.Context, _ string, _ rdsdriver.ModifyInstanceInput, out *rdsdriver.Instance,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, verbUpdate, out)
}

func (m *Mock) failoverInstanceOperation(ctx context.Context, _, _ string, out *rdsdriver.Instance) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, verbFailover, out)
}

func (m *Mock) restartInstanceOperation(ctx context.Context, _, _ string, out *rdsdriver.Instance) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, verbRestart, out)
}

func (m *Mock) rebootInstanceOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	insts, err := m.DescribeInstances(ctx, []string{id})
	if err != nil {
		return opdriver.Start{}, false
	}

	return m.instanceOperation(ctx, verbRestart, &insts[0])
}

// deleteInstanceOperation is false for a bare instance name: only the deleted
// instance knew its cluster, so there is no resource name to report.
func (m *Mock) deleteInstanceOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	cluster, instance, composite := splitInstanceKey(id)
	if !composite {
		return opdriver.Start{}, false
	}

	return m.operation(ctx, verbDelete, m.locationOf(cluster), "/clusters/"+cluster+"/instances/"+instance, nil)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createClusterSnapshotOperation(
	ctx context.Context, _ rdsdriver.ClusterSnapshotConfig, out *rdsdriver.ClusterSnapshot,
) (opdriver.Start, bool) {
	return m.operation(ctx, verbCreate, m.locationOf(out.ClusterID), "/backups/"+out.ID, out)
}

func (m *Mock) updateAlloyDBBackupOperation(
	ctx context.Context, _ string, _ rdsdriver.AlloyDBBackupUpdate, out *rdsdriver.ClusterSnapshot,
) (opdriver.Start, bool) {
	return m.operation(ctx, verbUpdate, m.locationOf(out.ClusterID), "/backups/"+out.ID, out)
}

func (m *Mock) deleteClusterSnapshotOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.operation(ctx, verbDelete, m.opts.Region, "/backups/"+id, nil)
}

func (m *Mock) clusterOperation(ctx context.Context, verb string, c *rdsdriver.Cluster) (opdriver.Start, bool) {
	info, err := m.AlloyDBClusterInfo(ctx, c.ID)
	if err != nil {
		return opdriver.Start{}, false
	}

	return m.operation(ctx, verb, m.locationOf(c.ID), "/clusters/"+c.ID, rdsdriver.AlloyDBClusterResult{Cluster: *c, Info: *info})
}

func (m *Mock) instanceOperation(ctx context.Context, verb string, inst *rdsdriver.Instance) (opdriver.Start, bool) {
	info, err := m.AlloyDBInstanceInfo(ctx, inst.ClusterID, inst.ID)
	if err != nil {
		return opdriver.Start{}, false
	}

	return m.operation(ctx, verb, m.locationOf(inst.ClusterID), "/clusters/"+inst.ClusterID+"/instances/"+inst.ID,
		rdsdriver.AlloyDBInstanceResult{Instance: *inst, Info: *info})
}

// locationOf is clusterLocation for a caller that holds no lock.
func (m *Mock) locationOf(cluster string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.clusterLocation(cluster)
}

// operation describes the operation that did verb on the resource at path
// below its location. result is nil for a delete.
func (m *Mock) operation(ctx context.Context, verb, location, path string, result any) (opdriver.Start, bool) {
	parent := scope.LocationOr(ctx, m.opts.ProjectID, location)
	start := opdriver.Start{
		Name:    parent + "/operations/" + idgen.GCPOperationID(m.opts.Clock.Now()),
		Service: rdsdriver.AlloyDBOperationService,
		Parent:  parent,
		Type:    verb,
		Target:  parent + path,
	}

	if result == nil {
		return start, true
	}

	raw, err := json.Marshal(result)
	if err != nil {
		return opdriver.Start{}, false
	}

	start.Result = raw

	return start, true
}
