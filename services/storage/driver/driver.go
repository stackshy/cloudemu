// Package driver defines the interface for storage service implementations.
package driver

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// ErrDeleteMarker is returned by GetObjectVersion/HeadObjectVersion when the
// requested version is a delete marker. S3 answers a version-addressed GET/HEAD
// of a delete marker with 405 Method Not Allowed and x-amz-delete-marker: true
// (not 404), so the wire layer matches this with errors.Is to emit that exact
// response instead of NoSuchKey.
var ErrDeleteMarker = cerrors.NewReason(cerrors.NotFound, S3ReasonDeleteMarker, "the specified version is a delete marker")

// Reasons of the S3 errors that S3 answers differently from their code.
const (
	S3ReasonDeleteMarker       = "DeleteMarker"
	S3ReasonInvalidObjectState = "InvalidObjectState"
	S3ReasonInvalidTag         = "InvalidTag"
	S3ReasonTooManyTags        = "TooManyTags"
)

// DeleteMarkerDetail is the detail of an ErrDeleteMarker. S3 returns
// LastModified in the Last-Modified header of the 405 response for a
// version-addressed GET/HEAD of a delete marker.
//
// A plain GET/HEAD (no version id) of a key whose current version is a delete
// marker also returns this error; S3 answers that with 404 and the marker's id
// in x-amz-version-id, which VersionID carries.
type DeleteMarkerDetail struct {
	LastModified string
	VersionID    string
}

// S3 archive and restore errors. They read as FailedPrecondition for library
// callers; the S3 wire layer matches them with errors.Is to send the S3 code.
var (
	// ErrInvalidObjectState: the object is archived (GLACIER, DEEP_ARCHIVE) and
	// has no restored copy, so it cannot be read or copied; or a restore was
	// requested for an object that is not archived. S3 answers 403.
	ErrInvalidObjectState = cerrors.NewReason(cerrors.FailedPrecondition, S3ReasonInvalidObjectState,
		"The operation is not valid for the object's storage class")
	// ErrRestoreAlreadyInProgress: a restore of the object is still running. S3
	// answers 409.
	ErrRestoreAlreadyInProgress = cerrors.New(cerrors.FailedPrecondition, "Object restore is already in progress")
	// ErrObjectAlreadyInActiveTier: a restore was requested for an
	// INTELLIGENT_TIERING object that is in an active (not archive) tier. S3
	// answers 403.
	ErrObjectAlreadyInActiveTier = cerrors.New(cerrors.FailedPrecondition, "This action is not allowed against this storage tier.")
	// ErrRestoreDaysRequired: a restore of a GLACIER/DEEP_ARCHIVE object did not
	// say for how many days the restored copy is kept.
	ErrRestoreDaysRequired = cerrors.New(cerrors.InvalidArgument, "Days is required for a restore of this storage class")
)

// ObjectStateDetail is the detail of an ErrInvalidObjectState: S3 names the
// object's storage class in the error response.
type ObjectStateDetail struct {
	StorageClass string
}

// S3 restore retrieval tiers.
const (
	RestoreTierExpedited = "Expedited"
	RestoreTierStandard  = "Standard"
	RestoreTierBulk      = "Bulk"
)

// RestoreRequest is an S3 RestoreObject request: Days is how long the restored
// copy is kept (0 means not given) and Tier the retrieval tier (empty means
// Standard).
type RestoreRequest struct {
	Days int
	Tier string
}

// ObjectRestoreStatus is the restore state of an archived object: InProgress
// while the restore runs, then the instant the restored copy expires. It
// backs the S3 x-amz-restore header and the ListObjects RestoreStatus.
type ObjectRestoreStatus struct {
	InProgress bool
	ExpiryDate time.Time
}

// ObjectRestorer is an OPTIONAL S3-specific capability (discovered by type
// assertion) for a driver that models archive storage classes: GLACIER and
// DEEP_ARCHIVE objects cannot be read or copied until RestoreObject makes a
// temporary copy available. RestoreObject restores the current object
// (versionID == "") or a specific version. accepted is true when a new
// restore started (S3 202) and false when an existing restored copy only had
// its expiry extended (S3 200).
type ObjectRestorer interface {
	RestoreObject(ctx context.Context, bucket, key, versionID string, req RestoreRequest) (accepted bool, err error)
}

// ObjectTagValidator is an OPTIONAL capability (discovered by type assertion)
// for a driver that enforces S3 object tag rules (tag count, key and value
// length, reserved prefixes). The wire handler calls it before an object write
// that carries tags, so a rejected tag set never leaves a stored object behind.
// A rejection is an InvalidArgument with S3ReasonInvalidTag or S3ReasonTooManyTags.
type ObjectTagValidator interface {
	ValidateObjectTags(tags map[string]string) error
}

// CreateBucketOptions are the CreateBucketConfiguration settings applied at
// bucket creation: the region (LocationConstraint, empty for the default) and
// the bucket's initial tag set.
type CreateBucketOptions struct {
	Region string
	Tags   map[string]string
}

// BucketCreator is an OPTIONAL capability (discovered by type assertion) for a
// driver that creates a bucket with its CreateBucketConfiguration in one step:
// the tags are validated before the bucket exists, so an invalid tag set never
// leaves a half-created bucket. A tag is rejected as
// ObjectTagValidator does.
type BucketCreator interface {
	CreateBucketWithOptions(ctx context.Context, name string, opts CreateBucketOptions) error
}

// AccountBuckets is an OPTIONAL capability, discovered by type assertion, of a
// driver that serves one region of an account with buckets in several.
type AccountBuckets interface {
	// ListAccountBuckets lists the buckets of every region.
	ListAccountBuckets(ctx context.Context) ([]BucketInfo, error)
	// BucketInOtherRegion returns the region that serves the bucket and the
	// error that sends a caller there, or "" when it is this region or there is
	// no such bucket.
	BucketInOtherRegion(ctx context.Context, name string) (string, error)
}

// PostForm is the form of an S3 browser upload.
type PostForm struct {
	// Policy is the policy document in base64, as sent.
	Policy string
	// Fields are the fields by lower case name, the bucket included and
	// the policy left out.
	Fields map[string]string
	// Size is the size of the file.
	Size int64
}

// PostPolicyChecker is an OPTIONAL capability, discovered by type assertion:
// it refuses a form its policy does not allow.
type PostPolicyChecker interface {
	CheckPostPolicy(ctx context.Context, form PostForm) error
}

// BucketInfo describes a storage bucket.
type BucketInfo struct {
	Name      string
	Region    string
	CreatedAt string
}

// AccountAttributes are the storage-account cost/identity attributes an Azure
// storage account carries but an S3/GCS bucket does not (SKU redundancy, kind,
// access tier). Surfaced through the optional BucketAttributes capability.
type AccountAttributes struct {
	SKU        string // e.g. Standard_LRS, Premium_LRS
	Kind       string // e.g. StorageV2, BlobStorage
	AccessTier string // Hot / Cool
	// Location is the account's region (e.g. westus2). Empty until an ARM
	// create-or-update stamps it; the handler falls back to a default.
	Location string
	// ResourceGroup is the Azure resource group the account was created under.
	// Recorded on the ARM create-or-update so a resource-group cascade delete can
	// find the accounts it must remove; empty for non-ARM (S3/GCS) buckets.
	ResourceGroup string
	// Tags are the ARM resource tags submitted on create-or-update, round-tripped
	// back on GET / list.
	Tags map[string]string
	// MinimumTLSVersion is the account's minimum permitted TLS version
	// (minimumTlsVersion, e.g. TLS1_0/TLS1_1/TLS1_2). Empty means unset; the
	// handler renders the real-Azure default (TLS1_2) instead.
	MinimumTLSVersion string
	// PublicNetworkAccess gates public endpoint reachability (publicNetworkAccess:
	// Enabled/Disabled/SecuredByPerimeter). Empty means unset; the handler
	// renders the real-Azure default (Enabled).
	PublicNetworkAccess string
	// EnableHTTPSTrafficOnly, AllowBlobPublicAccess and AllowSharedKeyAccess are
	// the account's security toggles (supportsHttpsTrafficOnly,
	// allowBlobPublicAccess, allowSharedKeyAccess). They are pointers so an ARM
	// PATCH can distinguish "field omitted" (leave as-is) from "explicitly set to
	// false", a distinction the value form would lose. Nil means unset; the
	// handler renders the real-Azure default (true / false / true respectively).
	EnableHTTPSTrafficOnly *bool
	AllowBlobPublicAccess  *bool
	AllowSharedKeyAccess   *bool
	// IdentityType is the ARM managed-identity type attached to the account
	// (None/SystemAssigned/UserAssigned/"SystemAssigned,UserAssigned"). Empty
	// means the create/update carried no identity block, so the handler emits
	// no identity object at all. IdentityPrincipalID/IdentityTenantID are the
	// ids synthesized for a system-assigned identity (empty otherwise), and
	// UserAssignedIdentities holds the attached user-assigned identity resource
	// IDs. Modeled here (not left to the echo overlay) because the identity
	// block is a top-level ARM sibling of properties: the overlay only echoes
	// unmodeled keys under properties, so a bare identity would be dropped.
	IdentityType           string
	IdentityPrincipalID    string
	IdentityTenantID       string
	UserAssignedIdentities []string
}

// AccountEncryption is the storage-account encryption configuration requested
// on create/update (ARM Properties.Encryption): KeySource is
// "Microsoft.Storage" (platform-managed, the default) or "Microsoft.Keyvault"
// (customer-managed key), in which case KeyVaultURI/KeyName/KeyVersion
// identify the CMK. A zero value means unset, which the handler renders as
// the platform-managed default. Kept separate from AccountAttributes (rather
// than a field on it) so that struct stays small enough to pass by value.
type AccountEncryption struct {
	KeySource   string
	KeyVaultURI string
	KeyName     string
	KeyVersion  string
}

// AccountEncryptionConfig is an OPTIONAL Azure-specific capability,
// discovered by type assertion (like BucketAttributes), that persists and
// echoes back an account's service-side encryption configuration
// (Properties.Encryption on create/update), so a customer-managed-key request
// doesn't silently downgrade to the platform-managed default on the next GET.
type AccountEncryptionConfig interface {
	SetAccountEncryption(account string, enc AccountEncryption)
	AccountEncryption(ctx context.Context, account string) (AccountEncryption, error)
}

// BlobServiceProperties are the storage-account-level Blob service settings
// configured via Set/Get Blob Service Properties
// (…/storageAccounts/{account}/blobServices/default): versioning, soft
// delete, change feed, and CORS. Real Azure applies these once per storage
// account, not per container, distinct from the per-bucket CORS/versioning
// surface on the Bucket interface that S3/GCS also implement.
type BlobServiceProperties struct {
	IsVersioningEnabled bool
	ChangeFeedEnabled   bool
	// ChangeFeedRetentionDays is 0 for infinite retention (unset).
	ChangeFeedRetentionDays int
	DeleteRetentionEnabled  bool
	// DeleteRetentionDays is 0 when unset.
	DeleteRetentionDays int
	CORS                []CORSRule
}

