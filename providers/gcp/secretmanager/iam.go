package secretmanager

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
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
	sd, ok := m.lookup(ctx, name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	sd.mu.RLock()
	defer sd.mu.RUnlock()

	if sd.iam == nil {
		return &driver.GCPIAMPolicy{Version: 1, Etag: resourceiam.InitialEtag()}, nil
	}

	return clonePolicy(sd.iam), nil
}

// SetSecretIAMPolicy stores the secret's IAM policy and returns it with a
// refreshed etag. An empty etag is a blind overwrite; an etag that no longer
// matches the stored policy is resourceiam.ErrAborted (real 409 ABORTED).
func (m *Mock) SetSecretIAMPolicy(ctx context.Context, name string, policy driver.GCPIAMPolicy) (*driver.GCPIAMPolicy, error) {
	sd, ok := m.lookup(ctx, name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	if err := checkPolicy(&policy); err != nil {
		return nil, err
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	cur := resourceiam.InitialEtag()
	if sd.iam != nil {
		cur = sd.iam.Etag
	}

	if policy.Etag != "" && policy.Etag != cur {
		return nil, resourceiam.ErrAborted
	}

	stored := clonePolicy(&policy)
	if stored.Version == 0 {
		stored.Version = 1
	}

	stored.Etag = resourceiam.NextEtag(cur)
	sd.iam = stored

	return clonePolicy(stored), nil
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

		if err := resourceiam.CheckMembers(b.Members); err != nil {
			return err
		}
	}

	return nil
}

// TestSecretIAMPermissions echoes back the requested permissions. CloudEmu
// does not enforce IAM, so every requested permission is reported as granted.
func (m *Mock) TestSecretIAMPermissions(ctx context.Context, name string, permissions []string) ([]string, error) {
	sd, ok := m.lookup(ctx, name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	sd.mu.RLock()
	defer sd.mu.RUnlock()

	granted := make([]string, len(permissions))
	copy(granted, permissions)

	return granted, nil
}

// clonePolicy deep-copies an IAM policy so stored and returned values don't
// share backing slices.
func clonePolicy(p *driver.GCPIAMPolicy) *driver.GCPIAMPolicy {
	out := &driver.GCPIAMPolicy{Version: p.Version, Etag: p.Etag}

	for _, b := range p.Bindings {
		members := make([]string, len(b.Members))
		copy(members, b.Members)
		out.Bindings = append(out.Bindings, driver.GCPIAMBinding{Role: b.Role, Members: members})
	}

	return out
}
