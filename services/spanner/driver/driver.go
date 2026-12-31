// Package driver defines the portable interface for the Google Cloud Spanner
// admin control plane (spanner.googleapis.com/v1). It is control-plane only:
// instances, databases, backups, database roles, the built-in instance
// configurations, and the long-running operations the mutating RPCs return, so it
// is independent of the other database drivers. The SQL data plane
// (sessions/read/executeSql/commit), custom instance configs, backup schedules
// and instance partitions are out of scope.
//
// Spanner is a global service: instances live directly under a project
// (projects/{p}/instances/{i}), not under a location. Full resource names follow
// the GCP convention:
//
//	projects/{p}/instances/{i}
//	projects/{p}/instances/{i}/databases/{d}
//	projects/{p}/instances/{i}/operations/{op}
package driver

import (
	"context"
	"time"
)

// Resource lifecycle states. CloudEmu completes every mutation synchronously, so
// a created instance or database reports READY immediately (real Spanner passes
// briefly through CREATING); the constant is retained for parity and tests.
const (
	StateReady    = "READY"
	StateCreating = "CREATING"
)

// Instance editions and types. A request that leaves them unset gets
// EditionStandard and InstanceTypeProvisioned.
const (
	EditionStandard       = "STANDARD"
	EditionEnterprise     = "ENTERPRISE"
	EditionEnterprisePlus = "ENTERPRISE_PLUS"

	InstanceTypeProvisioned = "PROVISIONED"
	InstanceTypeFree        = "FREE_INSTANCE"
)

// DefaultVersionRetentionPeriod is what a new database reports until
// version_retention_period is set through DDL.
const DefaultVersionRetentionPeriod = "1h"

// Long-running operation types.
const (
	OpCreateInstance  = "create-instance"
	OpUpdateInstance  = "update-instance"
	OpCreateDatabase  = "create-database"
	OpUpdateDatabase  = "update-database"
	OpUpdateDdl       = "update-ddl"
	OpRestoreDatabase = "restore-database"
	OpCreateBackup    = "create-backup"
	OpCopyBackup      = "copy-backup"
)

// DialectGoogleStandardSQL is the default database dialect when a create request
// leaves databaseDialect unset, matching real Spanner.
const DialectGoogleStandardSQL = "GOOGLE_STANDARD_SQL"

// ProcessingUnitsPerNode is the fixed Spanner ratio: one node equals 1000
// processing units. Whichever of nodeCount / processingUnits a create or update
// sets, the other is derived from it through this ratio.
const ProcessingUnitsPerNode = 1000

// Instance is a Spanner instance.
type Instance struct {
	Name            string // projects/{p}/instances/{i}
	Config          string // projects/{p}/instanceConfigs/{c}
	DisplayName     string
	NodeCount       int64
	ProcessingUnits int64
	State           string
	Labels          map[string]string
	CreateTime      time.Time
	UpdateTime      time.Time

	Edition                   string
	InstanceType              string
	DefaultBackupScheduleType string // empty until a request sets it

	Autoscaling *AutoscalingConfig // nil for fixed capacity
}

// AutoscalingConfig turns on autoscaling, which makes NodeCount and
// ProcessingUnits output only.
type AutoscalingConfig struct {
	Limits     AutoscalingLimits
	Targets    AutoscalingTargets
	Asymmetric []AsymmetricAutoscalingOption
}

// AutoscalingLimits bounds the capacity. Each bound is given in nodes or in
// processing units, not both.
type AutoscalingLimits struct {
	MinNodes           int64
	MaxNodes           int64
	MinProcessingUnits int64
	MaxProcessingUnits int64
}

// AutoscalingTargets are utilization percentages. A zero CPU target is off.
type AutoscalingTargets struct {
	HighPriorityCPU int64
	TotalCPU        int64
	Storage         int64
}

// AsymmetricAutoscalingOption scales one read-only replica location on its own.
type AsymmetricAutoscalingOption struct {
	Location  string
	Overrides *AutoscalingOverrides
}

// AutoscalingOverrides replaces parts of the top-level config for a replica.
type AutoscalingOverrides struct {
	Limits                 *AutoscalingLimits
	HighPriorityCPU        int64
	TotalCPU               int64
	DisableHighPriorityCPU bool
	DisableTotalCPU        bool
}

