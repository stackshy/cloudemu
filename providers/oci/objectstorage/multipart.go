package objectstorage

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Part numbers OCI accepts.
const (
	minPartNumber = 1
	maxPartNumber = 10000
)

func (m *Mock) CreateMultipartUpload(
	ctx context.Context, bucket, key, contentType string,
) (*driver.MultipartUpload, error) {
	return m.CreateMultipartUploadWith(ctx, bucket, driver.OCIMultipartUploadSpec{
		Object: key, ContentType: contentType,
	})
}

// CreateMultipartUploadWith starts a multipart upload carrying OCI's storage
// tier and user metadata.
func (m *Mock) CreateMultipartUploadWith(
	_ context.Context, bucket string, spec driver.OCIMultipartUploadSpec,
) (*driver.MultipartUpload, error) {
	if err := ocierr.Required("object", spec.Object); err != nil {
		return nil, err
	}

	if spec.StorageTier != "" && !validStorageTier(spec.StorageTier) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "unsupported storageTier %q", spec.StorageTier)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	uploadID := idgen.UUID()
	now := m.now()

	bkt.multiparts.Set(uploadID, &multipartUpload{
		id:          uploadID,
		object:      spec.Object,
		contentType: orDefault(spec.ContentType, defaultContentType),
		metadata:    maps.Clone(spec.Metadata),
		storageTier: orDefault(spec.StorageTier, bkt.StorageTier),
		parts:       memstore.New[[]byte](memstore.WithCounter(m.writes)),
		timeCreated: now,
	})

	return &driver.MultipartUpload{
		UploadID: uploadID, Bucket: bucket, Key: spec.Object, CreatedAt: now,
	}, nil
}

func (m *Mock) UploadPart(
	_ context.Context, bucket, key, uploadID string, partNumber int, data []byte,
) (*driver.UploadPart, error) {
	if err := requireUploadID(uploadID); err != nil {
		return nil, err
	}

	if partNumber < minPartNumber || partNumber > maxPartNumber {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"uploadPartNum must be between %d and %d, got %d", minPartNumber, maxPartNumber, partNumber)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	mp, err := m.uploadLocked(bucket, key, uploadID)
	if err != nil {
		return nil, err
	}

	mp.parts.Set(partKey(partNumber), cloneBytes(data))

	return &driver.UploadPart{
		PartNumber: partNumber, ETag: objectETag(data), Size: int64(len(data)),
	}, nil
}

// UploadOCIPart implements driver.OCIPartUploader.
func (m *Mock) UploadOCIPart(
	ctx context.Context, bucket, object string, spec driver.OCIPartSpec, data []byte,
) (*driver.UploadPart, error) {
	if err := requireUploadID(spec.UploadID); err != nil {
		return nil, err
	}

	if err := checkContentMD5(spec.ContentMD5, data); err != nil {
		return nil, err
	}

	return m.UploadPart(ctx, bucket, object, spec.UploadID, spec.PartNumber, data)
}

// CommitOCIUpload implements driver.OCIPartUploader.
func (m *Mock) CommitOCIUpload(ctx context.Context, bucket, object, uploadID string, parts []driver.UploadPart) error {
	if err := requireUploadID(uploadID); err != nil {
		return err
	}

	for _, p := range parts {
		if p.ETag == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "partsToCommit part %d needs the etag UploadPart returned", p.PartNumber)
		}
	}

	return m.CompleteMultipartUpload(ctx, bucket, object, uploadID, parts)
}

func requireUploadID(uploadID string) error { return ocierr.Required("uploadId", uploadID) }

// checkContentMD5 compares the digest the caller sent, if any, with the data.
func checkContentMD5(want string, data []byte) error {
	if want == "" || want == contentMD5(data) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "the Content-MD5 %q does not match the MD5 of the request body", want)
}

// partKey is the key of a part in its upload's store. The padding keeps the
// keys in part-number order.
func partKey(partNumber int) string { return fmt.Sprintf("%05d", partNumber) }

// ListParts returns the parts buffered so far, ordered by part number.
func (m *Mock) ListParts(_ context.Context, bucket, key, uploadID string) ([]driver.UploadPart, error) {
	if err := requireUploadID(uploadID); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	mp, err := m.uploadLocked(bucket, key, uploadID)
	if err != nil {
		return nil, err
	}

	parts := mp.parts.All()
	out := make([]driver.UploadPart, 0, len(parts))

	for _, key := range slices.Sorted(maps.Keys(parts)) {
		n, err := strconv.Atoi(key)
		if err != nil {
			return nil, err
		}

		out = append(out, driver.UploadPart{
			PartNumber: n, ETag: objectETag(parts[key]), Size: int64(len(parts[key])),
		})
	}

	return out, nil
}

