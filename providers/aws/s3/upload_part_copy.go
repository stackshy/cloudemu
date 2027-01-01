package s3

import (
	"context"
	"errors"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.PartCopier = (*Mock)(nil)

// UploadPartCopy implements driver.PartCopier: the source's bytes, or a range of
// them, become a part of the upload. It honors the copy-source conditions of CopyObject.
func (m *Mock) UploadPartCopy(ctx context.Context, req *driver.UploadPartCopyRequest) (*driver.UploadPartCopyResult, error) {
	if err := m.CheckPartNumber(req.PartNumber); err != nil {
		return nil, err
	}

	src, err := m.partCopySource(ctx, req)
	if err != nil {
		return nil, err
	}

	if cerr := checkCopyPreconditions(&driver.CopyObjectRequest{
		IfMatch: req.IfMatch, IfNoneMatch: req.IfNoneMatch,
		IfModifiedSince: req.IfModifiedSince, IfUnmodifiedSince: req.IfUnmodifiedSince,
	}, &copySrcSnapshot{etag: src.Info.ETag, lastModified: src.Info.LastModified}); cerr != nil {
		return nil, cerr
	}

	data, ok := copySourceRange(req.SrcRange, src.Data)
	if !ok {
		return nil, cerrors.New(cerrors.InvalidArgument, "The x-amz-copy-source-range value must be of the form bytes=first-last")
	}

	part, err := m.UploadPart(ctx, req.Bucket, req.Key, req.UploadID, req.PartNumber, data)
	if cerrors.IsNotFound(err) {
		return nil, cerrors.NewReason(cerrors.NotFound, driver.S3ReasonNoSuchUpload, cerrors.Message(err))
	}

	if err != nil {
		return nil, err
	}

	return &driver.UploadPartCopyResult{
		ETag: part.ETag, SourceLastModified: src.Info.LastModified, SourceVersionID: src.Info.VersionID,
	}, nil
}

// partCopySource reads the source object: a specific version when requested,
// else the current one.
func (m *Mock) partCopySource(ctx context.Context, req *driver.UploadPartCopyRequest) (*driver.Object, error) {
	obj, err := m.GetObjectVersion(ctx, req.Src.Bucket, req.Src.Key, req.SrcVersionID)
	if req.SrcVersionID != "" && errors.Is(err, driver.ErrDeleteMarker) {
		return nil, cerrors.New(cerrors.InvalidArgument, "cannot specify a delete marker as a copy source version")
	}

	return obj, err
}

// copySourceRange returns the bytes of an x-amz-copy-source-range value
// ("bytes=first-last", zero-based inclusive), or all of data when it is empty.
// Both offsets are required and must fall within the source.
func copySourceRange(value string, data []byte) ([]byte, bool) {
	if value == "" {
		return data, true
	}

	spec, ok := strings.CutPrefix(value, "bytes=")
	if !ok {
		return nil, false
	}

	first, last, ok := strings.Cut(spec, "-")
	if !ok {
		return nil, false
	}

	start, err1 := strconv.ParseInt(first, 10, 64)
	end, err2 := strconv.ParseInt(last, 10, 64)

	if err1 != nil || err2 != nil || start < 0 || end < start || end >= int64(len(data)) {
		return nil, false
	}

	return data[start : end+1], true
}
