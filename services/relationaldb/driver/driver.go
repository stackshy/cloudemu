// Package driver defines the interface for relational-database service
// implementations (RDS, Cloud SQL, Azure SQL, …). The shape covers the lifecycle
// of a managed DB server (instance) plus the Aurora-style cluster grouping and
// snapshot/restore operations. It does not model the SQL surface itself;
// connection-string consumers are expected to point at a real engine.
package driver

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Lifecycle states. Mirrors the AWS RDS terminology since RDS is the
// most-feature-rich provider; Cloud SQL / Azure SQL implementations map their
// native states onto this set.
const (
	StateCreating  = "creating"
	StateAvailable = "available"
	StateModifying = "modifying"
	StateStarting  = "starting"
	StateStopping  = "stopping"
	StateStopped   = "stopped"
	StateRebooting = "rebooting"
	StateDeleting  = "deleting"
	StateBackingUp = "backing-up"
)

// Snapshot states.
const (
	SnapshotCreating  = "creating"
	SnapshotAvailable = "available"
)

// Azure Flexible Server high-availability modes. These map directly onto the
// Azure MySQL/PostgreSQL Flexible Server properties.highAvailability.mode enum.
const (
	HAModeDisabled      = "Disabled"
	HAModeSameZone      = "SameZone"
	HAModeZoneRedundant = "ZoneRedundant"
)

// HAEnabled reports whether an HA mode designates an active standby replica
// (SameZone or ZoneRedundant). It is the single source of truth for deriving
// MultiAZ and the HA (2x) cost signal from a mode string.
func HAEnabled(mode string) bool {
	return mode == HAModeSameZone || mode == HAModeZoneRedundant
}

// HAModeOr is mode, or when it is empty the mode multiAZ stands for.
func HAModeOr(mode string, multiAZ bool) string {
	switch {
	case mode != "":
		return mode
	case multiAZ:
		return HAModeZoneRedundant
	default:
		return HAModeDisabled
	}
}

// ValidHAMode reports whether mode is an accepted highAvailability.mode value.
// The empty string is valid: it means "not specified" (no HA change on an
// update, HA disabled on a create). Any other non-enum value is rejected, so a
// caller sending a bogus mode gets the same 400 real Azure returns.
func ValidHAMode(mode string) bool {
	switch mode {
	case "", HAModeDisabled, HAModeSameZone, HAModeZoneRedundant:
		return true
	default:
		return false
	}
}

// InstanceConfig configures a managed database instance.
type InstanceConfig struct {
	ID            string
	Engine        string // "mysql", "postgres", "aurora-mysql", "aurora-postgresql", …
	EngineVersion string
	InstanceClass string // "db.t3.micro", …
	// SKUTier is the Azure Flexible Server compute tier
	// ("Burstable"/"GeneralPurpose"/"MemoryOptimized") that pairs with
	// InstanceClass (the compute SKU name) to form the ARM sku object. It is an
	// Azure Flexible Server concept; empty for AWS/GCP, which have no tier split.
	SKUTier              string
	AllocatedStorage     int    // GiB
	StorageType          string // "gp2", "io1", …
	MasterUsername       string
	MasterUserPassword   string
	DBName               string // optional initial DB name
	Port                 int
	MultiAZ              bool
	PubliclyAccessible   bool
	VPCSecurityGroups    []string
	SubnetGroupName      string
	DBParameterGroupName string
	OptionGroupName      string
	ClusterID            string // empty for standalone, set for Aurora cluster members
	AvailabilityZone     string
	// Location is the Azure region a managed server lives in (the ARM top-level
	// "location"). It is distinct from AvailabilityZone, which on Azure Flexible
	// Servers carries the compute zone id ("1"/"2"/"3"). Empty for AWS/GCP, which
	// derive region from the endpoint/self-link.
	Location string
	// PreferredBackupWindow/PreferredMaintenanceWindow are AWS RDS
	// CreateDBInstance attributes; empty means "use the provider's default",
	// mirroring how AllocatedStorage/StorageType/InstanceClass above are
	// already defaulted. Other engines leave them empty.
	PreferredBackupWindow      string
	PreferredMaintenanceWindow string
	// BackupRetentionPeriod is the AWS RDS CreateDBInstance attribute. Unlike
	// the two window fields above, 0 is a meaningful explicit value (it
	// disables automated backups; terraform-provider-aws's schema default is
	// 0), so it cannot be treated as "unset". Real RDS defaults it to 1 only
	// when the caller omits the parameter entirely: the wire layer, which can
	// see whether the parameter was present, applies that default before this
	// field is set. Other engines leave it zero/unused.
	BackupRetentionPeriod int
	// AutoMinorVersionUpgrade is the AWS RDS CreateDBInstance attribute (real RDS
	// defaults it to true when the caller omits it: the wire layer, which can
	// see whether the parameter was present, applies that default before this
	// field is set). Other engines leave it false/unused.
	AutoMinorVersionUpgrade bool
	// StorageEncrypted requests encryption-at-rest on the instance's storage
	// (AWS RDS StorageEncrypted); false for engines with no such flag.
	StorageEncrypted bool
	// KmsKeyId is the KMS key protecting an encrypted instance (AWS RDS
	// KmsKeyId). When StorageEncrypted is set and this is empty, RDS fills in
	// the account's default key; empty for unencrypted instances / other engines.
	KmsKeyID string
	// DeletionProtection guards a standalone instance from deletion while set
	// (AWS RDS DeletionProtection); defaults to false. For Aurora, protection is
	// managed at the cluster level, so this stays false on member instances.
	DeletionProtection bool
	// CopyTagsToSnapshot copies the instance's tags to its snapshots, and
	// EnabledLogExports lists the log types exported to CloudWatch Logs. Both
	// are AWS RDS attributes; other engines leave them unset.
	CopyTagsToSnapshot bool
	EnabledLogExports  []string
	// HighAvailabilityMode is the Azure Flexible Server HA mode
	// ("Disabled"/"SameZone"/"ZoneRedundant"); empty for engines with no such
	// concept. StandbyAvailabilityZone is the zone the standby replica runs in
	// when HA is enabled. Both drive the HA (2x) cost a discoverer prices on.
	HighAvailabilityMode    string
	StandbyAvailabilityZone string
	// ElasticPoolID is the Azure SQL elastic pool a database belongs to (the
	// pool's ARM resource ID); empty for standalone databases and non-Azure
	// engines.
	ElasticPoolID string
	// MasterInstanceName marks this instance as a read replica of the named
	// primary (Cloud SQL creates replicas via a normal insert with this field);
	// empty for a standalone primary.
	MasterInstanceName string
	// GCPDatabaseFlags / GCPBackupConfig / GCPIPConfig carry the Cloud SQL
	// settings sub-objects (databaseFlags, backupConfiguration, ipConfiguration)
	// as opaque JSON so they round-trip on Insert->Get. They are a Cloud SQL-only
	// concern; AWS RDS and Redshift never set or read them.
	GCPDatabaseFlags string
	GCPBackupConfig  string
	GCPIPConfig      string
	// GCPSettingsExtra carries every other Cloud SQL settings sub-field the wire
	// layer does not model explicitly (maintenanceWindow, insightsConfig,
	// locationPreference, connectorEnforcement, passwordValidationPolicy, …) as one
	// opaque JSON object, so they all round-trip on Insert->Get without the wire
	// layer modeling each. Cloud SQL-only; AWS RDS / Redshift never set it.
	GCPSettingsExtra string
	// GCPStorageAutoResize is the Cloud SQL settings.storageAutoResize flag, which
	// defaults to true on a real instance. A pointer so an omitted field means
	// "use the default" (true) rather than false; Cloud SQL-only, ignored by
	// AWS RDS / Redshift.
	GCPStorageAutoResize *bool
	// AzureFlex carries the Azure Flexible Server storage and backup toggles;
	// an empty field means "use the service default". Other engines ignore it.
	AzureFlex AzureFlexOptions
	Tags      map[string]string
	// Scope records where the resource lives (Azure subscription/resource
	// group). Zero for AWS/GCP and unscoped portable callers.
	Scope scope.Scope
}

// AzureFlexOptions are the Azure Database for MySQL Flexible Server
// EnableStatusEnum toggles ("Enabled"/"Disabled") under properties.storage
// (autoGrow, autoIoScaling, logOnDisk) and properties.backup
// (geoRedundantBackup).
type AzureFlexOptions struct {
	StorageAutoGrow      string `json:"storageAutoGrow,omitempty"`
	StorageAutoIOScaling string `json:"storageAutoIoScaling,omitempty"`
	StorageLogOnDisk     string `json:"storageLogOnDisk,omitempty"`
	GeoRedundantBackup   string `json:"geoRedundantBackup,omitempty"`
}

// Instance describes a managed database instance.
type Instance struct {
	ID            string
	ARN           string
	Engine        string
	EngineVersion string
	InstanceClass string
	// SKUTier echoes the Azure Flexible Server compute tier
	// ("Burstable"/"GeneralPurpose"/"MemoryOptimized") on read; it pairs with
	// InstanceClass to reconstruct the ARM sku object. Empty for AWS/GCP.
	SKUTier          string
	AllocatedStorage int
	StorageType      string
	MasterUsername   string
	DBName           string
	Endpoint         string
	// ConnectionName is the GCP Cloud SQL "project:region:id" identifier used in
	// connection strings and by the Auth Proxy. It is empty for AWS/Azure, which
	// have no such concept; those providers carry the reachable host in Endpoint.
	ConnectionName       string
	Port                 int
	State                string
	MultiAZ              bool
	PubliclyAccessible   bool
	VPCSecurityGroups    []string
	SubnetGroupName      string
	DBParameterGroupName string
	OptionGroupName      string
	ClusterID            string
	AvailabilityZone     string
	// Location is the Azure region the server lives in (ARM top-level "location"),
	// echoed on read. It is distinct from AvailabilityZone (the Azure Flexible
	// Server compute zone id). Empty for AWS/GCP.
	Location string
	// The fields below echo AWS RDS DBInstance attributes on read. They default
	// to their zero value for engines (Azure/GCP) that have no such concept.
	// DbiResourceId is the immutable region-unique resource id (db-XXXX...).
	// CACertificateIdentifier is the server CA cert id (e.g. rds-ca-rsa2048-g1).
	DbiResourceID              string
	BackupRetentionPeriod      int
	PreferredBackupWindow      string
	PreferredMaintenanceWindow string
	CACertificateIdentifier    string
	Iops                       int
	// AutoMinorVersionUpgrade echoes the AWS RDS DBInstance attribute; false for
	// engines with no such concept.
	AutoMinorVersionUpgrade bool
	StorageEncrypted        bool
	// KmsKeyId echoes the KMS key protecting an encrypted instance (AWS RDS
	// KmsKeyId) on read; empty for unencrypted instances / other engines.
	KmsKeyID           string
	DeletionProtection bool
	// CopyTagsToSnapshot / EnabledLogExports echo the AWS RDS DBInstance
	// attributes; unset for other engines.
	CopyTagsToSnapshot bool
	EnabledLogExports  []string
	// HighAvailabilityMode / StandbyAvailabilityZone echo the Azure Flexible
	// Server HA configuration on read; empty for engines with no HA concept.
	HighAvailabilityMode    string
	StandbyAvailabilityZone string
	ElasticPoolID           string
	CreatedAt               time.Time
	Tags                    map[string]string
	// ReadReplicaSource is the identifier of the primary this instance
	// replicates from; empty for a primary. ReadReplicaTargets lists the
	// replica identifiers reading from this instance.
	ReadReplicaSource  string
	ReadReplicaTargets []string
	// PendingModifiedValues holds the deferrable ModifyDBInstance changes that
	// have been requested with ApplyImmediately=false but not yet applied. It is
	// nil when nothing is pending (AWS RDS DBInstance.PendingModifiedValues).
	PendingModifiedValues *PendingModifiedValues
	// GCPDatabaseFlags / GCPBackupConfig / GCPIPConfig echo the Cloud SQL
	// settings sub-objects (databaseFlags, backupConfiguration, ipConfiguration)
	// as opaque JSON so they round-trip on read. Empty for AWS RDS / Redshift,
	// which never set or read them.
	GCPDatabaseFlags string
	GCPBackupConfig  string
	GCPIPConfig      string
	// GCPSettingsExtra echoes every other Cloud SQL settings sub-field the wire
	// layer does not model explicitly (maintenanceWindow, insightsConfig,
	// locationPreference, connectorEnforcement, …) as one opaque JSON object so
	// they round-trip on read. Empty for AWS RDS / Redshift.
	GCPSettingsExtra string
	// GCPStorageAutoResize echoes the Cloud SQL settings.storageAutoResize flag on
	// read. It is resolved to a concrete value on create (defaulting to true),
	// so a Get always reports it. False/unused for AWS RDS / Redshift.
	GCPStorageAutoResize bool
	// GCPSettingsVersion is Cloud SQL's server-managed settings.settingsVersion:
	// 1 on create, incremented by every successful settings update. Zero for
	// AWS RDS / Redshift.
	GCPSettingsVersion int64
	// AzureFlex echoes the Azure Flexible Server storage and backup toggles,
	// resolved to concrete values on create. Zero for other engines.
	AzureFlex AzureFlexOptions
	// Scope records where the resource lives (Azure subscription/resource
	// group), echoed from the InstanceConfig it was created with. Zero for
	// AWS/GCP and unscoped portable callers: Scope.Matches treats a zero
	// Scope as visible under any filter.
	Scope scope.Scope
}

