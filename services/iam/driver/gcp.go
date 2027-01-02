package driver

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver/gcproles"
)

// GCPRevisionTag is the service account tag that holds its update revision,
// which PatchServiceAccount bumps and the service account etag derives from.
const GCPRevisionTag = "cloudemu.rev"

// The service account tags that hold its displayName and description.
const (
	GCPDisplayNameTag = "displayName"
	GCPDescriptionTag = "description"
)

// GCPSigningKeys is the lookup the auth gate makes before a request runs: the
// keys that may have signed a service account's JWT. It is no call of the
// user, so it is not intercepted.
type GCPSigningKeys interface {
	// SigningKeys returns the keys of a service account, disabled ones
	// included, or false when the account does not exist.
	SigningKeys(ctx context.Context, account string) (SigningKeys, bool)
}

// SigningKeys are the keys of one service account at one moment.
type SigningKeys struct {
	AccountID string // the unique id: an account made again has another
	Disabled  bool   // the account is disabled
	Keys      []SigningKey
}

// SigningKey is one service account key with its private half in PEM.
type SigningKey struct {
	ID, PrivateKey string
	Disabled       bool
}

// UploadedKey is the result of UploadAccessKey: the stored key and the
// metadata derived from its certificate.
type UploadedKey struct {
	AccessKeyInfo
	KeyType         string
	KeyOrigin       string
	KeyAlgorithm    string
	ValidAfterTime  string
	ValidBeforeTime string
}

// GCPList names a paginated IAM list method.
type GCPList string

// The paginated IAM list methods.
const (
	GCPListServiceAccounts      GCPList = "serviceAccounts.list"
	GCPListRoles                GCPList = "roles.list"
	GCPQueryGrantableRoles      GCPList = "roles.queryGrantableRoles"
	GCPQueryTestablePermissions GCPList = "permissions.queryTestablePermissions"
)

// GCPOrgScopePrefix marks the role scope of an organization, "organizations:{number}".
// A scope without it is a project. A project ID never starts with it.
const GCPOrgScopePrefix = "organizations:"

// GCPGrantableRoles are the roles that can be granted on a resource.
type GCPGrantableRoles struct {
	Predefined []string // names, such as "roles/viewer"
	Scope      string   // the role scope that holds Custom
	Custom     []RoleInfo
}

// GCPExtras is an optional capability for GCP-only IAM operations.
// It covers in-place update, disable, undelete, key upload, token scopes, the soft-deleted state
// and the rules of the IAM v1 requests, which the portable interface has no place for. providers/gcp/iam implements
// it and the GCP wire handler type-asserts for it.
type GCPExtras interface {
	UpdateUser(ctx context.Context, name string, tags map[string]string) (*UserInfo, error)
	UndeleteUser(ctx context.Context, nameOrUniqueID string) (*UserInfo, error)
	SetUserDisabled(ctx context.Context, name string, disabled bool) error
	UserDisabled(name string) bool
	UserByUniqueID(id string) (string, bool)

	// UploadAccessKey adds the public key in a PEM certificate to the account.
	// SecretAccessKey of the result, and of the key in ListAccessKeys, is that
	// certificate.
	UploadAccessKey(ctx context.Context, userName string, certificatePEM []byte) (*UploadedKey, error)
	SetAccessKeyDisabled(ctx context.Context, userName, accessKeyID string, disabled bool) error
	AccessKeyDisabled(accessKeyID string) bool

	// ValidateTokenRequest checks an access token request: its space-separated
	// scopes, and targetAudience, which asks for an ID token.
	ValidateTokenRequest(ctx context.Context, scopes, targetAudience string) error

	UpdateRole(ctx context.Context, name, doc string) (*RoleInfo, error)
	DeletedRole(ctx context.Context, name string) (*RoleInfo, bool)
	DeletedRoles(ctx context.Context) []RoleInfo
	UndeleteRole(ctx context.Context, name string) (*RoleInfo, error)

	// PatchServiceAccount merges tags into a service account and bumps its
	// GCPRevisionTag in one step, so concurrent patches lose neither a field
	// nor a revision.
	PatchServiceAccount(ctx context.Context, name string, tags map[string]string) (*UserInfo, error)

	// PatchRole stores doc as a live custom role's definition if the role is
	// still at revision rev, and sets the doc's "rev" to rev+1. A role at
	// another revision has the reason ReasonStaleRevision.
	PatchRole(ctx context.Context, name string, rev int, doc string) (*RoleInfo, error)

	// DeleteRoleAt soft-deletes a custom role if it is still at revision rev;
	// a negative rev deletes it at any revision.
	DeleteRoleAt(ctx context.Context, name string, rev int) error

	// UndeleteRoleAt is UndeleteRole of a role deleted at revision rev. A role
	// deleted at another one has the reason ReasonStaleRevision.
	UndeleteRoleAt(ctx context.Context, name string, rev int) (*RoleInfo, error)

	// EnsureSystemManagedKey returns the account's Google-managed key. When it
	// has none, the given candidate becomes that key, so concurrent first uses
	// agree on one key.
	EnsureSystemManagedKey(ctx context.Context, userName, accessKeyID, secretAccessKey string) (*AccessKeyInfo, error)

	// CheckParent refuses an invalid project or organization parent.
	// A valid one is "projects/{ID or number}" or "organizations/{number}".
	CheckParent(ctx context.Context, parent string) error
	// CheckTestedPermissions refuses a permission that testIamPermissions cannot test.
	CheckTestedPermissions(ctx context.Context, permissions []string) error
	// RoleViewFull reports whether a RoleView asks for the permissions of each role.
	// An empty view is BASIC.
	RoleViewFull(ctx context.Context, view string) (bool, error)
	// ListPageSize returns the page size of a list call that asks for requested items.
	// 0 means the default of list, and a size above its limit is lowered to it.
	ListPageSize(ctx context.Context, list GCPList, requested int) (int, error)
	// CheckPageToken refuses a page token that another list call returned.
	// issuedFor and current identify a list and its arguments.
	CheckPageToken(ctx context.Context, token, issuedFor, current string) error
	// QueryGrantableRoles returns the roles that can be granted on the resource
	// of a full resource name.
	QueryGrantableRoles(ctx context.Context, fullResourceName string) (*GCPGrantableRoles, error)
	// QueryTestablePermissions returns the permissions that can be tested on the
	// resource of a full resource name, sorted by name.
	QueryTestablePermissions(ctx context.Context, fullResourceName string) ([]gcproles.Permission, error)
}

// ReasonStaleRevision is a change made against a revision of a custom role that is
// no longer current. The error is cerrors.Aborted.
const ReasonStaleRevision = "staleRevision"

// The reasons of a refused ValidateTokenRequest, named after the error codes of
// RFC 6749.
const (
	ReasonInvalidScope   = "invalid_scope"
	ReasonInvalidRequest = "invalid_request"
)

// StaleRevision returns the error of a change to the custom role name that lost
// the race.
func StaleRevision(name string) error {
	return cerrors.NewReasonf(cerrors.Aborted, ReasonStaleRevision, "role %s was modified since it was read", name)
}
