package gcs

import (
	"container/heap"
	"context"
	"net/http"
	"slices"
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

// expiryEntry schedules one soft-deleted generation for removal.
type expiryEntry struct {
	until time.Time
	obj   *gcsObject
}

// expiryQueue is a min-heap on hardDeleteTime, so a write only ever touches the
// entries that have actually expired.
type expiryQueue []expiryEntry

func (q expiryQueue) Len() int           { return len(q) }
func (q expiryQueue) Less(i, j int) bool { return q[i].until.Before(q[j].until) }
func (q expiryQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *expiryQueue) Push(x any)        { *q = append(*q, x.(expiryEntry)) }

func (q *expiryQueue) Pop() any {
	old := *q
	last := old[len(old)-1]
	old[len(old)-1] = expiryEntry{}
	*q = old[:len(old)-1]

	return last
}

// detach returns a copy of obj that stays readable after the storage engine
// entry for its key is overwritten or removed. Stored bytes are never modified
// in place, so in-memory data is shared; only engine-held bytes are read back.
func (m *Mock) detach(ctx context.Context, bucket string, obj *gcsObject) (*gcsObject, error) {
	cp := *obj

	if cp.Data == nil && m.opts.StorageEngine != nil {
		data, err := m.objectBytes(ctx, bucket, obj)
		if err != nil {
			return nil, err
		}

		// A nil Data would read the key's current engine content later.
		cp.Data = append([]byte{}, data...)
	}

	return &cp, nil
}

// retainsReplaced reports whether an overwritten or live-deleted generation is
// kept, as a noncurrent version or a soft-deleted one.
func retainsReplaced(bkt *bucketMeta) bool {
	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	return bkt.versioning || bkt.softDeleteSeconds > 0
}

// prepareReplace enforces WORM protection on the live object about to be
// overwritten. It returns that object when it has to be retained, else nil.
func (m *Mock) prepareReplace(
	ctx context.Context, bucket string, bkt *bucketMeta, current *gcsObject, exists bool,
) (*gcsObject, error) {
	if !exists {
		return nil, nil //nolint:nilnil // nothing is being replaced
	}

	if err := objectImmutable(m, bkt, current, bkt.versioning); err != nil {
		return nil, err
	}

	if !retainsReplaced(bkt) {
		return nil, nil //nolint:nilnil // nothing keeps the old generation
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

// softDeletePermanent soft-deletes a generation that is being removed for good,
// reading nothing when the bucket retains nothing.
func (m *Mock) softDeletePermanent(ctx context.Context, bucket string, bkt *bucketMeta, obj *gcsObject) error {
	bkt.mu.Lock()
	enabled := bkt.softDeleteSeconds > 0
	bkt.mu.Unlock()

	if !enabled {
		return nil
	}

	gone, err := m.detach(ctx, bucket, obj)
	if err != nil {
		return err
	}

	m.softDelete(bkt, gone)

	return nil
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

	addSoftDeletedLocked(bkt, &cp)
}

func addSoftDeletedLocked(bkt *bucketMeta, obj *gcsObject) {
	if bkt.softDeleted == nil {
		bkt.softDeleted = make(map[string][]*gcsObject)
	}

	bkt.softDeleted[obj.Key] = append(bkt.softDeleted[obj.Key], obj)

	until, _ := parseTime(obj.HardDeleteTime)
	heap.Push(&bkt.softExpiry, expiryEntry{until: until, obj: obj})
}

// purgeExpiredLocked drops the soft-deleted generations past their
// hardDeleteTime.
func (m *Mock) purgeExpiredLocked(bkt *bucketMeta) {
	now := m.opts.Clock.Now()

	for len(bkt.softExpiry) > 0 && !now.Before(bkt.softExpiry[0].until) {
		gone, _ := heap.Pop(&bkt.softExpiry).(expiryEntry)
		key := gone.obj.Key
		list := bkt.softDeleted[key]

		// The oldest entry of a key normally expires first.
		if i := slices.Index(list, gone.obj); i == 0 {
			list = list[1:]
		} else if i > 0 {
			list = slices.Delete(list, i, i+1)
		}

		if len(list) == 0 {
			delete(bkt.softDeleted, key)
			continue
		}

		bkt.softDeleted[key] = list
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

	// A generation soft-deleted before the policy was disabled stays restorable
	// until its recorded hardDeleteTime.
	obj, ok := m.findSoftDeleted(bkt, key, generation)
	if !ok {
		return nil, restoreMiss(bkt, key, generation)
	}

	data, err := m.objectBytes(ctx, bucket, obj)
	if err != nil {
		return nil, err
	}

	attrs := objectAttrs(obj)
	attrs.StorageClass = gcsDefaultStorageClass

	return m.storeObject(ctx, bucket, key, data, obj.ContentType, obj.Metadata, attrs, pre, obj.ComponentCount)
}

// restoreMiss explains why a generation cannot be restored.
func restoreMiss(bkt *bucketMeta, key string, generation int64) error {
	bkt.mu.Lock()
	seconds := bkt.softDeleteSeconds
	bkt.mu.Unlock()

	if seconds == 0 {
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
