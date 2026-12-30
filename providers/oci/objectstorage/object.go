package objectstorage

import (
	"context"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

// defaultListLimit is the page size OCI applies when the caller names none.
const defaultListLimit = 1000

func (m *Mock) PutObject(
	ctx context.Context, bucket, key string, data []byte, contentType string, metadata map[string]string,
) error {
	_, err := m.PutObjectWith(ctx, bucket, key, data, driver.OCIPutOptions{
		ContentType: contentType,
		Metadata:    metadata,
	})

	return err
}

// PutObjectWith stores an object with OCI's per-object settings and returns
// what OCI stamps on the response.
func (m *Mock) PutObjectWith(
	ctx context.Context, bucket, key string, data []byte, opts driver.OCIPutOptions,
) (*driver.OCIObjectDetails, error) {
	if err := checkContentMD5(opts.ContentMD5, data); err != nil {
		return nil, err
	}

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

	m.emitMetric(ctx, "PutRequests", 1, "Count", bucket)
	m.emitMetric(ctx, "StoredBytes", float64(len(data)), "Bytes", bucket)

	return details, nil
}

func (m *Mock) storeNew(
	ctx context.Context, bucket, key string, data []byte, opts *driver.OCIPutOptions,
) (*driver.OCIObjectDetails, error) {
	release := m.bucketOps.HoldKeys(ctx, bucket)
	defer release()

	obj, err := m.planPut(bucket, key, data, opts)
	if err != nil {
		return nil, err
	}

	if err := m.offload(ctx, bucket, obj); err != nil {
		return nil, err
	}

	details := detailsOf(obj)

	return &details, m.storeObject(ctx, bucket, obj)
}

// storeObject makes obj the current version of its name. The caller holds the
// bucket's key.
func (m *Mock) storeObject(ctx context.Context, bucket string, obj *objectData) error {
	return m.editObjects(ctx, bucket, func(bkt *bucketData) error {
		storeObjectLocked(bkt, obj)

		return nil
	}, obj.Name)
}

// planPut builds the object a put stores, once its preconditions and the
// bucket's retention rules allow it.
func (m *Mock) planPut(bucket, key string, data []byte, opts *driver.OCIPutOptions) (*objectData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	existing, exists := bkt.objects.Get(key)

	currentETag := ""
	if exists {
		currentETag = existing.ETag
	}

	if err := checkETag(currentETag, opts.IfMatch, opts.IfNoneMatch); err != nil {
		return nil, err
	}

	if err := retentionBlocksLocked(bkt, key, m.opts.Clock.Now()); err != nil {
		return nil, err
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
		ContentType:  orDefault(opts.ContentType, defaultContentType),
		ContentMD5:   contentMD5(data),
		ETag:         newETag(),
		TimeCreated:  created,
		TimeModified: now,
		Metadata:     maps.Clone(opts.Metadata),
		StorageTier:  orDefault(opts.StorageTier, bkt.StorageTier),
	}
	stampVersionLocked(bkt, obj)

	return obj, nil
}

func (m *Mock) GetObject(ctx context.Context, bucket, key string) (*driver.Object, error) {
	out, err := m.loadObject(ctx, bucket, key)
	if err != nil {
		return nil, err
	}

	m.emitMetric(ctx, "GetRequests", 1, "Count", bucket)

	return out, nil
}

func (m *Mock) loadObject(ctx context.Context, bucket, key string) (*driver.Object, error) {
	release := m.bucketOps.ShareKey(ctx, bucket)
	defer release()

	info, body, err := m.objectRecord(bucket, key)
	if err != nil {
		return nil, err
	}

	data, err := storageengine.Load(ctx, m.opts.StorageEngine, body)
	if err != nil {
		return nil, err
	}

	return &driver.Object{Info: info, Data: data}, nil
}

// objectRecord returns a current object's info and body.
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
func (m *Mock) ObjectDetailsOf(_ context.Context, bucket, key string) (*driver.OCIObjectDetails, error) {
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

	m.emitMetric(ctx, "DeleteRequests", 1, "Count", bucket)

	return nil
}

// RenameObject moves an object to a new name within the same bucket, OCI's
// atomic rename action. newName must not already exist.
func (m *Mock) RenameObject(ctx context.Context, bucket, sourceName, newName string) (*driver.OCIObjectDetails, error) {
	if sourceName == "" || newName == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "sourceName and newName are required")
	}

	if sourceName == newName {
		return nil, cerrors.New(cerrors.InvalidArgument, "newName must differ from sourceName")
	}

	release := m.bucketOps.HoldKeys(ctx, bucket)
	defer release()

	moved, err := m.planRename(bucket, sourceName, newName)
	if err != nil {
		return nil, err
	}

	// A versioned bucket keeps the source as a version, so the two cannot share
	// bytes.
	if err := m.copyBytes(ctx, bucket, moved); err != nil {
		return nil, err
	}

	details := detailsOf(moved)

	return &details, m.editObjects(ctx, bucket, func(bkt *bucketData) error {
		storeObjectLocked(bkt, moved)
		m.deleteCurrentLocked(bkt, sourceName)

		return nil
	}, sourceName, newName)
}

