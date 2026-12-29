package driver

import "context"

// PolicyChecks is the optional AWS capability that checks policy documents and
// filters. CreateRole and CreatePolicy take any document from a Go caller.
type PolicyChecks interface {
	// CheckPolicyDocument checks the document of a policy of that kind. An
	// empty document is left to the operation that takes it.
	CheckPolicyDocument(ctx context.Context, kind PolicyDocumentKind, doc string) error
	// CheckAuthorizationDetailsFilter checks the entity kinds a
	// GetAccountAuthorizationDetails request asks for.
	CheckAuthorizationDetailsFilter(ctx context.Context, kinds []string) error
}

// PolicyDocumentKind tells where a policy document is used. IAM words the
// refusal of a bad document differently for each.
type PolicyDocumentKind int

// Policy document kinds.
const (
	ManagedPolicyDocument PolicyDocumentKind = iota
	InlinePolicyDocument
	TrustPolicyDocument
)
