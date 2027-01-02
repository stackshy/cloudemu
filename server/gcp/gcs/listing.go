package gcs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const defaultMaxObjects = 1000

func (h *Handler) listObjects(w http.ResponseWriter, r *http.Request, bucket string) {
	if r.Method != http.MethodGet {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	q := r.URL.Query()

	maxResults, err := pageSize(q, defaultMaxObjects)
	if err != nil {
		writeErr(w, err)
		return
	}

	opts := storagedriver.ListOptions{
		Prefix:    q.Get("prefix"),
		Delimiter: q.Get("delimiter"),
		MaxKeys:   maxResults,
		PageToken: q.Get("pageToken"),

		StartOffset:              q.Get("startOffset"),
		EndOffset:                q.Get("endOffset"),
		MatchGlob:                q.Get("matchGlob"),
		IncludeTrailingDelimiter: queryBool(q, "includeTrailingDelimiter"),
	}

	opts.IncludeACLs = h.wantsObjectACL(r)

	if queryBool(q, "softDeleted") {
		h.listSoftDeleted(w, r, bucket, &opts)
		return
	}

	// versions=true lists every generation (current + archived), not just the
	// live objects. Real GCS retains prior generations on a versioned bucket.
	listFn := h.bucket.ListObjects
	if queryBool(q, "versions") {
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
		item := toObjectResourceFromInfo(&result.Objects[i], bucket, r)
		if err := h.addListedACL(r, &result.Objects[i], &item); err != nil {
			writeErr(w, err)
			return
		}

		out.Items = append(out.Items, item)
	}

	writeResource(w, r, out)
}