// CreateInstanceConfig is the input to CreateInstance. At most one of NodeCount
// or ProcessingUnits is expected to be set; the implementation derives the other.
type CreateInstanceConfig struct {
	Name            string // full resource name projects/{p}/instances/{i}
	Config          string
	DisplayName     string
	NodeCount       int64
	ProcessingUnits int64
	Labels          map[string]string

	Edition                   string
	InstanceType              string
	DefaultBackupScheduleType string

	Autoscaling *AutoscalingConfig
}

// UpdateInstanceConfig is the input to UpdateInstance. FieldMask holds the
// normalized (lowercased, snake/camel-insensitive) field tokens from the
// request's fieldMask; when empty the update applies presence heuristics.
type UpdateInstanceConfig struct {
	DisplayName     string
	NodeCount       int64
	ProcessingUnits int64
	Labels          map[string]string
	FieldMask       []string

	Edition                   string
	DefaultBackupScheduleType string

	Autoscaling *AutoscalingConfig
}

// Database is a Spanner database within an instance.
type Database struct {
	Name                   string // projects/{p}/instances/{i}/databases/{d}
	State                  string
	DatabaseDialect        string
	VersionRetentionPeriod string
	EnableDropProtection   bool
	DDL                    []string // accumulated DDL statements
	CreateTime             time.Time

	DefaultLeader       string // the default_leader database option, when set
	EarliestVersionTime time.Time
	KMSKeyName          string
	KMSKeyNames         []string
	RestoreInfo         *RestoreInfo // set on a database restored from a backup
}

// RestoreInfo records the backup a database was restored from.
type RestoreInfo struct {
	Backup         string
	SourceDatabase string
	VersionTime    time.Time
	CreateTime     time.Time
}

// CreateDatabaseConfig is the input to CreateDatabase.
type CreateDatabaseConfig struct {
	Parent          string // projects/{p}/instances/{i}
	Name            string // full resource name projects/{p}/instances/{i}/databases/{d}
	DatabaseDialect string
	ExtraStatements []string
	KMSKeyName      string
	KMSKeyNames     []string
}

// UpdateDatabaseConfig is the input to UpdateDatabase. FieldMask holds the
// normalized updateMask tokens; only enable_drop_protection can be updated.
type UpdateDatabaseConfig struct {
	EnableDropProtection bool
	FieldMask            []string
}

// UpdateDdlConfig is the input to ApplyDatabaseDdl. An empty OperationID gets a
// generated one.
type UpdateDdlConfig struct {
	Statements  []string
	OperationID string
}

// Backup is a Spanner database backup.
type Backup struct {
	Name            string // projects/{p}/instances/{i}/backups/{b}
	Database        string
	DatabaseDialect string
	State           string
	CreateTime      time.Time
	VersionTime     time.Time
	ExpireTime      time.Time
	MaxExpireTime   time.Time // a copy keeps its source's
	DDL             []string  // schema captured when the backup was taken
	DefaultLeader   string
	Retention       string
	KMSKeyName      string
	KMSKeyNames     []string
}

// CreateBackupConfig is the input to CreateBackup.
type CreateBackupConfig struct {
	Name        string // full backup resource name
	Database    string
	ExpireTime  time.Time
	VersionTime time.Time // zero means now
}

// CopyBackupConfig is the input to CopyBackup.
type CopyBackupConfig struct {
	Name         string // full name of the new backup
	SourceBackup string
	ExpireTime   time.Time
}

// InstanceConfig is a built-in instance configuration.
type InstanceConfig struct {
	Name          string // projects/{p}/instanceConfigs/{c}
	DisplayName   string
	QuorumType    string // REGION, DUAL_REGION or MULTI_REGION
	Replicas      []Replica
	LeaderOptions []string
}

// Replica is one replica placement of an instance configuration.
type Replica struct {
	Location      string
	Type          string // READ_WRITE, READ_ONLY or WITNESS
	DefaultLeader bool
}

// Operation is a completed long-running operation. Every CloudEmu mutation
// finishes synchronously, so Done is always true. It keeps the resource as it
// was when the operation finished, which a poll replays.
type Operation struct {
	Name       string // {resource}/operations/{op}
	Done       bool
	TargetName string // the resource the operation acted on
	Type       string // one of the Op* constants

	Seq          uint64 // creation order
	StartTime    time.Time
	EndTime      time.Time
	Instance     *Instance
	Database     *Database
	Backup       *Backup
	Statements   []string // update-ddl
	UpdateMask   []string // update-database
	SourceBackup string   // copy-backup
}

