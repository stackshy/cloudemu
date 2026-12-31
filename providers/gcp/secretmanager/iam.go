package secretmanager

import (
	"context"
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

// GetSecretIAMPolicy returns the secret's stored IAM policy. An existing secret
// with no policy yet returns an empty, versioned policy (real GCP never 404s
// getIamPolicy on an existing resource).
func (m *Mock) GetSecretIAMPolicy(ctx context.Context, name string) (*driver.GCPIAMPolicy, error) {
	sd, err := m.find(ctx, name)
	if err != nil {
		return nil, err
	}

	if sd.iam == nil {
		return &driver.GCPIAMPolicy{Version: 1, Etag: resourceiamdriver.InitialEtag()}, nil
	}

	return sd.iam.Clone(), nil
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

// checkPolicy enforces the policy version, role and member rules of
// https://cloud.google.com/iam/docs/reference/rest/v1/Policy.
func checkPolicy(policy *driver.GCPIAMPolicy) error {
	switch policy.Version {
	case 0, 1, conditionalPolicyVersion:
	default:
		return invalid("invalid policy version %d: valid values are 0, 1 and 3", policy.Version)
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
