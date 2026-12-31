package cloudsql

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The operationType values of a Cloud SQL operation.
const (
	opCreate         = "CREATE"
	opUpdate         = "UPDATE"
	opDelete         = "DELETE"
	opRestart        = "RESTART"
	opBackup         = "BACKUP_VOLUME"
	opRestore        = "RESTORE_VOLUME"
	opCreateDatabase = "CREATE_DATABASE"
	opUpdateDatabase = "UPDATE_DATABASE"
	opDeleteDatabase = "DELETE_DATABASE"
	opCreateUser     = "CREATE_USER"
	opUpdateUser     = "UPDATE_USER"
	opDeleteUser     = "DELETE_USER"
	opCreateSslCert  = "CREATE_SSL_CERT"
	opDeleteSslCert  = "DELETE_SSL_CERT"
	opClone          = "CLONE"
	opFailover       = "FAILOVER"
	opPromoteReplica = "PROMOTE_REPLICA"
	opStartReplica   = "START_REPLICA"
	opStopReplica    = "STOP_REPLICA"
)

// The describe functions of the methods marked //cloudemu:operation.
// DeleteSnapshot gets no instance, so only DeleteBackupRun leaves a record.

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createInstanceOperation(
	ctx context.Context, _ rdsdriver.InstanceConfig, out *rdsdriver.Instance,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opCreate, out.ID)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) modifyInstanceOperation(
	ctx context.Context, id string, _ rdsdriver.ModifyInstanceInput, _ *rdsdriver.Instance,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opUpdate, id)
}

func (m *Mock) deleteInstanceOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opDelete, id)
}

func (m *Mock) startInstanceOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opUpdate, id)
}

func (m *Mock) stopInstanceOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opUpdate, id)
}

func (m *Mock) rebootInstanceOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opRestart, id)
}

func (m *Mock) createSnapshotOperation(
	ctx context.Context, _ rdsdriver.SnapshotConfig, out *rdsdriver.Snapshot,
) (opdriver.Start, bool) {
	return m.backupOperation(ctx, opBackup, out.InstanceID, out.ID)
}

func (m *Mock) deleteBackupRunOperation(ctx context.Context, instanceID, backupRunID string) (opdriver.Start, bool) {
	return m.backupOperation(ctx, opDelete, instanceID, backupRunID)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) restoreInstanceFromSnapshotOperation(
	ctx context.Context, _ rdsdriver.RestoreInstanceInput, out *rdsdriver.Instance,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opCreate, out.ID)
}

func (m *Mock) restoreBackupOperation(
	ctx context.Context, targetInstanceID, backupRunID string, _ *rdsdriver.Instance,
) (opdriver.Start, bool) {
	if _, local, ok := scope.Split(backupRunID); ok {
		backupRunID = local
	}

	return m.operation(ctx, opRestore, "instances/"+targetInstanceID, targetInstanceID,
		rdsdriver.OperationDetail{Instance: targetInstanceID, BackupRunID: backupRunID})
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createDatabaseOperation(
	ctx context.Context, cfg rdsdriver.DatabaseConfig, _ *rdsdriver.Database,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opCreateDatabase, cfg.Server)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) updateDatabaseOperation(
	ctx context.Context, cfg rdsdriver.DatabaseConfig, _ *rdsdriver.Database,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opUpdateDatabase, cfg.Server)
}

func (m *Mock) deleteDatabaseOperation(ctx context.Context, instance, _ string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opDeleteDatabase, instance)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createUserOperation(ctx context.Context, cfg rdsdriver.UserConfig, _ *rdsdriver.User) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opCreateUser, cfg.Instance)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) updateUserOperation(ctx context.Context, cfg rdsdriver.UserConfig, _ *rdsdriver.User) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opUpdateUser, cfg.Instance)
}

func (m *Mock) deleteUserOperation(ctx context.Context, instance, _ string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opDeleteUser, instance)
}

func (m *Mock) deleteUserAtHostOperation(ctx context.Context, instance, _, _ string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opDeleteUser, instance)
}

func (m *Mock) createSslCertOperation(
	ctx context.Context, cfg rdsdriver.SslCertConfig, _ *rdsdriver.SslCert,
) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opCreateSslCert, cfg.Instance)
}

func (m *Mock) deleteSslCertOperation(ctx context.Context, instance, _ string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opDeleteSslCert, instance)
}

func (m *Mock) cloneInstanceOperation(ctx context.Context, _, destID string, _ *rdsdriver.Instance) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opClone, destID)
}

func (m *Mock) failoverInstanceOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opFailover, id)
}

func (m *Mock) failoverInstanceAtVersionOperation(ctx context.Context, id string, _ int64) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opFailover, id)
}

func (m *Mock) promoteReplicaOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opPromoteReplica, id)
}

func (m *Mock) startReplicaOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opStartReplica, id)
}

func (m *Mock) stopReplicaOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.instanceOperation(ctx, opStopReplica, id)
}

func (m *Mock) instanceOperation(ctx context.Context, opType, instance string) (opdriver.Start, bool) {
	return m.operation(ctx, opType, "instances/"+instance, instance, rdsdriver.OperationDetail{Instance: instance})
}

func (m *Mock) backupOperation(ctx context.Context, opType, instance, backupRunID string) (opdriver.Start, bool) {
	return m.operation(ctx, opType, "instances/"+instance+"/backupRuns/"+backupRunID, backupRunID,
		rdsdriver.OperationDetail{Instance: instance, BackupRunID: backupRunID})
}

// operation describes the operation of type opType on the resource at path
// below the project the request addressed.
func (m *Mock) operation(
	ctx context.Context, opType, path, targetID string, detail rdsdriver.OperationDetail,
) (opdriver.Start, bool) {
	raw, err := json.Marshal(detail)
	if err != nil {
		return opdriver.Start{}, false
	}

	parent := "projects/" + scope.ProjectOr(ctx, m.opts.ProjectID)

	return opdriver.Start{
		Name:     parent + "/operations/" + idgen.GCPOperationID(m.opts.Clock.Now()),
		Service:  rdsdriver.CloudSQLOperationService,
		Parent:   parent,
		Type:     opType,
		Target:   parent + "/" + path,
		TargetID: targetID,
		Detail:   raw,
	}, true
}
