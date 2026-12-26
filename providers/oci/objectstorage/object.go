package objectstorage

import (
	"context"
	"maps"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// defaultListLimit is the page size OCI applies when the caller names none.
const defaultListLimit = 1000

// ObjectDetails is an object as OCI reports it in list and rename responses.
type ObjectDetails struct {
	Name         string
	Size         int64
	MD5          string
	MultipartMD5 string
	ETag         string
	ContentType  string
	TimeCreated  string
	TimeModified string
	StorageTier  string
	Metadata     map[string]string
	VersionID    string
	DeleteMarker bool
}

// PutOptions carries the OCI-only fields that ride on a PutObject: the
// storage tier the object lands in and its opc-meta- user metadata.
type PutOptions struct {
	ContentType string
	StorageTier string
	Metadata    map[string]string
	IfMatch     string
	IfNoneMatch string
}

func (m *Mock) PutObject(
	ctx context.Context, bucket, key string, data []byte, contentType string, metadata map[string]string,
) error {
	_, err := m.PutObjectWith(ctx, bucket, key, data, PutOptions{
		ContentType: contentType,
		Metadata:    metadata,
	})

	return err
}

// PutObjectWith stores an object with OCI's per-object settings and returns
// what OCI stamps on the response.
func (m *Mock) PutObjectWith(
	ctx context.Context, bucket, key string, data []byte, opts PutOptions,
) (*ObjectDetails, error) {
	if key == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "object name cannot be empty")
	}

	if opts.StorageTier != "" && !validStorageTier(opts.StorageTier) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "unsupported storageTier %q", opts.StorageTier)
	}

	details, err := m.storeNew(ctx, bucket, key, data, &opts)
	if err != nil {
		return nil, err
	}

	m.emitMetric("PutRequests", 1, "Count", bucket)
	m.emitMetric("StoredBytes", float64(len(data)), "Bytes", bucket)

	return details, nil
}

func (m *Mock) storeNew(ctx context.Context, bucket, key string, data []byte, opts *PutOptions) (*ObjectDetails, error) {
	release := m.bucketOps.HoldKeys(ctx, bucket)
	defer release()

	bkt, obj, err := m.planPut(bucket, key, data, opts)
	if err != nil {
		return nil, err
	}

	if err := m.offload(ctx, bucket, obj); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	storeObjectLocked(bkt, obj)

	details := detailsOf(obj)

	return &details, nil
}

// planPut builds the object a put stores, once its preconditions and the
// bucket's retention rules allow it.
func (m *Mock) planPut(bucket, key string, data []byte, opts *PutOptions) (*bucketData, *objectData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, nil, err
	}

	existing, exists := bkt.objects.Get(key)

	currentETag := ""
	if exists {
		currentETag = existing.ETag
	}

	if err := checkETag(currentETag, opts.IfMatch, opts.IfNoneMatch); err != nil {
		return nil, nil, err
	}

	if err := retentionBlocksLocked(bkt, key, m.opts.Clock.Now()); err != nil {
		return nil, nil, err
	}

	now := m.now()
	created := now

	if exists {
		created = existing.TimeCreated
	}

	obj := &objectData{
		Name:         key,
		Data:         memstore.NewBody(data),
		Size:         int64(len(data)),
		ContentType:  orDefault(opts.ContentType, "application/octet-stream"),
		ContentMD5:   contentMD5(data),
		ETag:         newETag(),
		TimeCreated:  created,
		TimeModified: now,
		Metadata:     maps.Clone(opts.Metadata),
		StorageTier:  orDefault(opts.StorageTier, bkt.StorageTier),
	}
	stampVersionLocked(bkt, obj)

	return bkt, obj, nil
}

func (m *Mock) GetObject(ctx context.Context, bucket, key string) (*driver.Object, error) {
	out, err := m.loadObject(ctx, bucket, key)
	if err != nil {
		return nil, err
	}

	m.emitMetric("GetRequests", 1, "Count", bucket)

	return out, nil
}

func (m *Mock) loadObject(ctx context.Context, bucket, key string) (*driver.Object, error) {
	release := m.bucketOps.ShareKey(ctx, bucket)
	defer release()

	info, inMemory, err := m.objectRecord(bucket, key)
	if err != nil {
		return nil, err
	}

	data, err := m.engineLoad(ctx, m.engineRef(bucket, key, info.VersionID), inMemory, info.Size)
	if err != nil {
		return nil, err
	}

	return &driver.Object{Info: info, Data: data}, nil
}

// objectRecord returns a current object's info and its bytes when they are on
// the heap.
func (m *Mock) objectRecord(bucket, key string) (driver.ObjectInfo, memstore.Body, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return driver.ObjectInfo{}, memstore.Body{}, err
	}

	obj, err := objectLocked(bkt, key)
	if err != nil {
		return driver.ObjectInfo{}, memstore.Body{}, err
	}

	return infoOf(obj), obj.Data, nil
}