// ModifyInstanceInput holds modifiable instance (and cluster) attributes.
// Zero-valued fields mean "no change". DBParameterGroupName/OptionGroupName
// apply to instances; DBClusterParameterGroupName applies to clusters (the
// same input type backs ModifyInstance and ModifyCluster).
type ModifyInstanceInput struct {
	InstanceClass string
	// DatabaseFlags replaces the flags of an AlloyDB instance; nil means "no
	// change" and an empty map clears them. Other engines ignore it.
	DatabaseFlags map[string]string
	// AutomatedBackup updates the backup policy of an AlloyDB cluster
	// (ModifyCluster only); nil means "no change". Other engines ignore it.
	AutomatedBackup *AlloyDBAutomatedBackupUpdate
	// SKUTier updates the Azure Flexible Server compute tier
	// ("Burstable"/"GeneralPurpose"/"MemoryOptimized"); empty means "no change".
	// Other engines ignore it.
	SKUTier                     string
	AllocatedStorage            int
	EngineVersion               string
	MasterUserPassword          string
	MultiAZ                     *bool
	DBParameterGroupName        string
	OptionGroupName             string
	DBClusterParameterGroupName string
	ElasticPoolID               string
	// MinimalTLSVersion / PublicNetworkAccess / RestrictOutboundNetworkAccess
	// update the Azure SQL logical-server properties on a PATCH; empty means "no
	// change". Other engines ignore them.
	MinimalTLSVersion             string
	PublicNetworkAccess           string
	RestrictOutboundNetworkAccess string
	// Identity / PrimaryUserAssignedIdentityID update the managed identity of an
	// Azure SQL logical server; nil / empty means "no change" and an identity of
	// type None removes it. Other engines ignore them.
	Identity                      *azureidentity.Identity
	PrimaryUserAssignedIdentityID string
	// The fields below are AWS RDS ModifyDBInstance attributes; empty / zero /
	// nil means "no change". NewInstanceID renames the instance (and its ARN).
	NewInstanceID         string
	BackupRetentionPeriod int
	// BackupRetentionPeriodSet distinguishes an explicit 0 (disable automated
	// backups) from an omitted BackupRetentionPeriod on ModifyInstance.
	BackupRetentionPeriodSet   bool
	PreferredBackupWindow      string
	PreferredMaintenanceWindow string
	StorageType                string
	Iops                       int
	DeletionProtection         *bool
	// IAMDatabaseAuthenticationEnabled toggles the AWS RDS DBCluster IAM database
	// authentication attribute on ModifyDBCluster; nil means "no change". Cluster
	// scope only (Aurora/Neptune/DocumentDB); instances ignore it.
	IAMDatabaseAuthenticationEnabled *bool
	// AutoMinorVersionUpgrade updates the AWS RDS DBInstance attribute; nil means
	// "no change". Other engines ignore it.
	AutoMinorVersionUpgrade *bool
	// CopyTagsToSnapshot updates the AWS RDS DBInstance attribute; nil means "no
	// change". EnableLogExports and DisableLogExports are the
	// CloudwatchLogsExportConfiguration log types to add and remove.
	CopyTagsToSnapshot *bool
	EnableLogExports   []string
	DisableLogExports  []string
	// HighAvailabilityMode updates the Azure Flexible Server HA mode
	// ("Disabled"/"SameZone"/"ZoneRedundant"); empty means "no change".
	// StandbyAvailabilityZone updates the standby replica's zone when HA is
	// enabled; it is cleared automatically when HA is disabled.
	HighAvailabilityMode    string
	StandbyAvailabilityZone string
	// NodeType / NumberOfNodes / ClusterType are Redshift resize inputs on
	// ModifyCluster (empty / zero means "no change"); RDS/Aurora ignore them.
	// ClusterType is "single-node" | "multi-node"; single-node forces one node.
	NodeType      string
	NumberOfNodes int
	ClusterType   string
	// Port changes the Redshift cluster endpoint port and NewClusterID renames the
	// cluster (ModifyCluster Port / NewClusterIdentifier); zero / empty means "no
	// change". RDS/Aurora ignore them.
	Port         int
	NewClusterID string
	// AutomatedSnapshotRetentionPeriod is the Redshift ModifyCluster retention
	// input; nil means "no change". A pointer (not a plain int) because 0 is a
	// valid value that disables automated snapshots, distinct from "not sent".
	// RDS/Aurora ignore it (they use BackupRetentionPeriod). Redshift's
	// PreferredMaintenanceWindow reuses the shared field above.
	AutomatedSnapshotRetentionPeriod *int
	// VPCSecurityGroups / ClusterSecurityGroups are the Redshift ModifyCluster
	// VpcSecurityGroupIds / ClusterSecurityGroups inputs; a nil slice means "no
	// change" so a modify that touches an unrelated field never drops the
	// cluster's existing security-group associations. RDS/Aurora ignore them
	// (they use the shared VPCSecurityGroups on ClusterConfig/Cluster directly
	// at create time). Redshift-only.
	VPCSecurityGroups     []string
	ClusterSecurityGroups []string
	// AllowVersionUpgrade / PubliclyAccessible / Encrypted are Redshift
	// ModifyCluster inputs; nil means "no change" (false is a valid, distinct
	// value from "not sent"). Redshift-only.
	AllowVersionUpgrade *bool
	PubliclyAccessible  *bool
	Encrypted           *bool
	// KmsKeyID / ManualSnapshotRetentionPeriod are the Redshift ModifyCluster
	// inputs of the same name; empty / nil means "no change". Redshift-only.
	KmsKeyID                      string
	ManualSnapshotRetentionPeriod *int
	// MaintenanceTrackName / ElasticIP are the Redshift ModifyCluster
	// MaintenanceTrackName / ElasticIp inputs; empty means "no change".
	// Redshift-only.
	MaintenanceTrackName string
	ElasticIP            string
	// GCPDatabaseFlags / GCPBackupConfig / GCPIPConfig update the Cloud SQL
	// settings sub-objects (opaque JSON); empty means "no change". Cloud SQL-only;
	// RDS/Redshift ignore them.
	GCPDatabaseFlags string
	GCPBackupConfig  string
	GCPIPConfig      string
	// GCPSettingsExtra updates the opaque JSON object of Cloud SQL settings
	// sub-fields the wire layer does not model explicitly (maintenanceWindow,
	// insightsConfig, locationPreference, connectorEnforcement, …); empty means
	// "no change". Cloud SQL-only; RDS/Redshift ignore it.
	GCPSettingsExtra string
	// GCPSettingsExtraMerge selects how GCPSettingsExtra is applied. On a PATCH
	// (merge=true) the incoming sub-fields are overlaid per-key onto the stored
	// blob so siblings the patch does not name survive; on a PUT (merge=false)
	// GCPSettingsExtra wholesale replaces the stored blob (omitted keys drop).
	GCPSettingsExtraMerge bool
	// GCPStorageAutoResize updates the Cloud SQL settings.storageAutoResize flag; a
	// nil pointer means "no change". Cloud SQL-only; RDS/Redshift ignore it.
	GCPStorageAutoResize *bool
	// GCPActivationPolicy is the Cloud SQL settings.activationPolicy of an
	// update: "ALWAYS" starts a stopped instance, "NEVER" stops it, empty means
	// "no change". It is applied together with the other changes, after every
	// check has passed. Cloud SQL-only.
	GCPActivationPolicy string
	// GCPSettingsVersion is the settings.settingsVersion the caller last read.
	// A non-zero value that is not the instance's current version fails the
	// update with ErrSettingsVersionMismatch; zero applies it unconditionally.
	// Cloud SQL-only.
	GCPSettingsVersion int64
	// AzureFlex updates the Azure Flexible Server storage and backup toggles;
	// an empty field means "no change". Other engines ignore it.
	AzureFlex AzureFlexOptions
	Tags      map[string]string
	// ApplyImmediately controls when the deferrable changes above take effect
	// (AWS RDS ModifyDBInstance ApplyImmediately, default false). When true the
	// target fields are updated on the instance now and PendingModifiedValues is
	// cleared; when false the requested-but-not-yet-applied deferrable changes
	// are recorded in Instance.PendingModifiedValues and the current values stay
	// unchanged until the next maintenance window. Non-AWS engines ignore it.
	ApplyImmediately bool
	// AllowMajorVersionUpgrade (AWS RDS ModifyDBInstance / ModifyDBCluster)
	// permits an EngineVersion change to a different major version. Without it
	// a major upgrade is rejected with ErrInvalidParameterCombination.
	AllowMajorVersionUpgrade bool
}

// ErrInvalidParameterCombination marks a request whose parameters are valid
// individually but not together (AWS InvalidParameterCombination, HTTP 400).
// Use errors.Is to detect it.
var ErrInvalidParameterCombination = errors.New("InvalidParameterCombination")

// ErrSettingsVersionMismatch marks a Cloud SQL update whose settingsVersion is
// not the instance's current one (HTTP 412). Use errors.Is to detect it.
var ErrSettingsVersionMismatch = errors.New("SettingsVersionMismatch")

// ParameterCombinationError carries the human-readable message of an
// ErrInvalidParameterCombination failure.
type ParameterCombinationError struct{ Message string }

// NewParameterCombinationError returns an error matching
// ErrInvalidParameterCombination under errors.Is.
func NewParameterCombinationError(msg string) error {
	return &ParameterCombinationError{Message: msg}
}

func (e *ParameterCombinationError) Error() string { return e.Message }

// Is reports whether target is ErrInvalidParameterCombination.
func (*ParameterCombinationError) Is(target error) bool {
	return target == ErrInvalidParameterCombination
}

// MaskedPassword is the placeholder RDS echoes for a pending master-password
// change; the real password is never surfaced on a read.
const MaskedPassword = "****"

// PendingModifiedValues records the deferrable ModifyDBInstance changes that are
// scheduled but not yet applied (ApplyImmediately=false). Each field is set only
// when the requested value actually differs from the instance's current value,
// mirroring real AWS which omits no-op changes. It is an AWS RDS concept; other
// engines leave it nil.
type PendingModifiedValues struct {
	InstanceClass    string
	AllocatedStorage int
	EngineVersion    string
	// MasterUserPassword is always MaskedPassword ("****") when a password
	// change is pending; the plaintext is never echoed.
	MasterUserPassword    string
	BackupRetentionPeriod *int
	MultiAZ               *bool
	Iops                  int
	StorageType           string
}

// IsEmpty reports whether no deferrable change is pending, so callers can store
// a nil PendingModifiedValues (which reads as absent) instead of an empty one.
func (p *PendingModifiedValues) IsEmpty() bool {
	return p.InstanceClass == "" && p.AllocatedStorage == 0 && p.EngineVersion == "" &&
		p.MasterUserPassword == "" && p.BackupRetentionPeriod == nil && p.MultiAZ == nil &&
		p.Iops == 0 && p.StorageType == ""
}

// ClusterPendingModifiedValues records the deferrable ModifyDBCluster changes
// that are scheduled but not yet applied (ApplyImmediately=false). It is an
// AWS RDS concept; other engines leave it nil.
type ClusterPendingModifiedValues struct {
	EngineVersion                    string
	MasterUserPassword               string
	DBClusterIdentifier              string
	AllocatedStorage                 int
	BackupRetentionPeriod            int
	IAMDatabaseAuthenticationEnabled *bool
	Iops                             int
	StorageType                      string
}

// IsEmpty reports whether no deferrable cluster change is pending.
func (p *ClusterPendingModifiedValues) IsEmpty() bool {
	return p.EngineVersion == "" && p.MasterUserPassword == "" &&
		p.DBClusterIdentifier == "" && p.AllocatedStorage == 0 &&
		p.BackupRetentionPeriod == 0 && p.IAMDatabaseAuthenticationEnabled == nil &&
		p.Iops == 0 && p.StorageType == ""
}

