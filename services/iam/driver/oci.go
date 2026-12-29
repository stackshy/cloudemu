package driver

import (
	"context"
	"crypto/rsa"
)

// APIKeyInfo is an OCI API signing key. KeyID is "<tenancy OCID>/<user
// OCID>/<fingerprint>", the keyId a request signature names.
type APIKeyInfo struct {
	KeyID          string
	Fingerprint    string
	KeyValue       string
	UserID         string
	TimeCreated    string
	LifecycleState string
}

// OCIAPIKeys is an optional capability: the API signing keys of OCI users.
// They are the public halves of the RSA key pairs a user signs OCI requests
// with, which the portable interface has no place for. providers/oci/identity
// implements it; the OCI wire handler serves it and the OCI authenticate stage
// looks signatures up through it.
type OCIAPIKeys interface {
	// UploadAPIKey adds the PEM public key keyPEM to user userID.
	UploadAPIKey(ctx context.Context, userID, keyPEM string) (*APIKeyInfo, error)
	// ListAPIKeys lists the API keys of user userID.
	ListAPIKeys(ctx context.Context, userID string) ([]APIKeyInfo, error)
	// DeleteAPIKey deletes the API key of user userID with this fingerprint.
	DeleteAPIKey(ctx context.Context, userID, fingerprint string) error
	// SigningKey returns the public key of the active API key keyID names.
	// It is false when no user of this tenancy holds that key.
	SigningKey(ctx context.Context, keyID string) (*rsa.PublicKey, bool)
}

// OCIUpdate carries the mutable fields of a compartment, user or group. An empty
// field leaves the stored value alone.
type OCIUpdate struct {
	Name         string
	Description  string
	FreeformTags map[string]string
	// DefinedTags replaces the defined tags of a compartment. The other
	// resources don't keep any.
	DefinedTags map[string]map[string]string
}

// OCIPrincipalSpec describes a compartment-scoped user or group to create.
type OCIPrincipalSpec struct {
	// ID is the OCID a seed gives the principal. Empty makes a new one.
	ID            string
	CompartmentID string
	Name          string
	Description   string
	FreeformTags  map[string]string
}

// OCIPrincipalInfo describes a compartment-scoped user or group.
type OCIPrincipalInfo struct {
	ID             string
	CompartmentID  string
	Name           string
	Description    string
	TimeCreated    string
	LifecycleState string
	FreeformTags   map[string]string
}

// OCIMembershipInfo binds a user to a group as its own addressable resource.
type OCIMembershipInfo struct {
	ID             string
	CompartmentID  string
	UserID         string
	GroupID        string
	TimeCreated    string
	LifecycleState string
}

// OCICompartmentSpec describes a compartment to create.
type OCICompartmentSpec struct {
	ParentID     string
	Name         string
	Description  string
	FreeformTags map[string]string
	DefinedTags  map[string]map[string]string
}

// OCICompartmentInfo describes a compartment and its place in the tree.
type OCICompartmentInfo struct {
	ID             string
	ParentID       string
	Name           string
	Description    string
	TimeCreated    string
	LifecycleState string
	FreeformTags   map[string]string
	DefinedTags    map[string]map[string]string
	// DeleteFailure is why the work request of a DeleteCompartment failed.
	DeleteFailure string
}

// OCICompartmentFilter narrows a compartment listing. ParentID is the
// compartment whose direct children are listed, or every descendant with
// InSubtree. An empty Name or LifecycleState matches all; the state is
// compared without case.
type OCICompartmentFilter struct {
	ParentID       string
	InSubtree      bool
	Name           string
	LifecycleState string
}

// OCICompartmentFinder lists compartments the way ListCompartments of the OCI
// API does.
type OCICompartmentFinder interface {
	// FindCompartments returns the compartments filter selects. An unknown
	// lifecycle state is an InvalidArgument error.
	FindCompartments(ctx context.Context, filter OCICompartmentFilter) ([]OCICompartmentInfo, error)
}

// OCIDynamicGroupSpec describes a dynamic group to create. A dynamic group grants
// an identity to compute instances, functions and other resources whose
// attributes satisfy its matching rule, rather than to users added one by one.
type OCIDynamicGroupSpec struct {
	CompartmentID string
	Name          string
	Description   string
	MatchingRule  string
	FreeformTags  map[string]string
}

// OCIDynamicGroupUpdate carries the mutable fields of a dynamic group. A nil
// field leaves the stored value alone, so a description can be cleared with a
// pointer to "". The matching rule can be replaced but never emptied. OCI does
// not rename a dynamic group.
type OCIDynamicGroupUpdate struct {
	Description  *string
	MatchingRule *string
	FreeformTags map[string]string
}

// OCIDynamicGroupInfo describes a dynamic group. CloudEmu stores the matching rule
// as given and never evaluates it against any resource.
type OCIDynamicGroupInfo struct {
	ID             string
	CompartmentID  string
	Name           string
	Description    string
	MatchingRule   string
	TimeCreated    string
	LifecycleState string
	FreeformTags   map[string]string
}

// OCIPolicySpec describes a statement policy to create. VersionDate is the
// YYYY-MM-DD date OCI evaluates the policy as of; empty means none, so the
// policy follows current service behavior.
type OCIPolicySpec struct {
	CompartmentID string
	Name          string
	Description   string
	Statements    []string
	VersionDate   string
	FreeformTags  map[string]string
}

