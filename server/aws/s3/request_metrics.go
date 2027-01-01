package s3

import (
	"context"
	"net/http"
	"strconv"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// RecordRequest passes how a request ended to the request metrics of its
// bucket. The size of an aws-chunked upload is that of the object, without the
// chunk signatures.
func (h *Handler) RecordRequest(r *http.Request, res *server.Result) {
	rec, ok := h.bucket.(driver.RequestMetricsRecorder)
	if !ok {
		return
	}

	op, a := classify(r)

	received := res.BytesReceived
	if n, err := strconv.ParseInt(r.Header.Get("X-Amz-Decoded-Content-Length"), 10, 64); err == nil && received > n {
		received = n
	}

	var src driver.CopySource
	if op == opCopyObject {
		src.Bucket, src.Key, _ = parseCopySource(r.Header.Get("X-Amz-Copy-Source"))
	}

	rec.RecordRequestMetrics(context.WithoutCancel(r.Context()), a.bucket, a.key, string(op), driver.RequestResult{
		Status: res.Status, BytesReceived: received, BytesSent: res.BytesSent, FirstByte: res.FirstByte, Total: res.Total,
		CopySource: src,
	})
}