// ClusterConfig configures an Aurora-style cluster. Members are added by
// calling CreateInstance with ClusterID set.
type ClusterConfig struct {
	ID                          string
	Engine                      string // "aurora-mysql" or "aurora-postgresql"
	EngineVersion               string
	MasterUsername              string
	MasterUserPassword          string
	DatabaseName                string
	Port                        int
	VPCSecurityGroups           []string
	SubnetGroupName             string
	DBClusterParameterGroupName string
	// BackupRetentionPeriod / PreferredBackupWindow are AWS RDS DBCluster create
	// inputs shared by Aurora and DocumentDB/Neptune. The provider fills the
	// documented defaults (retention 1; an assigned backup window) when unset so a
	// read round-trips like real AWS. Zero/empty for non-AWS engines.
	BackupRetentionPeriod int
	PreferredBackupWindow string
	// EngineMode is the AWS Aurora engine mode ("provisioned"/"serverless");
	// empty defaults to "provisioned". StorageEncrypted / AllocatedStorage echo
	// the corresponding create inputs. All default to zero for non-AWS engines.
	EngineMode       string
	StorageEncrypted bool
	// KmsKeyId is the KMS key protecting an encrypted Aurora cluster (AWS RDS
	// DBCluster KmsKeyId). When StorageEncrypted is set and this is empty, RDS
	// fills in the account's default key; empty for unencrypted clusters.
	KmsKeyID         string
	AllocatedStorage int
	// DeletionProtection guards an Aurora DB cluster from deletion while set; it
	// echoes the AWS RDS DBCluster attribute and defaults to false. Zero for
	// non-AWS engines.
	DeletionProtection bool
	// IAMDatabaseAuthenticationEnabled maps to the AWS RDS DBCluster
	// EnableIAMDatabaseAuthentication create input (Aurora/Neptune/DocumentDB).
	// Defaults to false; echoed on read so Terraform's
	// iam_database_authentication_enabled does not drift.
	IAMDatabaseAuthenticationEnabled bool
	// Redshift-specific create inputs carried on the shared config (following the
	// Azure HighAvailabilityMode precedent); zero for RDS/Aurora/Azure/GCP.
	NodeType           string
	NumberOfNodes      int
	Encrypted          bool
	PubliclyAccessible bool
	AvailabilityZone   string
	// AutomatedSnapshotRetentionPeriod is the number of days Redshift retains
	// automatic snapshots (AWS default 1; 0 disables them). PreferredMaintenanceWindow
	// is the weekly UTC window Redshift schedules maintenance in (AWS assigns one
	// when unset). Both are Redshift-specific; zero for RDS/Aurora/Azure/GCP.
	AutomatedSnapshotRetentionPeriod int
	PreferredMaintenanceWindow       string
	// ClusterSecurityGroups / AllowVersionUpgrade / MaintenanceTrackName /
	// ElasticIP are further Redshift-specific create inputs carried on the
	// shared config; zero for RDS/Aurora/Azure/GCP. AllowVersionUpgrade is a
	// pointer only on the create input so the provider can fill the documented
	// AWS default (true) when the caller omits it.
	ClusterSecurityGroups []string
	AllowVersionUpgrade   *bool
	MaintenanceTrackName  string
	ElasticIP             string
	// ManualSnapshotRetentionPeriod is the retention (days, or -1 for no limit)
	// new manual snapshots of a Redshift cluster get; nil means the AWS default
	// of -1. Redshift-only.
	ManualSnapshotRetentionPeriod *int
	// IAMRoles / DefaultIAMRoleARN are the Redshift CreateCluster IamRoles and
	// DefaultIamRoleArn inputs; empty for RDS/Aurora/Azure/GCP.
	IAMRoles          []string
	DefaultIAMRoleARN string
	// Location is the Azure region an Azure SQL logical server lives in (ARM
	// top-level "location"). Empty for AWS/GCP.
	Location string
	Tags     map[string]string
	// Scope records where an Azure SQL logical server lives (subscription/
	// resource group). Zero for AWS/GCP and unscoped portable callers.
	Scope scope.Scope
	// MinimalTLSVersion / PublicNetworkAccess / RestrictOutboundNetworkAccess are
	// Azure SQL logical-server inputs; empty means the request omitted them, so
	// the Azure SQL provider fills the documented default. Empty for AWS/GCP.
	MinimalTLSVersion             string
	PublicNetworkAccess           string
	RestrictOutboundNetworkAccess string
	// Identity / PrimaryUserAssignedIdentityID are the managed identity of an
	// Azure SQL logical server and the user-assigned identity it uses by default
	// (properties.primaryUserAssignedIdentityId). Nil / empty for AWS/GCP.
	Identity                      *azureidentity.Identity
	PrimaryUserAssignedIdentityID string
	// AzureADOnlyAuthentication allows Azure SQL logical-server creation without
	// SQL administrator credentials. False for AWS/GCP and standard SQL servers.
	AzureADOnlyAuthentication bool
	// AzureADAdministrator is the Microsoft Entra administrator supplied on an
	// Azure SQL logical-server create. Nil for AWS/GCP and servers relying only
	// on SQL authentication.
	AzureADAdministrator *AzureADAdministrator
}

// Cluster describes an Aurora-style database cluster.
type Cluster struct {
	ID                          string
	ARN                         string
	Engine                      string
	EngineVersion               string
	MasterUsername              string
	DatabaseName                string
	Endpoint                    string
	ReaderEndpoint              string
	Port                        int
	State                       string
	Members                     []string // instance IDs
	VPCSecurityGroups           []string
	SubnetGroupName             string
	DBClusterParameterGroupName string
	// BackupRetentionPeriod / PreferredBackupWindow echo the AWS RDS DBCluster
	// attributes on read (Aurora and DocumentDB/Neptune). AWS assigns a retention
	// of 1 and a backup window when the create omits them, so Terraform's matching
	// schema values (backup_retention_period default 1; a computed backup window)
	// do not drift. Zero/empty for non-AWS engines.
	BackupRetentionPeriod int
	PreferredBackupWindow string
	// EngineMode / DbClusterResourceId / AllocatedStorage / StorageEncrypted /
	// AvailabilityZones echo AWS Aurora DBCluster attributes on read; they
	// default to zero for non-AWS engines.
	EngineMode          string
	DBClusterResourceID string
	AllocatedStorage    int
	StorageEncrypted    bool
	// KmsKeyId echoes the KMS key protecting an encrypted Aurora cluster (AWS
	// RDS DBCluster KmsKeyId) on read; empty for unencrypted clusters.
	KmsKeyID          string
	AvailabilityZones []string
	// DeletionProtection guards the cluster from deletion while set; echoes the
	// AWS RDS DBCluster attribute and defaults to false for non-AWS engines.
	DeletionProtection bool
	// IAMDatabaseAuthenticationEnabled echoes the AWS RDS DBCluster
	// IAMDatabaseAuthenticationEnabled attribute (Aurora/Neptune/DocumentDB) on
	// read; defaults to false for non-AWS engines.
	IAMDatabaseAuthenticationEnabled bool
	// NodeType / NumberOfNodes / Encrypted / PubliclyAccessible /
	// AvailabilityZone / VpcID are Redshift-specific cluster attributes carried
	// on the shared struct (Azure HighAvailabilityMode precedent); zero for
	// RDS/Aurora/Azure/GCP.
	NodeType           string
	NumberOfNodes      int
	Encrypted          bool
	PubliclyAccessible bool
	AvailabilityZone   string
	VpcID              string
	// AutomatedSnapshotRetentionPeriod / PreferredMaintenanceWindow echo the
	// Redshift cluster attributes on read so Terraform's matching schema values
	// (retention default 1; a computed maintenance window) do not drift. Zero for
	// RDS/Aurora/Azure/GCP.
	AutomatedSnapshotRetentionPeriod int
	PreferredMaintenanceWindow       string
	// ClusterSecurityGroups / AllowVersionUpgrade / MaintenanceTrackName /
	// ElasticIP echo the corresponding Redshift cluster attributes on read, so
	// a value set at create or by ModifyCluster round-trips instead of always
	// reporting a hardcoded default. Zero for RDS/Aurora/Azure/GCP.
	ClusterSecurityGroups []string
	AllowVersionUpgrade   bool
	MaintenanceTrackName  string
	ElasticIP             string
	// ManualSnapshotRetentionPeriod is the Redshift default retention for new
	// manual snapshots, in days; -1 keeps them forever. Zero for RDS/Aurora/Azure/GCP.
	ManualSnapshotRetentionPeriod int
	// IAMRoles are the IAM role ARNs associated with a Redshift cluster
	// (ClusterIamRoles on describe) and DefaultIAMRoleARN is the one of them
	// marked as the cluster default. Empty for non-Redshift engines.
	IAMRoles          []string
	DefaultIAMRoleARN string
	// Location is the Azure region an Azure SQL logical server lives in (ARM
	// top-level "location"), echoed on read. Empty for AWS/GCP.
	Location  string
	CreatedAt time.Time
	Tags      map[string]string
	// AssociatedRoles are the IAM roles associated with an Aurora DB cluster for
	// integrations such as S3 import/export, Lambda, or Comprehend (AWS RDS
	// DBCluster AssociatedRoles). Empty for non-AWS engines and clusters without
	// role associations.
	AssociatedRoles []DBClusterRole
	// PendingModifiedValues holds deferrable ModifyDBCluster changes (such as
	// EngineVersion) scheduled with ApplyImmediately=false until the next
	// maintenance window. Nil when nothing is pending (AWS RDS DBCluster).
	PendingModifiedValues *ClusterPendingModifiedValues
	// Scope records where an Azure SQL logical server lives (subscription/
	// resource group). Zero for AWS/GCP and unscoped portable callers.
	Scope scope.Scope
	// MinimalTLSVersion / PublicNetworkAccess / RestrictOutboundNetworkAccess
	// echo Azure SQL logical-server properties on read (minimalTlsVersion,
	// publicNetworkAccess, restrictOutboundNetworkAccess). Azure SQL only; empty
	// for AWS/GCP. Azure fills documented defaults ("1.2", "Enabled", "Disabled")
	// on a create that omits them, so a read round-trips like real Azure SQL.
	MinimalTLSVersion             string
	PublicNetworkAccess           string
	RestrictOutboundNetworkAccess string
	// Identity / PrimaryUserAssignedIdentityID echo the managed identity of an
	// Azure SQL logical server on read, with the ids Azure assigns. Nil / empty
	// for AWS/GCP and for a server without an identity.
	Identity                      *azureidentity.Identity `json:",omitempty"`
	PrimaryUserAssignedIdentityID string                  `json:",omitempty"`
	// AzureADOnlyAuthentication echoes the Entra-only authentication mode of
	// an Azure SQL logical server. False for AWS/GCP and standard SQL servers.
	AzureADOnlyAuthentication bool
	// AzureADAdministrator echoes the Microsoft Entra administrator configured
	// on an Azure SQL logical server. Nil for AWS/GCP and standard SQL servers
	// without an Entra administrator.
	AzureADAdministrator *AzureADAdministrator `json:",omitempty"`
}

// AzureADAdministrator is the external Microsoft Entra administrator of an
// Azure SQL logical server.
type AzureADAdministrator struct {
	AdministratorType string
	PrincipalType     string
	Login             string
	SID               string
	TenantID          string
}

// DBClusterRole is an IAM role associated with an Aurora DB cluster (AWS RDS
// DBClusterRole). FeatureName names the integration the role authorizes (e.g.
// "s3Import"); Status reports the association state (ACTIVE/PENDING/INVALID).
type DBClusterRole struct {
	RoleARN     string
	FeatureName string
	Status      string
}

// SnapshotConfig configures an instance snapshot.
type SnapshotConfig struct {
	ID         string
	InstanceID string
	Tags       map[string]string
}

// Snapshot describes an instance snapshot.
type Snapshot struct {
	ID               string
	ARN              string
	InstanceID       string
	Engine           string
	EngineVersion    string
	AllocatedStorage int
	State            string
	CreatedAt        time.Time
	Tags             map[string]string
	// The fields below capture the source instance's shape at snapshot time, so a
	// restore is a self-contained point-in-time image, matching real RDS ("the
	// target database is created from the source database restore point with most
	// of the source's original configuration") rather than a live lookup of a
	// source instance that may since have been deleted. They are empty on
	// snapshots created before this capture existed; restore falls back to a live
	// source-instance lookup in that case.
	MasterUsername string
	DBName         string
	Port           int
	// SourceDBSnapshotIdentifier is the AWS RDS DBSnapshot attribute that "only
	// has a value in the case of a cross-account or cross-Region copy" (per the
	// AWS API docs). cloudemu models only same-account/same-region copies, so
	// this stays empty on every snapshot, including ones made by CopyDBSnapshot.
	SourceDBSnapshotIdentifier string
	// InstanceClass / StorageType / Iops capture the source instance's shape at
	// snapshot time so RestoreInstanceFromSnapshot can reproduce it, matching the
	// AWS RestoreDBInstanceFromDBSnapshot docs: DBInstanceClass "Default: The
	// same DBInstanceClass as the original DB instance" and Iops "If this
	// parameter isn't specified, the IOPS value is taken from the backup."
	// Empty/zero on snapshots created before this capture existed; restore falls
	// back to a live source-instance lookup in that case.
	InstanceClass string
	StorageType   string
	Iops          int
	// Encrypted / KmsKeyID are the source instance's (AWS RDS DBSnapshot). An
	// instance restored from the snapshot takes them over.
	Encrypted bool
	KmsKeyID  string
}