// BlobServiceConfig is an OPTIONAL Azure-specific capability, discovered by
// type assertion (like BucketAttributes), that persists and echoes back the
// account-level Blob service properties sub-resource. S3/GCS have no
// equivalent and don't implement it.
type BlobServiceConfig interface {
	SetBlobServiceProperties(ctx context.Context, account string, props BlobServiceProperties) error
	BlobServiceProperties(ctx context.Context, account string) (BlobServiceProperties, error)
}

// AccountSetting is one stored account-level settings document, such as the
// fileServices/default properties or the managementPolicies/default policy.
// Properties is the ARM properties object kept verbatim.
type AccountSetting struct {
	Properties   []byte
	LastModified time.Time
}

// AccountServiceSettings is an OPTIONAL Azure-specific capability, discovered
// by type assertion, that keeps the account-level settings documents of a
// storage account (queueServices, tableServices, fileServices and
// managementPolicies), keyed by account and kind. S3/GCS don't implement it.
type AccountServiceSettings interface {
	// SetAccountSetting replaces the account's kind document and stamps its
	// LastModified time.
	SetAccountSetting(ctx context.Context, account, kind string, props []byte) (AccountSetting, error)
	// AccountSetting returns the stored document, and false when none is set.
	AccountSetting(ctx context.Context, account, kind string) (AccountSetting, bool, error)
	// DeleteAccountSetting removes the document and reports whether it existed.
	DeleteAccountSetting(ctx context.Context, account, kind string) (bool, error)
}

// AccountKey is one access key of an Azure storage account (Microsoft.Storage
// ListKeys / RegenerateKey). Value is a base64-encoded secret.
type AccountKey struct {
	KeyName      string
	Value        string
	Permissions  string // "Full" or "Read"
	CreationTime string // RFC3339
}

// StorageAccountKeys is an OPTIONAL Azure-specific capability, discovered by
// type assertion (like the networking AzureNetworkInterfaces surface). An Azure
// storage-account backend exposes its shared access keys so a data-plane client
// building a SharedKeyCredential can fetch and rotate them. S3/GCS buckets have
// no equivalent and don't implement it.
type StorageAccountKeys interface {
	// ListStorageAccountKeys returns the account's access keys, generating a
	// stable key1/key2 pair on first access.
	ListStorageAccountKeys(ctx context.Context, account string) ([]AccountKey, error)
	// RegenerateStorageAccountKey rotates the value of the named key (key1/key2)
	// and returns the full, updated key list.
	RegenerateStorageAccountKey(ctx context.Context, account, keyName string) ([]AccountKey, error)
}

// BlobProperties are the settable system (HTTP) properties of a blob, updated by
// the Azure Set Blob Properties operation (?comp=properties). Empty fields clear
// the corresponding property, matching Azure semantics.
type BlobProperties struct {
	ContentType        string
	ContentEncoding    string
	ContentLanguage    string
	ContentDisposition string
	CacheControl       string
	// AccessTier is the x-ms-access-tier requested on upload (Hot/Cool/Cold/
	// Archive); empty leaves the blob untiered.
	AccessTier string
}

// Reasons of the Azure Blob Storage errors. One condition has its own reason per
// operation: a lease mismatch differs between a blob write and a lease call.
// https://learn.microsoft.com/en-us/rest/api/storageservices/blob-service-error-codes
const (
	BlobReasonAppendPositionConditionNotMet         = "AppendPositionConditionNotMet"
	BlobReasonBlobArchived                          = "BlobArchived"
	BlobReasonBlobImmutableDueToLegalHold           = "BlobImmutableDueToLegalHold"
	BlobReasonBlobImmutableDueToPolicy              = "BlobImmutableDueToPolicy"
	BlobReasonContainerBeingDeleted                 = "ContainerBeingDeleted"
	BlobReasonInvalidBlobOrBlock                    = "InvalidBlobOrBlock"
	BlobReasonInvalidBlobType                       = "InvalidBlobType"
	BlobReasonInvalidBlockList                      = "InvalidBlockList"
	BlobReasonInvalidHeaderValue                    = "InvalidHeaderValue"
	BlobReasonInvalidOperation                      = "InvalidOperation"
	BlobReasonInvalidPageRange                      = "InvalidPageRange"
	BlobReasonLeaseAlreadyPresent                   = "LeaseAlreadyPresent"
	BlobReasonLeaseIDMismatchWithBlobOperation      = "LeaseIdMismatchWithBlobOperation"
	BlobReasonLeaseIDMismatchWithContainerOperation = "LeaseIdMismatchWithContainerOperation"
	BlobReasonLeaseIDMismatchWithLeaseOperation     = "LeaseIdMismatchWithLeaseOperation"
	BlobReasonLeaseIDMissing                        = "LeaseIdMissing"
	BlobReasonLeaseIsBreakingAndCannotBeAcquired    = "LeaseIsBreakingAndCannotBeAcquired"
	BlobReasonLeaseIsBreakingAndCannotBeChanged     = "LeaseIsBreakingAndCannotBeChanged"
	BlobReasonLeaseIsBrokenAndCannotBeRenewed       = "LeaseIsBrokenAndCannotBeRenewed"
	BlobReasonLeaseNotPresentWithBlobOperation      = "LeaseNotPresentWithBlobOperation"
	BlobReasonLeaseNotPresentWithContainerOperation = "LeaseNotPresentWithContainerOperation"
	BlobReasonLeaseNotPresentWithLeaseOperation     = "LeaseNotPresentWithLeaseOperation"
	BlobReasonMaxBlobSizeConditionNotMet            = "MaxBlobSizeConditionNotMet"
	BlobReasonSnapshotsPresent                      = "SnapshotsPresent"
)

// BlockInfo describes one block in a block blob's committed or uncommitted
// block list (Put Block List / Get Block List).
type BlockInfo struct {
	Name string
	Size int64
}

// BlockListEntry is one entry in a Put Block List request: a block id together
// with the source list Azure must resolve it against. List is "Committed"
// (a block already committed on the blob), "Uncommitted" (a freshly staged
// block), or "Latest" (the staged block if present, else the committed one).
// Preserving the source list lets a commit reference already-committed blocks,
// so the "re-commit existing blocks + a new one" append pattern works.
type BlockListEntry struct {
	ID   string
	List string
}

// Block source-list values for BlockListEntry.List.
const (
	BlockListCommitted   = "Committed"
	BlockListUncommitted = "Uncommitted"
	BlockListLatest      = "Latest"
)

// BlobLeaseResult is the outcome of a successful Lease Blob acquire, renew, or
// change operation.
type BlobLeaseResult struct {
	LeaseID      string
	ETag         string
	LastModified string
}

// LeaseProperties is a blob's or container's lease as Get Blob Properties,
// Get Container Properties and the List operations report it. Status is
// "locked" or "unlocked"; State is "available", "leased", "expired",
// "breaking" or "broken"; Duration is "infinite" or "fixed" while leased and
// empty otherwise.
type LeaseProperties struct {
	Status   string
	State    string
	Duration string
}

// AzureLeases is an OPTIONAL Azure-specific capability, discovered by type
// assertion, covering Lease Container (?restype=container&comp=lease) and the
// lease state reads of blobs and containers. The container lease actions
// follow the same state machine as Lease Blob.
type AzureLeases interface {
	AcquireContainerLease(ctx context.Context, container string, durationSeconds int32, proposedLeaseID string) (*BlobLeaseResult, error)
	RenewContainerLease(ctx context.Context, container, leaseID string) (*BlobLeaseResult, error)
	ChangeContainerLease(ctx context.Context, container, leaseID, proposedLeaseID string) (*BlobLeaseResult, error)
	ReleaseContainerLease(ctx context.Context, container, leaseID string) (*BlobLeaseResult, error)
	BreakContainerLease(ctx context.Context, container string, breakPeriod *int32) (leaseTimeSeconds int32, err error)
	// CheckContainerLease validates a container operation's x-ms-lease-id
	// against the container's lease, returning a FailedPrecondition when it does
	// not match. requireID is true for Delete Container, which must name the
	// lease while the container is leased.
	CheckContainerLease(ctx context.Context, container, headerLeaseID string, requireID bool) error
	// DeleteLeasedContainer is Delete Container: it checks headerLeaseID
	// against the lease and deletes the container with its blobs as one step,
	// so a lease acquired concurrently cannot be bypassed.
	DeleteLeasedContainer(ctx context.Context, container, headerLeaseID string) error
	ContainerLease(ctx context.Context, container string) (LeaseProperties, error)
	BlobLease(ctx context.Context, container, blob string) (LeaseProperties, error)
}

// AppendBlockConditions are the Append Block x-ms-blob-condition-maxsize and
// x-ms-blob-condition-appendpos headers. A nil field was not sent.
type AppendBlockConditions struct {
	MaxSize        *int64
	AppendPosition *int64
}

// AzureAppendConditions is an OPTIONAL Azure-specific capability, discovered
// by type assertion: Append Block with its size and position preconditions,
// checked atomically with the append. A failed condition is a 412
// BlobReasonMaxBlobSizeConditionNotMet or BlobReasonAppendPositionConditionNotMet.
type AzureAppendConditions interface {
	AppendBlockWithConditions(
		ctx context.Context, container, blob string, data []byte, cond AppendBlockConditions,
	) (offset int64, committedBlocks int, info *ObjectInfo, err error)
}

// EncryptionScope is a storage account encryption scope
// (Microsoft.Storage/storageAccounts/encryptionScopes). Source is
// "Microsoft.Storage" or "Microsoft.KeyVault" (then KeyURI is set); State is
// "Enabled" or "Disabled". Times are RFC3339, set by the provider.
type EncryptionScope struct {
	Name                            string
	Source                          string
	State                           string
	KeyURI                          string
	RequireInfrastructureEncryption bool
	CreationTime                    string
	LastModifiedTime                string
}

// AzureEncryptionScopes is an OPTIONAL Azure-specific capability, discovered by
// type assertion, holding a storage account's encryption scopes. Real Azure has
// no delete for an encryption scope: it is disabled instead.
type AzureEncryptionScopes interface {
	// PutEncryptionScope creates or replaces a scope, applying the defaults
	// (Microsoft.Storage, Enabled). created reports whether it was new.
	PutEncryptionScope(ctx context.Context, account string, scope *EncryptionScope) (out EncryptionScope, created bool, err error)
	GetEncryptionScope(ctx context.Context, account, name string) (EncryptionScope, error)
	ListEncryptionScopes(ctx context.Context, account string) ([]EncryptionScope, error)
}

