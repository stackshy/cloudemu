package sts

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	// maxSessionPolicyChars is the longest inline session policy.
	maxSessionPolicyChars = 2048
	// maxSessionPolicyARNs is the most managed session policies of a session.
	maxSessionPolicyARNs = 10
	// reasonMalformedPolicy is the STS error of a policy that is no document.
	reasonMalformedPolicy = "MalformedPolicyDocument"
)

// checkSessionPolicies refuses session policies STS does not accept.
func checkSessionPolicies(o *driver.SessionOwner) error {
	if n := utf8.RuneCountInString(o.SessionPolicy); n > maxSessionPolicyChars {
		return cerrors.New(cerrors.InvalidArgument, "1 validation error detected: Value at 'policy' failed to satisfy constraint: "+
			"Member must have length less than or equal to 2048")
	}

	if n := len(strings.Fields(o.SessionPolicyARNs)); n > maxSessionPolicyARNs {
		return cerrors.New(cerrors.InvalidArgument, "1 validation error detected: Value at 'policyArns' failed to satisfy constraint: "+
			"Member must have length less than or equal to 10")
	}

	if o.SessionPolicy == "" {
		return nil
	}

	var doc struct {
		Statement json.RawMessage `json:"Statement"`
	}

	if json.Unmarshal([]byte(o.SessionPolicy), &doc) != nil || len(doc.Statement) == 0 || string(doc.Statement) == "null" {
		return cerrors.NewReason(cerrors.InvalidArgument, reasonMalformedPolicy, "This policy contains invalid Json")
	}

	return nil
}
