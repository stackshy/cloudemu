// Package driver defines the interface for secret management service implementations.
package driver

import (
	"context"
	"errors"

	resourceiamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
)

// ErrDecryptionFailure marks a secret read that failed because KMS could not
// decrypt the stored value (e.g. its key is disabled or pending deletion); AWS
// Secrets Manager answers it as DecryptionFailure. The wrapped KMS error keeps
// its canonical code and message.
var ErrDecryptionFailure = errors.New("secrets manager can't decrypt the protected secret text using the provided KMS key")

// ErrEncryptionFailure marks a secret write that failed because KMS could not
// encrypt the value under its key (e.g. the key is disabled); AWS Secrets
// Manager answers it as EncryptionFailure.
var ErrEncryptionFailure = errors.New("secrets manager can't encrypt the protected secret text using the provided KMS key")

// SecretConfig describes a secret to create.
type SecretConfig struct {
	Name        string
	Description string
	Tags        map[string]string
	// KMSKeyID is the customer KMS key (ARN, key id, or alias) the secret is
	// encrypted with (AWS Secrets Manager). Empty means the default
	// aws/secretsmanager key. GCP takes it as the CMEK key of a regional
	// secret and rejects it on a global one. Ignored by Azure.
	KMSKeyID string
	// OwningService names the AWS service that manages the secret, such as
	// EventBridge. Its secrets may have a name a caller cannot choose.
	OwningService string
	// ClientRequestToken pins the initial version's id (AWS Secrets Manager uses
	// the token as the VersionId, a UUID). Empty means the provider generates
	// one. Ignored by Azure/GCP.
	ClientRequestToken string
	// Replication is the GCP Secret Manager replication policy (automatic or
	// user-managed). Required by GCP's secrets.create; ignored by AWS/Azure.
	Replication *GCPReplication
	// RequireReplication refuses a create without a Replication, as GCP does for
	// a global secret. A regional one has none.
	RequireReplication bool
	// Annotations is GCP Secret Manager custom metadata, distinct from labels.
	// Ignored by AWS/Azure.
	Annotations map[string]string
	// TTL is the input-only GCP Secret Manager time-to-live (a duration such as
	// "3600s"); the provider derives ExpireTime from it. Ignored by AWS/Azure.
	TTL string
	// ExpireTime is an explicit GCP Secret Manager RFC3339 expiry; an alternative
	// to TTL. Ignored by AWS/Azure.
	ExpireTime string
	// Rotation is the GCP Secret Manager rotation policy. Ignored by AWS/Azure.
	Rotation *GCPRotation
	// Topics are the GCP Secret Manager Pub/Sub topic names notified on control
	// plane operations. Ignored by AWS/Azure.
	Topics []string
	// VersionAliases maps GCP Secret Manager version aliases to version ids.
	// Ignored by AWS/Azure.
	VersionAliases map[string]string
	// VersionDestroyTTL is the GCP Secret Manager delayed-destruction window (a
	// duration such as "86400s"). Ignored by AWS/Azure.
	VersionDestroyTTL string
	// AddReplicaRegions are the AWS Secrets Manager Regions (and optional
	// per-replica KMS keys) to replicate the new secret to (CreateSecret
	// AddReplicaRegions). Ignored by Azure/GCP.
	AddReplicaRegions []SecretReplicaRegion
}