// SignedIdentifier is one stored access policy entry on a container (Set/Get
// Container ACL, ?restype=container&comp=acl). Start/Expiry are RFC3339
// timestamps, empty when unset.
type SignedIdentifier struct {
	ID         string
	Start      string
	Expiry     string
	Permission string
}

// AzureBlobConditions are the conditional headers of a request. A time is nil
// without its header, and zero when the header holds no date.
type AzureBlobConditions struct {
	IfNoneMatch, IfMatch               string
	IfUnmodifiedSince, IfModifiedSince *time.Time
}

// Empty reports whether the request had no condition.
func (c *AzureBlobConditions) Empty() bool {
	return c.IfNoneMatch == "" && c.IfMatch == "" && c.IfUnmodifiedSince == nil && c.IfModifiedSince == nil
}

// AzureBlobExtensions is an OPTIONAL Azure-specific blob data-plane capability,
// discovered by type assertion. It covers operations with no AWS/GCS equivalent
// (block staging + commit, metadata/properties/tier updates, snapshots, append
// blobs, container metadata) so they are not forced onto the shared Bucket
// interface every provider implements.
type AzureBlobExtensions interface {
	// StageBlock buffers an uncommitted block (Put Block, ?comp=block) for a blob
	// under blockID; the blob need not exist yet.
	StageBlock(ctx context.Context, container, blob, blockID string, data []byte) error
	// CommitBlockList assembles a block blob (Put Block List, ?comp=blocklist)
	// from the given block entries, in order. Each entry names a block id and the
	// source list to resolve it against (Committed/Uncommitted/Latest), so a
	// commit can reference blocks already committed on the blob, not just freshly
	// staged ones. Content properties from props (nil when none supplied) are
	// persisted on the blob.
	CommitBlockList(
		ctx context.Context, container, blob string, blocks []BlockListEntry,
		contentType string, props *BlobProperties, metadata map[string]string,
	) (*ObjectInfo, error)

	// PutBlockBlob writes a block blob's content together with its system content
	// properties (Put Blob), so Content-Encoding/Cache-Control/Content-Language/
	// Content-Disposition round-trip on a later read. props may be nil.
	PutBlockBlob(
		ctx context.Context, container, blob string, data []byte, props *BlobProperties, metadata map[string]string,
	) (*ObjectInfo, error)

	// SetBlobMetadata replaces only a blob's metadata (Set Blob Metadata,
	// ?comp=metadata), preserving its content, and returns the new info.
	SetBlobMetadata(ctx context.Context, container, blob string, metadata map[string]string) (*ObjectInfo, error)
	// SetBlobProperties replaces only a blob's system properties (Set Blob
	// Properties, ?comp=properties), preserving its content.
	SetBlobProperties(ctx context.Context, container, blob string, props *BlobProperties) (*ObjectInfo, error)
	// SetBlobTier sets a blob's access tier (Set Blob Tier, ?comp=tier),
	// preserving its content and ETag. tier must be one of Hot/Cool/Cold/
	// Archive; any other value is an InvalidArgument error. statusCode is 200
	// when the new tier takes effect immediately or 202 when a blob is
	// rehydrating out of Archive.
	SetBlobTier(ctx context.Context, container, blob, tier string) (statusCode int, err error)

	// CreateBlobSnapshot captures an immutable snapshot (Snapshot Blob,
	// ?comp=snapshot) of a blob, preserving the base blob, and returns the
	// snapshot's opaque timestamp identifier.
	CreateBlobSnapshot(ctx context.Context, container, blob string) (snapshot string, info *ObjectInfo, err error)
	// GetBlobSnapshot reads a previously captured snapshot (GET ?snapshot=…).
	GetBlobSnapshot(ctx context.Context, container, blob, snapshot string) (*Object, error)

	// CreateAppendBlob creates an empty append blob (Put Blob with
	// x-ms-blob-type: AppendBlob).
	CreateAppendBlob(ctx context.Context, container, blob, contentType string, metadata map[string]string) (*ObjectInfo, error)
	// AppendBlock appends a block to the end of an append blob (Append Block,
	// ?comp=appendblock). offset is the byte position the block was committed at;
	// committedBlocks is the total number of blocks appended so far.
	AppendBlock(
		ctx context.Context, container, blob string, data []byte,
	) (offset int64, committedBlocks int, info *ObjectInfo, err error)

	// SetContainerMetadata replaces a container's metadata (Set Container
	// Metadata, ?restype=container&comp=metadata).
	SetContainerMetadata(ctx context.Context, container string, metadata map[string]string) error
	// ContainerMetadata returns a container's metadata (Get Container Properties /
	// Get Container Metadata).
	ContainerMetadata(ctx context.Context, container string) (map[string]string, error)

	// GetBlockList returns the blob's committed and uncommitted blocks (Get
	// Block List, GET ?comp=blocklist).
	GetBlockList(ctx context.Context, container, blob string) (committed, uncommitted []BlockInfo, err error)

	// AcquireLease acquires a lease on a blob (Lease Blob, ?comp=lease,
	// x-ms-lease-action: acquire). durationSeconds is -1 for an infinite lease
	// or 15-60 for a fixed duration; proposedLeaseID may be empty to let the
	// provider generate one.
	AcquireLease(ctx context.Context, container, blob string, durationSeconds int32, proposedLeaseID string) (*BlobLeaseResult, error)
	// RenewLease renews the blob's current lease.
	RenewLease(ctx context.Context, container, blob, leaseID string) (*BlobLeaseResult, error)
	// ChangeLease changes the blob's lease ID.
	ChangeLease(ctx context.Context, container, blob, leaseID, proposedLeaseID string) (*BlobLeaseResult, error)
	// ReleaseLease releases the blob's current lease.
	ReleaseLease(ctx context.Context, container, blob, leaseID string) (*BlobLeaseResult, error)
	// BreakLease breaks the blob's current lease. breakPeriod is nil when the
	// caller omitted x-ms-lease-break-period. Returns the seconds remaining
	// until a new lease may be acquired.
	BreakLease(ctx context.Context, container, blob string, breakPeriod *int32) (leaseTimeSeconds int32, err error)
	// CheckBlobLease validates a write/delete request's x-ms-lease-id header
	// against any active lease on the blob, returning a lease reason when the
	// request must be rejected. A blob with no active lease and no header
	// always passes (nil), as does a blob that doesn't exist yet.
	CheckBlobLease(ctx context.Context, container, blob, headerLeaseID string) error

	// DeleteBlobSnapshots applies the Azure delete-snapshots directive
	// (x-ms-delete-snapshots: "" | "include" | "only") ahead of a Delete Blob.
	// mode "" with existing snapshots fails with SnapshotsPresent (409); modes
	// "include"/"only" delete the blob's snapshots. deleteBaseBlob reports
	// whether the caller must still delete the base blob itself via
	// Bucket.DeleteObject (false only for mode "only").
	DeleteBlobSnapshots(ctx context.Context, container, blob, mode string) (deleteBaseBlob bool, err error)
	// DeleteBlobSnapshot removes one snapshot and nothing else (Delete Blob,
	// ?snapshot=…). mode is x-ms-delete-snapshots, which only a request for the
	// base blob may carry: with one, it fails with BlobReasonInvalidOperation.
	DeleteBlobSnapshot(ctx context.Context, container, blob, snapshot, mode string) error

	// SetContainerAccessPolicy sets a container's public access level and
	// stored access policies (Set Container ACL,
	// ?restype=container&comp=acl).
	SetContainerAccessPolicy(ctx context.Context, container, publicAccess string, policies []SignedIdentifier) error
	// ContainerAccessPolicy returns a container's public access level and
	// stored access policies (Get Container ACL).
	ContainerAccessPolicy(ctx context.Context, container string) (publicAccess string, policies []SignedIdentifier, err error)

	// CheckContainerName refuses a name no container can have.
	CheckContainerName(container string) error
	// CheckAccessLevel refuses an unknown public access level. Empty is private.
	CheckAccessLevel(level string) error
	// CheckContainer returns NotFound for a container that does not exist.
	CheckContainer(container string) error
	// CheckWriteConditions judges the conditional headers of a write against
	// the blob as it is, nil when there is none. isCreate marks a write that
	// makes a blob, which answers If-None-Match: * in its own way.
	CheckWriteConditions(cond *AzureBlobConditions, blob *ObjectInfo, isCreate bool) error
	// CheckReadConditions judges the conditional headers of a read. notModified
	// says that the client already has the blob.
	CheckReadConditions(cond *AzureBlobConditions, blob *ObjectInfo) (notModified bool, err error)
}

// AzureVersionedBlob is an OPTIONAL Azure-specific capability, discovered by
// type assertion, that models automatic blob versioning (x-ms-version-id). When
// account-level versioning is enabled (Set Blob Service Properties,
// isVersioningEnabled) every write to a blob mints a new immutable version, the
// most recent of which is the current version served by the base blob; older
// versions stay readable, listable, and individually deletable by their id.
//
// It is distinct from the S3-shaped VersionedBucket: Azure enables versioning
// once at the account/blob-service level (not per bucket with a status) and does
// not use delete markers: deleting the base blob simply retains the existing
// versions. S3/GCS don't implement it.
//
// Note: version bytes are captured in memory at write time; combining an
// external StorageEngine with versioning captures version metadata only.
type AzureVersionedBlob interface {
	// VersioningEnabled reports whether account-level blob versioning is on.
	VersioningEnabled(ctx context.Context) (bool, error)
	// GetBlobVersion reads a specific version of a blob (GET ?versionid=…).
	GetBlobVersion(ctx context.Context, container, blob, versionID string) (*Object, error)
	// HeadBlobVersion returns a specific version's info (HEAD ?versionid=…).
	HeadBlobVersion(ctx context.Context, container, blob, versionID string) (*ObjectInfo, error)
	// DeleteBlobVersion permanently removes a specific version (DELETE
	// ?versionid=…). Removing the current version also removes the base blob.
	DeleteBlobVersion(ctx context.Context, container, blob, versionID string) error
	// ListBlobVersions returns every version (current and previous) of the blobs
	// matching opts, so a List Blobs include=versions can render each with its
	// VersionID and IsLatest (IsCurrentVersion) marker.
	ListBlobVersions(ctx context.Context, container string, opts ListOptions) (*VersionListResult, error)
}

// DeletedBlob is one soft-deleted blob reported by ListDeletedBlobs (List Blobs
// include=deleted). It carries the blob's info together with the soft-delete
// bookkeeping the wire layer echoes: when it was deleted and how many retention
// days remain before it is permanently purged.
type DeletedBlob struct {
	Info ObjectInfo
	// DeletedTime is when the blob was soft-deleted (blob time format, UTC).
	DeletedTime string
	// RemainingRetentionDays is the whole days left in the retention window
	// before the soft-deleted blob is permanently removed.
	RemainingRetentionDays int
}