// Spanner is the control-plane interface a provider implements.
//
//cloudemu:primary
type Spanner interface {
	// CreateInstance provisions a new instance (returns a completed LRO).
	CreateInstance(ctx context.Context, cfg CreateInstanceConfig) (*Instance, *Operation, error)
	// GetInstance returns an instance by full resource name.
	GetInstance(ctx context.Context, name string) (*Instance, error)
	// ListInstances returns every instance in a project.
	ListInstances(ctx context.Context, project string) ([]Instance, error)
	// UpdateInstance applies a masked update to an instance (returns a completed LRO).
	UpdateInstance(ctx context.Context, name string, cfg UpdateInstanceConfig) (*Instance, *Operation, error)
	// DeleteInstance removes an instance and its databases (synchronous). It
	// fails while the instance has backups or a drop-protected database.
	DeleteInstance(ctx context.Context, name string) error

	// CreateDatabase provisions a database under an instance (returns a completed LRO).
	CreateDatabase(ctx context.Context, cfg CreateDatabaseConfig) (*Database, *Operation, error)
	// GetDatabase returns a database by full resource name.
	GetDatabase(ctx context.Context, name string) (*Database, error)
	// ListDatabases returns every database under an instance (parent).
	ListDatabases(ctx context.Context, parent string) ([]Database, error)
	// UpdateDatabase updates database settings (returns a completed LRO).
	UpdateDatabase(ctx context.Context, name string, cfg UpdateDatabaseConfig) (*Database, *Operation, error)
	// UpdateDatabaseDdl appends DDL statements to a database (returns a completed LRO).
	UpdateDatabaseDdl(ctx context.Context, name string, statements []string) (*Database, *Operation, error)
	// ApplyDatabaseDdl is UpdateDatabaseDdl with a caller-chosen operation id.
	ApplyDatabaseDdl(ctx context.Context, name string, cfg UpdateDdlConfig) (*Database, *Operation, error)
	// GetDatabaseDdl returns a database's accumulated DDL statements.
	GetDatabaseDdl(ctx context.Context, name string) ([]string, error)
	// DropDatabase deletes a database (synchronous). It fails while drop
	// protection is on.
	DropDatabase(ctx context.Context, name string) error
	// ListDatabaseRoles returns the role names of a database.
	ListDatabaseRoles(ctx context.Context, database string) ([]string, error)
	// RestoreDatabase creates a database from a backup (returns a completed LRO).
	RestoreDatabase(ctx context.Context, name, backup string) (*Database, *Operation, error)

	// CreateBackup backs up a database (returns a completed LRO).
	CreateBackup(ctx context.Context, cfg *CreateBackupConfig) (*Backup, *Operation, error)
	// CopyBackup copies a backup (returns a completed LRO).
	CopyBackup(ctx context.Context, cfg CopyBackupConfig) (*Backup, *Operation, error)
	// GetBackup returns a backup by full resource name.
	GetBackup(ctx context.Context, name string) (*Backup, error)
	// ListBackups returns every backup under an instance (parent).
	ListBackups(ctx context.Context, parent string) ([]Backup, error)
	// UpdateBackupExpireTime moves a backup's expiration.
	UpdateBackupExpireTime(ctx context.Context, name string, expire time.Time) (*Backup, error)
	// DeleteBackup deletes a backup.
	DeleteBackup(ctx context.Context, name string) error

	// ListInstanceConfigs returns the built-in instance configurations.
	ListInstanceConfigs(ctx context.Context, project string) ([]InstanceConfig, error)
	// GetInstanceConfig returns one instance configuration by full name.
	GetInstanceConfig(ctx context.Context, name string) (*InstanceConfig, error)

	// GetOperation resolves a (done) long-running operation by name.
	GetOperation(ctx context.Context, name string) (*Operation, error)
	// ListOperations returns every operation on the resource named parent or
	// below it, newest first.
	ListOperations(ctx context.Context, parent string) ([]Operation, error)

	// OwnsInstance reports whether the instance with the full resource name exists
	// and HasInstances whether the project holds one. The server routes the
	// instances path, shared with Cloud SQL, by them.
	OwnsInstance(name string) bool
	HasInstances(project string) bool
}
