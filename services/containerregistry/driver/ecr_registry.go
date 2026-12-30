package driver

import "context"

// RegistryPolicies is an OPTIONAL capability, discovered by type assertion: the
// policy of an AWS ECR registry. Each call returns the registry id.
type RegistryPolicies interface {
	PutRegistryPolicy(ctx context.Context, policyText string) (registryID, policy string, err error)
	GetRegistryPolicy(ctx context.Context) (registryID, policy string, err error)
	DeleteRegistryPolicy(ctx context.Context) (registryID, policy string, err error)
}

// RegistryReplication is an OPTIONAL capability, discovered by type assertion:
// where AWS ECR copies the images of a registry to.
type RegistryReplication interface {
	PutReplicationConfiguration(
		ctx context.Context, cfg ReplicationConfiguration,
	) (ReplicationConfiguration, error)
	DescribeRegistry(ctx context.Context) (registryID string, cfg ReplicationConfiguration, err error)
}

// PullThroughCacheRules is an OPTIONAL capability, discovered by type
// assertion: the upstream registries AWS ECR caches. A nil ARN in an update
// leaves the stored one.
type PullThroughCacheRules interface {
	CreatePullThroughCacheRule(
		ctx context.Context, rule *PullThroughCacheRule,
	) (PullThroughCacheRule, error)
	UpdatePullThroughCacheRule(
		ctx context.Context, prefix string, credentialARN, customRoleARN *string,
	) (PullThroughCacheRule, error)
	DescribePullThroughCacheRules(
		ctx context.Context, prefixes []string,
	) (rules []PullThroughCacheRule, registryID string, err error)
	DeletePullThroughCacheRule(ctx context.Context, prefix string) (PullThroughCacheRule, error)
}

// RegistryScanning is an OPTIONAL capability, discovered by type assertion: the
// scan rules of an AWS ECR registry.
type RegistryScanning interface {
	PutRegistryScanningConfiguration(
		ctx context.Context, cfg RegistryScanningConfiguration,
	) (stored RegistryScanningConfiguration, registryID string, err error)
	GetRegistryScanningConfiguration(
		ctx context.Context,
	) (registryID string, cfg RegistryScanningConfiguration, err error)
}

// RegistryAccountSettings is an OPTIONAL capability, discovered by type
// assertion: the named settings of an AWS ECR account.
type RegistryAccountSettings interface {
	PutAccountSetting(ctx context.Context, name, value string) (settingName, settingValue string, err error)
	GetAccountSetting(ctx context.Context, name string) (settingName, settingValue string, err error)
}

// RegistryStatus is an OPTIONAL capability, discovered by type assertion: what
// AWS ECR reports about replication, scanning and pull-through rules.
type RegistryStatus interface {
	DescribeImageReplicationStatus(
		ctx context.Context, repository, reference string,
	) (statuses []ImageReplicationStatus, digest string, err error)
	BatchGetRepositoryScanningConfiguration(
		ctx context.Context, names []string,
	) ([]RepositoryScanningConfiguration, []RepositoryScanningConfigurationFailure, error)
	ValidatePullThroughCacheRule(ctx context.Context, prefix string) (PullThroughCacheRuleValidation, error)
}