// DeletedBlobListResult is the result of a ListDeletedBlobs operation.
type DeletedBlobListResult struct {
	Blobs []DeletedBlob
}

// AzureSoftDeleteBlob is an OPTIONAL Azure-specific capability, discovered by
// type assertion, that models blob soft delete. When the account-level delete
// retention policy is enabled (Set Blob Service Properties,
// deleteRetentionPolicy.enabled/days) a Delete Blob retains the blob instead of
// removing it: it disappears from a normal List but reappears under List Blobs
// include=deleted with Deleted=true, a DeletedTime, and a RemainingRetentionDays
// countdown, and Undelete Blob (PUT ?comp=undelete) restores it. After the
// retention window elapses the blob is permanently gone.
//
// It is distinct from the S3 delete-marker model and from Azure blob versioning:
// soft delete engages only when the account retention policy is on AND versioning
// is off (with versioning enabled, retained versions are the recovery mechanism,
// so a delete leaves the versions intact instead of soft-deleting the base blob).
// S3/GCS don't implement it.
//
// Note: soft-deleted bytes are captured in memory at delete time; combining an
// external StorageEngine with soft delete captures soft-deleted metadata only.
type AzureSoftDeleteBlob interface {
	// SoftDeleteEnabled reports whether soft delete is currently in effect for
	// the data plane (the account retention policy is enabled and versioning off).
	SoftDeleteEnabled(ctx context.Context) (bool, error)
	// UndeleteBlob restores a soft-deleted blob to active (PUT ?comp=undelete).
	// It is a no-op success when the blob is already active, and NotFound when no
	// active or soft-deleted blob of that name exists.
	UndeleteBlob(ctx context.Context, container, blob string) error
	// ListDeletedBlobs returns the soft-deleted blobs matching opts, so a List
	// Blobs include=deleted can render each with Deleted=true and its retention
	// bookkeeping.
	ListDeletedBlobs(ctx context.Context, container string, opts ListOptions) (*DeletedBlobListResult, error)
}

// Blob-level immutability policy modes (x-ms-immutability-policy-mode). An empty
// mode means no time-based immutability policy is set on the blob.
const (
	// BlobImmutabilityUnlocked is an editable time-based retention policy: the
	// retain-until date may be increased or decreased, and the policy deleted.
	BlobImmutabilityUnlocked = "Unlocked"
	// BlobImmutabilityLocked is a permanent time-based retention policy: the
	// retain-until date may only be extended (never shortened), and the policy
	// can never be removed.
	BlobImmutabilityLocked = "Locked"
)

// BlobImmutabilityPolicy is a blob-level (version-level) time-based retention
// immutability policy: a retain-until instant and a mode (Unlocked/Locked). A
// zero value (empty Mode, zero ExpiryTime) means no policy is set. While the
// current time is before ExpiryTime the blob is protected from delete and
// overwrite (WORM).
type BlobImmutabilityPolicy struct {
	ExpiryTime time.Time
	Mode       string
}

// AzureImmutableBlob is an OPTIONAL Azure-specific capability, discovered by
// type assertion, that ENFORCES blob immutable storage (WORM): a time-based
// retention immutability policy (Set/Delete Blob Immutability Policy,
// ?comp=immutabilityPolicies) and a legal hold (Set Blob Legal Hold,
// ?comp=legalhold). While a blob has an unexpired immutability policy OR a legal
// hold set, Delete Blob and any overwrite are rejected with the Azure 409
// BlobImmutableDueToPolicy / BlobImmutableDueToLegalHold error. An Unlocked
// policy may have its retain-until date raised or lowered and may be deleted; a
// Locked policy may only be extended and can never be removed. S3/GCS don't
// implement it (they carry their own object-lock/retention capabilities).
//
// Note: real Azure blob-level immutability builds on versioning, where an
// overwrite creates a new version and leaves the protected version intact;
// cloudemu models the container-level WORM semantics the world-case targets:
// while protected, both delete and overwrite of the blob are blocked.
type AzureImmutableBlob interface {
	// SetBlobImmutabilityPolicy sets (or updates) the blob's time-based
	// retention immutability policy and returns the effective policy. Setting a
	// policy in the past is rejected. On an Unlocked policy the retain-until date
	// may be raised or lowered and the mode may be promoted to Locked; on a
	// Locked policy the date may only be extended and the mode can never revert
	// to Unlocked; a disallowed change returns a FailedPrecondition error.
	SetBlobImmutabilityPolicy(
		ctx context.Context, container, blob string, policy BlobImmutabilityPolicy,
	) (BlobImmutabilityPolicy, error)
	// DeleteBlobImmutabilityPolicy removes the blob's immutability policy
	// (allowed only while it is Unlocked; a Locked policy returns a 409
	// BlobImmutableDueToPolicy error).
	DeleteBlobImmutabilityPolicy(ctx context.Context, container, blob string) error
	// SetBlobLegalHold sets or clears the blob's legal hold.
	SetBlobLegalHold(ctx context.Context, container, blob string, hold bool) error
	// BlobImmutability reports the blob's current immutability policy and legal
	// hold, so Get Blob Properties can echo the x-ms-immutability-policy-* and
	// x-ms-legal-hold headers.
	BlobImmutability(ctx context.Context, container, blob string) (policy BlobImmutabilityPolicy, legalHold bool, err error)
}

// PageRange is one contiguous [Start,End] byte span (inclusive) of a page blob
// that currently holds written data, as reported by Get Page Ranges.
type PageRange struct {
	Start int64
	End   int64
}

// AzurePageBlob is an OPTIONAL Azure-specific capability, discovered by type
// assertion, that models page blobs: fixed-capacity blobs written in 512-byte
// pages at arbitrary offsets (the backing type for Azure managed disks). A page
// blob is created empty at a declared size (all pages read as zeros); Put Page
// writes an aligned range, Clear Page zeroes one, and Get Page Ranges reports
// the ranges that currently hold written data (adjacent written pages coalesced
// into one range). All ranges are aligned to the 512-byte page boundary.
//
// It is distinct from block/append blobs: those grow by staging or appending
// whole blocks, whereas a page blob is a random-access fixed-size byte array.
// S3/GCS don't implement it.
//
// Note: page bytes are captured in memory; a page blob is not offloaded to an
// external StorageEngine.
type AzurePageBlob interface {
	// CreatePageBlob creates an empty page blob of size bytes (a multiple of 512)
	// with all pages zero-valued and no written ranges (Put Blob,
	// x-ms-blob-type: PageBlob, x-ms-blob-content-length: size). props may be nil.
	CreatePageBlob(
		ctx context.Context, container, blob string, size int64, props *BlobProperties, metadata map[string]string,
	) (*ObjectInfo, error)
	// PutPage writes data over the inclusive byte range [start,end] of a page blob
	// (Put Page, ?comp=page, x-ms-page-write: update). start and end must align to
	// the 512-byte page boundary (start%512==0, (end+1)%512==0), lie within the
	// blob, and len(data) must equal end-start+1.
	PutPage(ctx context.Context, container, blob string, start, end int64, data []byte) (*ObjectInfo, error)
	// ClearPage zeroes the inclusive byte range [start,end] of a page blob and
	// drops it from the written ranges (Clear Page, ?comp=page,
	// x-ms-page-write: clear). Same alignment/bounds rules as PutPage.
	ClearPage(ctx context.Context, container, blob string, start, end int64) (*ObjectInfo, error)
	// GetPageRanges returns the page blob's written ranges (Get Page Ranges,
	// GET ?comp=pagelist), coalesced and ordered by Start, together with the
	// blob's total size.
	GetPageRanges(ctx context.Context, container, blob string) (ranges []PageRange, blobSize int64, err error)
}

// TaggedBlob is one blob returned by FindBlobsByTags: its container, name, and
// the full index-tag set that matched the query.
type TaggedBlob struct {
	Container string
	Name      string
	Tags      map[string]string
}

// AzureFindBlobsByTags is an OPTIONAL Azure-specific capability, discovered by
// type assertion, that searches blobs by their index tags (Find Blobs by Tags,
// GET /?comp=blobs&where=… at the account level or
// GET /{container}?restype=container&comp=blobs&where=… scoped to one
// container). It returns every live blob whose tags satisfy all of the
// equality conditions in match; an empty match matches every tagged blob.
// container is "" for an account-wide search or a container name to scope it.
// The tags themselves are the ones set via Set Blob Tags (PutObjectTagging).
type AzureFindBlobsByTags interface {
	FindBlobsByTags(ctx context.Context, container string, match map[string]string) ([]TaggedBlob, error)
}

// BucketAttributes is an OPTIONAL capability, discovered by type assertion (like
// the networking NetworkInterfaces capability): a provider whose buckets map to
// a richer resource (Azure storage accounts) exposes their SKU/kind/access-tier
// for cost discovery. S3/GCS don't implement it and contribute nothing.
type BucketAttributes interface {
	BucketAttributes(ctx context.Context, bucket string) (AccountAttributes, error)
}

