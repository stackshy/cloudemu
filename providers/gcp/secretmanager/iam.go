package secretmanager

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	resourceiamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// conditionalPolicyVersion is the policy version that supports conditional
// role bindings.
const conditionalPolicyVersion = 3

// roleExpr matches a predefined role or a project or organization custom role.
const roleExpr = `^((projects|organizations)/[^/]+/)?roles/[^/]+$`

// GetSecretIAMPolicy returns the default view for clients that omit the version.
func (m *Mock) GetSecretIAMPolicy(ctx context.Context, name string) (*driver.GCPIAMPolicy, error) {
	return m.GetSecretIAMPolicyVersion(ctx, name, 0)
}

// GetSecretIAMPolicyVersion formats a copy so a legacy read cannot change the
// stored policy. See https://cloud.google.com/iam/docs/allow-policies#versions.
func (m *Mock) GetSecretIAMPolicyVersion(ctx context.Context, name string, version int) (*driver.GCPIAMPolicy, error) {
	if err := checkPolicyVersion(version); err != nil {
		return nil, err
	}

	sd, err := m.find(ctx, name)
	if err != nil {
		return nil, err
	}

	if sd.iam == nil {
		return &driver.GCPIAMPolicy{Version: 1, Etag: resourceiamdriver.InitialEtag()}, nil
	}

	policy := sd.iam.Clone()
	policy.Version = 1

	for i := range policy.Bindings {
		b := &policy.Bindings[i]
		if b.Condition == nil {
			continue
		}

		if version == conditionalPolicyVersion {
			policy.Version = conditionalPolicyVersion
			break
		}

		// IAM marks conditional roles with an opaque hash in version 1.
		const suffixBytes = 10

		digest := sha256.Sum256([]byte(fmt.Sprintf("%q", *b.Condition)))
		b.Role += fmt.Sprintf("_withcond_%x", digest[:suffixBytes])
		b.Condition = nil
	}

	return policy, nil
}

// SetSecretIAMPolicy stores the secret's IAM policy and returns it with a
// refreshed etag. An empty etag is a blind overwrite; an etag that no longer
// matches the stored policy is cerrors.Aborted (409 ABORTED).
func (m *Mock) SetSecretIAMPolicy(ctx context.Context, name string, policy driver.GCPIAMPolicy) (*driver.GCPIAMPolicy, error) {
	if _, err := m.find(ctx, name); err != nil {
		return nil, err
	}

	if err := checkPolicy(&policy); err != nil {
		return nil, err
	}

	stored := policy.Clone()
	if stored.Version == 0 {
		stored.Version = 1
	}

	found, err := m.secrets.Mutate(m.key(ctx, name), func(p **secretData) error {
		return (*p).replacePolicy(stored)
	})
	if !found {
		return nil, m.notFound(ctx, name)
	}

	if err != nil {
		return nil, err
	}

	return stored.Clone(), nil
}

func checkPolicyVersion(version int) error {
	switch version {
	case 0, 1, conditionalPolicyVersion:
		return nil
	default:
		return invalid("invalid policy version %d: valid values are 0, 1 and 3", version)
	}
}

// checkPolicy enforces the policy version, role and member rules of
// https://cloud.google.com/iam/docs/reference/rest/v1/Policy.
func checkPolicy(policy *driver.GCPIAMPolicy) error {
	if err := checkPolicyVersion(policy.Version); err != nil {
		return err
	}

	for _, b := range policy.Bindings {
		if !matches(roleExpr, b.Role) {
			return invalid("invalid role %q in policy binding: use roles/{role}, projects/{project}/roles/{role} "+
				"or organizations/{organization}/roles/{role}", b.Role)
		}

		if b.Condition != nil && policy.Version < conditionalPolicyVersion {
			return invalid("policy version %d cannot contain the conditional binding for role %s; use version 3", policy.Version, b.Role)
		}

		if err := resourceiam.CheckMembers(b.Members); err != nil {
			return err
		}
	}

	return nil
}

// replacePolicy checks the etag and any existing conditions under the store lock.
func (sd *secretData) replacePolicy(next *driver.GCPIAMPolicy) error {
	cur := resourceiamdriver.InitialEtag()
	if sd.iam != nil {
		cur = sd.iam.Etag
	}

	if next.Etag != "" && next.Etag != cur {
		return resourceiamdriver.StaleEtag()
	}

	// A client using the etag must not erase conditions it never read.
	if next.Etag != "" && next.Version < conditionalPolicyVersion && sd.iam != nil {
		if slices.ContainsFunc(sd.iam.Bindings, func(b driver.GCPIAMBinding) bool { return b.Condition != nil }) {
			return invalid("the existing policy has conditional bindings; set policy version 3 to change it")
		}
	}

	next.Etag = resourceiamdriver.NextEtag(cur)
	sd.iam = next

	return nil
}

// TestSecretIAMPermissions echoes back the requested permissions. CloudEmu
// does not enforce IAM, so every requested permission is reported as granted.
func (m *Mock) TestSecretIAMPermissions(ctx context.Context, name string, permissions []string) ([]string, error) {
	if _, err := m.find(ctx, name); err != nil {
		return nil, err
	}

	granted := make([]string, len(permissions))
	copy(granted, permissions)

	return granted, nil
}