// OCIPolicyUpdate carries the mutable fields of a statement policy. Nil Statements
// leaves the stored statements alone. Nil VersionDate leaves the stored
// version date alone and an empty one clears it.
type OCIPolicyUpdate struct {
	Description  string
	Statements   []string
	VersionDate  *string
	FreeformTags map[string]string
}

// OCIStatementPolicyInfo describes a statement policy. VersionDate is the
// caller-set YYYY-MM-DD evaluation date, or empty when none was set.
type OCIStatementPolicyInfo struct {
	ID             string
	CompartmentID  string
	Name           string
	Description    string
	Statements     []string
	TimeCreated    string
	VersionDate    string
	LifecycleState string
	FreeformTags   map[string]string
}

// OCIAccessRequest is an access check evaluated against policy statements.
type OCIAccessRequest struct {
	// Groups and DynamicGroups are the names or OCIDs the principal belongs to.
	Groups        []string
	DynamicGroups []string
	// AnyUser reports whether the principal is an authenticated user, which is
	// what an "any-user" subject grants to.
	AnyUser bool
	// Verb is one of inspect, read, use, manage.
	Verb string
	// ResourceType is an OCI resource type or family, e.g. buckets,
	// object-family, all-resources.
	ResourceType string
	// CompartmentID is the compartment the target resource lives in.
	CompartmentID string
}

// OCICompartmentReader reads one compartment. The server asks it for the
// compartment a create or a move names.
type OCICompartmentReader interface {
	GetCompartment(ctx context.Context, id string) (*OCICompartmentInfo, error)
}

// OCICompartments is the compartment tree, the resource container of OCI.
type OCICompartments interface {
	OCICompartmentReader
	OCICompartmentFinder
	CreateCompartment(ctx context.Context, spec OCICompartmentSpec) (*OCICompartmentInfo, error)
	UpdateCompartment(ctx context.Context, id string, upd OCIUpdate) (*OCICompartmentInfo, error)
	DeleteCompartment(ctx context.Context, id string) (*OCICompartmentInfo, error)
}

// OCIIdentity is the users and groups of OCI, which have OCIDs and a compartment.
// A group membership is a resource of its own.
type OCIIdentity interface {
	CreateOCIUser(ctx context.Context, spec OCIPrincipalSpec) (*OCIPrincipalInfo, error)
	GetOCIUser(ctx context.Context, id string) (*OCIPrincipalInfo, error)
	ListOCIUsers(ctx context.Context, compartmentID string) ([]OCIPrincipalInfo, error)
	UpdateOCIUser(ctx context.Context, id string, upd OCIUpdate) (*OCIPrincipalInfo, error)
	DeleteOCIUser(ctx context.Context, id string) error
	CreateOCIGroup(ctx context.Context, spec OCIPrincipalSpec) (*OCIPrincipalInfo, error)
	GetOCIGroup(ctx context.Context, id string) (*OCIPrincipalInfo, error)
	ListOCIGroups(ctx context.Context, compartmentID string) ([]OCIPrincipalInfo, error)
	UpdateOCIGroup(ctx context.Context, id string, upd OCIUpdate) (*OCIPrincipalInfo, error)
	DeleteOCIGroup(ctx context.Context, id string) error
	CreateOCIGroupMembership(ctx context.Context, userID, groupID string) (*OCIMembershipInfo, error)
	GetOCIGroupMembership(ctx context.Context, id string) (*OCIMembershipInfo, error)
	// ListOCIGroupMemberships filters by compartment, and further by userID or
	// groupID when either is non-empty.
	ListOCIGroupMemberships(ctx context.Context, compartmentID, userID, groupID string) ([]OCIMembershipInfo, error)
	DeleteOCIGroupMembership(ctx context.Context, id string) error
}

// OCIDynamicGroups are groups whose members a matching rule selects. The rule is
// stored as given and never evaluated.
type OCIDynamicGroups interface {
	CreateOCIDynamicGroup(ctx context.Context, spec OCIDynamicGroupSpec) (*OCIDynamicGroupInfo, error)
	GetOCIDynamicGroup(ctx context.Context, id string) (*OCIDynamicGroupInfo, error)
	ListOCIDynamicGroups(ctx context.Context, compartmentID string) ([]OCIDynamicGroupInfo, error)
	UpdateOCIDynamicGroup(ctx context.Context, id string, upd OCIDynamicGroupUpdate) (*OCIDynamicGroupInfo, error)
	DeleteOCIDynamicGroup(ctx context.Context, id string) error
}

// OCIStatementPolicies are policies written as statements for a compartment
// subtree, not as the JSON documents of the portable policy operations.
type OCIStatementPolicies interface {
	CreateStatementPolicy(ctx context.Context, spec *OCIPolicySpec) (*OCIStatementPolicyInfo, error)
	GetStatementPolicy(ctx context.Context, id string) (*OCIStatementPolicyInfo, error)
	ListStatementPolicies(ctx context.Context, compartmentID string) ([]OCIStatementPolicyInfo, error)
	UpdateStatementPolicy(ctx context.Context, id string, upd OCIPolicyUpdate) (*OCIStatementPolicyInfo, error)
	DeleteStatementPolicy(ctx context.Context, id string) error
	// Evaluate reports whether any statement grants the request. OCI policies
	// are allow-only, so there is nothing for a deny to override. A statement
	// the implementation cannot resolve returns Unimplemented rather than a
	// grant, so a restriction is never silently dropped.
	Evaluate(ctx context.Context, req *OCIAccessRequest) (bool, error)
}
