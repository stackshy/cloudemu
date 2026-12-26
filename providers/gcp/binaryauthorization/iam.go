package binaryauthorization

import (
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/binaryauthorization/driver"
	resourceiamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
)

// GetIamPolicy returns the attestor's stored IAM policy. An existing attestor
// with no policy yet returns an empty, versioned policy (real GCP never 404s
// getIamPolicy on an existing resource).
func (m *Mock) GetIamPolicy(_ context.Context, name string) (*driver.IAMPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.attestors.Get(name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "attestor %q not found", name)
	}

	if a.IAMPolicy == nil {
		return &driver.IAMPolicy{Version: 1, Etag: resourceiamdriver.InitialEtag()}, nil
	}

	return a.IAMPolicy.Clone(), nil
}

// SetIamPolicy stores the attestor's IAM policy and returns it with a refreshed
// etag. An empty etag is a blind overwrite; an etag that no longer matches the
// stored policy is resourceiamdriver.ErrAborted (real 409 ABORTED).
func (m *Mock) SetIamPolicy(_ context.Context, name string, policy driver.IAMPolicy) (*driver.IAMPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.attestors.Get(name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "attestor %q not found", name)
	}

	cur := resourceiamdriver.InitialEtag()
	if a.IAMPolicy != nil {
		cur = a.IAMPolicy.Etag
	}

	if policy.Etag != "" && policy.Etag != cur {
		return nil, resourceiamdriver.ErrAborted
	}

	stored := policy.Clone()
	if stored.Version == 0 {
		stored.Version = 1
	}

	stored.Etag = resourceiamdriver.NextEtag(cur)
	a = a.Clone()
	a.IAMPolicy = stored
	m.attestors.Set(name, a)

	return stored.Clone(), nil
}

// TestIamPermissions echoes back the requested permissions. CloudEmu does not
// enforce IAM, so every requested permission is reported as granted.
func (m *Mock) TestIamPermissions(_ context.Context, name string, permissions []string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.attestors.Has(name) {
		return nil, cerrors.Newf(cerrors.NotFound, "attestor %q not found", name)
	}

	return slices.Clone(permissions), nil
}
