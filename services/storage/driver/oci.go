package driver

import (
	"context"
	"time"
)

// Reasons of an Object Storage error the portable error codes cannot tell apart,
// read with cerrors.ReasonOf.
const (
	OCIReasonBucketExists   = "BucketExists"
	OCIReasonBucketInUse    = "BucketInUse"
	OCIReasonBucketMissing  = "BucketMissing"
	OCIReasonObjectMissing  = "ObjectMissing"
	OCIReasonETagMismatch   = "ETagMismatch"
	OCIReasonAlreadyPresent = "AlreadyPresent"
)

// OCINamespaceMetadata is the tenancy namespace's Object Storage metadata: the
// compartments the S3 and Swift compatibility endpoints create buckets in.
type OCINamespaceMetadata struct {
	Namespace                 string
	DefaultS3CompartmentID    string
	DefaultSwiftCompartmentID string
}

// OCIBucketSpec is a bucket to create. Only Name is required; the compartment
// falls back to the provider's default.
type OCIBucketSpec struct {
	Name                string
	CompartmentID       string
	PublicAccessType    string
	StorageTier         string
	Versioning          string
	KMSKeyID            string
	AutoTiering         string
	ObjectEventsEnabled bool
	Metadata            map[string]string
	FreeformTags        map[string]string
	DefinedTags         map[string]map[string]string
}

// OCIBucketUpdate is a partial bucket update. A nil pointer leaves the field
// alone; OCI's UpdateBucket replaces only what the caller sends.
type OCIBucketUpdate struct {
	// Namespace is the namespace to move the bucket to. The emulator refuses any
	// but the tenancy's own.
	Namespace           string
	Name                *string
	IfMatch             string
	CompartmentID       *string
	PublicAccessType    *string
	Versioning          *string
	KMSKeyID            *string
	AutoTiering         *string
	ObjectEventsEnabled *bool
	Metadata            map[string]string
	FreeformTags        map[string]string
	DefinedTags         map[string]map[string]string
}

// OCIBucket is a bucket as OCI reports it.
type OCIBucket struct {
	ID                  string
	Name                string
	Namespace           string
	CompartmentID       string
	CreatedBy           string
	TimeCreated         string
	ETag                string
	PublicAccessType    string
	StorageTier         string
	Versioning          string
	KMSKeyID            string
	AutoTiering         string
	ObjectEventsEnabled bool
	ReplicationEnabled  bool
	IsReadOnly          bool
	Metadata            map[string]string
	FreeformTags        map[string]string
	DefinedTags         map[string]map[string]string
	ApproximateCount    int64
	ApproximateSize     int64
}

// OCIObjectDetails is an object as OCI reports it in list and rename responses.
type OCIObjectDetails struct {
	Name         string
	Size         int64
	MD5          string
	MultipartMD5 string
	ETag         string
	ContentType  string
	TimeCreated  string
	TimeModified string
	StorageTier  string
	Metadata     map[string]string
	VersionID    string
	DeleteMarker bool
}

// OCIPutOptions carries the OCI-only fields that ride on a PutObject: the
// storage tier the object lands in and its opc-meta- user metadata.
type OCIPutOptions struct {
	ContentType string
	StorageTier string
	Metadata    map[string]string
	IfMatch     string
	IfNoneMatch string
	// ContentMD5 is the base64 MD5 the caller computed. It is checked when set.
	ContentMD5 string
}

// OCIPartSpec names the part of a multipart upload that UploadOCIPart stores.
type OCIPartSpec struct {
	UploadID   string
	PartNumber int
	// ContentMD5 is the base64 MD5 the caller computed. It is checked when set.
	ContentMD5 string
}

// OCIPartUploader stores the parts of a multipart upload as UploadPart of the
// OCI API does.
type OCIPartUploader interface {
	UploadOCIPart(ctx context.Context, bucket, object string, spec OCIPartSpec, data []byte) (*UploadPart, error)
	// CommitOCIUpload is CompleteMultipartUpload for a caller that has to send the
	// etag of every part.
	CommitOCIUpload(ctx context.Context, bucket, object, uploadID string, parts []UploadPart) error
}

// OCINamespaceChecker knows the Object Storage namespace of the tenancy.
type OCINamespaceChecker interface {
	// CheckNamespace answers a NotFound error for any other namespace.
	CheckNamespace(ctx context.Context, namespace string) error
}

// OCICopySpec is OCI's CopyObjectDetails within one namespace and region. Nil
// Metadata keeps the source's user metadata; an empty StorageTier keeps its
// tier.
type OCICopySpec struct {
	SourceBucket    string
	SourceObject    string
	SourceVersionID string
	SourceIfMatch   string
	// DestinationNamespace may be empty; DestinationRegion is required. The
	// emulator refuses any but its own.
	DestinationNamespace string
	DestinationRegion    string
	DestinationBucket    string
	DestinationObject    string
	DestinationIfMatch   string
	// DestinationIfNoneMatch accepts only "*", as OCI's does.
	DestinationIfNoneMatch string
	Metadata               map[string]string
	StorageTier            string
}

// OCIMultipartUploadSpec is a multipart upload to create, with the OCI-only
// fields the portable CreateMultipartUpload has no room for.
type OCIMultipartUploadSpec struct {
	Object      string
	ContentType string
	StorageTier string
	Metadata    map[string]string
}

// OCILifecycleRule is one OCI object lifecycle rule, kept exactly as the caller
// sent it so a policy reads back as it was written.
type OCILifecycleRule struct {
	Name              string
	Action            string
	TimeAmount        int64
	TimeUnit          string
	Target            string
	IsEnabled         bool
	InclusionPrefixes []string
	InclusionPatterns []string
	ExclusionPatterns []string
}

// OCILifecyclePolicy is a bucket's object lifecycle policy.
type OCILifecyclePolicy struct {
	Rules       []OCILifecycleRule
	TimeCreated string
}

// OCIRetentionDuration is how long a rule retains an object after its last
// modification.
type OCIRetentionDuration struct {
	TimeAmount int64
	TimeUnit   string
}

// OCIRetentionRule is a bucket retention rule. A rule with no duration is an
// indefinite hold on the whole bucket; a locked rule cannot be shortened or
// deleted, which is what makes OCI retention a compliance control.
type OCIRetentionRule struct {
	ID             string
	DisplayName    string
	Duration       *OCIRetentionDuration
	TimeRuleLocked string
	TimeCreated    string
	TimeModified   string
	ETag           string
}

// OCIRetentionRuleSpec is a rule to create or update.
type OCIRetentionRuleSpec struct {
	DisplayName    string
	Duration       *OCIRetentionDuration
	TimeRuleLocked *time.Time
}

// OCIPreauthenticatedRequest is OCI's presigned-URL equivalent: a first-class
// resource with its own OCID and lifetime, listable and revocable, rather than
// a signature baked into a URL.
type OCIPreauthenticatedRequest struct {
	ID                  string
	Name                string
	Bucket              string
	ObjectName          string
	AccessType          string
	BucketListingAction string
	TimeCreated         string
	TimeExpires         string
	// AccessURI is the path the request is redeemed at. Real OCI returns it
	// only from CreatePreauthenticatedRequest, never from a later Get.
	AccessURI string
}

// OCIPARSpec is a pre-authenticated request to create.
type OCIPARSpec struct {
	Name                string
	ObjectName          string
	AccessType          string
	BucketListingAction string
	TimeExpires         time.Time
}