// SecretInfo describes a secret.
type SecretInfo struct {
	ID          string
	Name        string
	ResourceID  string
	Description string
	CreatedAt   string
	UpdatedAt   string
	Tags        map[string]string
	// KMSKeyID is the customer KMS key the secret is encrypted with (AWS Secrets
	// Manager), echoed on DescribeSecret. Empty when the default
	// aws/secretsmanager key is used. GCP regional secrets report their CMEK
	// key name here. Ignored by Azure.
	KMSKeyID string
	// Etag is an opaque optimistic-concurrency tag (GCP Secret Manager), echoed
	// on the secret resource. Empty for providers that don't model it.
	Etag string
	// Replication is the GCP Secret Manager replication policy echoed on the
	// secret resource. Nil for providers that don't model it.
	Replication *GCPReplication
	// Annotations is GCP Secret Manager custom metadata echoed on the secret.
	// Nil for providers that don't model it.
	Annotations map[string]string
	// ExpireTime is the GCP Secret Manager RFC3339 expiry, always emitted on
	// output when set (derived from TTL on input). Empty when unset.
	ExpireTime string
	// Rotation is the GCP Secret Manager rotation policy echoed on the secret.
	// Nil for providers that don't model it.
	Rotation *GCPRotation
	// Topics are the GCP Secret Manager Pub/Sub topic names echoed on the secret.
	// Nil for providers that don't model it.
	Topics []string
	// VersionAliases maps GCP Secret Manager version aliases to version ids,
	// echoed on the secret and honored by GetSecretValue. Nil when unset.
	VersionAliases map[string]string
	// PrimaryRegion is the AWS Secrets Manager Region the secret was created in
	// (DescribeSecret/ListSecrets PrimaryRegion). Empty for Azure/GCP.
	PrimaryRegion string
	// LastAccessedDate is the RFC3339 date (truncated to midnight UTC, as AWS
	// reports it) the secret value was last retrieved. Empty when the secret
	// has never been retrieved. AWS Secrets Manager only.
	LastAccessedDate string
	// ReplicationStatus lists the AWS Secrets Manager replica Regions of this
	// primary secret and their status. Nil when the secret is not replicated.
	// The slice is replaced, never mutated in place, so copies of SecretInfo
	// may share it safely.
	ReplicationStatus []SecretReplicationStatus
	// VersionDestroyTTL is the GCP Secret Manager delayed-destruction window.
	// Empty when versions are destroyed immediately.
	VersionDestroyTTL string
}

// SecretReplicaRegion is one AWS Secrets Manager replica target
// (ReplicaRegionType): a Region and the optional KMS key that encrypts the
// replica (empty selects aws/secretsmanager).
type SecretReplicaRegion struct {
	Region   string
	KMSKeyID string
}

// SecretReplicationStatus is one AWS Secrets Manager replica's status
// (ReplicationStatusType). Status is one of InSync, InProgress or Failed.
type SecretReplicationStatus struct {
	Region           string
	KMSKeyID         string
	Status           string
	StatusMessage    string
	LastAccessedDate string
}

// GCPReplica is one location a user-managed GCP secret replicates to, with an
// optional customer-managed encryption key.
type GCPReplica struct {
	Location   string
	KMSKeyName string
}

// GCPReplication is a GCP Secret Manager replication policy: automatic (with an
// optional customer-managed key) or user-managed with an explicit replica list.
type GCPReplication struct {
	Automatic           bool
	AutomaticKMSKeyName string
	UserManaged         []GCPReplica
}

// GCPRotation is a GCP Secret Manager rotation policy. RotationPeriod is
// input-only; NextRotationTime is echoed on output.
type GCPRotation struct {
	RotationPeriod   string
	NextRotationTime string
}

// SecretVersion represents a specific version of a secret value.
type SecretVersion struct {
	VersionID string
	Value     []byte
	CreatedAt string
	Current   bool
	// Binary reports that the value was stored via SecretBinary (rather than
	// SecretString), so a reader returns it in the SecretBinary field. AWS Secrets
	// Manager keeps these mutually exclusive; other providers leave it false.
	Binary bool
	// State is the lifecycle state of the version (GCP Secret Manager):
	// "ENABLED", "DISABLED", or "DESTROYED". Empty for providers that don't
	// model per-version state.
	State string
	// DestroyTime is the RFC3339 time the version was destroyed (GCP Secret
	// Manager); empty unless State is "DESTROYED".
	DestroyTime string
	// Etag is an opaque optimistic-concurrency tag (GCP Secret Manager), echoed
	// on the version resource. Empty for providers that don't model it.
	Etag string
	// ScheduledDestroyTime is the RFC3339 time a delayed destroy takes effect
	// (GCP Secret Manager); empty unless a destroy is pending.
	ScheduledDestroyTime string
	// ClientSpecifiedChecksum reports that the caller supplied a CRC32C with
	// the payload (GCP Secret Manager).
	ClientSpecifiedChecksum bool
}

