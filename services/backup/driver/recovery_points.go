package driver

import (
	"context"
	"time"
)

// Recovery point statuses the emulator reports.
const (
	RecoveryPointCreating  = "CREATING"
	RecoveryPointCompleted = "COMPLETED"
	RecoveryPointExpired   = "EXPIRED"
	RecoveryPointDeleting  = "DELETING"
)

// Storage classes of a recovery point.
const (
	StorageClassWarm = "WARM"
	StorageClassCold = "COLD"
)

// RecoveryPoint is one backup held in a vault. RecoveryPointArn is the native
// snapshot's ARN for resource types AWS Backup does not fully manage (EBS, RDS,
// Aurora), and an arn:aws:backup recovery-point ARN otherwise.
type RecoveryPoint struct {
	RecoveryPointArn     string            `json:"recoveryPointArn"`
	BackupVaultName      string            `json:"backupVaultName"`
	BackupVaultArn       string            `json:"backupVaultArn"`
	SourceBackupVaultArn string            `json:"sourceBackupVaultArn,omitempty"`
	ResourceArn          string            `json:"resourceArn"`
	ResourceType         string            `json:"resourceType"`
	ResourceName         string            `json:"resourceName,omitempty"`
	IamRoleArn           string            `json:"iamRoleArn,omitempty"`
	BackupSizeInBytes    int64             `json:"backupSizeInBytes,omitempty"`
	EncryptionKeyArn     string            `json:"encryptionKeyArn,omitempty"`
	IsEncrypted          bool              `json:"isEncrypted,omitempty"`
	Lifecycle            *Lifecycle        `json:"lifecycle,omitempty"`
	Tags                 map[string]string `json:"tags,omitempty"`
	RestoreMetadata      map[string]string `json:"restoreMetadata,omitempty"`
	CreationDate         time.Time         `json:"creationDate"`
	// CompletionDate is when the job that writes the recovery point finishes. It
	// lies in the future while that job is still running.
	CompletionDate  time.Time  `json:"completionDate"`
	LastRestoreTime *time.Time `json:"lastRestoreTime,omitempty"`

	// The members below are derived on every read.
	Status              string     `json:"-"`
	StorageClass        string     `json:"-"`
	MoveToColdStorageAt *time.Time `json:"-"`
	DeleteAt            *time.Time `json:"-"`
}

// RecoveryPointFilter narrows ListRecoveryPointsByBackupVault. A zero member
// does not filter.
type RecoveryPointFilter struct {
	ResourceArn    string
	ResourceType   string
	BackupPlanID   string
	ParentArn      string
	VaultAccountID string
	CreatedAfter   time.Time
	CreatedBefore  time.Time
}

// ProtectedResource is a resource with at least one completed recovery point.
// The LatestRestore members are zero when it was never restored.
type ProtectedResource struct {
	ResourceArn          string
	ResourceType         string
	ResourceName         string
	LastBackupTime       time.Time
	LastBackupVaultArn   string
	LastRecoveryPointArn string

	LatestRestoreJobCreationDate           time.Time
	LatestRestoreRecoveryPointCreationDate time.Time
	LatestRestoreExecutionTimeMinutes      *int64
}

// RecoveryPoints is the recovery point and protected resource surface.
type RecoveryPoints interface {
	DescribeRecoveryPoint(ctx context.Context, vaultName, recoveryPointArn string) (*RecoveryPoint, error)
	DeleteRecoveryPoint(ctx context.Context, vaultName, recoveryPointArn string) error
	UpdateRecoveryPointLifecycle(ctx context.Context, vaultName, recoveryPointArn string, lifecycle *Lifecycle) (*RecoveryPoint, error)
	// GetRecoveryPointRestoreMetadata returns a recovery point with its RestoreMetadata.
	GetRecoveryPointRestoreMetadata(ctx context.Context, vaultName, recoveryPointArn string) (*RecoveryPoint, error)
	ListRecoveryPointsByBackupVault(
		ctx context.Context, vaultName string, filter *RecoveryPointFilter, page Page,
	) (points []*RecoveryPoint, nextToken string, err error)
	ListRecoveryPointsByResource(ctx context.Context, resourceArn string, page Page) (points []*RecoveryPoint, nextToken string, err error)

	// GetSupportedResourceTypes lists the resource types AWS Backup supports.
	GetSupportedResourceTypes(ctx context.Context) ([]string, error)
	ListProtectedResources(ctx context.Context, page Page) (resources []*ProtectedResource, nextToken string, err error)
	ListProtectedResourcesByBackupVault(
		ctx context.Context, vaultName string, page Page) (resources []*ProtectedResource, nextToken string, err error)
	DescribeProtectedResource(ctx context.Context, resourceArn string) (*ProtectedResource, error)
}
