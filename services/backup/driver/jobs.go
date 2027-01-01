package driver

import (
	"context"
	"time"
)

// Job states shared by backup, copy and restore jobs. Backup and copy jobs start
// in CREATED, restore jobs in PENDING.
const (
	StateCreated   = "CREATED"
	StatePending   = "PENDING"
	StateRunning   = "RUNNING"
	StateAborted   = "ABORTED"
	StateCompleted = "COMPLETED"
	StateFailed    = "FAILED"
)

// MessageCategorySuccess is the message category of a completed job. The
// emulator knows no category for any other one.
const MessageCategorySuccess = "SUCCESS"

// BackupJob is one backup job as observed at read time.
type BackupJob struct {
	BackupJobID        string            `json:"backupJobId"`
	BackupVaultName    string            `json:"backupVaultName"`
	BackupVaultArn     string            `json:"backupVaultArn"`
	RecoveryPointArn   string            `json:"recoveryPointArn,omitempty"`
	ResourceArn        string            `json:"resourceArn"`
	ResourceType       string            `json:"resourceType"`
	ResourceName       string            `json:"resourceName,omitempty"`
	IamRoleArn         string            `json:"iamRoleArn"`
	Lifecycle          *Lifecycle        `json:"lifecycle,omitempty"`
	BackupOptions      map[string]string `json:"backupOptions,omitempty"`
	EncryptionKeyArn   string            `json:"encryptionKeyArn,omitempty"`
	IsEncrypted        bool              `json:"isEncrypted,omitempty"`
	BackupSizeInBytes  int64             `json:"backupSizeInBytes,omitempty"`
	CreationDate       time.Time         `json:"creationDate"`
	StartBy            time.Time         `json:"startBy"`
	ExpectedCompletion time.Time         `json:"expectedCompletion"`

	// The members below are derived from the job's timeline on every read.
	State          string     `json:"-"`
	StatusMessage  string     `json:"-"`
	InitiationDate *time.Time `json:"-"`
	CompletionDate *time.Time `json:"-"`
	// PercentDone is 0 until the job has completed, and then 100.
	PercentDone     float64 `json:"-"`
	MessageCategory string  `json:"-"`
}

// CopyJob is one copy job as observed at read time.
type CopyJob struct {
	CopyJobID                   string     `json:"copyJobId"`
	SourceBackupVaultArn        string     `json:"sourceBackupVaultArn"`
	SourceRecoveryPointArn      string     `json:"sourceRecoveryPointArn"`
	DestinationBackupVaultArn   string     `json:"destinationBackupVaultArn"`
	DestinationRecoveryPointArn string     `json:"destinationRecoveryPointArn,omitempty"`
	DestinationLifecycle        *Lifecycle `json:"destinationLifecycle,omitempty"`
	ResourceArn                 string     `json:"resourceArn"`
	ResourceType                string     `json:"resourceType"`
	ResourceName                string     `json:"resourceName,omitempty"`
	IamRoleArn                  string     `json:"iamRoleArn"`
	BackupSizeInBytes           int64      `json:"backupSizeInBytes,omitempty"`
	CreationDate                time.Time  `json:"creationDate"`

	State           string     `json:"-"`
	StatusMessage   string     `json:"-"`
	CompletionDate  *time.Time `json:"-"`
	MessageCategory string     `json:"-"`
}

// RestoreJob is one restore job as observed at read time. CreatedResourceArn is
// reported once the job has completed.
type RestoreJob struct {
	RestoreJobID              string            `json:"restoreJobId"`
	RecoveryPointArn          string            `json:"recoveryPointArn"`
	RecoveryPointCreationDate time.Time         `json:"recoveryPointCreationDate"`
	BackupVaultName           string            `json:"backupVaultName"`
	BackupVaultArn            string            `json:"backupVaultArn"`
	SourceResourceArn         string            `json:"sourceResourceArn"`
	CreatedResourceArn        string            `json:"createdResourceArn,omitempty"`
	ResourceType              string            `json:"resourceType"`
	IamRoleArn                string            `json:"iamRoleArn,omitempty"`
	Metadata                  map[string]string `json:"metadata,omitempty"`
	BackupSizeInBytes         int64             `json:"backupSizeInBytes,omitempty"`
	CreationDate              time.Time         `json:"creationDate"`

	Status         string     `json:"-"`
	StatusMessage  string     `json:"-"`
	CompletionDate *time.Time `json:"-"`
	PercentDone    float64    `json:"-"`
}

