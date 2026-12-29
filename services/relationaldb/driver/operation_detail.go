package driver

import "context"

// CloudSQLOperationService is the Service of the operations Cloud SQL records.
const CloudSQLOperationService = "sqladmin"

// OperationDetail is the request detail a Cloud SQL operation reports besides
// its type and target.
type OperationDetail struct {
	// Instance is the instance the operation worked on or created. An
	// operations list can ask for one instance's operations.
	Instance string `json:"instance"`
	// BackupRunID is the backup run of a backup, a restore or a backup delete.
	BackupRunID string `json:"backupRunId,omitempty"`
}

// ReplicaReplication starts and stops replication on a read replica. The
// replica keeps running either way. An instance that is not a read replica is
// an InvalidArgument error. Cloud SQL implements it.
type ReplicaReplication interface {
	StartReplica(ctx context.Context, id string) error
	StopReplica(ctx context.Context, id string) error
}

// InstanceBackups deletes a backup run through the instance it belongs to. A
// run of another instance is a NotFound error. Cloud SQL implements it.
type InstanceBackups interface {
	DeleteBackupRun(ctx context.Context, instanceID, backupRunID string) error
}
