// Package driver defines the interface for container registry service implementations.
package driver

import (
	"context"
)

// Repository represents a container repository.
type Repository struct {
	Name      string
	URI       string
	CreatedAt string
	// UpdatedAt is the last-modified timestamp. Providers that support in-place
	// updates (GCP Artifact Registry patch) advance it; others leave it equal to
	// CreatedAt.
	UpdatedAt  string
	Tags       map[string]string
	ImageCount int
	// Format and Mode are the format and mode of a GCP Artifact Registry
	// repository, with their defaults; empty on other clouds.
	Format string
	Mode   string
	// Arn is the provider-native resource identifier (AWS ECR ARN). Optional
	// for providers that do not model ARNs.
	Arn string
	// RegistryID is the owning registry/account identifier (AWS ECR registryId).
	RegistryID string
	// ImageTagMutability is "MUTABLE" or "IMMUTABLE" (AWS ECR).
	ImageTagMutability string
	// ScanOnPush reflects the repository's scan-on-push configuration.
	ScanOnPush bool
	// EncryptionType is the at-rest encryption mode (AWS ECR): "AES256" (the
	// default) or "KMS". Real ECR always reports an encryptionConfiguration on
	// every repository, so the AWS provider populates this for every repository.
	EncryptionType string
	// KmsKey is the KMS key ARN backing a KMS-encrypted repository (AWS ECR);
	// empty for AES256 repositories.
	KmsKey string
}

// ImmutableTagsReservedTag is the reserved Repository.Tags key GCP Artifact
// Registry uses to persist dockerConfig.immutableTags: the shared Repository
// struct has no dedicated field for it (ImageTagMutability above is AWS ECR's
// own, differently-shaped mechanism), so the GCP provider folds the flag into
// Tags under this key and reads it back to enforce immutableTags on
// packages.tags write operations. AWS ECR / Azure ACR do not use this key.
const ImmutableTagsReservedTag = "cloudemu:gcpArImmutableTags"

// ImmutableTagsReservedValue is the Tags value that marks
// ImmutableTagsReservedTag as enabled.
const ImmutableTagsReservedValue = "true"

// RepositoryConfig describes a repository to create.
type RepositoryConfig struct {
	Name               string
	Tags               map[string]string
	ImageScanOnPush    bool
	ImageTagMutability string // "MUTABLE" or "IMMUTABLE"
	// Encryption is the optional at-rest encryption configuration (AWS ECR). Nil
	// means the provider's default (ECR: AES256). Ignored by providers that do
	// not model encryption configuration.
	Encryption *EncryptionConfig
}

// EncryptionConfig is a repository's at-rest encryption configuration (AWS ECR).
type EncryptionConfig struct {
	// Type is the encryption mode: "AES256" (the default when empty), "KMS", or
	// "KMS_DSSE".
	Type string
	// KmsKey is the optional KMS key ARN/id for a KMS-encrypted repository.
	KmsKey string
}

// ImageDetail describes a container image.
type ImageDetail struct {
	RegistryID   string
	Repository   string
	Digest       string
	Tags         []string
	SizeBytes    int64
	PushedAt     string
	LastPulledAt string
	MediaType    string
	// Manifest is the raw image manifest document, preserved so operations like
	// BatchGetImage can return it verbatim.
	Manifest string
}

// ImageManifest represents an image manifest for pushing.
type ImageManifest struct {
	Repository string
	Tag        string
	Digest     string
	MediaType  string
	SizeBytes  int64
	Layers     []LayerInfo
	// Manifest is the raw manifest document as submitted (AWS ECR PutImage
	// imageManifest). Preserved so it can be returned by BatchGetImage.
	Manifest string
	// RegistryPush is true for a manifest pushed over the registry v2 protocol of
	// AWS ECR. PutImage then reads the layers and the size from Manifest, takes
	// MediaType as the Content-Type the client sent, and refuses a manifest that
	// is malformed or names content the repository doesn't hold.
	RegistryPush bool
}

// LayerInfo describes a layer in an image.
type LayerInfo struct {
	Digest    string
	SizeBytes int64
	MediaType string
}

// LifecycleRule defines image lifecycle policies.
type LifecycleRule struct {
	Priority    int
	Description string
	TagStatus   string // "tagged", "untagged", "any"
	TagPattern  string // glob pattern for tag matching (single-pattern providers: Azure ACR, GCP Artifact Registry)
	// TagPatternList and TagPrefixList are AWS ECR's multi-entry tag selection
	// criteria (selection.tagPatternList / selection.tagPrefixList). ECR
	// matches an image if ANY of its tags satisfies ANY entry in either list.
	// They are additive to TagPattern (which single-pattern providers keep
	// using unchanged) so an ECR rule with more than one prefix/pattern is not
	// silently collapsed to its first entry during evaluation.
	TagPatternList []string // glob patterns; a tag matches if it matches any pattern
	TagPrefixList  []string // literal prefixes; a tag matches if it starts with any prefix
	CountType      string   // "imageCountMoreThan" or "sinceImagePushed"
	CountValue     int      // number of images or days
	Action         string   // "expire"
}

// LifecyclePolicy is a set of lifecycle rules.
type LifecyclePolicy struct {
	Rules []LifecycleRule
	// Document is the original policy document text, preserved verbatim so it can
	// be returned byte-faithfully on read (AWS ECR lifecyclePolicyText round-trips
	// without drift). Optional; providers that model policies purely structurally
	// leave it empty and callers fall back to serializing Rules.
	Document string
}

