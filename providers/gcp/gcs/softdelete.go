package gcs

import (
	"context"
	"net/http"
	"sort"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	secondsPerDay = 24 * 60 * 60
	// defaultSoftDeleteSeconds is the 7 day policy every new bucket gets.
	defaultSoftDeleteSeconds = 7 * secondsPerDay
	// A soft delete retention is 0 (disabled) or between 3 and 90 days.
	minSoftDeleteSeconds = 3 * secondsPerDay
	maxSoftDeleteSeconds = 90 * secondsPerDay
)

// SetBucketSoftDeletePolicyGCS sets the soft delete retention in seconds; 0
// disables soft delete. Already soft-deleted objects keep their hardDeleteTime.
func (m *Mock) SetBucketSoftDeletePolicyGCS(_ context.Context, bucket string, seconds int64) error {
	if seconds != 0 && (seconds < minSoftDeleteSeconds || seconds > maxSoftDeleteSeconds) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Soft delete retention duration must be 0 or between %d and %d seconds, got %d",
			minSoftDeleteSeconds, maxSoftDeleteSeconds, seconds)
	}

	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	if seconds != bkt.softDeleteSeconds {
		bkt.softDeleteSeconds = seconds
		bkt.softDeleteEffective = m.opts.Clock.Now().UTC().Format(gcsTimeFormat)
	}

	return nil
}

// BucketSoftDeletePolicyGCS returns the bucket's soft delete retention and the
// instant the policy took effect.
func (m *Mock) BucketSoftDeletePolicyGCS(_ context.Context, bucket string) (seconds int64, effective string, err error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return 0, "", cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	return bkt.softDeleteSeconds, bkt.softDeleteEffective, nil
}

// detach returns a copy of obj that owns its bytes, so it stays readable after
// the storage engine entry for its key is overwritten or removed.
func (m *Mock) detach(ctx context.Context, bucket string, obj *gcsObject) (*gcsObject, error) {
	data, err := m.objectBytes(ctx, bucket, obj)
	if err != nil {
		return nil, err
	}

	cp := *obj
	cp.Data = data

	return &cp, nil
}

// prepareReplace enforces WORM protection on the live object about to be
// overwritten and returns it with its bytes preserved, nil when none exists.
func (m *Mock) prepareReplace(
	ctx context.Context, bucket string, bkt *bucketMeta, current *gcsObject, exists bool,
) (*gcsObject, error) {
	if !exists {
		return nil, nil //nolint:nilnil // nothing is being replaced
	}

	if err := objectImmutable(m, bkt, current, bkt.versioning); err != nil {
		return nil, err
	}

	return m.detach(ctx, bucket, current)
}

// retire keeps a replaced generation: noncurrent on a versioned bucket,
// soft-deleted otherwise.
func (m *Mock) retire(bkt *bucketMeta, key string, replaced *gcsObject, now string) {
	if replaced == nil {
		return
	}

	if bkt.versioning {
		archiveVersion(bkt, key, replaced, true, now)
		return
	}

	m.softDelete(bkt, replaced)
}

func (m *Mock) softDelete(bkt *bucketMeta, obj *gcsObject) {
	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	m.softDeleteLocked(bkt, obj)
}

// softDeleteLocked records a permanently deleted generation for the bucket's
// retention window. The caller holds bkt.mu.
func (m *Mock) softDeleteLocked(bkt *bucketMeta, obj *gcsObject) {
	m.purgeExpiredLocked(bkt)

	if bkt.softDeleteSeconds <= 0 {
		return
	}

	now := m.opts.Clock.Now().UTC()
	cp := *obj
	cp.SoftDeleteTime = now.Format(gcsTimeFormat)
	cp.HardDeleteTime = now.Add(time.Duration(bkt.softDeleteSeconds) * time.Second).Format(gcsTimeFormat)

	if bkt.softDeleted == nil {
		bkt.softDeleted = make(map[string][]*gcsObject)
	}

	bkt.softDeleted[cp.Key] = append(bkt.softDeleted[cp.Key], &cp)
}

