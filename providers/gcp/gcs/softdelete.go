package gcs

import (
	"context"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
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

	return m.editSettings(bucket, func(s *bucketSettings) error {
		if seconds != s.softDeleteSeconds {
			s.softDeleteSeconds = seconds
			s.softDeleteEffective = m.opts.Clock.Now().UTC().Format(gcsTimeFormat)
		}

		return nil
	})
}

// BucketSoftDeletePolicyGCS returns the bucket's soft delete retention and the
// instant the policy took effect.
func (m *Mock) BucketSoftDeletePolicyGCS(_ context.Context, bucket string) (seconds int64, effective string, err error) {
	s, err := m.settingsOf(bucket)
	if err != nil {
		return 0, "", err
	}

	return s.softDeleteSeconds, s.softDeleteEffective, nil
}

// detach returns a copy of obj that stays readable after the storage engine
// entry for its key is overwritten or removed: engine-held bytes are read back.
func (m *Mock) detach(ctx context.Context, bkt *bucketMeta, obj *gcsObject) (*gcsObject, error) {
	cp := obj.Clone()

	if cp.offloaded() && m.opts.StorageEngine != nil {
		data, err := m.objectBytes(ctx, bkt, obj)
		if err != nil {
			return nil, err
		}

		cp.Data = memstore.NewBody(data)
	}

	return cp, nil
}

// prepareReplace enforces WORM protection on the live object about to be
// overwritten. It returns a copy of that object when it has to be retained, as
// a noncurrent version or a soft-deleted one, else nil.
func (m *Mock) prepareReplace(ctx context.Context, bkt *bucketMeta, current *gcsObject, exists bool) (*gcsObject, error) {
	if !exists {
		return nil, nil //nolint:nilnil // nothing is being replaced
	}

	s := bkt.settings.Load()

	if err := m.objectImmutable(bkt, current, s.versioning); err != nil {
		return nil, err
	}

	if !s.versioning && s.softDeleteSeconds <= 0 {
		return nil, nil //nolint:nilnil // nothing keeps the old generation
	}

	return m.detach(ctx, bkt, current)
}

// retire keeps a replaced generation: noncurrent on a versioned bucket,
// soft-deleted otherwise. The caller holds the record lock.
func (m *Mock) retire(bkt *bucketMeta, key string, replaced *gcsObject, now string) {
	if replaced == nil {
		return
	}

	if bkt.settings.Load().versioning {
		archiveVersion(bkt, key, replaced, now)
		return
	}

	m.softDelete(bkt, replaced)
}

// replaceObject makes obj the live generation of its key and retires the one it
// replaced. The caller holds the object.
func (m *Mock) replaceObject(bkt *bucketMeta, obj, replaced *gcsObject, now string) {
	unlock := m.lockWrites(bkt.Name)
	defer unlock()

	m.retire(bkt, obj.Key, replaced, now)
	bkt.objects.Set(obj.Key, obj)
}

// deleteLive removes the live generation obj for good. A bucket with a soft
// delete policy keeps a copy, readable after the engine drops the bytes; else
// nothing is read. The caller holds the object.
func (m *Mock) deleteLive(ctx context.Context, bkt *bucketMeta, obj *gcsObject) error {
	gone := obj

	if bkt.settings.Load().softDeleteSeconds > 0 {
		var err error
		if gone, err = m.detach(ctx, bkt, obj); err != nil {
			return err
		}
	}

	unlock := m.lockWrites(bkt.Name)
	defer unlock()

	m.softDelete(bkt, gone)
	bkt.objects.Delete(obj.Key)

	return nil
}