// ClusterSnapshotConfig configures a cluster snapshot.
type ClusterSnapshotConfig struct {
	ID        string
	ClusterID string
	Tags      map[string]string
	// ManualSnapshotRetentionPeriod is the Redshift manual snapshot retention
	// in days (-1 keeps it forever). Nil means omitted, which is -1.
	ManualSnapshotRetentionPeriod *int
	// Description and DisplayName are the texts of an AlloyDB backup. Other
	// engines ignore them.
	Description string
	DisplayName string
}

// ClusterSnapshot describes a cluster snapshot.
type ClusterSnapshot struct {
	ID  string
	ARN string
	// Description and DisplayName are what the caller gave an AlloyDB backup;
	// empty for other engines.
	Description   string
	DisplayName   string
	ClusterID     string
	Engine        string
	EngineVersion string
	State         string
	// NodeType / NumberOfNodes / Encrypted / TotalBackupSizeInMegaBytes echo the
	// AWS Redshift snapshot attributes on read (copied from the source cluster);
	// zero for Azure/GCP cluster snapshots. RDS/Aurora ones set Encrypted only.
	NodeType      string
	NumberOfNodes int
	Encrypted     bool
	// KmsKeyID is the KMS key protecting an encrypted AWS snapshot, copied
	// from the source cluster at snapshot time so a restore preserves the
	// encryption key (AWS Redshift Snapshot KmsKeyId). Empty for unencrypted
	// snapshots and for Azure/GCP cluster snapshots.
	KmsKeyID                   string
	TotalBackupSizeInMegaBytes float64
	// MasterUsername / DatabaseName capture the source cluster's admin user and
	// database at snapshot time so a Redshift restore is a self-contained image
	// (the restored cluster reads them back). Empty for RDS/Aurora/Azure/GCP.
	MasterUsername string
	DatabaseName   string
	CreatedAt      time.Time
	Tags           map[string]string
	// ManualSnapshotRetentionPeriod is the Redshift manual snapshot retention
	// in days; -1 keeps it forever. Zero is never valid. Unused outside
	// Redshift.
	ManualSnapshotRetentionPeriod int
	// ManualSnapshotRemainingDays is the days left before a Redshift manual
	// snapshot passes its retention period. Worked out on read, never stored,
	// and nil when the snapshot is kept forever.
	ManualSnapshotRemainingDays *int `json:"-"`
	// SourceSettings are the Redshift cluster settings a restore inherits. Nil
	// outside Redshift.
	SourceSettings *RedshiftSnapshotSettings `json:",omitempty"`
	// AllocatedStorage / EngineMode capture the source cluster's shape at
	// snapshot time so RestoreDBClusterFromSnapshot can reproduce it instead of
	// leaving the restored cluster with the Go zero value. Zero/empty on
	// snapshots created before this capture existed; restore falls back to the
	// same defaults CreateCluster applies. AllocatedStorage is RDS/Aurora-only
	// (echoes the AWS Aurora DBCluster attribute); zero for Redshift.
	AllocatedStorage int
	EngineMode       string
}

// RestoreInstanceInput configures restoring an instance from a snapshot.
type RestoreInstanceInput struct {
	NewInstanceID string
	SnapshotID    string
	InstanceClass string
	// SKUTier is the Azure Flexible Server compute tier for the restored server;
	// empty falls back to the provider default. Unused by AWS/GCP.
	SKUTier string
	// Port overrides the restored instance's connection port. Zero means "no
	// override": AWS falls back to the same port as the original DB instance
	// the snapshot was taken from, not the engine default.
	Port int
	Tags map[string]string
	// AutoMinorVersionUpgrade is the AWS RDS RestoreDBInstanceFromDBSnapshot
	// attribute; real RDS defaults it to true when the caller omits it: the
	// wire layer, which can see whether the parameter was present, applies
	// that default before this field is set (mirroring InstanceConfig's field
	// of the same name).
	AutoMinorVersionUpgrade bool
	MultiAZ                 bool
	PubliclyAccessible      bool
	DeletionProtection      bool
	// SubnetGroupName is the AWS RDS RestoreDBInstanceFromDBSnapshot
	// DBSubnetGroupName attribute; empty means the account/region default VPC.
	SubnetGroupName string
	// StorageType / Iops override the snapshot-captured values when set. Real
	// RDS docs: Iops "If this parameter isn't specified, the IOPS value is
	// taken from the backup."
	StorageType string
	Iops        int
	// HighAvailabilityMode is the mode an Azure Flexible Server restore asks
	// for. It has to be a known mode; the restored server has no standby.
	HighAvailabilityMode string
}

// RestoreClusterInput configures restoring a cluster from a snapshot.
type RestoreClusterInput struct {
	// Redshift holds the RestoreFromClusterSnapshot overrides. Nil restores the
	// cluster with the snapshot's own settings. Unused outside Redshift.
	Redshift     *RedshiftRestoreOptions
	NewClusterID string
	SnapshotID   string
	// KmsKeyID overrides the encryption key on the restored cluster. When empty,
	// the restored cluster inherits the snapshot's KmsKeyId (AWS Redshift
	// RestoreFromClusterSnapshot KmsKeyId). Zero for RDS/Aurora/Azure/GCP.
	KmsKeyID string
	Tags     map[string]string
}

// RedshiftSnapshotSettings are the source cluster settings a Redshift snapshot
// carries so a restore can start from them.
type RedshiftSnapshotSettings struct {
	Port                             int
	AutomatedSnapshotRetentionPeriod int
	PreferredMaintenanceWindow       string
	MaintenanceTrackName             string
}

// RedshiftRestoreOptions are the settings RestoreFromClusterSnapshot can
// change on the new cluster. A zero or nil field keeps the default.
type RedshiftRestoreOptions struct {
	// SnapshotARN names the snapshot by its ARN, instead of the snapshot
	// identifier. Exactly one of the two must be given.
	SnapshotARN                      string
	NodeType                         string
	NumberOfNodes                    int
	Port                             int
	Encrypted                        bool
	PubliclyAccessible               bool
	AvailabilityZone                 string
	SubnetGroupName                  string
	ParameterGroupName               string
	VPCSecurityGroups                []string
	ClusterSecurityGroups            []string
	IAMRoles                         []string
	DefaultIAMRoleARN                string
	ElasticIP                        string
	AllowVersionUpgrade              *bool
	MaintenanceTrackName             string
	PreferredMaintenanceWindow       string
	AutomatedSnapshotRetentionPeriod *int
	ManualSnapshotRetentionPeriod    *int
}

// ClusterCredentialsInput is a Redshift GetClusterCredentials request.
// DurationSeconds 0 takes the default.
type ClusterCredentialsInput struct {
	ClusterID       string
	DBUser          string
	DurationSeconds int
}

// ClusterCredentials are temporary database credentials for a Redshift cluster.
type ClusterCredentials struct {
	DBUser     string
	DBPassword string
	Expiration time.Time
}

// RelationalDB is the interface that relational-database providers must satisfy.
//
//cloudemu:primary
type RelationalDB interface {
	// Instances
	CreateInstance(ctx context.Context, cfg InstanceConfig) (*Instance, error)
	DescribeInstances(ctx context.Context, ids []string) ([]Instance, error)
	ModifyInstance(ctx context.Context, id string, input ModifyInstanceInput) (*Instance, error)
	DeleteInstance(ctx context.Context, id string) error
	StartInstance(ctx context.Context, id string) error
	StopInstance(ctx context.Context, id string) error
	RebootInstance(ctx context.Context, id string) error

	// Clusters (Aurora-style)
	CreateCluster(ctx context.Context, cfg ClusterConfig) (*Cluster, error)
	DescribeClusters(ctx context.Context, ids []string) ([]Cluster, error)
	ModifyCluster(ctx context.Context, id string, input ModifyInstanceInput) (*Cluster, error)
	DeleteCluster(ctx context.Context, id string) error
	StartCluster(ctx context.Context, id string) error
	StopCluster(ctx context.Context, id string) error

	// Instance snapshots
	CreateSnapshot(ctx context.Context, cfg SnapshotConfig) (*Snapshot, error)
	DescribeSnapshots(ctx context.Context, ids []string, instanceID string) ([]Snapshot, error)
	DeleteSnapshot(ctx context.Context, id string) error
	RestoreInstanceFromSnapshot(ctx context.Context, input RestoreInstanceInput) (*Instance, error)

	// Cluster snapshots
	CreateClusterSnapshot(ctx context.Context, cfg ClusterSnapshotConfig) (*ClusterSnapshot, error)
	DescribeClusterSnapshots(ctx context.Context, ids []string, clusterID string) ([]ClusterSnapshot, error)
	DeleteClusterSnapshot(ctx context.Context, id string) error
	RestoreClusterFromSnapshot(ctx context.Context, input RestoreClusterInput) (*Cluster, error)
}

// SubnetGroup is a named set of subnets a managed database is placed into.
type SubnetGroup struct {
	Name        string
	Description string
	VPCID       string
	SubnetIDs   []string
	Status      string
	ARN         string
}

// SubnetGroupConfig describes a subnet group to create.
type SubnetGroupConfig struct {
	Name        string
	Description string
	SubnetIDs   []string
	Tags        map[string]string
}

// SubnetGroups is an OPTIONAL capability. Subnet groups are an AWS concept;
// Azure and GCP place managed databases with vnet integration instead, so
// this is deliberately kept out of the RelationalDB interface and discovered
// by type assertion. Drivers that do not implement it answer InvalidAction,
// which is the truthful response for a cloud that has no such resource.
type SubnetGroups interface {
	CreateDBSubnetGroup(ctx context.Context, cfg SubnetGroupConfig) (*SubnetGroup, error)
	DescribeDBSubnetGroups(ctx context.Context, names []string) ([]SubnetGroup, error)
	// ModifyDBSubnetGroup replaces the group's subnet membership (real RDS
	// ModifyDBSubnetGroup requires SubnetIds) and optionally its description
	// (empty means "no change", mirroring real RDS leaving it as-is when
	// omitted).
	ModifyDBSubnetGroup(ctx context.Context, name string, subnetIDs []string, description string) (*SubnetGroup, error)
	DeleteDBSubnetGroup(ctx context.Context, name string) error
}

// DatabaseConfig describes a logical database to create inside a server.
type DatabaseConfig struct {
	Server    string
	Name      string
	Charset   string
	Collation string
	// Location is the Azure region the database lives in (ARM top-level
	// "location"); Tags are the ARM resource tags. Both round-trip on read.
	Location string
	Tags     map[string]string
	// SKUName / SKUTier / SKUFamily are the database compute SKU (e.g.
	// "GP_Gen5_2" / "GeneralPurpose" / "Gen5") and ZoneRedundant is the HA
	// flag: cost inputs a discoverer reads from an Azure SQL database's
	// sku / properties.
	SKUName   string
	SKUTier   string
	SKUFamily string
	// SKUCapacity is the vCore/DTU count on an Azure SQL database SKU
	// (sku.capacity). Optional: zero means unset, so a request that omits it
	// carries no capacity. Only the Azure SQL provider populates it.
	SKUCapacity   int
	ZoneRedundant bool
	// ElasticPoolID is the Azure SQL elastic pool this database belongs to (a
	// bare pool name or a full ARM resource ID); empty for a standalone
	// database. Set via properties.elasticPoolId on the ARM request body.
	ElasticPoolID string
	// CreateMode selects how the database is provisioned (Azure SQL
	// properties.createMode). Empty / "Default" is a new empty database, while
	// "Copy" and "PointInTimeRestore" provision a new, independent database
	// seeded from an existing source database named by SourceDatabaseID. Other
	// providers leave it empty.
	CreateMode string
	// SourceDatabaseID is the source a Copy / PointInTimeRestore create derives
	// from: a full ARM database resource ID (".../servers/{s}/databases/{d}")
	// or a bare database name on the same server. Ignored for a Default create.
	SourceDatabaseID string
	// MaxSizeBytes / BackupStorageRedundancy / ReadScale are Azure SQL database
	// inputs (properties.maxSizeBytes, requestedBackupStorageRedundancy,
	// readScale). Zero/empty means the request omitted them, so the Azure SQL
	// provider fills the documented default. Other providers leave them zero.
	MaxSizeBytes            int64
	BackupStorageRedundancy string
	ReadScale               string
	// Identity is the managed identity of an Azure SQL database. Other providers
	// leave it nil.
	Identity *azureidentity.Identity
}

