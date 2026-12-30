package driver

import "context"

// RepositoryCreationTemplates is an OPTIONAL capability, discovered by type
// assertion: the settings AWS ECR gives the repositories it creates on push.
type RepositoryCreationTemplates interface {
	CreateRepositoryCreationTemplate(
		ctx context.Context, t *RepositoryCreationTemplate,
	) (RepositoryCreationTemplate, error)
	DescribeRepositoryCreationTemplates(
		ctx context.Context, prefixes []string,
	) ([]RepositoryCreationTemplate, string, error)
	UpdateRepositoryCreationTemplate(
		ctx context.Context, prefix string, upd *RepositoryCreationTemplateUpdate,
	) (RepositoryCreationTemplate, error)
	DeleteRepositoryCreationTemplate(ctx context.Context, prefix string) (RepositoryCreationTemplate, error)
}

// TemplateRepositoryCreator is an OPTIONAL capability, discovered by type
// assertion: AWS ECR creates a repository on push from the template that
// matches its name.
type TemplateRepositoryCreator interface {
	CreateRepositoryFromTemplate(ctx context.Context, name, appliedFor string) (*Repository, error)
}

// RepositoryPolicies is an OPTIONAL capability, discovered by type assertion:
// the resource policies of AWS ECR repositories. Each call returns the registry
// the repository is in.
type RepositoryPolicies interface {
	SetRepositoryPolicy(ctx context.Context, repository, policyText string) (registryID, policy string, err error)
	GetRepositoryPolicy(ctx context.Context, repository string) (registryID, policy string, err error)
	DeleteRepositoryPolicy(ctx context.Context, repository string) (registryID, policy string, err error)
}

// TagMutabilitySetter is an OPTIONAL capability, discovered by type assertion:
// it changes whether the tags of an AWS ECR repository can move.
type TagMutabilitySetter interface {
	PutImageTagMutability(ctx context.Context, repository, mutability string) (*Repository, error)
}

// ScanOnPushSetter is an OPTIONAL capability, discovered by type assertion: it
// changes whether AWS ECR scans the images pushed to a repository.
type ScanOnPushSetter interface {
	PutImageScanningConfiguration(ctx context.Context, repository string, scanOnPush bool) (*Repository, error)
}

// RepositoryTagger is an OPTIONAL capability, discovered by type assertion: the
// resource tags of AWS ECR repositories.
type RepositoryTagger interface {
	TagRepository(ctx context.Context, name string, tags map[string]string) error
	UntagRepository(ctx context.Context, name string, keys []string) error
	ListRepositoryTags(ctx context.Context, name string) (map[string]string, error)
}

// LifecyclePolicyPreviewer is an OPTIONAL capability, discovered by type
// assertion: AWS ECR shows what a lifecycle policy would expire. Without an
// override it previews the stored policy.
type LifecyclePolicyPreviewer interface {
	StartLifecyclePolicyPreview(
		ctx context.Context, repository string, override *LifecyclePolicy,
	) (text, status string, err error)
	GetLifecyclePolicyPreview(
		ctx context.Context, repository string,
	) (results []LifecyclePreviewResult, text, status string, err error)
}

// ImageScanFindingsReader is an OPTIONAL capability, discovered by type
// assertion: AWS ECR returns each finding of a scan, not only the counts.
type ImageScanFindingsReader interface {
	ImageScanFindings(ctx context.Context, repository, reference string) (*ImageScanFindings, error)
}
