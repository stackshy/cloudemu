package gcs

import (
	"net/http"

	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// defaultMaxObjects is the objects.list page size when maxResults is unset.
const defaultMaxObjects = 1000

// listObjects serves objects.list.
func (h *Handler) listObjects(w http.ResponseWriter, r *http.Request, bucket string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	q := r.URL.Query()

	maxResults, err := pageSize(q, defaultMaxObjects)
	if err != nil {
		writePreconditionOrErr(w, err)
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
		item := toObjectResourceFromInfo(&result.Objects[i], bucket, r)
		h.withObjectACL(r, &item)
		out.Items = append(out.Items, item)
	}

	writeResource(w, r, out)
}