func (m *Mock) HeadObject(_ context.Context, bucket, key string) (*driver.ObjectInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	obj, err := objectLocked(bkt, key)
	if err != nil {
		return nil, err
	}

	info := infoOf(obj)

	return &info, nil
}

// ObjectDetailsOf returns the OCI projection of an object's current version,
// carrying the fields the portable ObjectInfo has no room for.
func (m *Mock) ObjectDetailsOf(_ context.Context, bucket, key string) (*ObjectDetails, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	obj, err := objectLocked(bkt, key)
	if err != nil {
		return nil, err
	}

	d := detailsOf(obj)

	return &d, nil
}

func (m *Mock) DeleteObject(ctx context.Context, bucket, key string) error {
	if _, _, err := m.DeleteObjectIf(ctx, bucket, key, "", ""); err != nil {
		return err
	}

	m.emitMetric("DeleteRequests", 1, "Count", bucket)

	return nil
}

// RenameObject moves an object to a new name within the same bucket, OCI's
// atomic rename action. newName must not already exist.
func (m *Mock) RenameObject(ctx context.Context, bucket, sourceName, newName string) (*ObjectDetails, error) {
	if sourceName == "" || newName == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "sourceName and newName are required")
	}

	if sourceName == newName {
		return nil, cerrors.New(cerrors.InvalidArgument, "newName must differ from sourceName")
	}

	release := m.bucketOps.HoldKeys(ctx, bucket)
	defer release()

	bkt, moved, from, err := m.planRename(bucket, sourceName, newName)
	if err != nil {
		return nil, err
	}

	if err := m.moveObject(ctx, from, bucket, moved); err != nil {
		return nil, err
	}

	m.mu.Lock()
	storeObjectLocked(bkt, moved)
	vid, marker, _ := m.deleteCurrentLocked(bkt, sourceName)
	details := detailsOf(moved)
	m.mu.Unlock()

	m.purgeDeleted(ctx, bucket, sourceName, vid, marker)

	return &details, nil
}

// planRename builds the object a rename stores and returns the reference its
// bytes are at now.
func (m *Mock) planRename(bucket, sourceName, newName string) (*bucketData, *objectData, config.StorageRef, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	fail := func(err error) (*bucketData, *objectData, config.StorageRef, error) {
		return nil, nil, config.StorageRef{}, err
	}

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return fail(err)
	}

	src, err := objectLocked(bkt, sourceName)
	if err != nil {
		return fail(err)
	}

	if bkt.objects.Has(newName) {
		return fail(cerrors.Newf(cerrors.AlreadyExists, "object %q already exists in bucket %q", newName, bucket))
	}

	if err := retentionBlocksLocked(bkt, sourceName, m.opts.Clock.Now()); err != nil {
		return fail(err)
	}

	moved := *src
	moved.Name = newName
	moved.TimeModified = m.now()
	moved.Metadata = maps.Clone(src.Metadata)

	stampVersionLocked(bkt, &moved)

	return bkt, &moved, m.engineRef(bucket, sourceName, src.VersionID), nil
}

// CopyObject copies an object between buckets in this namespace. OCI runs the
// copy asynchronously; the wire layer records the work request.
func (m *Mock) CopyObject(ctx context.Context, dstBucket, dstKey string, src driver.CopySource) error {
	return m.CopyObjectWith(ctx, CopySpec{
		SourceBucket: src.Bucket, SourceObject: src.Key,
		DestinationBucket: dstBucket, DestinationObject: dstKey,
	})
}

// CopySpec is OCI's CopyObjectDetails within one namespace and region. Nil
// Metadata keeps the source's user metadata; an empty StorageTier keeps its
// tier.
type CopySpec struct {
	SourceBucket       string
	SourceObject       string
	SourceVersionID    string
	SourceIfMatch      string
	DestinationBucket  string
	DestinationObject  string
	DestinationIfMatch string
	// DestinationIfNoneMatch accepts only "*", as OCI's does.
	DestinationIfNoneMatch string
	Metadata               map[string]string
	StorageTier            string
}

// CopyObjectWith copies an object, honoring the source version, both sides'
// ETag preconditions, and a replacement metadata set and storage tier.
//
//nolint:gocritic // CopySpec is a request shape, passed by value like BucketSpec.
func (m *Mock) CopyObjectWith(ctx context.Context, spec CopySpec) error {
	if spec.StorageTier != "" && !validStorageTier(spec.StorageTier) {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported storageTier %q", spec.StorageTier)
	}

	release := m.bucketOps.HoldKeys(ctx, spec.SourceBucket, spec.DestinationBucket)
	defer release()

	dstBkt, dstObj, from, err := m.planCopy(spec)
	if err != nil {
		return err
	}

	if err := m.moveObject(ctx, from, spec.DestinationBucket, dstObj); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	storeObjectLocked(dstBkt, dstObj)

	return nil
}