// SecretRotationRules is the AWS Secrets Manager RotateSecret rotation-schedule
// configuration (RotationRules on the wire). AutomaticallyAfterDays of 0 means
// unset.
type SecretRotationRules struct {
	AutomaticallyAfterDays int64
	Duration               string
	ScheduleExpression     string
}

// SecretRotationInfo is a secret's AWS Secrets Manager rotation configuration,
// echoed by DescribeSecret/ListSecrets. LastRotatedDate and NextRotationDate
// are RFC3339, empty when not applicable.
type SecretRotationInfo struct {
	Enabled          bool
	LambdaARN        string
	Rules            SecretRotationRules
	LastRotatedDate  string
	NextRotationDate string
}

// Secrets is the interface that secret management provider implementations must satisfy.
//
//cloudemu:primary
type Secrets interface {
	CreateSecret(ctx context.Context, config SecretConfig, value []byte) (*SecretInfo, error)
	DeleteSecret(ctx context.Context, name string) error
	GetSecret(ctx context.Context, name string) (*SecretInfo, error)
	ListSecrets(ctx context.Context) ([]SecretInfo, error)

	PutSecretValue(ctx context.Context, name string, value []byte) (*SecretVersion, error)
	GetSecretValue(ctx context.Context, name string, versionID string) (*SecretVersion, error)
	ListSecretVersions(ctx context.Context, name string) ([]SecretVersion, error)
}

// Version lifecycle states reported by GCP Secret Manager.
const (
	VersionEnabled   = "ENABLED"
	VersionDisabled  = "DISABLED"
	VersionDestroyed = "DESTROYED"
)

// GCPSecretPatch is the GCP Secret Manager secrets.patch payload. Only the
// fields whose Set* flag is true (mapped from the update mask) are applied; a
// Set* flag with an empty/nil value clears that field.
type GCPSecretPatch struct {
	Labels    map[string]string
	SetLabels bool

	Annotations    map[string]string
	SetAnnotations bool

	Topics    []string
	SetTopics bool

	VersionAliases    map[string]string
	SetVersionAliases bool

	// SetRotation replaces the whole policy; SetRotationPeriod and
	// SetNextRotationTime change one field of it (nested update-mask paths).
	Rotation            *GCPRotation
	SetRotation         bool
	SetRotationPeriod   bool
	SetNextRotationTime bool

	VersionDestroyTTL    string
	SetVersionDestroyTTL bool

	// KMSKeyName is the CMEK key of a regional secret.
	KMSKeyName    string
	SetKMSKeyName bool

	// ExpireTime / TTL carry the new expiry: TTL (a duration such as "3600s") is
	// resolved against the provider clock, ExpireTime is an explicit RFC3339
	// stamp. SetExpireTime true with both empty clears the expiry.
	ExpireTime    string
	TTL           string
	SetExpireTime bool

	// Etag is the caller-supplied optimistic-concurrency precondition: when
	// non-empty, the patch is only applied if it matches the secret's currently
	// stored etag (real GCP's leniency: an empty Etag always skips the check).
	Etag string
}

// GCPReasonEtagMismatch is a FailedPrecondition for a caller-supplied etag (on a
// version lifecycle verb, secrets.patch or secrets.delete) that does not match
// the currently stored resource's etag. Secret Manager answers 400, not the 409
// of a stale etag elsewhere: https://cloud.google.com/secret-manager/docs/etags
const GCPReasonEtagMismatch = "etagMismatch"