// ObjectInfo describes a stored object.
type ObjectInfo struct {
	Key          string
	Size         int64
	ContentType  string
	ETag         string
	LastModified string
	// Created is the object's original creation time (GCS timeCreated), set once
	// when the generation is first written and preserved across metadata-only
	// updates while LastModified advances. Empty for providers that don't model a
	// distinct creation time (callers fall back to LastModified).
	Created  string
	Metadata map[string]string
	// VersionID is the object's version identifier on a versioning-enabled
	// bucket ("null" on a suspended/unversioned bucket, empty when the bucket
	// never had versioning). Providers without versioning leave it empty.
	VersionID string
	// DeleteMarker reports whether this version is a delete marker.
	DeleteMarker bool
	// BlobType is the Azure blob type ("BlockBlob" or "AppendBlob"). Empty is
	// treated as BlockBlob; non-Azure providers leave it empty.
	BlobType string
	// AccessTier is the Azure blob access tier (Hot/Cool/Cold/Archive), set by
	// Set Blob Tier. Empty when unset; non-Azure providers leave it empty.
	AccessTier string
	// Generation is the GCS object generation: a unique, monotonically
	// increasing id minted on every write of the object's data. Zero for
	// providers that don't model generations (S3/Azure).
	Generation int64
	// Metageneration is the GCS object metageneration: starts at 1 for each
	// generation and increments on each metadata-only update. Zero for
	// non-GCS providers.
	Metageneration int64
	// ACLJSON is the object's ACL entries as a JSON array. Cloud Storage
	// listings set it when ListOptions.IncludeACLs is true; a bucket with
	// uniform bucket-level access has none.
	ACLJSON []byte
	// MD5 is the base64-encoded MD5 digest of the object bytes (GCS md5Hash).
	// Empty for providers that don't compute it.
	MD5 string
	// CRC32C is the base64-encoded big-endian CRC32C (Castagnoli) of the object
	// bytes (GCS crc32c). Empty for providers that don't compute it.
	CRC32C string
	// CacheControl / ContentEncoding / ContentDisposition / ContentLanguage are
	// GCS/S3 system object properties, settable via an object metadata update.
	// Empty when unset.
	CacheControl       string
	ContentEncoding    string
	ContentDisposition string
	ContentLanguage    string
	// StorageClass is the GCS object storage class (STANDARD/NEARLINE/COLDLINE/
	// ARCHIVE), defaulting to the bucket's default class at insert; on S3 it is
	// the object's storage class (STANDARD, STANDARD_IA, GLACIER, …), where empty
	// is treated as STANDARD. Empty for providers that don't model it.
	StorageClass string
	// Expires is the S3 Expires system header (an HTTP-date string) recorded on
	// PutObject and echoed on GET/HEAD. Empty when unset; providers that don't
	// model it leave it empty.
	Expires string
	// TemporaryHold / EventBasedHold report the GCS object WORM holds. While
	// either is set the object cannot be deleted or overwritten. Zero for
	// providers that don't model holds.
	TemporaryHold  bool
	EventBasedHold bool
	// RetentionExpiration is the GCS retentionExpirationTime: the RFC3339 instant
	// before which the object cannot be deleted or overwritten under the bucket's
	// retention policy. Empty when the bucket has no retention policy (or an
	// eventBasedHold is currently pinning the object).
	RetentionExpiration string
	// Deleted is the GCS timeDeleted (RFC3339): the instant a version became
	// noncurrent, either archived by an overwrite or a live delete on a
	// versioning-enabled bucket. Empty for a live version, or for providers that
	// don't model versioning/generations.
	Deleted string
	// Restore is the S3 restore state of an archived object: nil when no
	// restore was requested or the restored copy has expired. Providers that
	// don't model archive storage classes leave it nil.
	Restore *ObjectRestoreStatus
	// The fields below are GCS-only; other providers leave them zero.
	ComponentCount    int
	CustomerKeySHA256 string
	RetentionMode     string
	RetainUntilTime   string
	SoftDeleteTime    string
	HardDeleteTime    string
}

// Object is an object with its data.
type Object struct {
	Info ObjectInfo
	Data []byte
}

// ListOptions configures a list operation.
type ListOptions struct {
	Prefix    string
	Delimiter string
	MaxKeys   int
	PageToken string
	// StartAfter makes listing begin strictly after this key (lexicographic),
	// matching the S3 ListObjectsV2 start-after parameter. It applies only to a
	// fresh listing (no PageToken); on a resumed page S3 ignores it. Providers
	// that do not model start-after ignore this field.
	StartAfter string
	// MaxKeysSet marks MaxKeys as an explicit request, so that 0 means "return
	// nothing" (S3 max-keys=0) and not "use the default page size".
	MaxKeysSet bool
	// KeyMarker and VersionIDMarker resume ListObjectVersions strictly after
	// that key, or after that version of the key when both are set.
	KeyMarker       string
	VersionIDMarker string
	// StartOffset (inclusive) and EndOffset (exclusive) bound the listed names,
	// MatchGlob filters them by a glob pattern, and IncludeTrailingDelimiter
	// lists a name ending in the delimiter as an object as well as a prefix.
	// They are the Cloud Storage objects.list parameters; the other providers
	// ignore them.
	StartOffset              string
	EndOffset                string
	MatchGlob                string
	IncludeTrailingDelimiter bool
	// IncludeACLs asks a Cloud Storage listing to fill ObjectInfo.ACLJSON, so
	// that every ACL belongs to the revision that was listed.
	IncludeACLs bool
}

// ListResult is the result of a list operation.
type ListResult struct {
	Objects        []ObjectInfo
	CommonPrefixes []string
	NextPageToken  string
	IsTruncated    bool
}

// ObjectVersion is one version (or delete marker) of a key, as reported by
// ListObjectVersions.
type ObjectVersion struct {
	Key          string
	VersionID    string
	IsLatest     bool
	DeleteMarker bool
	Size         int64
	ETag         string
	ContentType  string
	LastModified string
	// StorageClass is the version's S3 storage class; empty is treated as
	// STANDARD. Providers that don't model it leave it empty.
	StorageClass string
}

// VersionListResult is the result of a ListObjectVersions operation: every
// version and delete marker matching the options, newest-first within each key.
type VersionListResult struct {
	Versions       []ObjectVersion
	CommonPrefixes []string
	// IsTruncated, NextKeyMarker and NextVersionIDMarker describe a cut page.
	// The markers name the last item returned; NextVersionIDMarker is empty
	// when that item is a common prefix.
	IsTruncated         bool
	NextKeyMarker       string
	NextVersionIDMarker string
}

// VersionedBucket is an optional extension a storage provider implements when
// it retains per-object version history (real S3 semantics). The S3 handler
// uses it, when present, to honor bucket versioning status, version-addressable
// GET/HEAD/DELETE, and ListObjectVersions. Providers that don't implement it
// keep the flat single-version behavior of Bucket.
type VersionedBucket interface {
	Bucket

	// SetVersioningStatus sets the bucket's versioning status: "Enabled" or
	// "Suspended". VersioningStatus returns "Enabled", "Suspended", or "" (never
	// configured).
	SetVersioningStatus(ctx context.Context, bucket, status string) error
	VersioningStatus(ctx context.Context, bucket string) (string, error)

	// GetObjectVersion / HeadObjectVersion fetch a specific version by ID. A
	// delete-marker version yields a NotFound (with DeleteMarker set on the
	// returned info where applicable).
	GetObjectVersion(ctx context.Context, bucket, key, versionID string) (*Object, error)
	HeadObjectVersion(ctx context.Context, bucket, key, versionID string) (*ObjectInfo, error)

	// DeleteObjectVersion removes a specific version when versionID != "".
	// With versionID == "" it performs a top-level delete: on an Enabled bucket
	// that appends a delete marker (deleteMarker=true) and returns its new ID;
	// otherwise it removes the current object. deletedVersionID is the affected
	// version's ID (empty when nothing was deleted on an unversioned bucket).
	DeleteObjectVersion(ctx context.Context, bucket, key, versionID string) (deletedVersionID string, deleteMarker bool, err error)

	// ListObjectVersions returns the full version history matching opts.
	ListObjectVersions(ctx context.Context, bucket string, opts ListOptions) (*VersionListResult, error)
}

// ObjectVersionTagger is an OPTIONAL S3-specific capability: every object
// version has its own tags. An empty versionID is the current object, and a
// version that is a delete marker is ErrDeleteMarker.
type ObjectVersionTagger interface {
	PutObjectVersionTagging(ctx context.Context, bucket, key, versionID string, tags map[string]string) error
	GetObjectVersionTagging(ctx context.Context, bucket, key, versionID string) (map[string]string, error)
	DeleteObjectVersionTagging(ctx context.Context, bucket, key, versionID string) error
}

// Object-lock retention modes (S3 Object Lock). GOVERNANCE can be bypassed by a
// principal holding s3:BypassGovernanceRetention; COMPLIANCE can be bypassed by
// no one, not even the root account, until the retention period elapses.
const (
	ObjectLockGovernance = "GOVERNANCE"
	ObjectLockCompliance = "COMPLIANCE"
)

// ObjectRetention is an S3 Object Lock retention setting on a single object
// version: a Mode (GOVERNANCE or COMPLIANCE) and the UTC instant until which the
// version is retained. A zero value (empty Mode, zero RetainUntilDate) means no
// retention is configured.
type ObjectRetention struct {
	Mode            string
	RetainUntilDate time.Time
}

// ObjectLockSettings are the Object Lock settings a write sets on the new
// object version (x-amz-object-lock-mode / -retain-until-date / -legal-hold).
// An empty Mode means no explicit retention, so the bucket's default retention
// (if any) applies.
type ObjectLockSettings struct {
	Mode        string
	RetainUntil time.Time
	LegalHold   bool
}

// ObjectLockConfiguration is a bucket's S3 Object Lock configuration. Object
// Lock is enabled whenever a configuration exists. DefaultMode (GOVERNANCE or
// COMPLIANCE) with exactly one of DefaultDays or DefaultYears is the default
// retention applied to every new object version; an empty DefaultMode means
// no default retention.
type ObjectLockConfiguration struct {
	DefaultMode  string
	DefaultDays  int
	DefaultYears int
}

// Object Lock configuration errors, matched by the S3 wire layer with errors.Is.
var (
	// ErrObjectLockNeedsVersioning: Object Lock can only be enabled on a bucket
	// whose versioning is Enabled. S3 answers 409 InvalidBucketState.
	ErrObjectLockNeedsVersioning = cerrors.New(cerrors.FailedPrecondition,
		"Versioning must be 'Enabled' on the bucket to apply a Object Lock configuration")
	// ErrNoObjectLockConfiguration: the bucket does not have Object Lock
	// enabled. S3 answers 404 ObjectLockConfigurationNotFoundError.
	ErrNoObjectLockConfiguration = cerrors.New(cerrors.NotFound, "Object Lock configuration does not exist for this bucket")
)

