package loadbalancer

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// Compile-time check that Mock implements the backend-bucket capability.
var _ driver.GCPBackendBucketStore = (*Mock)(nil)

// backendBucketScope is the store scope of a backend bucket; they are global.
const backendBucketScope = "global"

// InsertGCPBackendBucket stores a Cloud CDN backend bucket, returning
// AlreadyExists when the name is taken. Collection and Scope are forced so a
// caller can't file a backend bucket under another collection.
//
//nolint:gocritic // hugeParam: interface method signature is fixed.
//cloudemu:operation compute
func (m *Mock) InsertGCPBackendBucket(ctx context.Context, res driver.GCPResource) error {
	res.Collection = driver.GCPBackendBucketCollection
	res.Scope = backendBucketScope

	if err := checkName(res.Name); err != nil {
		return err
	}

	if err := m.CheckGCPStorageBucket(ctx, str(res.Body, "bucketName")); err != nil {
		return err
	}

	if err := checkBackendBucket(res.Body); err != nil {
		return err
	}

	err := m.PutGCPResource(ctx, res)
	if cerrors.IsAlreadyExists(err) {
		return cerrors.Newf(cerrors.AlreadyExists, "The resource 'backendBuckets/%s' already exists", res.Name)
	}

	return err
}

// GetGCPBackendBucket returns the named backend bucket, or NotFound.
func (m *Mock) GetGCPBackendBucket(ctx context.Context, name string) (*driver.GCPResource, error) {
	res, ok := m.gcpResources.Get(m.resourceKey(ctx, driver.GCPBackendBucketCollection, backendBucketScope, name))
	if !ok {
		return nil, backendBucketNotFound(name)
	}

	return &res, nil
}

// ListGCPBackendBuckets returns every backend bucket.
func (m *Mock) ListGCPBackendBuckets(ctx context.Context) ([]driver.GCPResource, error) {
	return m.ListGCPResources(ctx, driver.GCPBackendBucketCollection, backendBucketScope)
}

// UpdateGCPBackendBucket applies mutate to the named backend bucket under the
// store lock. A mutate error or a refused body leaves the stored record unchanged.
//
//cloudemu:operation compute
func (m *Mock) UpdateGCPBackendBucket(ctx context.Context, name string, mutate func(*driver.GCPResource) error) error {
	var mutateErr error

	updated := m.gcpResources.Update(m.resourceKey(ctx, driver.GCPBackendBucketCollection, backendBucketScope, name),
		func(res driver.GCPResource) driver.GCPResource {
			next := res
			if err := mutate(&next); err != nil {
				mutateErr = err
				return res
			}

			if mutateErr = checkBackendBucket(next.Body); mutateErr != nil {
				return res
			}

			return next
		})
	if !updated {
		return backendBucketNotFound(name)
	}

	return mutateErr
}

// DeleteGCPBackendBucket removes the named backend bucket, or NotFound.
//
//cloudemu:operation compute
func (m *Mock) DeleteGCPBackendBucket(ctx context.Context, name string) error {
	if !m.gcpResources.Delete(m.resourceKey(ctx, driver.GCPBackendBucketCollection, backendBucketScope, name)) {
		return backendBucketNotFound(name)
	}

	return nil
}

// backendBucketNotFound renders compute's not-found message for a backend bucket.
func backendBucketNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "The resource 'backendBuckets/%s' was not found", name)
}