// planCopy builds the object a copy stores and returns the reference its bytes
// come from.
//
//nolint:gocritic // mirrors CopyObjectWith's by-value spec.
func (m *Mock) planCopy(spec CopySpec) (*bucketData, *objectData, config.StorageRef, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	fail := func(err error) (*bucketData, *objectData, config.StorageRef, error) {
		return nil, nil, config.StorageRef{}, err
	}

	srcBkt, err := m.bucketLocked(spec.SourceBucket)
	if err != nil {
		return fail(cerrors.Newf(cerrors.NotFound, "source bucket %q not found", spec.SourceBucket))
	}

	src, err := copySourceLocked(srcBkt, spec)
	if err != nil {
		return fail(err)
	}

	dstBkt, err := m.copyDestinationLocked(spec, src.etag)
	if err != nil {
		return fail(err)
	}

	metadata := maps.Clone(src.metadata)
	if spec.Metadata != nil {
		metadata = maps.Clone(spec.Metadata)
	}

	now := m.now()
	dstObj := &objectData{
		Name:         spec.DestinationObject,
		Data:         src.data,
		Size:         src.size,
		ContentType:  src.contentType,
		ContentMD5:   src.contentMD5,
		MultipartMD5: src.multipartMD5,
		ETag:         newETag(),
		TimeCreated:  now,
		TimeModified: now,
		Metadata:     metadata,
		StorageTier:  orDefault(spec.StorageTier, src.storageTier),
	}
	stampVersionLocked(dstBkt, dstObj)

	return dstBkt, dstObj, m.engineRef(spec.SourceBucket, spec.SourceObject, src.versionID), nil
}

// copyDestinationLocked resolves a copy's destination bucket once both sides'
// preconditions and the destination's retention hold. Callers hold mu.
//
//nolint:gocritic // mirrors CopyObjectWith's by-value spec.
func (m *Mock) copyDestinationLocked(spec CopySpec, sourceETag string) (*bucketData, error) {
	if err := checkETag(sourceETag, spec.SourceIfMatch, ""); err != nil {
		return nil, err
	}

	dstBkt, err := m.bucketLocked(spec.DestinationBucket)
	if err != nil {
		return nil, cerrors.Newf(cerrors.NotFound, "destination bucket %q not found", spec.DestinationBucket)
	}

	current := targetETagLocked(dstBkt, spec.DestinationObject, "")
	if err := checkETag(current, spec.DestinationIfMatch, spec.DestinationIfNoneMatch); err != nil {
		return nil, err
	}

	if err := retentionBlocksLocked(dstBkt, spec.DestinationObject, m.opts.Clock.Now()); err != nil {
		return nil, err
	}

	return dstBkt, nil
}

// copySourceLocked resolves a copy's source: the current object, or the named
// version. Callers hold mu.
//
//nolint:gocritic // mirrors CopyObjectWith's by-value spec.
func copySourceLocked(bkt *bucketData, spec CopySpec) (*objectVersion, error) {
	if spec.SourceVersionID == "" {
		obj, err := objectLocked(bkt, spec.SourceObject)
		if err != nil {
			return nil, cerrors.Newf(cerrors.NotFound, "source object %q not found in bucket %q",
				spec.SourceObject, spec.SourceBucket)
		}

		return versionOf(obj), nil
	}

	for _, v := range chainOf(bkt, spec.SourceObject) {
		if v.versionID == spec.SourceVersionID && !v.deleteMarker {
			return v, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "version %q of %q not found", spec.SourceVersionID, spec.SourceObject)
}

func (m *Mock) ListObjects(_ context.Context, bucket string, opts driver.ListOptions) (*driver.ListResult, error) {
	m.mu.RLock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		m.mu.RUnlock()
		return nil, err
	}

	matched, prefixes := matchObjectsLocked(bkt, opts)
	m.mu.RUnlock()

	limit := opts.MaxKeys
	if limit <= 0 {
		limit = defaultListLimit
	}

	page, err := pagination.Paginate(matched, opts.PageToken, limit)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid page token: %v", err)
	}

	m.emitMetric("ListRequests", 1, "Count", bucket)

	return &driver.ListResult{
		Objects:        page.Items,
		CommonPrefixes: prefixes,
		NextPageToken:  page.NextPageToken,
		IsTruncated:    page.HasMore,
	}, nil
}