// ObjectLockBucket is an OPTIONAL S3-specific capability (discovered by type
// assertion, like VersionedBucket) that ENFORCES S3 Object Lock (WORM). Retention
// (GOVERNANCE/COMPLIANCE + RetainUntilDate) and legal hold are recorded per
// object version; while a version is protected (legal hold ON, or a retention
// period that has not elapsed) its bytes cannot be permanently deleted or
// overwritten. A GOVERNANCE retention (but not the version's legal hold) can be
// lifted with s3:BypassGovernanceRetention; a COMPLIANCE retention cannot be
// shortened, removed, or bypassed by anyone until it expires. Object Lock builds
// on versioning, so it layers on VersionedBucket. Providers without it keep the
// plain versioned behavior with no WORM protection.
type ObjectLockBucket interface {
	VersionedBucket

	// ObjectLockEnabled reports whether the bucket was created with Object Lock
	// enabled (x-amz-bucket-object-lock-enabled), so retention/legal hold may be
	// configured on its objects.
	ObjectLockEnabled(ctx context.Context, bucket string) (bool, error)
	// EnableObjectLock marks a bucket Object-Lock-enabled and turns on versioning
	// (Object Lock requires it). Idempotent.
	EnableObjectLock(ctx context.Context, bucket string) error

	// PutObjectLockConfiguration enables Object Lock on the bucket (which must
	// have versioning Enabled unless lock is already on) and replaces its
	// default retention. GetObjectLockConfiguration returns it, or
	// ErrNoObjectLockConfiguration when Object Lock is not enabled.
	PutObjectLockConfiguration(ctx context.Context, bucket string, cfg ObjectLockConfiguration) error
	GetObjectLockConfiguration(ctx context.Context, bucket string) (*ObjectLockConfiguration, error)

	// PutObjectWithLock is PutObjectWithSystemProps that also sets the new
	// version's Object Lock settings in the same write. An explicit retention
	// replaces the bucket's default retention for that version.
	PutObjectWithLock(
		ctx context.Context, bucket, key string, data []byte, contentType string,
		metadata map[string]string, props *ObjectSystemProps, lock ObjectLockSettings,
	) error

	// GetObjectRetention returns the retention on a version (the current version
	// when versionID==""). A zero ObjectRetention means none is set.
	GetObjectRetention(ctx context.Context, bucket, key, versionID string) (ObjectRetention, error)
	// PutObjectRetention sets the retention on a version (current when
	// versionID==""). First-setting or extending a retention is always allowed;
	// shortening, removing, or downgrading an ACTIVE GOVERNANCE retention requires
	// bypassGovernance, and an active COMPLIANCE retention can never be shortened,
	// removed, or downgraded. A disallowed change returns a PermissionDenied error.
	PutObjectRetention(
		ctx context.Context, bucket, key, versionID string, ret ObjectRetention, bypassGovernance bool,
	) error
	// GetObjectLegalHold reports whether legal hold is ON for a version (current
	// when versionID=="").
	GetObjectLegalHold(ctx context.Context, bucket, key, versionID string) (bool, error)
	// PutObjectLegalHold sets legal hold ON/OFF for a version (current when
	// versionID==""). Always allowed.
	PutObjectLegalHold(ctx context.Context, bucket, key, versionID string, on bool) error

	// DeleteObjectVersionWithBypass is DeleteObjectVersion with Object Lock
	// enforcement: a protected version cannot be permanently removed, and
	// bypassGovernance lifts only a GOVERNANCE block (never COMPLIANCE, never a
	// legal hold). A blocked delete returns a PermissionDenied error. A top-level
	// delete (versionID=="") still records a delete marker without touching the
	// protected versions beneath it.
	DeleteObjectVersionWithBypass(
		ctx context.Context, bucket, key, versionID string, bypassGovernance bool,
	) (deletedVersionID string, deleteMarker bool, err error)
}

// ErrNoBucketConfig means the bucket exists but has no document for the
// sub-resource. Each S3 sub-resource answers it in its own way.
var ErrNoBucketConfig = cerrors.New(cerrors.NotFound, "the bucket has no such configuration")

// RawBucketConfig is an OPTIONAL capability (discovered by type assertion, like
// VersionedBucket) a storage provider implements to persist and echo back opaque
// bucket-configuration sub-resource documents (policy (JSON), cors, encryption,
// lifecycle, website, and the like (XML)) byte-for-byte. The S3 handler uses it
// to make PutBucketX/GetBucketX/DeleteBucketX round-trip; providers that don't
// implement it fall back to the read-only "not configured" responses.
type RawBucketConfig interface {
	// PutBucketConfig stores document body under the sub-resource name (e.g.
	// "policy", "cors") for bucket, replacing any previous document.
	PutBucketConfig(ctx context.Context, bucket, name string, body []byte) error
	// GetBucketConfig returns the stored document, or ErrNoBucketConfig.
	// A missing bucket is another NotFound error.
	GetBucketConfig(ctx context.Context, bucket, name string) ([]byte, error)
	// DeleteBucketConfig removes the stored document (idempotent).
	DeleteBucketConfig(ctx context.Context, bucket, name string) error
}

// CopySource identifies the source for a copy operation.
type CopySource struct {
	Bucket string
	Key    string
}

// CopyObjectRequest describes an S3 server-side copy with the semantics the
// basic CopyObject cannot express: a versioned source, a metadata directive
// (COPY vs REPLACE), and copy-source preconditions. Carried by the optional
// ObjectCopier capability.
type CopyObjectRequest struct {
	DstBucket string
	DstKey    string
	Src       CopySource
	// SrcVersionID selects a specific source version ("" = current version).
	SrcVersionID string
	// SrcSnapshot selects a snapshot of the source blob (Azure only).
	SrcSnapshot string
	// ReplaceMetadata is true for x-amz-metadata-directive: REPLACE. The
	// destination takes Metadata and ContentType from the request instead of
	// inheriting the source object's.
	ReplaceMetadata bool
	Metadata        map[string]string
	ContentType     string
	// ChangesAttributes is true when the request names a website redirect
	// location or encryption, which makes a copy onto itself legal (AWS only).
	ChangesAttributes bool
	// Tags is the destination object's tag set, applied only when ReplaceTags is
	// true (x-amz-tagging with x-amz-tagging-directive: REPLACE). With ReplaceTags
	// false (the default COPY tagging directive) the destination inherits the
	// source object's tags.
	Tags        map[string]string
	ReplaceTags bool
	// SystemProps carries the destination's storage class (from x-amz-storage-class,
	// which is never inherited from the source) and, when ReplaceMetadata is set,
	// the replacement system properties. With ReplaceMetadata false the destination
	// inherits the source object's system properties; StorageClass still applies.
	SystemProps ObjectSystemProps
	// Copy-source preconditions; a zero value means the header was absent. A
	// failed precondition must abort the copy with a FailedPrecondition error.
	IfMatch           string
	IfNoneMatch       string
	IfModifiedSince   time.Time
	IfUnmodifiedSince time.Time
}

// CopyObjectResult reports the outcome of an ObjectCopier copy.
type CopyObjectResult struct {
	ETag         string
	LastModified string
	// VersionID is the destination version id ("" when the destination bucket
	// is unversioned); SourceVersionID is the source version actually copied.
	VersionID       string
	SourceVersionID string
}

// ObjectCopier is an OPTIONAL capability (discovered by type assertion, like
// VersionedBucket) for a full-fidelity S3 server-side copy: a versioned source,
// the COPY/REPLACE metadata directive, and copy-source preconditions. A failed
// precondition is reported as a FailedPrecondition error; a delete-marker source
// version as an InvalidArgument error. Providers without it fall back to the
// basic Bucket.CopyObject (current version, COPY directive, no preconditions).
type ObjectCopier interface {
	CopyObjectV2(ctx context.Context, req *CopyObjectRequest) (*CopyObjectResult, error)
}

// RegionalBucket is an OPTIONAL capability a storage provider implements to
// create a bucket in a caller-specified region (S3
// CreateBucketConfiguration.LocationConstraint), so GetBucketLocation reports
// that region back. Providers without it create buckets in their default region.
type RegionalBucket interface {
	CreateBucketInRegion(ctx context.Context, name, region string) error
}

// The methods a presigned URL grants.
const (
	PresignedMethodGet = "GET"
	PresignedMethodPut = "PUT"
)

// The answers of SetBlobTier, as Set Blob Tier documents them.
// https://learn.microsoft.com/en-us/rest/api/storageservices/set-blob-tier
const (
	// BlobTierChanged is a tier change that took effect.
	BlobTierChanged = 200
	// BlobTierRehydrating is a move out of the archive tier, which goes on in
	// the background.
	BlobTierRehydrating = 202
)

// The access a request needs from an OCI pre-authenticated request.
const (
	PARAccessRead  = "read"
	PARAccessWrite = "write"
)

// PresignedURLRequest describes a presigned URL to generate.
type PresignedURLRequest struct {
	Bucket    string
	Key       string
	Method    string // PresignedMethodGet or PresignedMethodPut
	ExpiresIn time.Duration
}

// PresignedURL is a generated presigned URL.
type PresignedURL struct {
	URL       string
	Method    string
	ExpiresAt time.Time
}

// LifecycleRule defines an object lifecycle policy rule.
type LifecycleRule struct {
	ID                       string
	Enabled                  bool
	Prefix                   string
	ExpirationDays           int
	TransitionDays           int
	TransitionStorageClass   string
	AbortMultipartDays       int
	NoncurrentExpirationDays int
}

// LifecycleConfig is a set of lifecycle rules for a bucket.
type LifecycleConfig struct {
	Rules []LifecycleRule
}

// MultipartUpload represents an in-progress multipart upload.
type MultipartUpload struct {
	UploadID  string
	Bucket    string
	Key       string
	CreatedAt string
}

// UploadPart represents a part of a multipart upload.
type UploadPart struct {
	PartNumber int
	ETag       string
	Size       int64
}

// BucketPolicy represents a bucket access policy.
type BucketPolicy struct {
	Version    string
	Statements []PolicyStatement
}

// PolicyStatement represents a single statement in a bucket policy.
type PolicyStatement struct {
	Effect    string   // "Allow" or "Deny"
	Principal string   // "*" or specific principal
	Actions   []string // e.g., "s3:GetObject"
	Resources []string // e.g., "arn:aws:s3:::bucket/*"
}

// CORSRule defines a CORS rule for a bucket.
type CORSRule struct {
	AllowedOrigins []string
	AllowedMethods []string
	AllowedHeaders []string
	ExposeHeaders  []string
	MaxAgeSeconds  int
}

// CORSConfig is a set of CORS rules for a bucket.
type CORSConfig struct {
	Rules []CORSRule
}

// EncryptionConfig describes the default encryption for a bucket.
type EncryptionConfig struct {
	Enabled   bool
	Algorithm string // "AES256" or "aws:kms"
	KeyID     string // KMS key ID (optional)
}