// purgeExpiredLocked drops soft-deleted generations past their hardDeleteTime.
func (m *Mock) purgeExpiredLocked(bkt *bucketMeta) {
	now := m.opts.Clock.Now()

	for key, list := range bkt.softDeleted {
		kept := list[:0:0]

		for _, o := range list {
			if until, ok := parseTime(o.HardDeleteTime); ok && now.Before(until) {
				kept = append(kept, o)
			}
		}

		if len(kept) == 0 {
			delete(bkt.softDeleted, key)
			continue
		}

		bkt.softDeleted[key] = kept
	}
}

// ListSoftDeletedGCS lists the bucket's soft-deleted generations.
func (m *Mock) ListSoftDeletedGCS(_ context.Context, bucket string, opts *driver.ListOptions) (*driver.ListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	bkt.mu.Lock()
	m.purgeExpiredLocked(bkt)

	var all []*gcsObject

	for _, list := range bkt.softDeleted {
		all = append(all, list...)
	}

	bkt.mu.Unlock()

	sort.Slice(all, func(i, j int) bool {
		if all[i].Key != all[j].Key {
			return all[i].Key < all[j].Key
		}

		return all[i].Generation < all[j].Generation
	})

	return listEntries(all, opts)
}

func (m *Mock) findSoftDeleted(bkt *bucketMeta, key string, generation int64) (*gcsObject, bool) {
	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	m.purgeExpiredLocked(bkt)

	for _, o := range bkt.softDeleted[key] {
		if o.Generation == generation {
			return o, true
		}
	}

	return nil, false
}

// HeadSoftDeletedGCS returns one soft-deleted generation.
func (m *Mock) HeadSoftDeletedGCS(_ context.Context, bucket, key string, generation int64) (*driver.ObjectInfo, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	obj, ok := m.findSoftDeleted(bkt, key, generation)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "No such object: %s/%s", bucket, key)
	}

	info := toInfo(obj, true)

	return &info, nil
}

// RestoreObjectGCS makes a soft-deleted generation live again as a new
// STANDARD generation. The soft-deleted copy stays until its hardDeleteTime.
func (m *Mock) RestoreObjectGCS(
	ctx context.Context, bucket, key string, generation int64, pre driver.GCSPrecondition,
) (*driver.ObjectInfo, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	if seconds, _, err := m.BucketSoftDeletePolicyGCS(ctx, bucket); err != nil {
		return nil, err
	} else if seconds == 0 {
		return nil, softDeleteError("softDeletePolicyNotSet", "The bucket does not have a soft delete policy.")
	}

	obj, ok := m.findSoftDeleted(bkt, key, generation)
	if !ok {
		if _, live := findGeneration(bkt, key, &generation); live {
			return nil, softDeleteError("objectNotSoftDeleted", "The object is not soft deleted.")
		}

		return nil, cerrors.Newf(cerrors.NotFound, "No such object: %s/%s", bucket, key)
	}

	data, err := m.objectBytes(ctx, bucket, obj)
	if err != nil {
		return nil, err
	}

	attrs := objectAttrs(obj)
	attrs.StorageClass = gcsDefaultStorageClass

	return m.storeObject(ctx, bucket, key, data, obj.ContentType, obj.Metadata, attrs, pre, obj.ComponentCount)
}

func softDeleteError(reason, message string) error {
	return &driver.GCSAPIError{
		Status: http.StatusPreconditionFailed, Reason: reason, Message: message,
		Cause: cerrors.New(cerrors.FailedPrecondition, message),
	}
}

// objectAttrs returns the editable insert-time attributes of obj.
func objectAttrs(obj *gcsObject) *driver.GCSObjectAttrs {
	return &driver.GCSObjectAttrs{
		CacheControl:       obj.CacheControl,
		ContentEncoding:    obj.ContentEncoding,
		ContentDisposition: obj.ContentDisposition,
		ContentLanguage:    obj.ContentLanguage,
		StorageClass:       obj.StorageClass,
		CustomerKeySHA256:  obj.CustomerKeySHA256,
	}
}
