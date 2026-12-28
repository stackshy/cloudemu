package gcs

import (
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func (h *Handler) listObjects(w http.ResponseWriter, r *http.Request, bucket string) {
	if r.Method != http.MethodGet {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	q := r.URL.Query()

	maxResults := 1000

	if v := q.Get("maxResults"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			maxResults = n
		}
	}

	opts := storagedriver.ListOptions{
		Prefix:    q.Get("prefix"),
		Delimiter: q.Get("delimiter"),
		MaxKeys:   maxResults,
		PageToken: q.Get("pageToken"),
	}

	if queryBool(q, "softDeleted") {
		h.listSoftDeleted(w, r, bucket, &opts)
		return
	}

	// versions=true lists every generation (current + archived), not just the
	// live objects. Real GCS retains prior generations on a versioned bucket.
	listFn := h.bucket.ListObjects
	if queryBool(q, "versions") && h.ext != nil {
		listFn = h.ext.ListObjectGenerations
	}

	result, err := listFn(r.Context(), bucket, opts)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := objectsListResponse{
		Kind:          kindObjects,
		Prefixes:      result.CommonPrefixes,
		NextPageToken: result.NextPageToken,
	}

	for i := range result.Objects {
		out.Items = append(out.Items, toObjectResourceFromInfo(&result.Objects[i], bucket, r))
	}

	writeResource(w, r, out)
}