// GCPIAMBinding binds an IAM role to a set of members.
type GCPIAMBinding struct {
	Role      string
	Members   []string
	Condition *resourceiamdriver.Expr `json:",omitempty"`
}

// GCPIAMPolicy is a GCP IAM policy as served by getIamPolicy/setIamPolicy.
type GCPIAMPolicy struct {
	Version  int
	Bindings []GCPIAMBinding
	Etag     string
}

// GCPLocation is one location Secret Manager is available in.
type GCPLocation struct {
	ID          string
	DisplayName string
}

// GCPSecrets is the GCP Secret Manager-specific surface kept off the shared
// Secrets interface (a type-asserted optional interface) so the AWS and Azure
// providers need not model version lifecycle, secret patch, or IAM semantics.
type GCPSecrets interface {
	// AddSecretVersion adds a version, verifying the caller's CRC32C checksum of
	// the payload when one is given.
	AddSecretVersion(ctx context.Context, name string, value []byte, crc32c *int64) (*SecretVersion, error)
	// GetSecretVersion returns a version's metadata, resolving "latest" (empty
	// id) and version aliases.
	GetSecretVersion(ctx context.Context, name, versionID string) (*SecretVersion, error)
	// DeleteSecretWithEtag deletes a secret; a non-empty etag must match.
	DeleteSecretWithEtag(ctx context.Context, name, etag string) error
	// ListSecretLocations returns the locations of the request project.
	ListSecretLocations(ctx context.Context) ([]GCPLocation, error)
	// ListSecretLocationsFiltered applies a Secret Manager list filter before pagination.
	ListSecretLocationsFiltered(ctx context.Context, filter string) ([]GCPLocation, error)
	GetSecretLocation(ctx context.Context, id string) (*GCPLocation, error)
	// EnableSecretVersion moves a version to ENABLED. It is idempotent on an
	// already-enabled version and fails on a DESTROYED one. A non-empty etag
	// must match the version's currently stored etag or the call fails with a
	// GCPReasonEtagMismatch; an empty etag always succeeds.
	EnableSecretVersion(ctx context.Context, name, versionID, etag string) (*SecretVersion, error)
	// DisableSecretVersion moves a version to DISABLED. It fails on a DESTROYED
	// version. A non-empty etag must match the version's currently stored etag
	// or the call fails with GCPReasonEtagMismatch; an empty etag
	// always succeeds.
	DisableSecretVersion(ctx context.Context, name, versionID, etag string) (*SecretVersion, error)
	// DestroySecretVersion moves a version to DESTROYED, wipes its payload, and
	// stamps its destroyTime. With a versionDestroyTtl on the secret it instead
	// disables the version and schedules the destruction. It fails on an already-DESTROYED version. A
	// non-empty etag must match the version's currently stored etag or the call
	// fails with GCPReasonEtagMismatch; an empty etag always succeeds.
	DestroySecretVersion(ctx context.Context, name, versionID, etag string) (*SecretVersion, error)
	// CheckSecretMask checks an update mask of a secret: it is required and names
	// only fields that can change.
	CheckSecretMask(ctx context.Context, mask string) error
	// PatchSecret applies a partial update (labels, annotations, topics, version
	// aliases, rotation, expiry) to a secret's metadata, honoring the update
	// mask. A non-empty patch.Etag must match the secret's currently stored
	// etag or the call fails with GCPReasonEtagMismatch.
	PatchSecret(ctx context.Context, name string, patch GCPSecretPatch) (*SecretInfo, error)
	// GetSecretIAMPolicy returns the default version 1 view of the policy.
	GetSecretIAMPolicy(ctx context.Context, name string) (*GCPIAMPolicy, error)
	// GetSecretIAMPolicyVersion returns the policy with up to the requested
	// version. Request version 3 to read binding conditions.
	GetSecretIAMPolicyVersion(ctx context.Context, name string, version int) (*GCPIAMPolicy, error)
	// SetSecretIAMPolicy stores the secret's IAM policy and returns it with a
	// refreshed etag.
	SetSecretIAMPolicy(ctx context.Context, name string, policy GCPIAMPolicy) (*GCPIAMPolicy, error)
	// TestSecretIAMPermissions returns the subset of permissions the caller
	// holds. CloudEmu does not enforce IAM, so all requested permissions are
	// reported as granted.
	TestSecretIAMPermissions(ctx context.Context, name string, permissions []string) ([]string, error)
}

