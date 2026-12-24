package driver

// This file holds the AWS ECR-only types the ECR provider exposes through
// optional interfaces the wire handler type-asserts for. None of them are part
// of the portable ContainerRegistry interface: Azure ACR and GCP Artifact
// Registry have no equivalent.

// RepositoryCreationTemplate is an ECR repository creation template: the
// settings a repository gets when ECR creates it on push, for a pull-through
// cache or for replication, selected by the longest matching Prefix.
type RepositoryCreationTemplate struct {
	// Prefix is the repository namespace the template covers, or "ROOT" for all
	// repositories no other template matches.
	Prefix      string
	Description string
	// AppliedFor lists the creation paths the template applies to:
	// "REPLICATION", "PULL_THROUGH_CACHE", "CREATE_ON_PUSH".
	AppliedFor []string
	// ImageTagMutability is "MUTABLE", "IMMUTABLE", "IMMUTABLE_WITH_EXCLUSION"
	// or "MUTABLE_WITH_EXCLUSION".
	ImageTagMutability string
	// ImageTagMutabilityExclusionFilters is a list of "filter" and "filterType"
	// pairs (filterType is "WILDCARD").
	ImageTagMutabilityExclusionFilters []TagMutabilityExclusionFilter
	// Encryption is the at-rest encryption configuration; nil means AES256.
	Encryption       *EncryptionConfig
	ResourceTags     map[string]string
	RepositoryPolicy string
	LifecyclePolicy  string
	CustomRoleARN    string
	CreatedAt        string
	UpdatedAt        string
}

// TagMutabilityExclusionFilter is one imageTagMutabilityExclusionFilters entry.
type TagMutabilityExclusionFilter struct {
	Filter     string
	FilterType string
}

// RepositoryCreationTemplateUpdate carries the optional fields of an
// UpdateRepositoryCreationTemplate call. A nil pointer or slice leaves the
// stored value unchanged.
type RepositoryCreationTemplateUpdate struct {
	Description                        *string
	AppliedFor                         []string
	ImageTagMutability                 *string
	ImageTagMutabilityExclusionFilters []TagMutabilityExclusionFilter
	Encryption                         *EncryptionConfig
	ResourceTags                       map[string]string
	RepositoryPolicy                   *string
	LifecyclePolicy                    *string
	CustomRoleARN                      *string
}

// ScanFinding is one basic-scan finding (a CVE) from DescribeImageScanFindings.
type ScanFinding struct {
	Name        string
	Description string
	URI         string
	Severity    string
	Attributes  map[string]string
}

// EnhancedScanFinding is one enhanced-scan (Amazon Inspector) finding.
type EnhancedScanFinding struct {
	AWSAccountID      string
	Description       string
	FindingARN        string
	FirstObservedAt   string
	LastObservedAt    string
	UpdatedAt         string
	Severity          string
	Status            string
	Title             string
	Type              string
	FixAvailable      string
	ExploitAvailable  string
	Score             float64
	VulnerabilityID   string
	VulnerabilityURL  string
	Source            string
	ReferenceURLs     []string
	PackageName       string
	PackageVersion    string
	PackageManager    string
	FixedInVersion    string
	Epoch             int
	Architecture      string
	Remediation       string
	ImageDigest       string
	ImageTags         []string
	ImagePushedAt     string
	RepositoryName    string
	RegistryAccountID string
}

// ImageScanFindings is the DescribeImageScanFindings payload for one image.
type ImageScanFindings struct {
	Status         string
	Description    string
	CompletedAt    string
	SourceUpdated  string
	SeverityCounts map[string]int
	// Findings is set for BASIC scanning, EnhancedFindings for ENHANCED.
	Findings         []ScanFinding
	EnhancedFindings []EnhancedScanFinding
	Digest           string
	Tags             []string
	Enhanced         bool
}

// ImageReplicationStatus is one destination's status in
// DescribeImageReplicationStatus.
type ImageReplicationStatus struct {
	Region      string
	RegistryID  string
	Status      string
	FailureCode string
}

// RepositoryScanningConfiguration is one repository's effective scanning
// configuration (BatchGetRepositoryScanningConfiguration).
type RepositoryScanningConfiguration struct {
	RepositoryARN      string
	RepositoryName     string
	ScanOnPush         bool
	ScanFrequency      string
	AppliedScanFilters []ScanningRepositoryFilter
}

// RepositoryScanningConfigurationFailure reports a repository the batch lookup
// could not resolve.
type RepositoryScanningConfigurationFailure struct {
	RepositoryName string
	FailureCode    string
	FailureReason  string
}

// PullThroughCacheRuleValidation is the ValidatePullThroughCacheRule result.
type PullThroughCacheRuleValidation struct {
	Rule    PullThroughCacheRule
	IsValid bool
	Failure string
}