// softDelete records a permanently deleted generation for the bucket's
// retention window. The caller holds the record lock.
func (m *Mock) softDelete(bkt *bucketMeta, obj *gcsObject) {
	m.purgeExpired(bkt)

	seconds := bkt.settings.Load().softDeleteSeconds
	if seconds <= 0 {
		return
	}

	now := m.opts.Clock.Now().UTC()
	gone := obj.Clone()
	gone.SoftDeleteTime = now.Format(gcsTimeFormat)
	gone.HardDeleteTime = now.Add(time.Duration(seconds) * time.Second).Format(gcsTimeFormat)

	addSoftDeleted(bkt, gone)
}

func addSoftDeleted(bkt *bucketMeta, obj *gcsObject) {
	appendGeneration(bkt.softDeleted, obj.Key, obj)

	until, _ := parseTime(obj.HardDeleteTime)

	_ = bkt.softExpiry.Mutate(func(next *time.Time) error {
		if next.IsZero() || until.Before(*next) {
			*next = until
		}

		return nil
	})
}

// purgeExpired drops the soft-deleted generations past their hardDeleteTime.
// It looks at them only once the earliest one has expired; as those instants
// are whole seconds, a busy bucket is swept at most once a second. The caller
// holds the record lock.
func (m *Mock) purgeExpired(bkt *bucketMeta) {
	now := m.opts.Clock.Now()
	if next := bkt.softExpiry.Load(); next.IsZero() || now.Before(next) {
		return
	}

	var next time.Time

	for key, chain := range bkt.softDeleted.All() {
		kept := unexpired(chain, now)
		if len(kept) != len(chain) {
			setChain(bkt.softDeleted, key, kept)
		}

		for _, o := range kept {
			if until, _ := parseTime(o.HardDeleteTime); next.IsZero() || until.Before(next) {
				next = until
			}
		}
	}

	_ = bkt.softExpiry.Mutate(func(t *time.Time) error {
		*t = next

		return nil
	})
}

// unexpired returns the generations whose hardDeleteTime is still ahead.
func unexpired(chain []*gcsObject, now time.Time) []*gcsObject {
	var out []*gcsObject

	for _, o := range chain {
		if until, _ := parseTime(o.HardDeleteTime); now.Before(until) {
			out = append(out, o)
		}
	}

	return out
}

// ListSoftDeletedGCS lists the bucket's soft-deleted generations.
func (m *Mock) ListSoftDeletedGCS(_ context.Context, bucket string, opts *driver.ListOptions) (*driver.ListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	now := m.opts.Clock.Now()

	var all []*gcsObject

	for _, chain := range bkt.softDeleted.All() {
		all = append(all, unexpired(chain, now)...)
	}

	return listEntries(all, opts)
}

func (m *Mock) findSoftDeleted(bkt *bucketMeta, key string, generation int64) (*gcsObject, bool) {
	chain, _ := bkt.softDeleted.Get(key)

	for _, o := range unexpired(chain, m.opts.Clock.Now()) {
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

	// A generation soft-deleted before the policy was disabled stays restorable
	// until its recorded hardDeleteTime.
	obj, ok := m.findSoftDeleted(bkt, key, generation)
	if !ok {
		return nil, restoreMiss(bkt, key, generation)
	}

	data, err := m.objectBytes(ctx, bkt, obj)
	if err != nil {
		return nil, err
	}

	attrs := objectAttrs(obj)
	attrs.StorageClass = gcsDefaultStorageClass

	return m.storeObject(ctx, bucket, key, data, obj.ContentType, obj.Metadata, attrs, pre, obj.ComponentCount)
}

// restoreMiss explains why a generation cannot be restored.
func restoreMiss(bkt *bucketMeta, key string, generation int64) error {
	if bkt.settings.Load().softDeleteSeconds == 0 {
		return softDeleteError("softDeletePolicyNotSet", "The bucket does not have a soft delete policy.")
	}

	if _, live := findGeneration(bkt, key, &generation); live {
		return softDeleteError("objectNotSoftDeleted", "The object is not soft deleted.")
	}

	return cerrors.Newf(cerrors.NotFound, "No such object: %s/%s", bkt.Name, key)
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
