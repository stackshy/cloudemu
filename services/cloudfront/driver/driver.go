// Package driver defines the interface and types for the Amazon CloudFront
// distribution control plane.
//
// CloudFront is an AWS-only REST/XML service (API version 2020-05-31). The
// emulator models the distribution control plane: create/get/update/delete/list
// of distributions, their ETag-based optimistic concurrency, synchronous
// Deployed status, tags, and a synchronous invalidation surface. It does NOT
// emulate any edge/CDN data plane.
//
// A distribution's DistributionConfig is a large, open-ended XML sub-tree that
// must round-trip byte-for-byte (Terraform diffs it deeply on every plan, so a
// single dropped field is perpetual drift). Rather than model every nested
// field as a Go type, the config is carried verbatim as ConfigXML: the inner
// XML of the <DistributionConfig> element, exactly as GuardDuty carries
// open-ended feature blocks as raw JSON. The handful of scalars the emulator
// must interpret (CallerReference for dedup, Enabled for the delete-guard,
// Comment) are lifted out alongside it.
package driver

import (
	"context"
	"errors"
	"time"
)

// Status values a distribution reports. The emulator has no asynchronous
// propagation, so a distribution is Deployed the moment it is created or
// updated. This is deliberate: aws_cloudfront_distribution blocks on a
// Status=Deployed waiter, and a distribution stuck InProgress would hang the
// apply forever.
const (
	StatusDeployed   = "Deployed"
	StatusInProgress = "InProgress"
)

// InvalidationStatus values. Invalidations complete synchronously.
const (
	InvalidationCompleted  = "Completed"
	InvalidationInProgress = "InProgress"
)

