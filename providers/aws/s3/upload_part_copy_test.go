package s3

import (
	"context"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func TestUploadPartCopy(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	requireNoError(t, m.CreateBucket(ctx, "bkt"))
	requireNoError(t, m.PutObject(ctx, "bkt", "src", []byte("hello world"), "", nil))

	mp, err := m.CreateMultipartUpload(ctx, "bkt", "dst", "")
	requireNoError(t, err)

	request := func(change func(*driver.UploadPartCopyRequest)) *driver.UploadPartCopyRequest {
		req := &driver.UploadPartCopyRequest{
			Bucket: "bkt", Key: "dst", UploadID: mp.UploadID, PartNumber: 1,
			Src: driver.CopySource{Bucket: "bkt", Key: "src"},
		}
		change(req)

		return req
	}

	res, err := m.UploadPartCopy(ctx, request(func(r *driver.UploadPartCopyRequest) { r.SrcRange = "bytes=6-10" }))
	requireNoError(t, err)
	assertEqual(t, md5Hex([]byte("world")), res.ETag)

	before, after := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	for name, tc := range map[string]struct {
		code   cerrors.Code
		reason string
		change func(*driver.UploadPartCopyRequest)
	}{
		"part number": {cerrors.InvalidArgument, "", func(r *driver.UploadPartCopyRequest) { r.PartNumber = 0; r.Src.Key = "none" }},
		"no source":   {cerrors.NotFound, "", func(r *driver.UploadPartCopyRequest) { r.Src.Key = "none"; r.SrcRange = "x" }},
		"no upload": {
			cerrors.NotFound, driver.S3ReasonNoSuchUpload,
			func(r *driver.UploadPartCopyRequest) { r.UploadID = "none" },
		},
		"range past the end": {cerrors.InvalidArgument, "", func(r *driver.UploadPartCopyRequest) { r.SrcRange = "bytes=0-11" }},
		"open range":         {cerrors.InvalidArgument, "", func(r *driver.UploadPartCopyRequest) { r.SrcRange = "bytes=3-" }},
		"if-match":           {cerrors.FailedPrecondition, "", func(r *driver.UploadPartCopyRequest) { r.IfMatch = "x"; r.SrcRange = "x" }},
		"if-none-match":      {cerrors.FailedPrecondition, "", func(r *driver.UploadPartCopyRequest) { r.IfNoneMatch = "*" }},
		"if-modified":        {cerrors.FailedPrecondition, "", func(r *driver.UploadPartCopyRequest) { r.IfModifiedSince = after }},
		"if-unmodified":      {cerrors.FailedPrecondition, "", func(r *driver.UploadPartCopyRequest) { r.IfUnmodifiedSince = before }},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := m.UploadPartCopy(ctx, request(tc.change))
			assertReason(t, err, tc.code, tc.reason)
		})
	}

	// A true if-match overrides a false if-unmodified-since.
	_, err = m.UploadPartCopy(ctx, request(func(r *driver.UploadPartCopyRequest) { r.IfMatch = "*"; r.IfUnmodifiedSince = before }))
	requireNoError(t, err)
}

func TestUploadPartCopyFromDeleteMarker(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	requireNoError(t, m.CreateBucket(ctx, "bkt"))
	requireNoError(t, m.SetBucketVersioning(ctx, "bkt", true))
	requireNoError(t, m.PutObject(ctx, "bkt", "src", []byte("x"), "", nil))

	marker, _, err := m.DeleteObjectVersion(ctx, "bkt", "src", "")
	requireNoError(t, err)

	_, err = m.UploadPartCopy(ctx, &driver.UploadPartCopyRequest{
		Bucket: "bkt", Key: "dst", UploadID: "none", PartNumber: 1,
		Src: driver.CopySource{Bucket: "bkt", Key: "src"}, SrcVersionID: marker,
	})
	assertReason(t, err, cerrors.InvalidArgument, "")
}