// Bucket is the interface that storage provider implementations must satisfy.
//
//cloudemu:primary
type Bucket interface {
	CreateBucket(ctx context.Context, name string) error
	DeleteBucket(ctx context.Context, name string) error
	ListBuckets(ctx context.Context) ([]BucketInfo, error)

	PutObject(ctx context.Context, bucket, key string, data []byte, contentType string, metadata map[string]string) error
	GetObject(ctx context.Context, bucket, key string) (*Object, error)
	DeleteObject(ctx context.Context, bucket, key string) error
	HeadObject(ctx context.Context, bucket, key string) (*ObjectInfo, error)
	ListObjects(ctx context.Context, bucket string, opts ListOptions) (*ListResult, error)
	CopyObject(ctx context.Context, dstBucket, dstKey string, src CopySource) error

	// Presigned URLs
	GeneratePresignedURL(ctx context.Context, req PresignedURLRequest) (*PresignedURL, error)

	// Lifecycle policies
	PutLifecycleConfig(ctx context.Context, bucket string, config LifecycleConfig) error
	GetLifecycleConfig(ctx context.Context, bucket string) (*LifecycleConfig, error)
	EvaluateLifecycle(ctx context.Context, bucket string) ([]string, error)

	// Multipart uploads
	CreateMultipartUpload(ctx context.Context, bucket, key, contentType string) (*MultipartUpload, error)
	UploadPart(ctx context.Context, bucket, key, uploadID string, partNumber int, data []byte) (*UploadPart, error)
	CompleteMultipartUpload(ctx context.Context, bucket, key, uploadID string, parts []UploadPart) error
	AbortMultipartUpload(ctx context.Context, bucket, key, uploadID string) error
	ListMultipartUploads(ctx context.Context, bucket string) ([]MultipartUpload, error)
	// ListParts returns the parts buffered so far for an in-progress upload,
	// ordered by part number. It errors with NotFound if the upload is unknown.
	ListParts(ctx context.Context, bucket, key, uploadID string) ([]UploadPart, error)

	// Versioning
	SetBucketVersioning(ctx context.Context, bucket string, enabled bool) error
	GetBucketVersioning(ctx context.Context, bucket string) (bool, error)

	// Bucket Policy
	PutBucketPolicy(ctx context.Context, bucket string, policy BucketPolicy) error
	GetBucketPolicy(ctx context.Context, bucket string) (*BucketPolicy, error)
	DeleteBucketPolicy(ctx context.Context, bucket string) error

	// CORS
	PutCORSConfig(ctx context.Context, bucket string, config CORSConfig) error
	GetCORSConfig(ctx context.Context, bucket string) (*CORSConfig, error)
	DeleteCORSConfig(ctx context.Context, bucket string) error

	// Encryption
	PutEncryptionConfig(ctx context.Context, bucket string, config EncryptionConfig) error
	GetEncryptionConfig(ctx context.Context, bucket string) (*EncryptionConfig, error)

	// Object Tagging
	PutObjectTagging(ctx context.Context, bucket, key string, tags map[string]string) error
	GetObjectTagging(ctx context.Context, bucket, key string) (map[string]string, error)
	DeleteObjectTagging(ctx context.Context, bucket, key string) error

	// Bucket Tagging
	PutBucketTagging(ctx context.Context, bucket string, tags map[string]string) error
	GetBucketTagging(ctx context.Context, bucket string) (map[string]string, error)
	DeleteBucketTagging(ctx context.Context, bucket string) error
}

// S3PutPrecondition carries the S3 conditional-write headers (If-None-Match /
// If-Match) sent on a plain PutObject, the guard AWS added for S3 conditional
// writes. A zero value means an unconditional write. IfNoneMatch == "*" means
// "the object must not already exist" (create-if-absent); a specific ETag means
// "no current object with that ETag may exist". IfMatch == "<etag>" means "the
// current object's ETag must match" (optimistic replace). A failed condition
// must abort the write with a FailedPrecondition error, leaving any existing
// object untouched, and must be evaluated atomically with the store so a
// Get-then-Put race cannot lose an update.
type S3PutPrecondition struct {
	IfNoneMatch string
	IfMatch     string
}

// ConditionalBucket is an OPTIONAL capability (discovered by type assertion like
// VersionedBucket) letting a driver perform an atomic conditional PutObject that
// honors the If-None-Match / If-Match request headers. The returned ObjectInfo
// carries the stored ETag and (on a versioned bucket) the minted VersionID so
// the wire handler can answer with them.
type ConditionalBucket interface {
	PutObjectConditional(
		ctx context.Context, bucket, key string, data []byte, contentType string,
		metadata map[string]string, pre S3PutPrecondition,
	) (*ObjectInfo, error)
}

// ObjectSystemProps carries the S3 system-defined object properties and storage
// class that travel with an object on PutObject/CopyObject. Every field is
// optional; an empty field means the property is unset (StorageClass empty is
// treated as STANDARD). It is kept separate from the shared PutObject signature
// so drivers that don't model these properties are unaffected.
type ObjectSystemProps struct {
	CacheControl       string
	ContentEncoding    string
	ContentDisposition string
	ContentLanguage    string
	Expires            string
	StorageClass       string
}

// SystemPropsBucket is an OPTIONAL capability (discovered by type assertion like
// ConditionalBucket) for a driver that persists the S3 system-defined object
// properties (Cache-Control, Content-Encoding, Content-Disposition,
// Content-Language, Expires) and storage class alongside an object, so the wire
// handler can round-trip them on GET/HEAD/List. props is nil when the caller
// sent none of them. Providers without it keep the plain PutObject behavior and
// leave these properties unset.
type SystemPropsBucket interface {
	PutObjectWithSystemProps(
		ctx context.Context, bucket, key string, data []byte, contentType string,
		metadata map[string]string, props *ObjectSystemProps,
	) error
}

// GCSPrecondition carries the GCS write preconditions
// (ifGenerationMatch/ifGenerationNotMatch/ifMetagenerationMatch/
// ifMetagenerationNotMatch query parameters). A nil pointer means the caller
// did not send that precondition. ifGenerationMatch == 0 means "the object must
// not already exist" (create-if-absent).
type GCSPrecondition struct {
	IfGenerationMatch        *int64
	IfGenerationNotMatch     *int64
	IfMetagenerationMatch    *int64
	IfMetagenerationNotMatch *int64
}

// GCSCustomerKey is an encryption key as a client sends it: the key and its
// SHA-256, both in base64.
type GCSCustomerKey struct {
	Algorithm string
	Key       string
	SHA256    string
}

// Reasons of the Cloud Storage errors that need their own status or reason on
// the wire.
// https://cloud.google.com/storage/docs/json_api/v1/status-codes
const (
	// GCSReasonNoSuchBucket is a NotFound for a missing bucket on an object
	// read, which the XML API tells apart from a missing object.
	GCSReasonNoSuchBucket = "NoSuchBucket"
	// GCSReasonConditionNotMet is a failed generation, metageneration or etag
	// precondition, or a public grant under public access prevention.
	GCSReasonConditionNotMet = "conditionNotMet"
	// GCSReasonNotEmpty is a delete of a bucket that still holds objects.
	GCSReasonNotEmpty = "notEmpty"
	// GCSReasonForbidden is a change an object retention configuration refuses.
	GCSReasonForbidden = "forbidden"
	// GCSReasonRetentionPolicyNotMet and GCSReasonObjectUnderActiveHold block a
	// delete or overwrite of a retained or held object.
	GCSReasonRetentionPolicyNotMet  = "retentionPolicyNotMet"
	GCSReasonObjectUnderActiveHold  = "objectUnderActiveHold"
	GCSReasonSoftDeletePolicyNotSet = "softDeletePolicyNotSet"
	GCSReasonObjectNotSoftDeleted   = "objectNotSoftDeleted"
	// Reasons of a customer-supplied encryption key that does not fit the object.
	GCSReasonEncryptedWithCustomerKey    = "resourceIsEncryptedWithCustomerEncryptionKey"
	GCSReasonNotEncryptedWithCustomerKey = "resourceNotEncryptedWithCustomerEncryptionKey"
	GCSReasonCustomerKeyIncorrect        = "customerEncryptionKeyIsIncorrect"
	// Reasons of a malformed customer-supplied encryption key.
	GCSReasonKeyAlgorithmInvalid = "customerEncryptionAlgorithmIsInvalid"
	GCSReasonKeyFormatInvalid    = "customerEncryptionKeyFormatIsInvalid"
	GCSReasonKeySHA256Invalid    = "customerEncryptionKeySha256IsInvalid"
)

// GCSObjectUpdate carries the mutable properties an Objects: patch/update sets.
// A nil pointer field leaves that property unchanged; a nil Metadata map leaves
// custom metadata unchanged, while a non-nil map is merged (a nil value deletes
// that key).
type GCSObjectUpdate struct {
	ContentType        *string
	CacheControl       *string
	ContentEncoding    *string
	ContentDisposition *string
	ContentLanguage    *string
	Metadata           map[string]*string
	// TemporaryHold / EventBasedHold set or clear the object's WORM holds
	// (Objects: patch). A nil pointer leaves the hold unchanged. Releasing an
	// eventBasedHold (true→false) resets the object's retention clock.
	TemporaryHold  *bool
	EventBasedHold *bool
	// Replace selects Objects: update (PUT) semantics: every mutable property the
	// request omits is cleared instead of left unchanged, and Metadata replaces
	// the stored map. ContentType is kept when omitted.
	Replace bool
	// Retention sets the object's retention configuration; RemoveRetention
	// clears it. OverrideUnlockedRetention allows shortening or removing an
	// Unlocked configuration.
	Retention                 *GCSObjectRetention
	RemoveRetention           bool
	OverrideUnlockedRetention bool
}

// GCSObjectAttrs carries the object system properties settable at INSERT time
// (Objects: insert), so they persist on the first write rather than only via a
// later patch. Empty StorageClass means "use the bucket's default class".
type GCSObjectAttrs struct {
	CacheControl       string
	ContentEncoding    string
	ContentDisposition string
	ContentLanguage    string
	StorageClass       string
	// ExpectedMD5 / ExpectedCRC32C are the base64 digests the client declared
	// for the upload; a mismatch rejects the write.
	ExpectedMD5    string
	ExpectedCRC32C string
	// CustomerKeySHA256 is the base64 SHA-256 of the customer-supplied
	// encryption key protecting the object, empty for Google-managed encryption.
	CustomerKeySHA256 string
	// Retention is the object's own retention configuration.
	Retention *GCSObjectRetention
	// TemporaryHold places a temporary hold on the new object; a nil
	// EventBasedHold takes the bucket's default.
	TemporaryHold  bool
	EventBasedHold *bool
	// PredefinedACL is the objects.insert predefinedAcl query value; ACLJSON is
	// the request body's `acl` array verbatim. Both empty keeps the bucket's
	// default object ACL.
	PredefinedACL string
	ACLJSON       []byte
}

// GCSRetentionPolicy is a bucket retention policy (WORM). RetentionPeriod is in
// seconds; objects cannot be deleted or overwritten until they are older than
// it. EffectiveTime is when the policy took effect; IsLocked reports whether it
// has been made permanent (it can then only be increased, never shortened or
// removed).
type GCSRetentionPolicy struct {
	RetentionPeriod int64
	EffectiveTime   string
	IsLocked        bool
}

// GCSComposeSource names one source component of an Objects: compose request.
// Generation is nil to use the source's live generation, or a specific
// archived/live generation to pin.
type GCSComposeSource struct {
	Key        string
	Generation *int64
	// IfGenerationMatch requires the source to be at this generation
	// (objectPreconditions.ifGenerationMatch).
	IfGenerationMatch *int64
}

// GCSBucketMeta are the GCS-specific bucket attributes the shared BucketInfo
// doesn't carry: multi-region/region location, default storage class, and the
// metageneration/updated pair that back etag/ifMetagenerationMatch concurrency.
type GCSBucketMeta struct {
	Location       string
	StorageClass   string
	Metageneration int64
	Updated        string
	// Versioning is the bucket's current versioning-enabled state, and
	// VersioningSet reports whether versioning has ever been explicitly
	// configured. Real GCS omits the versioning field on a bucket that has never
	// had it set but returns {enabled:false} once it has been disabled, so the
	// wire layer needs the two apart to avoid a perpetual Terraform diff on a
	// `versioning { enabled = false }` block.
	Versioning    bool
	VersioningSet bool
	// ProjectNumber is the number of the project that owns the bucket.
	ProjectNumber string
}