// LifecyclePreviewResult describes one image a lifecycle policy evaluation
// would expire, with enough detail to render AWS ECR's
// GetLifecyclePolicyPreview response (imageDigest/imageTags/imagePushedAt/
// appliedRulePriority). AWS-specific (Azure ACR and GCP Artifact Registry
// have no lifecycle-preview API), so it is not part of the ContainerRegistry
// interface below; the AWS provider exposes a PreviewLifecyclePolicy method
// that the ECR wire handler reaches via type assertion (see
// providers/aws/ecr and server/aws/ecr).
type LifecyclePreviewResult struct {
	Digest              string
	Tags                []string
	PushedAt            string
	AppliedRulePriority int
}

// ScanResult represents an image vulnerability scan result.
type ScanResult struct {
	Repository    string
	Digest        string
	Status        string         // "COMPLETE", "IN_PROGRESS", "FAILED"
	FindingCounts map[string]int // severity -> count (CRITICAL, HIGH, MEDIUM, LOW, INFORMATIONAL)
	CompletedAt   string
}

// ReplicationConfiguration is an AWS ECR registry-level cross-region/cross-account
// replication configuration. AWS-specific (Azure ACR and GCP Artifact Registry have
// no equivalent registry-level replication API), so it is not part of the
// ContainerRegistry interface below; the AWS provider exposes registry-level
// methods the ECR wire handler reaches via type assertion, the same pattern used for
// LifecyclePreviewResult.
type ReplicationConfiguration struct {
	Rules []ReplicationRule
}

// ReplicationRule is one replication rule: a set of destinations plus optional
// repository filters that scope which repositories the rule replicates.
type ReplicationRule struct {
	Destinations      []ReplicationDestination
	RepositoryFilters []ReplicationFilter
}

// ReplicationDestination is a replication target region/registry.
type ReplicationDestination struct {
	Region     string
	RegistryID string
}

// ReplicationFilter scopes a replication rule to matching repositories.
// FilterType is "PREFIX_MATCH".
type ReplicationFilter struct {
	Filter     string
	FilterType string
}

// PullThroughCacheRule is an AWS ECR registry-level pull-through cache rule,
// mapping a local repository prefix to an upstream registry. AWS-specific.
type PullThroughCacheRule struct {
	ECRRepositoryPrefix string
	UpstreamRegistryURL string
	UpstreamRegistry    string
	CredentialARN       string
	// CustomRoleARN is the optional IAM role ARN Amazon ECR assumes to reach the
	// upstream registry (AWS customRoleArn). Empty when the rule uses the
	// service-linked role.
	CustomRoleARN string
	// UpstreamRepositoryPrefix is the optional upstream namespace the rule
	// matches (AWS upstreamRepositoryPrefix). Empty means the caller omitted it;
	// Amazon ECR then matches as ROOT without echoing ROOT for non-ECR upstreams.
	UpstreamRepositoryPrefix string
	RegistryID               string
	CreatedAt                string
	UpdatedAt                string
}

// RegistryScanningConfiguration is an AWS ECR registry-level scanning
// configuration. ScanType is "BASIC" (the default) or "ENHANCED". AWS-specific.
type RegistryScanningConfiguration struct {
	ScanType string
	Rules    []RegistryScanningRule
}

// RegistryScanningRule is one registry scanning rule: a scan frequency plus the
// repository filters it applies to. ScanFrequency is "SCAN_ON_PUSH",
// "CONTINUOUS_SCAN", or "MANUAL".
type RegistryScanningRule struct {
	ScanFrequency     string
	RepositoryFilters []ScanningRepositoryFilter
}

// ScanningRepositoryFilter scopes a registry scanning rule. FilterType is
// "WILDCARD".
type ScanningRepositoryFilter struct {
	Filter     string
	FilterType string
}

// ContainerRegistry is the interface that container registry providers must implement.
//
//cloudemu:primary
type ContainerRegistry interface {
	// Repository management
	CreateRepository(ctx context.Context, config RepositoryConfig) (*Repository, error)
	DeleteRepository(ctx context.Context, name string, force bool) error
	GetRepository(ctx context.Context, name string) (*Repository, error)
	ListRepositories(ctx context.Context) ([]Repository, error)

	// Image management
	PutImage(ctx context.Context, manifest *ImageManifest) (*ImageDetail, error)
	GetImage(ctx context.Context, repository, reference string) (*ImageDetail, error)
	ListImages(ctx context.Context, repository string) ([]ImageDetail, error)
	DeleteImage(ctx context.Context, repository, reference string) error
	TagImage(ctx context.Context, repository, sourceRef, targetTag string) error

	// Lifecycle policies
	PutLifecyclePolicy(ctx context.Context, repository string, policy LifecyclePolicy) error
	GetLifecyclePolicy(ctx context.Context, repository string) (*LifecyclePolicy, error)
	// DeleteLifecyclePolicy removes the repository's lifecycle policy and returns
	// the policy that was deleted. It is NotFound both when the repository does
	// not exist and when the repository has no policy set; callers distinguish
	// the two by re-checking GetRepository.
	DeleteLifecyclePolicy(ctx context.Context, repository string) (*LifecyclePolicy, error)
	EvaluateLifecyclePolicy(ctx context.Context, repository string) ([]string, error)

	// Image scanning
	StartImageScan(ctx context.Context, repository, reference string) (*ScanResult, error)
	GetImageScanResults(ctx context.Context, repository, reference string) (*ScanResult, error)
}
