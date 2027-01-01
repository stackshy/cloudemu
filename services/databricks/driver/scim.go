package driver

import "context"

// Identities holds the users, groups and service principals of a workspace.
// It is an optional capability of a DataPlane, found by type assertion.
type Identities interface {
	CreatePrincipal(ctx context.Context, workspaceID string, p Principal) (*Principal, error)
	GetPrincipal(ctx context.Context, workspaceID string, kind PrincipalKind, id string) (*Principal, error)
	ListPrincipals(ctx context.Context, workspaceID string, kind PrincipalKind) ([]Principal, error)
	// ReplacePrincipal overwrites everything but the id and the groups.
	ReplacePrincipal(ctx context.Context, workspaceID string, p Principal) (*Principal, error)
	// PatchPrincipal applies every change or none.
	PatchPrincipal(ctx context.Context, workspaceID string, kind PrincipalKind, id string, changes []PrincipalChange) (*Principal, error)
	DeletePrincipal(ctx context.Context, workspaceID string, kind PrincipalKind, id string) error
}

// PrincipalKind tells users, groups and service principals apart.
type PrincipalKind string

// The kinds of a Principal.
const (
	PrincipalUser             PrincipalKind = "user"
	PrincipalGroup            PrincipalKind = "group"
	PrincipalServicePrincipal PrincipalKind = "service principal"
)

// Principal is a user, group or service principal.
type Principal struct {
	Kind          PrincipalKind
	ID            string
	UserName      string // users only
	ApplicationID string // service principals only
	DisplayName   string
	GivenName     string
	FamilyName    string
	ExternalID    string
	Active        bool
	Emails        []PrincipalValue
	Entitlements  []PrincipalValue
	Roles         []PrincipalValue
	Members       []PrincipalValue // groups only
	// Groups are the groups the principal is a direct member of. They follow
	// from the members of those groups and are never written.
	Groups []PrincipalValue
}

// PrincipalValue is one entry of a multi-valued attribute.
type PrincipalValue struct {
	Value   string
	Display string
	Type    string
	Primary bool
	// Kind is the kind of the principal that a member is, "" for one the
	// workspace does not know.
	Kind PrincipalKind
}

// PrincipalOp is what a PrincipalChange does to its attribute.
type PrincipalOp string

// The operations of SCIM (RFC 7644, 3.5.2).
const (
	PrincipalAdd     PrincipalOp = "add"
	PrincipalRemove  PrincipalOp = "remove"
	PrincipalReplace PrincipalOp = "replace"
)

// PrincipalChange changes one attribute, named as in SCIM.
type PrincipalChange struct {
	Op        PrincipalOp
	Attribute string
	Text      string // of a single-valued attribute
	// Values of a multi-valued attribute. A remove without values removes all.
	Values []PrincipalValue
}