// Database is a logical database hosted by a managed server (Azure MySQL /
// PostgreSQL Flexible Server, Cloud SQL, Azure SQL).
type Database struct {
	Server    string
	Name      string
	Charset   string
	Collation string
	ARN       string
	// Location is the Azure region the database lives in (ARM top-level
	// "location"); Tags are the ARM resource tags. Both echoed on read.
	Location string
	Tags     map[string]string
	// SKUName / SKUTier / SKUFamily / ZoneRedundant are echoed on read for cost
	// discovery (Azure SQL database sku.name/family + properties.currentSku /
	// zoneRedundant).
	SKUName   string
	SKUTier   string
	SKUFamily string
	// SKUCapacity echoes the vCore/DTU count on read (sku.capacity /
	// properties.currentSku.capacity); zero when unset. Azure SQL only.
	SKUCapacity   int
	ZoneRedundant bool
	// ElasticPoolID echoes the elastic pool this database belongs to on read
	// (properties.elasticPoolId); empty for a standalone database.
	ElasticPoolID string
	// MaxSizeBytes / BackupStorageRedundancy / ReadScale echo Azure SQL database
	// properties on read (maxSizeBytes, requestedBackupStorageRedundancy /
	// currentBackupStorageRedundancy, readScale). Azure SQL only; zero/empty for
	// AWS/GCP. Azure fills documented defaults (32 GB, "Geo", "Disabled") on a
	// create that omits them, so a read round-trips like real Azure SQL.
	MaxSizeBytes            int64
	BackupStorageRedundancy string
	ReadScale               string
	// Identity echoes the managed identity of an Azure SQL database on read; nil
	// for a database without one.
	Identity *azureidentity.Identity `json:",omitempty"`
	// Status is the ARM status of an Azure SQL database (Creating, Scaling,
	// Online). It is worked out on each read and never stored.
	Status string `json:",omitempty"`
}

// Databases is an OPTIONAL capability for managing the logical databases inside
// a server. It is discovered by type assertion; drivers that do not implement
// it answer InvalidAction.
type Databases interface {
	CreateDatabase(ctx context.Context, cfg DatabaseConfig) (*Database, error)
	GetDatabase(ctx context.Context, server, name string) (*Database, error)
	ListDatabases(ctx context.Context, server string) ([]Database, error)
	DeleteDatabase(ctx context.Context, server, name string) error
}

// DatabaseUpdater is an OPTIONAL capability for updating a logical database's
// charset/collation (Cloud SQL databases.update / databases.patch), discovered
// by type assertion. Kept separate from Databases so providers that only expose
// create/get/list/delete are unaffected.
type DatabaseUpdater interface {
	UpdateDatabase(ctx context.Context, cfg DatabaseConfig) (*Database, error)
}

// Transparent-data-encryption states, matching Microsoft.Sql's
// TransparentDataEncryptionState. Azure SQL databases are encrypted at rest by
// default, so a freshly created database reports TDEStateEnabled.
const (
	TDEStateEnabled  = "Enabled"
	TDEStateDisabled = "Disabled"
)

// TransparentDataEncryptionConfig sets a logical database's TDE state.
type TransparentDataEncryptionConfig struct {
	Server   string
	Database string
	State    string
}

// TransparentDataEncryption is a logical database's transparent-data-encryption
// configuration. Azure models it as a single "current" sub-resource of the
// database, so it is keyed by (server, database) and carries just the state.
type TransparentDataEncryption struct {
	Server   string
	Database string
	State    string
}

// TransparentDataEncryptions is an OPTIONAL Azure SQL capability, discovered by
// type assertion. It exposes the database transparentDataEncryption/current
// sub-resource (set/get/list). A TDE record is materialized as Enabled when a
// database is created, so a database always has one. Drivers that do not
// implement it answer InvalidAction.
type TransparentDataEncryptions interface {
	SetTransparentDataEncryption(
		ctx context.Context, cfg TransparentDataEncryptionConfig,
	) (*TransparentDataEncryption, error)
	GetTransparentDataEncryption(ctx context.Context, server, database string) (*TransparentDataEncryption, error)
	ListTransparentDataEncryption(ctx context.Context, server, database string) ([]TransparentDataEncryption, error)
}

// ShortTermRetentionPolicy is a database's backupShortTermRetentionPolicies/
// default: point-in-time restore retention and differential backup interval.
type ShortTermRetentionPolicy struct {
	Server                    string
	Database                  string
	RetentionDays             int
	DiffBackupIntervalInHours int
}

// LongTermRetentionPolicy is a database's backupLongTermRetentionPolicies/
// default. Retentions are ISO-8601 durations, stored verbatim.
type LongTermRetentionPolicy struct {
	Server           string
	Database         string
	WeeklyRetention  string
	MonthlyRetention string
	YearlyRetention  string
	WeekOfYear       int
}

// DatabaseRetentionPolicies is an OPTIONAL Azure SQL capability, discovered by
// type assertion. Every database has both policies; a database that never set
// one reports the Azure default.
type DatabaseRetentionPolicies interface {
	SetShortTermRetention(ctx context.Context, p *ShortTermRetentionPolicy) (*ShortTermRetentionPolicy, error)
	GetShortTermRetention(ctx context.Context, server, database string) (*ShortTermRetentionPolicy, error)
	SetLongTermRetention(ctx context.Context, p *LongTermRetentionPolicy) (*LongTermRetentionPolicy, error)
	GetLongTermRetention(ctx context.Context, server, database string) (*LongTermRetentionPolicy, error)
}

// ServerConnectionPolicies is an OPTIONAL Azure SQL capability: a server's
// connectionPolicies/default connection type (Default, Proxy or Redirect).
type ServerConnectionPolicies interface {
	SetConnectionPolicy(ctx context.Context, server, connectionType string) (string, error)
	GetConnectionPolicy(ctx context.Context, server string) (string, error)
}

// FirewallRuleConfig describes a server firewall rule to create or replace.
type FirewallRuleConfig struct {
	Server         string
	Name           string
	StartIPAddress string
	EndIPAddress   string
}

// FirewallRule is a server-level IP allow rule.
type FirewallRule struct {
	Server         string
	Name           string
	StartIPAddress string
	EndIPAddress   string
	ARN            string
}

// FirewallRules is an OPTIONAL capability for managing server firewall rules,
// discovered by type assertion.
type FirewallRules interface {
	CreateFirewallRule(ctx context.Context, cfg FirewallRuleConfig) (*FirewallRule, error)
	GetFirewallRule(ctx context.Context, server, name string) (*FirewallRule, error)
	ListFirewallRules(ctx context.Context, server string) ([]FirewallRule, error)
	DeleteFirewallRule(ctx context.Context, server, name string) error
}

// ConfigurationConfig sets a single server parameter value.
type ConfigurationConfig struct {
	Server string
	Name   string
	Value  string
}

// Configuration is a server parameter (engine setting). DefaultValue,
// DataType and AllowedValues describe the parameter; Source records whether the
// current value is a user override or the system default.
type Configuration struct {
	Server        string
	Name          string
	Value         string
	Source        string
	DataType      string
	DefaultValue  string
	AllowedValues string
	ARN           string
}

// Configurations is an OPTIONAL capability for reading and setting server
// parameters, discovered by type assertion. Parameters have engine defaults, so
// there is no create/delete: only set (update), get and list.
type Configurations interface {
	SetConfiguration(ctx context.Context, cfg ConfigurationConfig) (*Configuration, error)
	GetConfiguration(ctx context.Context, server, name string) (*Configuration, error)
	ListConfigurations(ctx context.Context, server string) ([]Configuration, error)
}

// BatchConfigurations is an OPTIONAL capability for applying several server
// parameters atomically (MySQL Flexible Server's updateConfigurations),
// discovered by type assertion. All entries are validated before any is
// applied, so a bad entry never leaves earlier ones persisted.
type BatchConfigurations interface {
	BatchSetConfigurations(ctx context.Context, server string, cfgs []ConfigurationConfig) ([]Configuration, error)
}

// Failover is an OPTIONAL capability that triggers a server failover to its
// standby, discovered by type assertion.
type Failover interface {
	FailoverInstance(ctx context.Context, id string) error
}

// ScopedDelete is an OPTIONAL capability, discovered by type assertion. It lets
// a scoped provider (Azure MySQL/Postgres Flexible Server) refuse to delete an
// instance that does not belong to the caller's subscription/resource group:
// a single atomic check-and-delete, avoiding the fetch-then-delete race a
// handler-level Scope check on top of the plain DeleteInstance would leave.
// AWS RDS and GCP Cloud SQL have no resource-group concept and do not
// implement this interface, so their DeleteInstance is used unscoped.
type ScopedDelete interface {
	DeleteInstanceInScope(ctx context.Context, id string, filter scope.Scope) error
}

// FinalSnapshot says what a delete does with the data of the resource: take a
// snapshot named ID, or none when Skip is set.
type FinalSnapshot struct {
	Skip bool
	ID   string
	// RetentionPeriod is how many days a Redshift manual snapshot is kept. Nil
	// takes the cluster's default.
	RetentionPeriod *int
}

// FinalSnapshotInstances is an OPTIONAL capability, discovered by type
// assertion: a delete that takes a final snapshot first. A refused delete
// leaves no snapshot.
type FinalSnapshotInstances interface {
	DeleteInstanceWithSnapshot(ctx context.Context, id string, final FinalSnapshot) error
}

// FinalSnapshotClusters is FinalSnapshotInstances for clusters.
type FinalSnapshotClusters interface {
	DeleteClusterWithSnapshot(ctx context.Context, id string, final FinalSnapshot) error
}

// ReasonServerNameInUse is the reason of a create whose server name belongs to
// another resource group: the names are part of a public host name.
const ReasonServerNameInUse = "Conflict"

// ScopedInstances is an OPTIONAL capability, discovered by type assertion, of
// the providers that keep instances in resource groups (Azure MySQL/Postgres
// Flexible Server). An instance outside filter is not found, and the check and
// the change are one step.
type ScopedInstances interface {
	GetInstanceInScope(ctx context.Context, id string, filter scope.Scope) (*Instance, error)
	ModifyInstanceInScope(ctx context.Context, id string, input ModifyInstanceInput, filter scope.Scope) (*Instance, error)
}

// VulnerabilityAssessment is the vulnerability assessment setting every Azure
// SQL server has.
type VulnerabilityAssessment struct {
	Server string
	State  string
}

// VulnerabilityAssessments is an OPTIONAL capability (Azure SQL), discovered by
// type assertion.
type VulnerabilityAssessments interface {
	GetVulnerabilityAssessment(ctx context.Context, server string) (*VulnerabilityAssessment, error)
}

// VNetRuleConfig describes a virtual-network rule to create (Azure SQL).
type VNetRuleConfig struct {
	Server                string
	Name                  string
	SubnetID              string
	IgnoreMissingEndpoint bool
}

// VNetRule allows traffic from a virtual-network subnet to a server.
type VNetRule struct {
	Server                string
	Name                  string
	SubnetID              string
	IgnoreMissingEndpoint bool
	State                 string
	ARN                   string
}

// VNetRules is an OPTIONAL Azure SQL capability, discovered by type assertion.
type VNetRules interface {
	CreateVNetRule(ctx context.Context, cfg VNetRuleConfig) (*VNetRule, error)
	GetVNetRule(ctx context.Context, server, name string) (*VNetRule, error)
	ListVNetRules(ctx context.Context, server string) ([]VNetRule, error)
	DeleteVNetRule(ctx context.Context, server, name string) error
}

// ElasticPoolConfig describes an elastic pool to create (Azure SQL).
type ElasticPoolConfig struct {
	Server   string
	Name     string
	Location string
	SKUName  string
	SKUTier  string
	// SKUCapacity is the vCore/DTU count on the pool SKU (sku.capacity).
	// Optional: zero means unset, so a request that omits it carries no
	// capacity. Only the Azure SQL provider populates it.
	SKUCapacity  int
	MaxSizeBytes int64
	MinCapacity  float64
	MaxCapacity  float64
}

// ElasticPool is a shared-resource pool that databases on a server draw from.
type ElasticPool struct {
	Server   string
	Name     string
	Location string
	SKUName  string
	SKUTier  string
	// SKUCapacity echoes the vCore/DTU count on read (sku.capacity); zero
	// when unset. Azure SQL only.
	SKUCapacity  int
	MaxSizeBytes int64
	MinCapacity  float64
	MaxCapacity  float64
	State        string
	ARN          string
}

// ElasticPools is an OPTIONAL Azure SQL capability, discovered by type assertion.
type ElasticPools interface {
	CreateElasticPool(ctx context.Context, cfg ElasticPoolConfig) (*ElasticPool, error)
	UpdateElasticPool(ctx context.Context, cfg ElasticPoolConfig) (*ElasticPool, error)
	GetElasticPool(ctx context.Context, server, name string) (*ElasticPool, error)
	ListElasticPools(ctx context.Context, server string) ([]ElasticPool, error)
	DeleteElasticPool(ctx context.Context, server, name string) error
}