// CompleteMultipartUpload assembles the named parts, in ascending part-number
// order, into the upload's object.
func (m *Mock) CompleteMultipartUpload(
	ctx context.Context, bucket, key, uploadID string, parts []driver.UploadPart,
) error {
	if err := requireUploadID(uploadID); err != nil {
		return err
	}

	if len(parts) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "partsToCommit cannot be empty")
	}

	release := m.bucketOps.HoldKeys(ctx, bucket)
	defer release()

	obj, err := m.planCommit(bucket, key, uploadID, parts)
	if err != nil {
		return err
	}

	// Parts stay on the heap until the upload commits; only the assembled
	// object reaches the engine.
	if err := m.offload(ctx, bucket, obj); err != nil {
		return err
	}

	return m.editObjects(ctx, bucket, func(bkt *bucketData) error {
		storeObjectLocked(bkt, obj)
		bkt.multiparts.Delete(uploadID)

		return nil
	}, key)
}

// planCommit assembles the object an upload commits to.
func (m *Mock) planCommit(
	bucket, key, uploadID string, parts []driver.UploadPart,
) (*objectData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	mp, err := m.uploadLocked(bucket, key, uploadID)
	if err != nil {
		return nil, err
	}

	data, partsMD5, err := assembleParts(mp, parts)
	if err != nil {
		return nil, err
	}

	if err := retentionBlocksLocked(bkt, mp.object, m.opts.Clock.Now()); err != nil {
		return nil, err
	}

	now := m.now()
	obj := &objectData{
		Name:         mp.object,
		Data:         memstore.NewBody(data),
		Size:         int64(len(data)),
		ContentType:  mp.contentType,
		ContentMD5:   contentMD5(data),
		MultipartMD5: partsMD5,
		ETag:         newETag(),
		TimeCreated:  now,
		TimeModified: now,
		Metadata:     maps.Clone(mp.metadata),
		StorageTier:  mp.storageTier,
	}
	stampVersionLocked(bkt, obj)

	return obj, nil
}

// assembleParts concatenates the named parts in ascending part-number order,
// refusing a repeated part, a part never uploaded or one whose etag does not
// match. It also returns the object's multipart MD5.
func assembleParts(mp *multipartUpload, parts []driver.UploadPart) (data []byte, partsMD5 string, err error) {
	ordered := append([]driver.UploadPart(nil), parts...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].PartNumber < ordered[j].PartNumber })

	bufs := make([][]byte, 0, len(ordered))

	for i, p := range ordered {
		if i > 0 && ordered[i-1].PartNumber == p.PartNumber {
			return nil, "", cerrors.Newf(cerrors.InvalidArgument, "part %d is listed more than once", p.PartNumber)
		}

		buf, exists := mp.parts.Get(partKey(p.PartNumber))
		if !exists {
			return nil, "", cerrors.Newf(cerrors.InvalidArgument, "part %d was never uploaded to %q", p.PartNumber, mp.id)
		}

		if p.ETag != "" && p.ETag != objectETag(buf) {
			return nil, "", cerrors.Newf(cerrors.InvalidArgument,
				"part %d's etag %q does not match the uploaded part", p.PartNumber, p.ETag)
		}

		data = append(data, buf...)
		bufs = append(bufs, buf)
	}

	return data, multipartMD5(bufs), nil
}

func (m *Mock) AbortMultipartUpload(_ context.Context, bucket, key, uploadID string) error {
	if err := requireUploadID(uploadID); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return err
	}

	mp, ok := bkt.multiparts.Get(uploadID)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "upload %q not found in bucket %q", uploadID, bucket)
	}

	if key != "" && key != mp.object {
		return cerrors.Newf(cerrors.InvalidArgument,
			"upload %q is for object %q, not %q", uploadID, mp.object, key)
	}

	bkt.multiparts.Delete(uploadID)

	return nil
}

func (m *Mock) ListMultipartUploads(_ context.Context, bucket string) ([]driver.MultipartUpload, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	ids := bkt.multiparts.Keys()
	sort.Strings(ids)

	out := make([]driver.MultipartUpload, 0, len(ids))

	for _, id := range ids {
		mp, ok := bkt.multiparts.Get(id)
		if !ok {
			continue
		}

		out = append(out, driver.MultipartUpload{
			UploadID: mp.id, Bucket: bucket, Key: mp.object, CreatedAt: mp.timeCreated,
		})
	}

	return out, nil
}

// uploadLocked resolves an upload, checking the object name when the caller
// supplied one. Callers hold mu.
func (m *Mock) uploadLocked(bucket, key, uploadID string) (*multipartUpload, error) {
	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	mp, ok := bkt.multiparts.Get(uploadID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "upload %q not found in bucket %q", uploadID, bucket)
	}

	if key != "" && key != mp.object {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"upload %q is for object %q, not %q", uploadID, mp.object, key)
	}

	return mp, nil
}