// Sentinel errors mapped by the wire handler to CloudFront's XML error codes
// and HTTP statuses. They are distinct because CloudFront distinguishes an
// If-Match ETag mismatch (PreconditionFailed, HTTP 412) from a delete of an
// enabled distribution (DistributionNotDisabled, HTTP 409) from a
// missing/blank If-Match header (InvalidIfMatchVersion, HTTP 400): outcomes a
// single canonical error code cannot separate.
var (
	// ErrNoSuchDistribution means the distribution id does not exist (HTTP 404).
	ErrNoSuchDistribution = errors.New("the specified distribution does not exist")
	// ErrDistributionAlreadyExists means the CallerReference was already used by an
	// existing distribution (HTTP 409).
	ErrDistributionAlreadyExists = errors.New("the caller reference is associated with a distribution that already exists")
	// ErrInvalidIfMatchVersion means the If-Match header is missing or blank (HTTP 400).
	ErrInvalidIfMatchVersion = errors.New("the If-Match version is missing or not valid")
	// ErrPreconditionFailed means the If-Match ETag does not match the current one (HTTP 412).
	ErrPreconditionFailed = errors.New("the precondition in one or more of the request-header fields evaluated to false")
	// ErrDistributionNotDisabled means the distribution must be disabled (Enabled=false)
	// before it can be deleted (HTTP 409).
	ErrDistributionNotDisabled = errors.New("the distribution you are trying to delete has not been disabled")
	// ErrNoSuchInvalidation means the invalidation id does not exist (HTTP 404).
	ErrNoSuchInvalidation = errors.New("the specified invalidation does not exist")
	// ErrCallerReferenceImmutable means an update changed the CallerReference, which
	// is fixed for the life of a distribution (HTTP 400, IllegalUpdate).
	ErrCallerReferenceImmutable = errors.New("the update contains modifications that are not allowed for the given caller reference")
	// ErrNoSuchResource means the ARN passed to a tagging operation (ListTagsForResource/
	// TagResource/UntagResource) does not name an existing resource. Real
	// CloudFront's tagging API is resource-type-agnostic, so it answers
	// NoSuchResource rather than the distribution-specific NoSuchDistribution
	// (HTTP 404).
	ErrNoSuchResource = errors.New("the specified resource does not exist")
	// ErrNoSuchOriginAccessControl means the origin access control id does not exist (HTTP 404).
	ErrNoSuchOriginAccessControl = errors.New("the specified origin access control does not exist")
	// ErrOriginAccessControlAlreadyExists means an origin access control with the
	// same name already exists in the account (HTTP 409).
	ErrOriginAccessControlAlreadyExists = errors.New("an origin access control with the same name already exists")
	// ErrOriginAccessControlInUse means a distribution origin still references the
	// origin access control (HTTP 409).
	ErrOriginAccessControlInUse = errors.New("the origin access control is associated with one or more distributions")
	// ErrInvalidOriginAccessControl means a distribution origin names an origin
	// access control that does not exist (HTTP 400).
	ErrInvalidOriginAccessControl = errors.New("the origin access control is not valid")
	// ErrNoSuchCachePolicy means the cache policy id does not exist (HTTP 404).
	ErrNoSuchCachePolicy = errors.New("the specified cache policy does not exist")
	// ErrCachePolicyAlreadyExists means a cache policy with the same name exists (HTTP 409).
	ErrCachePolicyAlreadyExists = errors.New("a cache policy with the same name already exists")
	// ErrCachePolicyInUse means a distribution cache behavior still references the
	// cache policy (HTTP 409).
	ErrCachePolicyInUse = errors.New("the cache policy is attached to one or more cache behaviors")
	// ErrNoSuchOriginRequestPolicy means the origin request policy id does not exist (HTTP 404).
	ErrNoSuchOriginRequestPolicy = errors.New("the specified origin request policy does not exist")
	// ErrOriginRequestPolicyAlreadyExists means an origin request policy with the
	// same name exists (HTTP 409).
	ErrOriginRequestPolicyAlreadyExists = errors.New("an origin request policy with the same name already exists")
	// ErrOriginRequestPolicyInUse means a distribution cache behavior still
	// references the origin request policy (HTTP 409).
	ErrOriginRequestPolicyInUse = errors.New("the origin request policy is attached to one or more cache behaviors")
	// ErrNoSuchResponseHeadersPolicy means the response headers policy id does not exist (HTTP 404).
	ErrNoSuchResponseHeadersPolicy = errors.New("the specified response headers policy does not exist")
	// ErrResponseHeadersPolicyAlreadyExists means a response headers policy with the
	// same name exists (HTTP 409).
	ErrResponseHeadersPolicyAlreadyExists = errors.New("a response headers policy with the same name already exists")
	// ErrResponseHeadersPolicyInUse means a distribution cache behavior still
	// references the response headers policy (HTTP 409).
	ErrResponseHeadersPolicyInUse = errors.New("the response headers policy is attached to one or more cache behaviors")
	// ErrIllegalUpdate means the update is not allowed, such as changing an AWS
	// managed policy (HTTP 400).
	ErrIllegalUpdate = errors.New("the update contains modifications that are not allowed")
	// ErrIllegalDelete means the entity cannot be deleted, such as an AWS managed
	// policy (HTTP 400).
	ErrIllegalDelete = errors.New("deletion is not allowed for this entity")
	// ErrInconsistentQuantities means a Quantity does not match the size of its
	// Items (HTTP 400).
	ErrInconsistentQuantities = errors.New("the value of Quantity and the size of Items do not match")
	// ErrInvalidArgument means a request field is missing or holds an unsupported
	// value (HTTP 400). It is wrapped with the offending field.
	ErrInvalidArgument = errors.New("invalid argument")
	// ErrMalformedXML means a config is not the XML the operation expects.
	ErrMalformedXML = errors.New("the XML you provided was not well-formed")
)

// Allowed OriginAccessControlConfig values.
const (
	SigningProtocolSigV4  = "sigv4"
	SigningProtocolSigV4A = "sigv4a"

	SigningBehaviorNever      = "never"
	SigningBehaviorAlways     = "always"
	SigningBehaviorNoOverride = "no-override"
	SigningBehaviorAlwaysAmz  = "always-amz-auth"

	OriginTypeS3           = "s3"
	OriginTypeMediaStore   = "mediastore"
	OriginTypeLambda       = "lambda"
	OriginTypeMediaPackage = "mediapackagev2"
)

