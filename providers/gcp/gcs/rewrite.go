package gcs

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// rewriteChunkUnit is the multiple maxBytesRewrittenPerCall must be.
const rewriteChunkUnit = 1 << 20

// RewriteObjectGCS copies an object, honoring source and destination
// preconditions. Across locations or storage classes, MaxBytesPerCall splits
// the work into several calls; the destination appears only on the last one.
func (m *Mock) RewriteObjectGCS(ctx context.Context, req *driver.GCSRewriteRequest) (*driver.GCSRewriteResult, error) {
	if req.MaxBytesPerCall < 0 || req.MaxBytesPerCall%rewriteChunkUnit != 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "maxBytesRewrittenPerCall must be a multiple of 1048576")
	}

	if err := validateObjectName(req.DstKey); err != nil {
		return nil, err
	}

	if err := validateStorageClass(req.StorageClass); err != nil {
		return nil, err
	}

	srcBkt, dstBkt, src, err := m.rewriteTargets(req)
	if err != nil {
		return nil, err
	}

	res := &driver.GCSRewriteResult{ObjectSize: src.Size, SourceGeneration: src.Generation}

	if next := req.Offset + req.MaxBytesPerCall; req.MaxBytesPerCall > 0 && next < src.Size &&
		rewriteNeedsData(srcBkt, dstBkt, src, req.StorageClass) {
		res.BytesRewritten = next
		return res, nil
	}

	info, err := m.finishRewrite(ctx, src, req)
	if err != nil {
		return nil, err
	}

	res.Done, res.BytesRewritten, res.Object = true, src.Size, info

	return res, nil
}

// rewriteTargets resolves the buckets and source of a rewrite and checks its
// preconditions and source key.
func (m *Mock) rewriteTargets(req *driver.GCSRewriteRequest) (srcBkt, dstBkt *bucketMeta, src *gcsObject, err error) {
	srcBkt, ok := m.buckets.Get(req.SrcBucket)
	if !ok {
		return nil, nil, nil, cerrors.Newf(cerrors.NotFound, "source bucket %q not found", req.SrcBucket)
	}

	dstBkt, ok = m.buckets.Get(req.DstBucket)
	if !ok {
		return nil, nil, nil, cerrors.Newf(cerrors.NotFound, "destination bucket %q not found", req.DstBucket)
	}

	src, ok = findGeneration(srcBkt, req.SrcKey, req.SourceGeneration)
	if !ok {
		return nil, nil, nil, cerrors.Newf(cerrors.NotFound, "No such object: %s/%s", req.SrcBucket, req.SrcKey)
	}

	if err := checkPrecondition(req.SourcePre, src, true); err != nil {
		return nil, nil, nil, err
	}

	if err := m.VerifyCustomerKeyGCS(src.CustomerKeySHA256, req.SourceKeySHA256); err != nil {
		return nil, nil, nil, err
	}

	current, exists := dstBkt.objects.Get(req.DstKey)

	return srcBkt, dstBkt, src, checkPrecondition(req.DestinationPre, current, exists)
}

// rewriteNeedsData reports whether the copy moves bytes (another location or
// storage class) instead of being a metadata-only operation.
func rewriteNeedsData(srcBkt, dstBkt *bucketMeta, src *gcsObject, class string) bool {
	location := func(b *bucketMeta) string {
		b.mu.Lock()
		defer b.mu.Unlock()

		return b.location
	}

	return location(srcBkt) != location(dstBkt) || (class != "" && !strings.EqualFold(class, src.StorageClass))
}

func (m *Mock) finishRewrite(ctx context.Context, src *gcsObject, req *driver.GCSRewriteRequest) (*driver.ObjectInfo, error) {
	data, err := m.objectBytes(ctx, req.SrcBucket, src)
	if err != nil {
		return nil, err
	}

	attrs, contentType, metadata := rewriteAttrs(src, req)

	return m.storeObject(ctx, req.DstBucket, req.DstKey, data, contentType, metadata, attrs,
		req.DestinationPre, src.ComponentCount)
}

// rewriteAttrs picks the destination's properties: the request body's when one
// was sent, else the source's editable metadata.
func rewriteAttrs(
	src *gcsObject, req *driver.GCSRewriteRequest,
) (attrs *driver.GCSObjectAttrs, contentType string, metadata map[string]string) {
	attrs = objectAttrs(src)
	contentType, metadata = src.ContentType, src.Metadata

	if o := req.Override; o != nil {
		cp := *o
		attrs = &cp

		if req.ContentType != "" {
			contentType = req.ContentType
		}

		metadata = req.Metadata
	}

	attrs.StorageClass = req.StorageClass
	if attrs.StorageClass == "" && req.SrcBucket == req.DstBucket {
		attrs.StorageClass = src.StorageClass
	}

	attrs.CustomerKeySHA256 = req.DestinationKeySHA256
	attrs.TemporaryHold, attrs.EventBasedHold = req.TemporaryHold, req.EventBasedHold
	attrs.Retention, attrs.ACLJSON = req.Retention, req.ACLJSON

	return attrs, contentType, metadata
}