// ElasticPoolName extracts the pool name from an elasticPoolId, which may be
// a bare name or a full ARM resource ID ending in ".../elasticPools/{name}".
// Shared by the provider (which owns the pool store) and the wire server
// (which must validate a pool reference before mutating a database), so the
// two never parse the id differently.
func ElasticPoolName(id string) string {
	const marker = "/elasticPools/"
	if i := strings.LastIndex(id, marker); i >= 0 {
		return id[i+len(marker):]
	}

	return id
}

// SourceDatabaseRef extracts the source server and database name from an Azure
// SQL sourceDatabaseId, a full ARM resource ID of the form
// ".../servers/{server}/databases/{database}". Returns ok=false when id is not
// a database resource ID (e.g. a bare database name), so a caller can fall back
// to treating it as a same-server reference. Shared by the provider (which owns
// the database store) and the wire server so both parse the id identically.
func SourceDatabaseRef(id string) (server, database string, ok bool) {
	const dbMarker = "/databases/"

	const srvMarker = "/servers/"

	di := strings.LastIndex(id, dbMarker)
	si := strings.Index(id, srvMarker)

	if di < 0 || si < 0 || si >= di {
		return "", "", false
	}

	server = id[si+len(srvMarker) : di]
	database = id[di+len(dbMarker):]

	if server == "" || database == "" || strings.Contains(server, "/") || strings.Contains(database, "/") {
		return "", "", false
	}

	return server, database, true
}

// ParseAzureSQLSKU derives the tier, hardware family and vCore/DTU capacity that
// real Azure SQL reports for a database service-objective (SKU) name, so a create
// that supplies only the name reads back the full sku object real Azure fills in.
// Matching is case-insensitive. The service-objective name is authoritative:
// Azure ignores a mismatched tier/capacity in the request and returns the values
// the name implies.
//
//   - vCore names encode tier_[S_]family_capacity: "GP_Gen5_2" → GeneralPurpose,
//     Gen5, 2; "GP_S_Gen5_2" (serverless) → GeneralPurpose, Gen5, 2;
//     "BC_Gen5_4" → BusinessCritical, Gen5, 4; "HS_Gen5_2" → Hyperscale, Gen5, 2;
//     "BC_M_8" → BusinessCritical, M, 8; "HS_8IM_24" → Hyperscale, 8IM, 24.
//   - DTU names encode only the tier: the documented Standard and Premium
//     service objectives map to their tier, and "Basic" → Basic (their fixed
//     DTU capacity is not encoded in the name and is left to the caller).
//
// Returns zero values for an unrecognized name (e.g. an elastic-pool sku), so a
// caller derives nothing and keeps whatever it already holds. Shared by the
// provider (which stores the sku so Resource Graph discovery reports the right
// tier) and the wire server (which echoes sku.family on read), so the two never
// derive the sku differently.
func ParseAzureSQLSKU(name string) (tier, family string, capacity int) {
	if name == "" {
		return "", "", 0
	}

	normalized := strings.ToUpper(name)
	parts := strings.Split(normalized, "_")

	switch parts[0] {
	case "GP":
		tier = "GeneralPurpose"
	case "BC":
		tier = "BusinessCritical"
	case "HS":
		tier = "Hyperscale"
	}

	if tier != "" {
		family, capacity = vCoreFamilyCapacity(parts)
		return tier, canonicalAzureSQLFamily(family), capacity
	}

	return dtuTier(normalized), "", 0
}

const (
	azureSQLFamilyGen4   = "Gen4"
	azureSQLFamilyGen5   = "Gen5"
	azureSQLFamilyFsv2   = "Fsv2"
	azureSQLFamilyM      = "M"
	azureSQLFamily8IM    = "8IM"
	azureSQLFamilyDC     = "DC"
	azureSQLFamilyPRMS   = "PRMS"
	azureSQLFamilyMOPRMS = "MOPRMS"
)

// canonicalAzureSQLFamily maps an uppercased family segment back to the mixed
// case Azure reports, while preserving already-canonical or unknown values.
func canonicalAzureSQLFamily(family string) string {
	switch family {
	case "GEN4":
		return azureSQLFamilyGen4
	case "GEN5":
		return azureSQLFamilyGen5
	case "FSV2":
		return azureSQLFamilyFsv2
	case azureSQLFamilyM:
		return azureSQLFamilyM
	case azureSQLFamily8IM:
		return azureSQLFamily8IM
	case azureSQLFamilyDC:
		return azureSQLFamilyDC
	case azureSQLFamilyPRMS:
		return azureSQLFamilyPRMS
	case azureSQLFamilyMOPRMS:
		return azureSQLFamilyMOPRMS
	default:
		return family
	}
}

const vCorePartsWithFamily = 2

// vCoreFamilyCapacity extracts the hardware family and vCore count from the parts
// of a vCore sku name split on "_". A trailing integer segment is the capacity;
// the hardware family is the second segment, skipping the optional "S"
// serverless marker (Gen5, Fsv2, DC, PRMS, …). Split names such as "HS_PRMS"
// still identify their family while leaving capacity to the caller. parts always
// has at least one element (strings.Split never returns empty), so the checks
// below are bounds-safe.
func vCoreFamilyCapacity(parts []string) (family string, capacity int) {
	if len(parts) < vCorePartsWithFamily {
		return "", 0
	}

	if c, err := strconv.Atoi(parts[len(parts)-1]); err == nil {
		capacity = c
	}

	family = parts[1]
	if family == "S" && len(parts) >= 3 {
		family = parts[2]
	}

	return family, capacity
}

// dtuTier maps a documented DTU service-objective name to its pricing tier.
// Every other name is a non-DTU sku this helper does not classify.
func dtuTier(name string) string {
	const (
		basic    = "Basic"
		standard = "Standard"
		premium  = "Premium"
	)

	switch name {
	case "BASIC":
		return basic
	case "STANDARD", "S0", "S1", "S2", "S3", "S4", "S6", "S7", "S9", "S12":
		return standard
	case "PREMIUM", "P1", "P2", "P4", "P6", "P11", "P15":
		return premium
	default:
		return ""
	}
}

// FailoverGroupConfig describes a failover group to create (Azure SQL).
type FailoverGroupConfig struct {
	Server             string
	Name               string
	FailoverPolicy     string
	GracePeriodMinutes int32
	PartnerServers     []string
	Databases          []string
}

// FailoverGroup groups databases that fail over together to a partner server.
type FailoverGroup struct {
	Server             string
	Name               string
	FailoverPolicy     string
	GracePeriodMinutes int32
	PartnerServers     []string
	Databases          []string
	ReplicationRole    string
	ARN                string
}

// FailoverGroups is an OPTIONAL Azure SQL capability, discovered by type
// assertion. Failover flips the local replication role between Primary and
// Secondary.
type FailoverGroups interface {
	CreateFailoverGroup(ctx context.Context, cfg FailoverGroupConfig) (*FailoverGroup, error)
	UpdateFailoverGroup(ctx context.Context, cfg FailoverGroupConfig) (*FailoverGroup, error)
	GetFailoverGroup(ctx context.Context, server, name string) (*FailoverGroup, error)
	ListFailoverGroups(ctx context.Context, server string) ([]FailoverGroup, error)
	DeleteFailoverGroup(ctx context.Context, server, name string) error
	FailoverFailoverGroup(ctx context.Context, server, name string) (*FailoverGroup, error)
}

// AADAdminConfig sets the Azure AD administrator on a server (Azure SQL).
type AADAdminConfig struct {
	Server   string
	Login    string
	SID      string
	TenantID string
}

// AADAdmin is a server's Azure Active Directory administrator. A server has at
// most one; Name is always "ActiveDirectory".
type AADAdmin struct {
	Server   string
	Name     string
	Login    string
	SID      string
	TenantID string
	ARN      string
}

// AADAdmins is an OPTIONAL Azure SQL capability, discovered by type assertion.
type AADAdmins interface {
	SetAADAdmin(ctx context.Context, cfg AADAdminConfig) (*AADAdmin, error)
	GetAADAdmin(ctx context.Context, server, name string) (*AADAdmin, error)
	ListAADAdmins(ctx context.Context, server string) ([]AADAdmin, error)
	DeleteAADAdmin(ctx context.Context, server, name string) error
}

// ManagedInstanceConfig describes an Azure SQL Managed Instance to create.
type ManagedInstanceConfig struct {
	Name        string
	Location    string
	AdminLogin  string
	SKUName     string
	SKUTier     string
	LicenseType string
	SubnetID    string
	VCores      int
	StorageGB   int
	// StorageAccountType is the backup storage redundancy (GRS/ZRS/LRS →
	// GeoRedundant/ZoneRedundant/LocalRedundant), a per-instance cost input.
	StorageAccountType string
	Tags               map[string]string
	// Scope is the subscription and resource group the instance is created
	// in, so a resource-group delete can find it.
	Scope scope.Scope
}

// ManagedInstance is a SQL Managed Instance: a fully-managed instance that
// hosts managed databases, distinct from the single-database logical server.
type ManagedInstance struct {
	Name        string
	Location    string
	AdminLogin  string
	SKUName     string
	SKUTier     string
	LicenseType string
	SubnetID    string
	VCores      int
	StorageGB   int
	// StorageAccountType is the backup storage redundancy echoed on read.
	StorageAccountType string
	State              string
	FQDN               string
	ARN                string
	Tags               map[string]string
	Scope              scope.Scope
}

// ManagedDatabaseConfig describes a database on a managed instance.
type ManagedDatabaseConfig struct {
	Instance  string
	Name      string
	Collation string
}

// ManagedDatabase is a database hosted on a managed instance.
type ManagedDatabase struct {
	Instance  string
	Name      string
	Collation string
	Status    string
	ARN       string
}

// ManagedInstances is an OPTIONAL Azure SQL capability covering SQL Managed
// Instances and their managed databases, discovered by type assertion.
type ManagedInstances interface {
	CreateManagedInstance(ctx context.Context, cfg ManagedInstanceConfig) (*ManagedInstance, error)
	UpdateManagedInstance(ctx context.Context, cfg ManagedInstanceConfig) (*ManagedInstance, error)
	GetManagedInstance(ctx context.Context, name string) (*ManagedInstance, error)
	ListManagedInstances(ctx context.Context) ([]ManagedInstance, error)
	DeleteManagedInstance(ctx context.Context, name string) error
	StartManagedInstance(ctx context.Context, name string) error
	StopManagedInstance(ctx context.Context, name string) error
	FailoverManagedInstance(ctx context.Context, name string) error

	CreateManagedDatabase(ctx context.Context, cfg ManagedDatabaseConfig) (*ManagedDatabase, error)
	GetManagedDatabase(ctx context.Context, instance, name string) (*ManagedDatabase, error)
	ListManagedDatabases(ctx context.Context, instance string) ([]ManagedDatabase, error)
	DeleteManagedDatabase(ctx context.Context, instance, name string) error
}

// UserConfig describes a database user to create or update (Cloud SQL).
type UserConfig struct {
	Instance string
	Name     string
	Host     string
	Password string
	// DatabaseRoles are the PostgreSQL roles granted to an AlloyDB user. On
	// UpdateUser nil means "no change" and an empty list revokes them all, unless
	// KeepExtraRoles keeps the roles the list does not name. Other engines ignore both.
	DatabaseRoles  []string
	KeepExtraRoles bool
}

// User is a database user account on a server/instance.
type User struct {
	Instance string
	Name     string
	Host     string
	// Password is the user's login credential. It is write-only: set on
	// CreateUser/UpdateUser and used to authenticate against a real backing
	// engine, but never surfaced back on the wire (Cloud SQL, like AWS/Azure,
	// does not echo passwords). RDS/Redshift/Azure-SQL consumers leave it empty.
	Password string
	// DatabaseRoles are the PostgreSQL roles of an AlloyDB user.
	DatabaseRoles []string
}

// Users is an OPTIONAL capability for managing database user accounts,
// discovered by type assertion.
type Users interface {
	CreateUser(ctx context.Context, cfg UserConfig) (*User, error)
	GetUser(ctx context.Context, instance, name string) (*User, error)
	ListUsers(ctx context.Context, instance string) ([]User, error)
	UpdateUser(ctx context.Context, cfg UserConfig) (*User, error)
	DeleteUser(ctx context.Context, instance, name string) error
}

// SslCertConfig describes a client SSL certificate to create (Cloud SQL).
type SslCertConfig struct {
	Instance   string
	CommonName string
}

// SslCert is a client SSL certificate for connecting to an instance. The mock
// derives a deterministic fingerprint from the common name and returns a
// placeholder PEM so SDK round-trips carry a well-formed shape.
type SslCert struct {
	Instance        string
	CommonName      string
	Sha1Fingerprint string
	Cert            string
	SerialNumber    string
}

