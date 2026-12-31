package driver

import "context"

// PasswordConfig is a GetRandomPassword request of AWS Secrets Manager.
type PasswordConfig struct {
	Length                  int64 // 0 means the default
	ExcludeCharacters       string
	ExcludeNumbers          bool
	ExcludePunctuation      bool
	ExcludeUppercase        bool
	ExcludeLowercase        bool
	IncludeSpace            bool
	RequireEachIncludedType bool
}

// PasswordGenerator is an OPTIONAL capability, discovered by type assertion: it
// makes the random passwords of AWS Secrets Manager.
type PasswordGenerator interface {
	GetRandomPassword(ctx context.Context, cfg PasswordConfig) (string, error)
}

// PolicyFinding is one reason a resource policy does not pass validation.
type PolicyFinding struct {
	CheckName string
	Message   string
}

// PolicyChecker is an OPTIONAL capability, discovered by type assertion: the
// checks AWS Secrets Manager runs on a resource policy.
type PolicyChecker interface {
	// PutResourcePolicyBlockingPublic is PutResourcePolicy with
	// BlockPublicPolicy: a policy that grants broad access is refused.
	PutResourcePolicyBlockingPublic(ctx context.Context, name, policy string) (*SecretInfo, error)
	// ValidateResourcePolicy returns what is wrong with policy, nothing when it
	// passes.
	ValidateResourcePolicy(ctx context.Context, policy string) ([]PolicyFinding, error)
}

// SecretUpdater is an OPTIONAL capability, discovered by type assertion: it
// changes a secret of AWS Secrets Manager and its tags.
type SecretUpdater interface {
	UpdateSecret(ctx context.Context, name, description string, value []byte) (*SecretInfo, string, error)
	TagSecret(ctx context.Context, name string, tags map[string]string) error
	UntagSecret(ctx context.Context, name string, keys []string) error
}

// SecretVersions is an OPTIONAL capability, discovered by type assertion: the
// version stages, rotation and scheduled deletion of AWS Secrets Manager.
type SecretVersions interface {
	MarkVersionBinary(ctx context.Context, name, versionID string) error
	GetSecretValueStage(ctx context.Context, name, versionID, stage string) (*SecretVersion, error)
	SecretVersionStages(ctx context.Context, name string) (map[string][]string, error)
	SecretDeletionDate(ctx context.Context, name string) (string, bool)
	SecretMetadata(ctx context.Context, name string) (*SecretInfo, error)
	SecretRotationDetails(ctx context.Context, name string) (*SecretRotationInfo, error)
	DeleteSecretWithOptions(
		ctx context.Context, name string, recoveryWindow *int64, force bool,
	) (*SecretInfo, string, error)
	RestoreSecret(ctx context.Context, name string) (*SecretInfo, error)
	RotateSecret(
		ctx context.Context, name, rotationLambdaARN string, rules SecretRotationRules, rotateImmediately bool,
	) (*SecretVersion, error)
	CancelRotateSecret(ctx context.Context, name string) (*SecretInfo, string, error)
	PutSecretValueStaged(
		ctx context.Context, name string, value []byte, clientRequestToken string, versionStages []string,
	) (*SecretVersion, error)
	UpdateSecretVersionStage(
		ctx context.Context, name, versionStage, removeFrom, moveTo string,
	) (*SecretInfo, error)
}

// SecretPolicies is an OPTIONAL capability, discovered by type assertion: the
// resource policies of AWS secrets.
type SecretPolicies interface {
	PutResourcePolicy(ctx context.Context, name, policy string) (*SecretInfo, error)
	GetResourcePolicy(ctx context.Context, name string) (*SecretInfo, string, error)
	DeleteResourcePolicy(ctx context.Context, name string) (*SecretInfo, error)
}

// SecretReplicator is an OPTIONAL capability, discovered by type assertion: it
// copies an AWS secret to other regions.
type SecretReplicator interface {
	ReplicateSecretToRegions(
		ctx context.Context, name string, regions []SecretReplicaRegion, forceOverwrite bool,
	) (*SecretInfo, error)
	RemoveRegionsFromReplication(ctx context.Context, name string, regions []string) (*SecretInfo, error)
	StopReplicationToReplica(ctx context.Context, name string) (*SecretInfo, error)
}

// SecretPageLister is an OPTIONAL capability, discovered by type assertion: it
// filters, orders and pages the secrets of AWS Secrets Manager.
type SecretPageLister interface {
	ListSecretsPage(ctx context.Context, opts *ListSecretsOptions) (*ListSecretsResult, error)
}