// Distribution is a CloudFront distribution: its server-assigned identity and
// status plus the verbatim DistributionConfig it was created/updated with.
type Distribution struct {
	// ID is the 14-character distribution id ("E" + 13 uppercase alphanumerics).
	ID string
	// ARN is arn:aws:cloudfront::<account>:distribution/<ID> (region-less).
	ARN string
	// Status is StatusDeployed once created (the emulator never leaves InProgress).
	Status string
	// DomainName is the distribution's <random>.cloudfront.net hostname.
	DomainName string
	// ETag is the opaque optimistic-concurrency token, rotated on every update.
	ETag string
	// LastModifiedTime is when the config was last created or updated.
	LastModifiedTime time.Time
	// CallerReference is the caller's idempotency token, lifted from the config;
	// it dedups creates and is immutable across updates.
	CallerReference string
	// Enabled is lifted from the config; a distribution must be disabled before
	// it can be deleted.
	Enabled bool
	// Comment is lifted from the config (used only for summaries).
	Comment string
	// ConfigXML is the verbatim inner XML of the <DistributionConfig> element,
	// stored exactly as received so a read round-trips every field byte-for-byte.
	ConfigXML []byte
	// Tags are the distribution's resource tags.
	Tags map[string]string
	// seq orders ListDistributions deterministically by creation.
	Seq int64
}

// CreateDistributionInput carries a new distribution's config and tags.
type CreateDistributionInput struct {
	CallerReference string
	Enabled         bool
	Comment         string
	ConfigXML       []byte
	Tags            map[string]string
}

// UpdateDistributionInput carries a replacement config guarded by an ETag.
type UpdateDistributionInput struct {
	ID              string
	IfMatch         string
	CallerReference string
	Enabled         bool
	Comment         string
	ConfigXML       []byte
}

// OriginAccessControlConfig is the caller-supplied part of an origin access control.
type OriginAccessControlConfig struct {
	Name            string
	Description     string
	SigningProtocol string
	SigningBehavior string
	OriginType      string
}

// OriginAccessControl is a stored origin access control. Its ID has the same
// 14-character shape as a distribution id.
type OriginAccessControl struct {
	ID     string
	ARN    string
	ETag   string
	Config OriginAccessControlConfig
	// Seq orders ListOriginAccessControls by creation.
	Seq int64
}

// Policy kinds. Cache, origin request and response headers policies share one
// stored shape and one set of rules, differing only in their config XML.
const (
	PolicyKindCache           = "cache"
	PolicyKindOriginRequest   = "origin-request"
	PolicyKindResponseHeaders = "response-headers"
)

// Policy list type filters.
const (
	PolicyTypeManaged = "managed"
	PolicyTypeCustom  = "custom"
)

// PolicyInput is the caller-supplied part of a policy. ConfigXML is the inner
// XML of the policy's config element (CachePolicyConfig, OriginRequestPolicyConfig
// or ResponseHeadersPolicyConfig), already validated and normalized.
type PolicyInput struct {
	Name      string
	Comment   string
	ConfigXML []byte
}

// Policy is a cache, origin request or response headers policy, custom or AWS
// managed. Managed policies are read-only and exist in every account.
type Policy struct {
	Kind             string
	ID               string
	ETag             string
	Name             string
	Comment          string
	ConfigXML        []byte
	LastModifiedTime time.Time
	// Managed is true for the policies AWS provides.
	Managed bool
	// Seq orders custom policies by creation.
	Seq int64
}

// Invalidation is a synchronous cache-invalidation request against a distribution.
type Invalidation struct {
	ID              string
	Status          string
	CreateTime      time.Time
	CallerReference string
	Paths           []string
}

// CreateInvalidationInput carries the invalidation batch.
type CreateInvalidationInput struct {
	CallerReference string
	Paths           []string
}

