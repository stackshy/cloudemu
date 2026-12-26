package secretmanager

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	resourceiamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// GetSecretIAMPolicy returns the secret's stored IAM policy. An existing secret
// with no policy yet returns an empty, versioned policy (real GCP never 404s
// getIamPolicy on an existing resource).
func (m *Mock) GetSecretIAMPolicy(ctx context.Context, name string) (*driver.GCPIAMPolicy, error) {
	sd, ok := m.lookup(ctx, name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	if sd.iam == nil {
		return &driver.GCPIAMPolicy{Version: 1, Etag: resourceiamdriver.InitialEtag()}, nil
	}

	return sd.iam.Clone(), nil
}

// SetSecretIAMPolicy stores the secret's IAM policy and returns it with a
// refreshed etag. An empty etag is a blind overwrite; an etag that no longer
// matches the stored policy is resourceiamdriver.ErrAborted (real 409 ABORTED).
func (m *Mock) SetSecretIAMPolicy(ctx context.Context, name string, policy driver.GCPIAMPolicy) (*driver.GCPIAMPolicy, error) {
	_, ok := m.lookup(ctx, name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	for _, b := range policy.Bindings {
		if err := resourceiam.CheckMembers(b.Members); err != nil {
			return nil, err
		}
	}

	stored := policy.Clone()
	if stored.Version == 0 {
		stored.Version = 1
	}

	found, err := m.secrets.Mutate(m.key(ctx, name), func(p **secretData) error {
		cur := resourceiamdriver.InitialEtag()
		if (*p).iam != nil {
			cur = (*p).iam.Etag
		}

		if policy.Etag != "" && policy.Etag != cur {
			return resourceiamdriver.ErrAborted
		}

		stored.Etag = resourceiamdriver.NextEtag(cur)
		(*p).iam = stored

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	if err != nil {
		return nil, err
	}

	return stored.Clone(), nil
}

// TestSecretIAMPermissions echoes back the requested permissions. CloudEmu
// does not enforce IAM, so every requested permission is reported as granted.
func (m *Mock) TestSecretIAMPermissions(ctx context.Context, name string, permissions []string) ([]string, error) {
	_, ok := m.lookup(ctx, name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	granted := make([]string, len(permissions))
	copy(granted, permissions)

	return granted, nil
}
