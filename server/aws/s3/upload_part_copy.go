package s3

import (
	"fmt"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// uploadPartCopy implements UploadPartCopy: PUT a part whose bytes are copied
// from an existing object (optionally a byte range of it), returning a
// <CopyPartResult> with the new part's ETag.
func (h *Handler) uploadPartCopy(w http.ResponseWriter, r *http.Request, bucket, key, uploadID string) {
	partNumber, ok := h.partNumber(w, r)
	if !ok {
		return
	}

	srcBucket, srcKey, srcVersionID := parseCopySource(r.Header.Get("X-Amz-Copy-Source"))
	if srcBucket == "" || srcKey == "" {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid copy source"))
		return
	}

	if h.partCopier == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "copying a part is not supported"))
		return
	}

	var cond driver.CopyObjectRequest

	applyCopyConditions(&cond, r.Header)

	res, err := h.partCopier.UploadPartCopy(r.Context(), &driver.UploadPartCopyRequest{
		Bucket: bucket, Key: key, UploadID: uploadID, PartNumber: partNumber,
		Src: driver.CopySource{Bucket: srcBucket, Key: srcKey}, SrcVersionID: srcVersionID,
		SrcRange: r.Header.Get("X-Amz-Copy-Source-Range"),
		IfMatch:  cond.IfMatch, IfNoneMatch: cond.IfNoneMatch,
		IfModifiedSince: cond.IfModifiedSince, IfUnmodifiedSince: cond.IfUnmodifiedSince,
	})
	if err != nil {
		writeCopyErr(w, err)
		return
	}

	if res.SourceVersionID != "" {
		w.Header().Set("X-Amz-Copy-Source-Version-Id", res.SourceVersionID)
	}

	wire.WriteXML(w, http.StatusOK, copyPartResult{
		Xmlns: xmlns, ETag: fmt.Sprintf("%q", res.ETag), LastModified: res.SourceLastModified,
	})
}