// CloudFront is the interface a CloudFront backend implements. It carries the
// distribution control plane, a synchronous invalidation surface, and the
// resource-tagging operations Terraform reads on every refresh.
//
//cloudemu:primary
type CloudFront interface {
	// Distributions.
	CreateDistribution(ctx context.Context, in *CreateDistributionInput) (*Distribution, error)
	GetDistribution(ctx context.Context, id string) (*Distribution, error)
	UpdateDistribution(ctx context.Context, in *UpdateDistributionInput) (*Distribution, error)
	DeleteDistribution(ctx context.Context, id, ifMatch string) error
	ListDistributions(ctx context.Context) ([]Distribution, error)

	// Origin access controls. Update and delete are guarded by an If-Match ETag;
	// delete is refused while a distribution origin references the control.
	CreateOriginAccessControl(ctx context.Context, cfg *OriginAccessControlConfig) (*OriginAccessControl, error)
	GetOriginAccessControl(ctx context.Context, id string) (*OriginAccessControl, error)
	UpdateOriginAccessControl(ctx context.Context, id, ifMatch string, cfg *OriginAccessControlConfig) (*OriginAccessControl, error)
	DeleteOriginAccessControl(ctx context.Context, id, ifMatch string) error
	// ListOriginAccessControls returns up to maxItems controls after the one
	// whose id is marker, and the marker of the next page ("" on the last).
	ListOriginAccessControls(ctx context.Context, marker string, maxItems int) ([]OriginAccessControl, string, error)

	// Cache, origin request and response headers policies. Update and delete are
	// guarded by an If-Match ETag and refused for managed policies; delete is also
	// refused while a distribution cache behavior references the policy. The
	// List calls take a type filter ("managed", "custom" or "") and return up to
	// maxItems policies after the one whose id is marker, with the next marker
	// ("" on the last page). AWS managed policies come first.
	CreateCachePolicy(ctx context.Context, in *PolicyInput) (*Policy, error)
	GetCachePolicy(ctx context.Context, id string) (*Policy, error)
	UpdateCachePolicy(ctx context.Context, id, ifMatch string, in *PolicyInput) (*Policy, error)
	DeleteCachePolicy(ctx context.Context, id, ifMatch string) error
	ListCachePolicies(ctx context.Context, policyType, marker string, maxItems int) ([]Policy, string, error)

	CreateOriginRequestPolicy(ctx context.Context, in *PolicyInput) (*Policy, error)
	GetOriginRequestPolicy(ctx context.Context, id string) (*Policy, error)
	UpdateOriginRequestPolicy(ctx context.Context, id, ifMatch string, in *PolicyInput) (*Policy, error)
	DeleteOriginRequestPolicy(ctx context.Context, id, ifMatch string) error
	ListOriginRequestPolicies(ctx context.Context, policyType, marker string, maxItems int) ([]Policy, string, error)

	CreateResponseHeadersPolicy(ctx context.Context, in *PolicyInput) (*Policy, error)
	GetResponseHeadersPolicy(ctx context.Context, id string) (*Policy, error)
	UpdateResponseHeadersPolicy(ctx context.Context, id, ifMatch string, in *PolicyInput) (*Policy, error)
	DeleteResponseHeadersPolicy(ctx context.Context, id, ifMatch string) error
	ListResponseHeadersPolicies(ctx context.Context, policyType, marker string, maxItems int) ([]Policy, string, error)

	// Invalidations (synchronous: every invalidation is Completed immediately).
	CreateInvalidation(ctx context.Context, distributionID string, in *CreateInvalidationInput) (*Invalidation, error)
	GetInvalidation(ctx context.Context, distributionID, invalidationID string) (*Invalidation, error)
	ListInvalidations(ctx context.Context, distributionID string) ([]Invalidation, error)

	// Tags (ARN-keyed).
	CreateEntity(ctx context.Context, kind string, in *EntityInput) (*Entity, error)
	GetEntity(ctx context.Context, kind, id string) (*Entity, error)
	UpdateEntity(ctx context.Context, kind, id, ifMatch string, in *EntityInput) (*Entity, error)
	DeleteEntity(ctx context.Context, kind, id, ifMatch string) error
	ListEntities(ctx context.Context, kind, marker string, maxItems int) ([]Entity, string, error)

	CreateFunction(ctx context.Context, in *FunctionInput) (*Function, error)
	DescribeFunction(ctx context.Context, name, stage string) (*Function, error)
	UpdateFunction(ctx context.Context, name, ifMatch string, in *FunctionInput) (*Function, error)
	DeleteFunction(ctx context.Context, name, ifMatch string) error
	ListFunctions(ctx context.Context, stage, marker string, maxItems int) ([]Function, string, error)
	PublishFunction(ctx context.Context, name, ifMatch string) (*Function, error)
	TestFunction(ctx context.Context, name, ifMatch, stage string, event []byte) error

	// ListDistributionIDsByRef returns the ids of the distributions whose
	// config references the given policy or key group, in creation order.
	ListDistributionIDsByRef(ctx context.Context, refKind, refID string) ([]string, error)

	ListTagsForResource(ctx context.Context, arn string) (map[string]string, error)
	TagResource(ctx context.Context, arn string, tags map[string]string) error
	UntagResource(ctx context.Context, arn string, keys []string) error
}