// matchObjectsLocked applies prefix and delimiter to the bucket's current
// objects, returning the matches in name order and the rolled-up prefixes.
func matchObjectsLocked(bkt *bucketData, opts driver.ListOptions) (matched []driver.ObjectInfo, prefixes []string) {
	for _, obj := range walkObjectsLocked(bkt, opts, &prefixes) {
		matched = append(matched, infoOf(obj))
	}

	return matched, prefixes
}

// walkObjectsLocked returns the objects matching opts in name order, rolling
// the delimiter-collapsed names into prefixes. Callers hold mu.
func walkObjectsLocked(bkt *bucketData, opts driver.ListOptions, prefixes *[]string) []*objectData {
	names := bkt.objects.Keys()
	sort.Strings(names)

	var matched []*objectData

	prefixSet := make(map[string]struct{})

	for _, n := range names {
		if opts.Prefix != "" && !strings.HasPrefix(n, opts.Prefix) {
			continue
		}

		if opts.Delimiter != "" {
			rest := n[len(opts.Prefix):]
			if idx := strings.Index(rest, opts.Delimiter); idx >= 0 {
				prefixSet[opts.Prefix+rest[:idx+len(opts.Delimiter)]] = struct{}{}
				continue
			}
		}

		if obj, ok := bkt.objects.Get(n); ok {
			matched = append(matched, obj)
		}
	}

	out := make([]string, 0, len(prefixSet))
	for p := range prefixSet {
		out = append(out, p)
	}

	sort.Strings(out)

	*prefixes = out

	return matched
}

// ListObjectDetails is ListObjects in OCI's shape, carrying the storage tier
// and MD5 the portable ObjectInfo has no field for.
func (m *Mock) ListObjectDetails(
	_ context.Context, bucket string, opts driver.ListOptions,
) (items []ObjectDetails, prefixes []string, nextPageToken string, err error) {
	m.mu.RLock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		m.mu.RUnlock()
		return nil, nil, "", err
	}

	objects := walkObjectsLocked(bkt, opts, &prefixes)

	matched := make([]ObjectDetails, 0, len(objects))
	for _, obj := range objects {
		matched = append(matched, detailsOf(obj))
	}

	m.mu.RUnlock()

	limit := opts.MaxKeys
	if limit <= 0 {
		limit = defaultListLimit
	}

	page, err := pagination.Paginate(matched, opts.PageToken, limit)
	if err != nil {
		return nil, nil, "", cerrors.Newf(cerrors.InvalidArgument, "invalid page token: %v", err)
	}

	return page.Items, prefixes, page.NextPageToken, nil
}

func infoOf(obj *objectData) driver.ObjectInfo {
	return driver.ObjectInfo{
		Key:          obj.Name,
		Size:         obj.Size,
		ContentType:  obj.ContentType,
		ETag:         obj.ETag,
		LastModified: obj.TimeModified,
		Metadata:     maps.Clone(obj.Metadata),
		VersionID:    obj.VersionID,
	}
}

func detailsOf(obj *objectData) ObjectDetails {
	return ObjectDetails{
		Name:         obj.Name,
		Size:         obj.Size,
		MD5:          obj.ContentMD5,
		MultipartMD5: obj.MultipartMD5,
		ETag:         obj.ETag,
		ContentType:  obj.ContentType,
		TimeCreated:  obj.TimeCreated,
		TimeModified: obj.TimeModified,
		StorageTier:  obj.StorageTier,
		Metadata:     maps.Clone(obj.Metadata),
		VersionID:    obj.VersionID,
	}
}

// UpdateObjectMetadata replaces an object's opc-meta- user metadata, OCI's
// updateObjectStorageTier sibling for metadata-only changes.
func (m *Mock) UpdateObjectMetadata(ctx context.Context, bucket, key string, metadata map[string]string) error {
	release := m.bucketOps.HoldKeys(ctx, bucket)
	defer release()

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.changeObjectLocked(bucket, key, func(obj *objectData) {
		obj.Metadata = maps.Clone(metadata)
		obj.TimeModified = m.now()
	})
}

// changeObjectLocked edits an object's current version. Callers hold mu for
// writing.
func (m *Mock) changeObjectLocked(bucket, key string, fn func(*objectData)) error {
	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return err
	}

	if !bkt.objects.Update(key, func(obj *objectData) *objectData {
		fn(obj)

		return obj
	}) {
		return objectNotFound(bucket, key)
	}

	return nil
}

// UpdateObjectStorageTier moves an object between storage tiers.
func (m *Mock) UpdateObjectStorageTier(ctx context.Context, bucket, key, tier string) error {
	if !validStorageTier(tier) {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported storageTier %q", tier)
	}

	release := m.bucketOps.HoldKeys(ctx, bucket)
	defer release()

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.changeObjectLocked(bucket, key, func(obj *objectData) { obj.StorageTier = tier })
}
