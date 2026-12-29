package objectstorage

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

// GetObjectIf implements driver.OCIObjects.
func (m *Mock) GetObjectIf(
	ctx context.Context, bucket, key, versionID string, cond driver.OCIReadConditions,
) (*driver.OCIObjectRead, error) {
	release := m.bucketOps.ShareKey(ctx, bucket)
	defer release()

	read, body, err := m.readIf(bucket, key, versionID, cond)
	if err != nil {
		return nil, err
	}

	if !read.NotModified {
		if read.Data, err = storageengine.Load(ctx, m.opts.StorageEngine, body); err != nil {
			return nil, err
		}
	}

	if versionID == "" {
		m.emitMetric(ctx, "GetRequests", 1, "Count", bucket)
	}

	return read, nil
}

// HeadObjectIf implements driver.OCIObjects.
func (m *Mock) HeadObjectIf(
	_ context.Context, bucket, key, versionID string, cond driver.OCIReadConditions,
) (*driver.OCIObjectRead, error) {
	read, _, err := m.readIf(bucket, key, versionID, cond)

	return read, err
}

// readIf looks a version up and compares it with the conditions under one lock.
func (m *Mock) readIf(
	bucket, key, versionID string, cond driver.OCIReadConditions,
) (*driver.OCIObjectRead, memstore.Body, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	read, body, err := m.versionLocked(bucket, key, versionID)
	if err != nil {
		return nil, memstore.Body{}, err
	}

	etag := read.Info.ETag
	if err := checkETag(etag, cond.IfMatch, ""); err != nil {
		return nil, memstore.Body{}, cerrors.WithDetail(err, *read)
	}

	read.NotModified = cond.IfNoneMatch != "" && (cond.IfNoneMatch == "*" || cond.IfNoneMatch == etag)

	return read, body, nil
}

// versionLocked returns the metadata and the body of a version, the current one
// when versionID is empty. The caller holds mu.
func (m *Mock) versionLocked(bucket, key, versionID string) (*driver.OCIObjectRead, memstore.Body, error) {
	if versionID != "" {
		v, err := m.findVersionLocked(bucket, key, versionID)
		if err != nil {
			return nil, memstore.Body{}, err
		}

		return &driver.OCIObjectRead{Info: infoOfVersion(key, v)}, v.data, nil
	}

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, memstore.Body{}, err
	}

	obj, err := objectLocked(bkt, key)
	if err != nil {
		return nil, memstore.Body{}, err
	}

	details := detailsOf(obj)

	return &driver.OCIObjectRead{Info: infoOf(obj), Details: &details}, obj.Data, nil
}