// StartBackupJobInput is the input to StartBackupJob.
type StartBackupJobInput struct {
	BackupVaultName       string
	ResourceArn           string
	IamRoleArn            string
	IdempotencyToken      string
	StartWindowMinutes    *int64
	CompleteWindowMinutes *int64
	Lifecycle             *Lifecycle
	RecoveryPointTags     map[string]string
	BackupOptions         map[string]string
	// Index is ENABLED or DISABLED, or empty for none.
	Index                            string
	LogicallyAirGappedBackupVaultArn string
}

// StartCopyJobInput is the input to StartCopyJob.
type StartCopyJobInput struct {
	RecoveryPointArn          string
	SourceBackupVaultName     string
	DestinationBackupVaultArn string
	IamRoleArn                string
	IdempotencyToken          string
	Lifecycle                 *Lifecycle
}

// StartRestoreJobInput is the input to StartRestoreJob. A nil Metadata means the
// caller sent none.
type StartRestoreJobInput struct {
	RecoveryPointArn       string
	Metadata               map[string]string
	IamRoleArn             string
	IdempotencyToken       string
	ResourceType           string
	CopySourceTagsToTarget bool
}

// JobFilter narrows the job lists. A zero member does not filter, and neither
// does a nil JobFilter. VaultName
// applies to backup jobs, DestinationVaultArn and SourceRecoveryPointArn to copy
// jobs, and the RecoveryPointCreated bounds to restore jobs.
type JobFilter struct {
	AccountID              string
	State                  string
	ResourceArn            string
	ResourceType           string
	MessageCategory        string
	ParentJobID            string
	RestoreTestingPlanArn  string
	VaultName              string
	DestinationVaultArn    string
	SourceRecoveryPointArn string

	CreatedAfter               time.Time
	CreatedBefore              time.Time
	CompleteAfter              time.Time
	CompleteBefore             time.Time
	RecoveryPointCreatedAfter  time.Time
	RecoveryPointCreatedBefore time.Time
}

// Jobs is the backup, copy and restore job surface.
type Jobs interface {
	StartBackupJob(ctx context.Context, in *StartBackupJobInput) (*BackupJob, error)
	DescribeBackupJob(ctx context.Context, id string) (*BackupJob, error)
	ListBackupJobs(ctx context.Context, filter *JobFilter, page Page) (jobs []*BackupJob, nextToken string, err error)
	StopBackupJob(ctx context.Context, id string) error

	StartCopyJob(ctx context.Context, in *StartCopyJobInput) (*CopyJob, error)
	DescribeCopyJob(ctx context.Context, id string) (*CopyJob, error)
	ListCopyJobs(ctx context.Context, filter *JobFilter, page Page) (jobs []*CopyJob, nextToken string, err error)

	StartRestoreJob(ctx context.Context, in *StartRestoreJobInput) (*RestoreJob, error)
	DescribeRestoreJob(ctx context.Context, id string) (*RestoreJob, error)
	ListRestoreJobs(ctx context.Context, filter *JobFilter, page Page) (jobs []*RestoreJob, nextToken string, err error)
	// ListRestoreJobsByProtectedResource lists the restores of filter.ResourceArn.
	ListRestoreJobsByProtectedResource(
		ctx context.Context, filter *JobFilter, page Page) (jobs []*RestoreJob, nextToken string, err error)
	// GetRestoreJobMetadata returns the metadata StartRestoreJob was called with.
	GetRestoreJobMetadata(ctx context.Context, id string) (map[string]string, error)
}