// GCSExtensions is an OPTIONAL GCS-specific capability, discovered by type
// assertion (like VersionedBucket). It persists GCS bucket/object behaviors the
// shared Bucket interface can't express: preconditioned writes with generation
// minting, object metadata patch, server-side compose, versioned (all-
// generation) listing, and bucket location/storageClass/IAM + metageneration.
// S3/Azure don't implement it and keep their own semantics.
type GCSExtensions interface {
	// PutObjectGCS writes an object honoring pre (a failed condition returns a
	// GCSReasonConditionNotMet) and returns the stored object's info with the newly
	// minted generation. A non-nil attrs persists the insert-time system
	// properties.
	PutObjectGCS(
		ctx context.Context, bucket, key string, data []byte, contentType string,
		metadata map[string]string, attrs *GCSObjectAttrs, pre GCSPrecondition,
	) (*ObjectInfo, error)
	// GetObjectGCS returns an object's bytes+info, selecting a specific
	// generation when generation is non-nil (else the live object).
	GetObjectGCS(ctx context.Context, bucket, key string, generation *int64) (*Object, error)
	// HeadMediaGCS selects the generation for a direct media HEAD request.
	HeadMediaGCS(ctx context.Context, bucket, key string, generation *int64) (*ObjectInfo, error)
	// HeadObjectGCS returns an object's info, selecting a specific generation
	// when generation is non-nil (else the live object).
	HeadObjectGCS(ctx context.Context, bucket, key string, generation *int64) (*ObjectInfo, error)
	// DeleteObjectGCS deletes an object honoring pre and optional generation
	// addressing. On a versioning-enabled bucket a live delete (nil generation)
	// archives the current generation as noncurrent instead of removing it; a
	// generation-addressed delete is always permanent.
	DeleteObjectGCS(ctx context.Context, bucket, key string, generation *int64, pre GCSPrecondition) error
	// UpdateObjectGCS mutates an existing object's system properties and/or
	// custom metadata without touching its data, bumping metageneration; a failed
	// pre returns a GCSReasonConditionNotMet.
	UpdateObjectGCS(ctx context.Context, bucket, key string, upd GCSObjectUpdate, pre GCSPrecondition) (*ObjectInfo, error)
	// ComposeObjectGCS concatenates the source objects' bytes (in order) into
	// dstKey, minting a new generation for the destination and honoring the
	// destination pre and each source's pinned generation.
	ComposeObjectGCS(
		ctx context.Context, bucket, dstKey string, srcs []GCSComposeSource,
		contentType string, metadata map[string]string, pre GCSPrecondition,
	) (*ObjectInfo, error)
	// ListObjectGenerations returns every generation (current + archived) of the
	// objects matching opts, for a versions=true listing.
	ListObjectGenerations(ctx context.Context, bucket string, opts ListOptions) (*ListResult, error)

	// SetBucketAttrsGCS records the bucket's location and default storage class
	// (empty values leave the current value unchanged).
	SetBucketAttrsGCS(ctx context.Context, bucket, location, storageClass string) error
	// BucketAttrsGCS returns the bucket's GCS-specific attributes, with the
	// defaults of those that were never set.
	BucketAttrsGCS(ctx context.Context, bucket string) (GCSBucketMeta, error)
	// GetBucketGCS returns one bucket, or NotFound.
	GetBucketGCS(ctx context.Context, bucket string) (*BucketInfo, error)
	// CheckBucketConditionGCS fails with GCSReasonConditionNotMet when the
	// metageneration of a bucket is not the one pre asks for.
	CheckBucketConditionGCS(ctx context.Context, bucket string, pre GCSPrecondition) error
	// CustomerKeyHashGCS checks a customer-supplied encryption key and returns
	// its hash, "" when no part of one was given. The key is not stored.
	CustomerKeyHashGCS(key GCSCustomerKey) (string, error)
	// TouchBucket bumps the bucket's metageneration and updated timestamp,
	// called after any bucket configuration change.
	TouchBucket(ctx context.Context, bucket string) error
	// BucketIAMPolicy returns the bucket's IAM policy document verbatim
	// (Buckets: getIamPolicy).
	BucketIAMPolicy(ctx context.Context, bucket string) ([]byte, error)
	// BucketIAMPolicyAtVersionGCS returns the bucket's IAM policy document for a
	// caller that asked for a policy version (optionsRequestedPolicyVersion),
	// nil when it named none, which means version 1. A policy with conditions
	// needs version 3 or greater; a lower one is a *GCSInvalidParameterError.
	BucketIAMPolicyAtVersionGCS(ctx context.Context, bucket string, requested *int64) ([]byte, error)
	// CompareAndSetBucketIAMPolicy atomically applies a setIamPolicy write
	// (Buckets: setIamPolicy). When expectedEtag is non-empty it must match
	// the bucket's current stored policy etag, or the write is rejected with
	// GCSReasonConditionNotMet (412 on the wire); an empty
	// expectedEtag is an unconditional write. The etag check and the write
	// happen under a single lock, so concurrent setIamPolicy calls that all
	// read the same etag can't all "win": the lost update a separate
	// BucketIAMPolicy-then-CompareAndSetBucketIAMPolicy pair would allow.
	// The implementation validates the document, stamps the server-owned
	// fields, mints the etag from the bucket's current state and returns the
	// final stored document. A document without a version is stored as version 1,
	// and one with conditions but a version below 3 is an InvalidArgument error.
	CompareAndSetBucketIAMPolicy(ctx context.Context, bucket, expectedEtag string, policyJSON []byte) ([]byte, error)

	// CreateNotificationConfig registers a Pub/Sub notification config on a
	// bucket (Notifications: insert), returning the stored config with its
	// minted id and etag. GCS emits an event to the config's topic on matching
	// object changes.
	CreateNotificationConfig(ctx context.Context, bucket string, cfg *GCSNotificationConfig) (GCSNotificationConfig, error)
	// GetNotificationConfig returns a bucket's notification config by id
	// (Notifications: get).
	GetNotificationConfig(ctx context.Context, bucket, id string) (GCSNotificationConfig, error)
	// ListNotificationConfigs returns every notification config on a bucket
	// (Notifications: list).
	ListNotificationConfigs(ctx context.Context, bucket string) ([]GCSNotificationConfig, error)
	// DeleteNotificationConfig removes a bucket's notification config by id
	// (Notifications: delete).
	DeleteNotificationConfig(ctx context.Context, bucket, id string) error
}

// GCSPayloadFormatJSON is the payload format that sends the object resource as the
// message data. The other one, NONE, sends attributes only.
const GCSPayloadFormatJSON = "JSON_API_V1"

// GCSNotificationConfig is one bucket Pub/Sub notification configuration: which
// Pub/Sub topic receives events, which object-change event types fire, and the
// payload format + custom attributes attached to each message.
type GCSNotificationConfig struct {
	// ID is the server-minted numeric notification id (also the etag).
	ID string
	// Topic is the destination in the //pubsub.googleapis.com/projects/{p}/
	// topics/{t} form the storage SDK sends and reads back.
	Topic string
	// PayloadFormat is JSON_API_V1 (object resource JSON as data) or NONE.
	PayloadFormat string
	// EventTypes filters which changes fire; empty means all event types.
	EventTypes []string
	// CustomAttributes are added verbatim to every published message.
	CustomAttributes map[string]string
	// ObjectNamePrefix fires only for objects whose name has this prefix.
	ObjectNamePrefix string
	// Etag mirrors the id, as real GCS returns.
	Etag string
}

// GCSObjectRetention is an object retention configuration. Mode is "Unlocked"
// or "Locked"; RetainUntilTime is RFC3339.
type GCSObjectRetention struct {
	Mode            string
	RetainUntilTime string
}

const (
	GCSReasonBadKMSKey        = "cloudKmsBadKey"
	GCSReasonInvalidParameter = "invalidParameter"
)

// GCSBadKMSKeyError reports a default Cloud KMS key name that is not a key
// resource name.
type GCSBadKMSKeyError struct {
	Name string
}

func (e *GCSBadKMSKeyError) Error() string {
	return "Bad Cloud KMS key: '" + e.Name + "'. encryption.defaultKmsKeyName must have the form " +
		"projects/PROJECT/locations/LOCATION/keyRings/KEY_RING/cryptoKeys/KEY."
}

// Unwrap returns the canonical error for the failure.
func (e *GCSBadKMSKeyError) Unwrap() error {
	return cerrors.NewReason(cerrors.InvalidArgument, GCSReasonBadKMSKey, e.Error())
}

// GCSRequestedPolicyVersionParam is the parameter that names the highest IAM
// policy version a getIamPolicy caller understands.
const GCSRequestedPolicyVersionParam = "optionsRequestedPolicyVersion"

// GCSInvalidParameterError reports a Cloud Storage request parameter whose
// value the service rejects.
type GCSInvalidParameterError struct {
	Name   string
	Reason string
	// Message is the whole error text when set, for a value that is valid by
	// itself but not for the resource it is used on.
	Message string
}

func (e *GCSInvalidParameterError) Error() string {
	if e.Message != "" {
		return e.Message
	}

	return "Invalid value for query parameter " + e.Name + ": " + e.Reason
}

// Unwrap returns the canonical error for the failure.
func (e *GCSInvalidParameterError) Unwrap() error {
	return cerrors.NewReason(cerrors.InvalidArgument, GCSReasonInvalidParameter, e.Error())
}

// GCSRewriteRequest describes an Objects: rewrite (or legacy copy).
type GCSRewriteRequest struct {
	SrcBucket, SrcKey string
	DstBucket, DstKey string
	// SourceGeneration selects a source revision; nil is the live object.
	SourceGeneration *int64
	SourcePre        GCSPrecondition
	DestinationPre   GCSPrecondition
	// Override replaces the source's editable metadata when non-nil.
	Override    *GCSObjectAttrs
	ContentType string
	Metadata    map[string]string
	// Holds, Retention and ACLJSON are never copied from the source; they apply
	// only when the request body carries them.
	TemporaryHold  bool
	EventBasedHold *bool
	Retention      *GCSObjectRetention
	ACLJSON        []byte
	// StorageClass sets the destination class; empty keeps the source's.
	StorageClass string
	// SourceKeySHA256 / DestinationKeySHA256 are customer-supplied key hashes.
	SourceKeySHA256      string
	DestinationKeySHA256 string
	// MaxBytesPerCall caps the bytes rewritten per call across locations or
	// storage classes (0 = unlimited); Offset is the bytes already rewritten.
	MaxBytesPerCall int64
	Offset          int64
}

// GCSRewriteResult is the outcome of one rewrite call. Object is nil until Done.
type GCSRewriteResult struct {
	Done             bool
	BytesRewritten   int64
	ObjectSize       int64
	SourceGeneration int64
	Object           *ObjectInfo
}
