package iam

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

var _ driver.PolicyChecks = (*Mock)(nil)

// CheckPolicyDocument implements driver.PolicyChecks. Of the version, the id
// and the statement of a document only the statement is required.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckPolicyDocument(_ context.Context, kind driver.PolicyDocumentKind, doc string) error {
	if doc == "" {
		return nil
	}

	var obj map[string]any
	if json.Unmarshal([]byte(doc), &obj) == nil && obj["Statement"] != nil {
		return nil
	}

	msg := "Syntax errors in policy"

	switch kind {
	case driver.TrustPolicyDocument:
		msg = "The trust policy is not a valid JSON document"
	case driver.InlinePolicyDocument:
		msg = "The policy failed legacy parsing"
	case driver.ManagedPolicyDocument:
	}

	return errors.NewReason(errors.InvalidArgument, "MalformedPolicyDocument", msg)
}

// CheckAuthorizationDetailsFilter implements driver.PolicyChecks.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckAuthorizationDetailsFilter(_ context.Context, kinds []string) error {
	for _, k := range kinds {
		switch k {
		case "User", "Role", "Group", "LocalManagedPolicy", "AWSManagedPolicy":
		default:
			return errors.NewReason(errors.InvalidArgument, "ValidationError",
				"Value '"+k+"' at 'filter' failed to satisfy constraint: "+
					"Member must satisfy enum value set: "+
					"[User, Role, Group, LocalManagedPolicy, AWSManagedPolicy]")
		}
	}

	return nil
}
