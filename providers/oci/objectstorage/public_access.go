package objectstorage

import (
	"context"
)

// AllowAnonymousRead reports whether a request without credentials may read
// bucket: GetObject and HeadObject on an ObjectRead or ObjectReadWithoutList
// bucket, and ListObjects (list) only on an ObjectRead bucket. Any other
// bucket answers BucketNotFound as if it did not exist, the way OCI hides a
// private bucket from an anonymous caller.
func (m *Mock) AllowAnonymousRead(_ context.Context, bucket string, list bool) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return err
	}

	switch bkt.PublicAccessType {
	case AccessObjectRead:
		return nil
	case AccessObjectReadWithoutList:
		if !list {
			return nil
		}
	}

	return bucketNotFound(m.namespace, bucket)
}
