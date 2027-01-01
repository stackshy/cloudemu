package secretsmanager

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// PutResourcePolicy attaches (or replaces) the JSON resource-based policy on a
// secret, the write path Terraform's aws_secretsmanager_secret_policy uses. A
// secret scheduled for deletion is rejected.
func (m *Mock) PutResourcePolicy(_ context.Context, name, policy string) (*driver.SecretInfo, error) {
	if !isValidPolicyJSON(policy) {
		return nil, errMalformedPolicy()
	}

	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	var out *driver.SecretInfo

	err := m.editSecret(sd, func(cur *secretData) error {
		if !cur.deletedAt.IsZero() {
			return errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
		}

		cur.resourcePolicy = policy
		m.touch(cur)
		info := cur.info

		out = &info

		return nil
	})

	return out, err
}

// GetResourcePolicy returns the secret's metadata and its resource policy JSON
// (empty when none is set). It reads leniently so DescribeSecret-style reads
// keep working; only a missing secret is a NotFound.
func (m *Mock) GetResourcePolicy(_ context.Context, name string) (*driver.SecretInfo, string, error) {
	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, "", errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	info := sd.info

	return &info, sd.resourcePolicy, nil
}

// DeleteResourcePolicy clears the secret's resource policy. A secret scheduled
// for deletion is rejected.
func (m *Mock) DeleteResourcePolicy(_ context.Context, name string) (*driver.SecretInfo, error) {
	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	var out *driver.SecretInfo

	err := m.editSecret(sd, func(cur *secretData) error {
		if !cur.deletedAt.IsZero() {
			return errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
		}

		cur.resourcePolicy = ""
		m.touch(cur)
		info := cur.info

		out = &info

		return nil
	})

	return out, err
}

var _ driver.PolicyChecker = (*Mock)(nil)

func errMalformedPolicy() error {
	return errors.NewReason(errors.InvalidArgument, "MalformedPolicyDocumentException", "the resource policy is not valid JSON")
}

// PutResourcePolicyBlockingPublic is PutResourcePolicy with BlockPublicPolicy
// set: a policy that grants broad access is refused.
func (m *Mock) PutResourcePolicyBlockingPublic(ctx context.Context, name, policy string) (*driver.SecretInfo, error) {
	if policyGrantsPublicAccess(policy) {
		return nil, errors.NewReason(errors.InvalidArgument,
			"PublicPolicyException", "the resource policy grants broad access and BlockPublicPolicy is set")
	}

	return m.PutResourcePolicy(ctx, name, policy)
}

// ValidateResourcePolicy returns a syntax finding when policy is not a JSON
// object and a broad access finding when it grants public access.
func (*Mock) ValidateResourcePolicy(_ context.Context, policy string) ([]driver.PolicyFinding, error) {
	switch {
	case !isValidPolicyJSON(policy):
		return []driver.PolicyFinding{{CheckName: "SYNTAX", Message: "The resource policy is not valid JSON."}}, nil
	case policyGrantsPublicAccess(policy):
		return []driver.PolicyFinding{{CheckName: "PUBLIC_ACCESS", Message: "The resource policy grants broad access to the secret."}}, nil
	default:
		return nil, nil
	}
}

// effectAllow is the policy Effect that grants (rather than denies) access; only
// an Allow statement can widen access to the public.
const effectAllow = "Allow"

// isValidPolicyJSON reports whether policy parses as a JSON object.
func isValidPolicyJSON(policy string) bool {
	var doc map[string]json.RawMessage

	return json.Unmarshal([]byte(policy), &doc) == nil
}

// policyStatement is the subset of an IAM statement needed to detect a public
// grant: an Allow with a wildcard Principal and no Condition narrowing it.
type policyStatement struct {
	Effect    string          `json:"Effect"`
	Principal json.RawMessage `json:"Principal"`
	Condition json.RawMessage `json:"Condition"`
}

// policyGrantsPublicAccess reports whether any statement grants public access:
// Effect Allow, a wildcard ("*") Principal, and no Condition. It mirrors the
// broad-access check AWS runs for BlockPublicPolicy/ValidateResourcePolicy.
func policyGrantsPublicAccess(policy string) bool {
	var doc struct {
		Statement json.RawMessage `json:"Statement"`
	}

	if json.Unmarshal([]byte(policy), &doc) != nil {
		return false
	}

	for _, s := range parseStatements(doc.Statement) {
		if s.Effect == effectAllow && len(s.Condition) == 0 && principalIsWildcard(s.Principal) {
			return true
		}
	}

	return false
}

// parseStatements decodes a Statement that may be a single object or an array
// of objects into a slice.
func parseStatements(raw json.RawMessage) []policyStatement {
	if len(raw) == 0 {
		return nil
	}

	var many []policyStatement
	if json.Unmarshal(raw, &many) == nil {
		return many
	}

	var one policyStatement
	if json.Unmarshal(raw, &one) == nil {
		return []policyStatement{one}
	}

	return nil
}

// principalIsWildcard reports whether a Principal grants everyone: the string
// "*", or a map whose values include "*" (e.g. {"AWS":"*"}).
func principalIsWildcard(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}

	var asString string
	if json.Unmarshal(raw, &asString) == nil {
		return asString == "*"
	}

	var asMap map[string]json.RawMessage
	if json.Unmarshal(raw, &asMap) != nil {
		return false
	}

	for _, v := range asMap {
		if rawContainsWildcard(v) {
			return true
		}
	}

	return false
}

// rawContainsWildcard reports whether a principal map value ("*", or a list
// containing "*") is a wildcard.
func rawContainsWildcard(raw json.RawMessage) bool {
	var asString string
	if json.Unmarshal(raw, &asString) == nil {
		return asString == "*"
	}

	var asList []string
	if json.Unmarshal(raw, &asList) == nil {
		for _, v := range asList {
			if v == "*" {
				return true
			}
		}
	}

	return false
}