// SslCerts is an OPTIONAL capability for managing client SSL certificates,
// discovered by type assertion.
type SslCerts interface {
	CreateSslCert(ctx context.Context, cfg SslCertConfig) (*SslCert, error)
	GetSslCert(ctx context.Context, instance, sha1 string) (*SslCert, error)
	ListSslCerts(ctx context.Context, instance string) ([]SslCert, error)
	DeleteSslCert(ctx context.Context, instance, sha1 string) error
}

// Clonable is an OPTIONAL capability that copies an instance to a new one
// (Cloud SQL), discovered by type assertion.
type Clonable interface {
	CloneInstance(ctx context.Context, sourceID, destID string) (*Instance, error)
}

// ReplicaPromotion is an OPTIONAL capability that promotes a read replica to a
// standalone primary (Cloud SQL), discovered by type assertion.
type ReplicaPromotion interface {
	PromoteReplica(ctx context.Context, id string) error
}

// Parameter is a single engine parameter within a parameter group. Only
// user-set parameters are modeled; the emulator does not fabricate the hundreds
// of engine defaults real AWS returns.
type Parameter struct {
	Name        string
	Value       string
	ApplyMethod string // "immediate" | "pending-reboot"
	Source      string // "user" | "engine-default"
	ApplyType   string
	DataType    string
	Description string
}

// ParameterGroupConfig configures a new DB (or DB cluster) parameter group.
type ParameterGroupConfig struct {
	Name        string
	Family      string // e.g. "mysql8.0", "aurora-postgresql15"
	Description string
	Tags        map[string]string
}

// ParameterGroup is a named set of engine parameters applied to instances.
// Parameters is keyed by parameter name and retains each parameter's apply
// method.
type ParameterGroup struct {
	Name        string
	Family      string
	Description string
	ARN         string
	Parameters  map[string]Parameter
}

// ClusterParameterGroup is the cluster-scoped analog of ParameterGroup.
type ClusterParameterGroup struct {
	Name        string
	Family      string
	Description string
	ARN         string
	Parameters  map[string]Parameter
}

// ParameterGroups is an OPTIONAL capability covering both DB parameter groups
// and DB cluster parameter groups, discovered by type assertion like
// SubnetGroups. Real AWS reuses the same DBParameterGroup fault codes for the
// cluster variants, so they share error mapping.
type ParameterGroups interface {
	CreateDBParameterGroup(ctx context.Context, cfg ParameterGroupConfig) (*ParameterGroup, error)
	DescribeDBParameterGroups(ctx context.Context, names []string) ([]ParameterGroup, error)
	ModifyDBParameterGroup(ctx context.Context, name string, params []Parameter) (*ParameterGroup, error)
	DeleteDBParameterGroup(ctx context.Context, name string) error
	DescribeDBParameters(ctx context.Context, name string) ([]Parameter, error)
	ResetDBParameterGroup(ctx context.Context, name string, params []string, resetAll bool) (*ParameterGroup, error)
	CopyDBParameterGroup(ctx context.Context, source, target, description string) (*ParameterGroup, error)

	CreateDBClusterParameterGroup(ctx context.Context, cfg ParameterGroupConfig) (*ClusterParameterGroup, error)
	DescribeDBClusterParameterGroups(ctx context.Context, names []string) ([]ClusterParameterGroup, error)
	ModifyDBClusterParameterGroup(ctx context.Context, name string, params []Parameter) (*ClusterParameterGroup, error)
	DeleteDBClusterParameterGroup(ctx context.Context, name string) error
	DescribeDBClusterParameters(ctx context.Context, name string) ([]Parameter, error)
	ResetDBClusterParameterGroup(ctx context.Context, name string, params []string, resetAll bool) (*ClusterParameterGroup, error)
	CopyDBClusterParameterGroup(ctx context.Context, source, target, description string) (*ClusterParameterGroup, error)
}

// OptionGroupConfig configures a new option group.
type OptionGroupConfig struct {
	Name               string
	EngineName         string
	MajorEngineVersion string
	Description        string
	Tags               map[string]string
}

// Option is an option included in an option group.
type Option struct {
	Name     string
	Port     int
	Version  string
	Settings map[string]string
}

// OptionGroup is a named set of engine options applied to instances.
type OptionGroup struct {
	Name               string
	EngineName         string
	MajorEngineVersion string
	Description        string
	ARN                string
	Options            []Option
}

// OptionGroupOption is an option available to include in an option group for a
// given engine (metadata, returned by DescribeOptionGroupOptions).
type OptionGroupOption struct {
	Name               string
	Description        string
	EngineName         string
	MajorEngineVersion string
	Persistent         bool
	Permanent          bool
}

// OptionGroups is an OPTIONAL capability. Option groups are an AWS-only
// concept, discovered by type assertion like SubnetGroups.
type OptionGroups interface {
	CreateOptionGroup(ctx context.Context, cfg OptionGroupConfig) (*OptionGroup, error)
	DescribeOptionGroups(ctx context.Context, names []string, engineName string) ([]OptionGroup, error)
	ModifyOptionGroup(ctx context.Context, name string, include []Option, remove []string) (*OptionGroup, error)
	DeleteOptionGroup(ctx context.Context, name string) error
	CopyOptionGroup(ctx context.Context, source, target, description string) (*OptionGroup, error)
	DescribeOptionGroupOptions(ctx context.Context, engineName, majorEngineVersion string) ([]OptionGroupOption, error)
}

// ReadReplicaConfig configures a new read replica.
type ReadReplicaConfig struct {
	ID                 string // new replica instance identifier
	SourceInstanceID   string
	InstanceClass      string
	AvailabilityZone   string
	Port               int
	PubliclyAccessible bool
	// DBParameterGroupName overrides the replica's parameter group. Empty
	// means "no override": AWS inherits the source instance's DBParameterGroup
	// for a same-Region replica.
	DBParameterGroupName string
	Tags                 map[string]string
}

// ReadReplicas is an OPTIONAL capability for creating and promoting read
// replicas, discovered by type assertion.
type ReadReplicas interface {
	CreateDBInstanceReadReplica(ctx context.Context, cfg ReadReplicaConfig) (*Instance, error)
	PromoteReadReplica(ctx context.Context, id string) (*Instance, error)
}

// RestoreInstanceToPointInTimeInput configures a point-in-time instance restore.
type RestoreInstanceToPointInTimeInput struct {
	SourceInstanceID        string
	TargetInstanceID        string
	InstanceClass           string
	UseLatestRestorableTime bool
	RestoreTime             time.Time
	Tags                    map[string]string
}

// RestoreClusterToPointInTimeInput configures a point-in-time cluster restore.
type RestoreClusterToPointInTimeInput struct {
	SourceClusterID         string
	TargetClusterID         string
	UseLatestRestorableTime bool
	RestoreTime             time.Time
	Tags                    map[string]string
}

// AdvancedRestore is an OPTIONAL capability covering snapshot copy and
// point-in-time restore for instances and clusters, discovered by type
// assertion.
type AdvancedRestore interface {
	CopyDBSnapshot(ctx context.Context, source, target string, tags map[string]string) (*Snapshot, error)
	CopyDBClusterSnapshot(ctx context.Context, source, target string, tags map[string]string) (*ClusterSnapshot, error)
	RestoreDBInstanceToPointInTime(ctx context.Context, input RestoreInstanceToPointInTimeInput) (*Instance, error)
	RestoreDBClusterToPointInTime(ctx context.Context, input RestoreClusterToPointInTimeInput) (*Cluster, error)
}

// BackupRestorer is an OPTIONAL capability for restoring a backup in place
// onto an existing instance, discovered by type assertion. Cloud SQL's
// restoreBackup overwrites the target instance's data from a backup run rather
// than provisioning a new instance (unlike RestoreInstanceFromSnapshot), so the
// target must already exist.
type BackupRestorer interface {
	RestoreBackup(ctx context.Context, targetInstanceID, backupRunID string) (*Instance, error)
}

// ProxyAuth is one authentication config entry on a DB proxy.
type ProxyAuth struct {
	AuthScheme             string // "SECRETS"
	SecretARN              string
	IAMAuth                string // "DISABLED" | "REQUIRED"
	Description            string
	ClientPasswordAuthType string
}

// DBProxyConfig configures a new DB proxy.
type DBProxyConfig struct {
	Name                string
	EngineFamily        string // "MYSQL" | "POSTGRESQL" | "SQLSERVER"
	RoleARN             string
	VPCSubnetIDs        []string
	VPCSecurityGroupIDs []string
	RequireTLS          bool
	IdleClientTimeout   int
	DebugLogging        bool
	Auth                []ProxyAuth
	Tags                map[string]string
}

// ModifyDBProxyInput holds modifiable proxy attributes; nil pointers mean "no
// change".
type ModifyDBProxyInput struct {
	RequireTLS        *bool
	IdleClientTimeout *int
	DebugLogging      *bool
	RoleARN           string
}

// ProxyTarget is an instance or cluster registered behind a proxy.
type ProxyTarget struct {
	Type          string // "RDS_INSTANCE" | "TRACKED_CLUSTER"
	RDSResourceID string
	Endpoint      string
	Port          int
}

// ProxyTargetGroup is a proxy's connection-pool target group. Each proxy has a
// single implicit "default" group.
type ProxyTargetGroup struct {
	Name      string
	ProxyName string
	ARN       string
	IsDefault bool
}

// DBProxy is an RDS Proxy in front of one or more instances/clusters.
type DBProxy struct {
	Name                string
	ARN                 string
	Status              string
	EngineFamily        string
	RoleARN             string
	Endpoint            string
	VPCSubnetIDs        []string
	VPCSecurityGroupIDs []string
	RequireTLS          bool
	IdleClientTimeout   int
	DebugLogging        bool
	Auth                []ProxyAuth
	CreatedAt           time.Time
	Targets             []ProxyTarget
}

// EventSubscriptionConfig configures a new RDS event subscription.
type EventSubscriptionConfig struct {
	Name            string
	SnsTopicARN     string
	SourceType      string // "db-instance", "db-cluster", "db-snapshot", …
	EventCategories []string
	SourceIDs       []string
	Enabled         bool
	Tags            map[string]string
}

// EventSubscription is an RDS event notification subscription.
type EventSubscription struct {
	Name            string
	ARN             string
	CustomerAWSID   string
	SnsTopicARN     string
	SourceType      string
	Status          string
	EventCategories []string
	SourceIDs       []string
	Enabled         bool
	CreatedAt       time.Time
}

// ModifyEventSubscriptionInput holds modifiable subscription attributes; nil /
// zero fields mean "no change".
type ModifyEventSubscriptionInput struct {
	SnsTopicARN     string
	SourceType      string
	EventCategories []string
	Enabled         *bool
}

// Event is a single RDS event.
type Event struct {
	SourceIdentifier string
	SourceType       string
	SourceARN        string
	Message          string
	EventCategories  []string
	Date             time.Time
}

// DescribeEventsInput holds the DescribeEvents filters. Zero values mean "not
// supplied": with no StartTime/EndTime/Duration the window is the past 60
// minutes, MaxRecords defaults to 100, and an empty Marker starts at the first
// record.
type DescribeEventsInput struct {
	SourceType       string
	SourceIdentifier string
	EventCategories  []string
	StartTime        time.Time
	EndTime          time.Time
	// Duration is the window length in minutes ending at EndTime (or now).
	Duration   int
	MaxRecords int
	Marker     string
}

// EventCategoryGroup lists the event categories available for a source type.
type EventCategoryGroup struct {
	SourceType      string
	EventCategories []string
}

// EventSubscriptions is an OPTIONAL capability for RDS event subscriptions and
// event queries, discovered by type assertion.
type EventSubscriptions interface {
	CreateEventSubscription(ctx context.Context, cfg EventSubscriptionConfig) (*EventSubscription, error)
	DescribeEventSubscriptions(ctx context.Context, names []string) ([]EventSubscription, error)
	ModifyEventSubscription(ctx context.Context, name string, input ModifyEventSubscriptionInput) (*EventSubscription, error)
	DeleteEventSubscription(ctx context.Context, name string) (*EventSubscription, error)
	// DescribeEvents returns matching events oldest first plus the next-page Marker.
	DescribeEvents(ctx context.Context, input DescribeEventsInput) ([]Event, string, error)
	DescribeEventCategories(ctx context.Context, sourceType string) ([]EventCategoryGroup, error)
}

// DBProxies is an OPTIONAL capability for RDS Proxy, discovered by type
// assertion. A proxy has a single implicit "default" target group.
type DBProxies interface {
	CreateDBProxy(ctx context.Context, cfg DBProxyConfig) (*DBProxy, error)
	DescribeDBProxies(ctx context.Context, names []string) ([]DBProxy, error)
	ModifyDBProxy(ctx context.Context, name string, input ModifyDBProxyInput) (*DBProxy, error)
	DeleteDBProxy(ctx context.Context, name string) (*DBProxy, error)
	RegisterDBProxyTargets(ctx context.Context, name, targetGroup string, instanceIDs, clusterIDs []string) ([]ProxyTarget, error)
	DeregisterDBProxyTargets(ctx context.Context, name, targetGroup string, instanceIDs, clusterIDs []string) error
	DescribeDBProxyTargets(ctx context.Context, name, targetGroup string) ([]ProxyTarget, error)
	DescribeDBProxyTargetGroups(ctx context.Context, name string) ([]ProxyTargetGroup, error)
}