// KVAttributes are Azure Key Vault per-version secret management attributes.
// Expires and NotBefore are Unix epoch seconds; 0 means unset.
type KVAttributes struct {
	Enabled   bool
	Expires   int64
	NotBefore int64
}

// KVSetParams is the Azure Key Vault SetSecret payload for a new version.
type KVSetParams struct {
	Value       []byte
	ContentType string
	Tags        map[string]string
	Attributes  KVAttributes
}

// KVPatch is the Azure Key Vault UpdateSecretProperties payload. Nil pointer
// fields are left unchanged; SetTags true replaces the tag set with Tags.
type KVPatch struct {
	ContentType *string
	Enabled     *bool
	Expires     *int64
	NotBefore   *int64
	Tags        map[string]string
	SetTags     bool
}

// KVSecret is one Azure Key Vault secret version with its attributes. Created,
// Updated, Expires and NotBefore are Unix epoch seconds (0 = unset). Value is
// empty on list projections.
type KVSecret struct {
	Name        string
	Version     string
	Value       []byte
	ContentType string
	Tags        map[string]string
	Enabled     bool
	Expires     int64
	NotBefore   int64
	Created     int64
	Updated     int64
	Managed     bool
	Current     bool
}

// KVDeletedSecret is a soft-deleted Azure Key Vault secret with its purge
// schedule. DeletedDate and ScheduledPurgeDate are Unix epoch seconds.
type KVDeletedSecret struct {
	KVSecret

	DeletedDate        int64
	ScheduledPurgeDate int64
}

// KeyVaultSecrets is the Azure Key Vault-specific secret surface: per-version
// content type and attributes (enabled/exp/nbf), update, soft-delete/recover,
// and backup/restore. It is kept off the shared Secrets interface (a
// type-asserted optional interface) so the AWS and GCP providers need not
// model Key Vault semantics.
//
// Every method takes vault, the vault name the request is scoped to (derived
// by the wire layer from the request host, e.g. the {vault-name} label of
// {vault-name}.vault.azure.net). Each vault is an isolated namespace: the
// same secret name in two different vaults refers to two different secrets.
type KeyVaultSecrets interface {
	SetKeyVaultSecret(ctx context.Context, vault, name string, params KVSetParams) (*KVSecret, error)
	GetKeyVaultSecret(ctx context.Context, vault, name, version string) (*KVSecret, error)
	ListKeyVaultSecrets(ctx context.Context, vault string) ([]KVSecret, error)
	ListKeyVaultSecretVersions(ctx context.Context, vault, name string) ([]KVSecret, error)
	UpdateKeyVaultSecret(ctx context.Context, vault, name, version string, patch KVPatch) (*KVSecret, error)
	DeleteKeyVaultSecret(ctx context.Context, vault, name string) (*KVDeletedSecret, error)
	GetDeletedKeyVaultSecret(ctx context.Context, vault, name string) (*KVDeletedSecret, error)
	ListDeletedKeyVaultSecrets(ctx context.Context, vault string) ([]KVDeletedSecret, error)
	RecoverDeletedKeyVaultSecret(ctx context.Context, vault, name string) (*KVSecret, error)
	PurgeDeletedKeyVaultSecret(ctx context.Context, vault, name string) error
	BackupKeyVaultSecret(ctx context.Context, vault, name string) ([]byte, error)
	RestoreKeyVaultSecret(ctx context.Context, vault string, backup []byte) (*KVSecret, error)
}
