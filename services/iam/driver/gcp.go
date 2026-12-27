package driver

import "context"

// GCPExtras is an optional capability for GCP-only IAM operations.
// It covers in-place update, disable, undelete, key upload, token scopes and the soft-deleted state,
// which the portable interface has no place for. providers/gcp/iam implements
// it and the GCP wire handler type-asserts for it.
type GCPExtras interface {
	UpdateUser(ctx context.Context, name string, tags map[string]string) (*UserInfo, error)
	UndeleteUser(ctx context.Context, nameOrUniqueID string) (*UserInfo, error)
	SetUserDisabled(ctx context.Context, name string, disabled bool) error
	UserDisabled(name string) bool
	UserByUniqueID(id string) (string, bool)

	// UploadAccessKey registers the public key in a PEM X.509 certificate as a
	// key of the service account. SecretAccessKey of the result, and of the key
	// in ListAccessKeys, is that certificate.
	UploadAccessKey(ctx context.Context, userName string, certificatePEM []byte) (*AccessKeyInfo, error)
	SetAccessKeyDisabled(ctx context.Context, userName, accessKeyID string, disabled bool) error
	AccessKeyDisabled(accessKeyID string) bool

	// ValidateTokenScopes checks the space-separated OAuth scopes an access
	// token is requested with.
	ValidateTokenScopes(scopes string) error

	UpdateRole(ctx context.Context, name, doc string) (*RoleInfo, error)
	DeletedRole(ctx context.Context, name string) (*RoleInfo, bool)
	DeletedRoles(ctx context.Context) []RoleInfo
	UndeleteRole(ctx context.Context, name string) (*RoleInfo, error)
}