// ClusterEndpointConfig configures a custom Aurora cluster endpoint.
type ClusterEndpointConfig struct {
	EndpointID      string
	ClusterID       string
	EndpointType    string // "READER" | "ANY"
	StaticMembers   []string
	ExcludedMembers []string
}

// ModifyClusterEndpointInput holds modifiable custom-endpoint attributes.
type ModifyClusterEndpointInput struct {
	EndpointType    string
	StaticMembers   []string
	ExcludedMembers []string
}

// ClusterEndpoint is an Aurora cluster endpoint: either a built-in WRITER /
// READER endpoint auto-provisioned at cluster create time, or a user-created
// CUSTOM endpoint.
type ClusterEndpoint struct {
	EndpointID         string
	ClusterID          string
	ARN                string
	Endpoint           string
	Status             string
	EndpointType       string // "WRITER" | "READER" (built-in) or "CUSTOM" (user-created)
	CustomEndpointType string // "READER" | "ANY" (custom endpoints only)
	StaticMembers      []string
	ExcludedMembers    []string
}

// ClusterEndpoints is an OPTIONAL capability for Aurora custom cluster
// endpoints, discovered by type assertion.
type ClusterEndpoints interface {
	CreateDBClusterEndpoint(ctx context.Context, cfg ClusterEndpointConfig) (*ClusterEndpoint, error)
	DescribeDBClusterEndpoints(ctx context.Context, clusterID, endpointID string) ([]ClusterEndpoint, error)
	ModifyDBClusterEndpoint(ctx context.Context, endpointID string, input ModifyClusterEndpointInput) (*ClusterEndpoint, error)
	DeleteDBClusterEndpoint(ctx context.Context, endpointID string) (*ClusterEndpoint, error)
}

// ClusterFailover is an OPTIONAL capability to fail a cluster over to a
// specific member, discovered by type assertion.
type ClusterFailover interface {
	FailoverDBCluster(ctx context.Context, clusterID, targetInstanceID string) (*Cluster, error)
}

// ClusterRoles is an OPTIONAL capability to associate and disassociate IAM
// roles with an Aurora DB cluster (AWS RDS AddRoleToDBCluster /
// RemoveRoleFromDBCluster), discovered by type assertion. The associations are
// reported in Cluster.AssociatedRoles.
type ClusterRoles interface {
	AddRoleToDBCluster(ctx context.Context, clusterID, roleARN, featureName string) error
	RemoveRoleFromDBCluster(ctx context.Context, clusterID, roleARN, featureName string) error
}

// GlobalClusterMember is a cluster participating in an Aurora global cluster.
type GlobalClusterMember struct {
	DBClusterARN string
	IsWriter     bool
}

// GlobalClusterConfig configures a new Aurora global cluster.
type GlobalClusterConfig struct {
	ID                string
	Engine            string
	EngineVersion     string
	SourceDBClusterID string // optional primary cluster
	Tags              map[string]string
}

// GlobalCluster is an Aurora global (multi-region) cluster.
type GlobalCluster struct {
	ID            string
	ARN           string
	Engine        string
	EngineVersion string
	Status        string
	Members       []GlobalClusterMember
}

// GlobalClusters is an OPTIONAL capability for Aurora global clusters,
// discovered by type assertion.
type GlobalClusters interface {
	CreateGlobalCluster(ctx context.Context, cfg GlobalClusterConfig) (*GlobalCluster, error)
	DescribeGlobalClusters(ctx context.Context, ids []string) ([]GlobalCluster, error)
	ModifyGlobalCluster(ctx context.Context, id, newID, engineVersion string) (*GlobalCluster, error)
	DeleteGlobalCluster(ctx context.Context, id string) (*GlobalCluster, error)
	RemoveFromGlobalCluster(ctx context.Context, id, clusterARN string) (*GlobalCluster, error)
}

// DBEngineVersion describes an available engine version.
type DBEngineVersion struct {
	Engine                 string
	EngineVersion          string
	DBEngineDescription    string
	DBParameterGroupFamily string
}

// OrderableDBInstanceOption describes an orderable instance configuration.
type OrderableDBInstanceOption struct {
	Engine          string
	EngineVersion   string
	DBInstanceClass string
	StorageType     string
	MultiAZCapable  bool
}

// Metadata is an OPTIONAL capability exposing the engine-version and
// orderable-instance-option catalogs, discovered by type assertion.
type Metadata interface {
	DescribeDBEngineVersions(ctx context.Context, engine, engineVersion string) ([]DBEngineVersion, error)
	DescribeOrderableDBInstanceOptions(ctx context.Context, engine, engineVersion string) ([]OrderableDBInstanceOption, error)
}

// Tagging is an OPTIONAL capability for resource-level tag operations,
// discovered by type assertion. Tags are addressed by resource ARN.
type Tagging interface {
	AddTagsToResource(ctx context.Context, resourceARN string, tags map[string]string) error
	RemoveTagsFromResource(ctx context.Context, resourceARN string, keys []string) error
	ListTagsForResource(ctx context.Context, resourceARN string) (map[string]string, error)
}

// ---- AlloyDB (GCP) ----
//
// AlloyDB is a PostgreSQL-compatible managed database whose cluster/instance
// CRUD, backups (as cluster snapshots), users and databases reuse the portable
// RelationalDB + Users + Databases surface. The attributes and actions below
// are AlloyDB-specific and can't be expressed through the portable config
// structs, so they live in this optional capability (discovered by type
// assertion), mirroring the ManagedInstances precedent. GET/LIST/DELETE/MODIFY
// reuse the base surface; the *Info accessors expose the extra attributes for
// wire rendering.

// AlloyDBClusterConfig carries AlloyDB-specific cluster-create fields.
type AlloyDBClusterConfig struct {
	ID                     string
	DisplayName            string // user-settable; echoed only when the caller sets it
	DatabaseVersion        string // "POSTGRES_15", …
	Network                string
	InitialUser            string
	InitialPassword        string
	AutomatedBackupEnabled bool
	ContinuousBackup       bool
	MaintenanceDay         string // e.g. "SUNDAY"
	Tags                   map[string]string
	// Location is the request region the cluster lives in; empty means the
	// provider's default region.
	Location string
	// AllocatedIPRange is networkConfig.allocatedIpRange, echoed back.
	AllocatedIPRange string
	// AutomatedBackupPolicy holds the settings of the automated backups; nil when
	// the caller sent none. AutomatedBackupEnabled turns them on.
	AutomatedBackupPolicy *AlloyDBAutomatedBackupPolicy
}

// AlloyDBAutomatedBackupPolicy is the automatedBackupPolicy of an AlloyDB
// cluster, without its enabled flag. Durations use the API's form, such as
// "3600s". A policy retains by count or by period, not both.
type AlloyDBAutomatedBackupPolicy struct {
	BackupWindow    string // at least five minutes; empty means one hour
	Location        string // empty means the cluster's region
	KMSKeyName      string
	Labels          map[string]string
	RetentionCount  int64  // quantityBasedRetention.count
	RetentionPeriod string // timeBasedRetention.retentionPeriod
	WeeklySchedule  *AlloyDBWeeklySchedule
}

// AlloyDBWeeklySchedule says when automated backups start.
type AlloyDBWeeklySchedule struct {
	DaysOfWeek []string // "MONDAY", …
	StartTimes []AlloyDBTimeOfDay
}

// AlloyDBTimeOfDay is a UTC time of day.
type AlloyDBTimeOfDay struct {
	Hours, Minutes, Seconds, Nanos int64
}

// AlloyDBAutomatedBackupUpdate changes a cluster's automated backups. Fields
// names the policy fields to overwrite, in the API's JSON form ("backupWindow",
// "enabled"); empty overwrites the whole policy.
type AlloyDBAutomatedBackupUpdate struct {
	Enabled bool
	Policy  *AlloyDBAutomatedBackupPolicy
	Fields  []string
}

// AlloyDBBackupUpdate changes a backup; a nil field means "no change".
type AlloyDBBackupUpdate struct {
	Description *string
	DisplayName *string
	Tags        map[string]string
}

// SecondaryClusterConfig configures a cross-region SECONDARY (read replica)
// cluster created from a PRIMARY.
type SecondaryClusterConfig struct {
	ID             string
	PrimaryCluster string // source PRIMARY cluster ID
	Tags           map[string]string
	Location       string // request region; empty means the default region
}

// AlloyDBInstanceConfig carries AlloyDB-specific instance-create fields.
type AlloyDBInstanceConfig struct {
	ClusterID        string
	ID               string
	InstanceType     string // "PRIMARY" | "READ_POOL" | "SECONDARY"
	CPUCount         int
	NodeCount        int    // READ_POOL node count
	AvailabilityType string // "REGIONAL" | "ZONAL"
	GceZone          string // ZONAL only; empty picks a zone in the cluster's region
	Tags             map[string]string
	DatabaseFlags    map[string]string
}

// AlloyDBClusterInfo is the AlloyDB-native view of a cluster's extra attributes.
type AlloyDBClusterInfo struct {
	ClusterType            string // "PRIMARY" | "SECONDARY"
	DatabaseVersion        string
	Network                string
	AutomatedBackupEnabled bool
	ContinuousBackup       bool
	MaintenanceDay         string
	PrimaryCluster         string // set for a SECONDARY cluster
	AllocatedIPRange       string
	// AutomatedBackupPolicy is nil when the cluster has no policy settings.
	AutomatedBackupPolicy *AlloyDBAutomatedBackupPolicy
	// UID is the server-generated system UID (distinct from the resource id).
	UID string
	// DisplayName is the caller-supplied display name, empty when unset.
	DisplayName string
	// CreateTime / UpdateTime are the cluster's creation and last-modification
	// timestamps.
	CreateTime time.Time
	UpdateTime time.Time
}

// AlloyDBInstanceInfo is the AlloyDB-native view of an instance's extra
// attributes.
type AlloyDBInstanceInfo struct {
	InstanceType     string
	CPUCount         int
	NodeCount        int
	AvailabilityType string
	IPAddress        string
	GceZone          string
	DatabaseFlags    map[string]string
	// CreateTime / UpdateTime are the instance's creation and last-modification
	// timestamps.
	CreateTime time.Time
	UpdateTime time.Time
}

// AlloyDB is an OPTIONAL capability for AlloyDB-specific cluster/instance
// management, discovered by type assertion.
type AlloyDB interface {
	CreateAlloyDBCluster(ctx context.Context, cfg AlloyDBClusterConfig) (*Cluster, error)
	CreateSecondaryCluster(ctx context.Context, cfg SecondaryClusterConfig) (*Cluster, error)
	PromoteCluster(ctx context.Context, id string) (*Cluster, error)
	// DeleteAlloyDBCluster deletes a cluster; without force it fails with
	// FailedPrecondition while the cluster still has instances.
	DeleteAlloyDBCluster(ctx context.Context, id string, force bool) error

	CreateAlloyDBInstance(ctx context.Context, cfg AlloyDBInstanceConfig) (*Instance, error)
	FailoverInstance(ctx context.Context, clusterID, instanceID string) (*Instance, error)
	RestartInstance(ctx context.Context, clusterID, instanceID string) (*Instance, error)

	// UpdateAlloyDBBackup changes the texts and labels of a backup.
	UpdateAlloyDBBackup(ctx context.Context, id string, update AlloyDBBackupUpdate) (*ClusterSnapshot, error)

	AlloyDBClusterInfo(ctx context.Context, id string) (*AlloyDBClusterInfo, error)
	AlloyDBInstanceInfo(ctx context.Context, clusterID, instanceID string) (*AlloyDBInstanceInfo, error)

	// OwnsCluster reports whether the named cluster exists and HasClusters whether
	// there is one. The server routes the clusters path, shared with GKE and
	// Managed Kafka, by them.
	OwnsCluster(id string) bool
	HasClusters() bool

	// SupportedDatabaseFlags lists the flags an instance can set.
	SupportedDatabaseFlags(ctx context.Context) ([]AlloyDBDatabaseFlag, error)
}

// AlloyDBDatabaseFlag describes one database flag. AllowedValues belongs to a
// STRING flag, Min and Max to an INTEGER one.
type AlloyDBDatabaseFlag struct {
	Name              string
	ValueType         string
	RequiresDBRestart bool
	AllowedValues     []string
	Min, Max          int64
	// DBVersions are the database versions that have the flag.
	DBVersions []string
}