// planRename builds the object a rename stores, with the body of the source.
func (m *Mock) planRename(bucket, sourceName, newName string) (*objectData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	src, err := objectLocked(bkt, sourceName)
	if err != nil {
		return nil, err
	}

	if bkt.objects.Has(newName) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "object %q already exists in bucket %q", newName, bucket)
	}

	if err := retentionBlocksLocked(bkt, sourceName, m.opts.Clock.Now()); err != nil {
		return nil, err
	}

	moved := *src
	moved.Name = newName
	moved.TimeModified = m.now()
	moved.Metadata = maps.Clone(src.Metadata)

	stampVersionLocked(bkt, &moved)

	return &moved, nil
}

// CopyObject copies an object between buckets in this namespace. OCI runs the
// copy asynchronously; the wire layer records the work request.
func (m *Mock) CopyObject(ctx context.Context, dstBucket, dstKey string, src driver.CopySource) error {
	return m.copyObject(ctx, &driver.OCICopySpec{
		SourceBucket: src.Bucket, SourceObject: src.Key,
		DestinationBucket: dstBucket, DestinationObject: dstKey,
	})
}

// CopyObjectWith copies an object, honoring the source version, both sides'
// ETag preconditions, and a replacement metadata set and storage tier.
//
//cloudemu:operation workrequest
//nolint:gocritic // CopySpec is a request shape, passed by value like BucketSpec.
func (m *Mock) CopyObjectWith(ctx context.Context, spec driver.OCICopySpec) error {
	if err := m.checkCopyDestination(&spec); err != nil {
		return err
	}

	return m.copyObject(ctx, &spec)
}

// checkCopyDestination refuses a copy that misses a required field, and one to
// another region or namespace, which is not copied locally instead.
func (m *Mock) checkCopyDestination(spec *driver.OCICopySpec) error {
	switch {
	case spec.SourceObject == "" || spec.DestinationRegion == "" || spec.DestinationBucket == "" || spec.DestinationObject == "":
		return cerrors.New(cerrors.InvalidArgument,
			"sourceObjectName, destinationRegion, destinationBucket and destinationObjectName are required")
	case spec.DestinationRegion != m.Region():
		return cerrors.New(cerrors.InvalidArgument, "cross-region copy is not emulated; destinationRegion must be "+m.Region())
	case spec.DestinationNamespace != "" && spec.DestinationNamespace != m.namespace:
		return cerrors.New(cerrors.InvalidArgument,
			"cross-namespace copy is not emulated; destinationNamespace must be "+m.namespace)
	}

	return nil
}

func (m *Mock) copyObject(ctx context.Context, spec *driver.OCICopySpec) error {
	if spec.StorageTier != "" && !validStorageTier(spec.StorageTier) {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported storageTier %q", spec.StorageTier)
	}

	release := m.bucketOps.HoldKeys(ctx, spec.SourceBucket, spec.DestinationBucket)
	defer release()

	dstObj, err := m.planCopy(*spec)
	if err != nil {
		return err
	}

	if err := m.copyBytes(ctx, spec.DestinationBucket, dstObj); err != nil {
		return err
	}

	return m.storeObject(ctx, spec.DestinationBucket, dstObj)
}

// planCopy builds the object a copy stores, with the body of the source.
//
//nolint:gocritic // mirrors CopyObjectWith's by-value spec.
func (m *Mock) planCopy(spec driver.OCICopySpec) (*objectData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	srcBkt, err := m.bucketLocked(spec.SourceBucket)
	if err != nil {
		return nil, cerrors.Newf(cerrors.NotFound, "source bucket %q not found", spec.SourceBucket)
	}

	src, err := copySourceLocked(srcBkt, spec)
	if err != nil {
		return nil, err
	}

	dstBkt, err := m.copyDestinationLocked(spec, src.etag)
	if err != nil {
		return nil, err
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

	return dstObj, nil
}

// copyDestinationLocked resolves a copy's destination bucket once both sides'
// preconditions and the destination's retention hold. Callers hold mu.
//
//nolint:gocritic // mirrors CopyObjectWith's by-value spec.
func (m *Mock) copyDestinationLocked(spec driver.OCICopySpec, sourceETag string) (*bucketData, error) {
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
func copySourceLocked(bkt *bucketData, spec driver.OCICopySpec) (*objectVersion, error) {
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

func detailsOf(obj *objectData) driver.OCIObjectDetails {
	return driver.OCIObjectDetails{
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
	if key == "" || tier == "" {
		return cerrors.New(cerrors.InvalidArgument, "objectName and storageTier are required")
	}

	if !validStorageTier(tier) {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported storageTier %q", tier)
	}

	release := m.bucketOps.HoldKeys(ctx, bucket)
	defer release()

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.changeObjectLocked(bucket, key, func(obj *objectData) { obj.StorageTier = tier })
}

// GetObjectIf implements driver.OCIObjects.
//
//cloudemu:name GetObject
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
//
//cloudemu:name ObjectDetailsOf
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
