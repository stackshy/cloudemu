package s3

import (
	"encoding/xml"
	"net/http"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

func (h *Handler) putObjectTagging(w http.ResponseWriter, r *http.Request, bucket, key string) {
	var body tagging
	if err := xml.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MalformedXML", "could not parse request body"))
		return
	}

	tags, err := tagSetMap(body.TagSet)
	if err != nil {
		writeErr(w, err)
		return
	}

	versionID := r.URL.Query().Get("versionId")

	if versionID != "" && h.versionTags != nil {
		err = h.versionTags.PutObjectVersionTagging(r.Context(), bucket, key, versionID, tags)
	} else {
		err = h.bucket.PutObjectTagging(r.Context(), bucket, key, tags)
	}

	if taggingFailed(w, err, versionID) {
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *Handler) getObjectTagging(w http.ResponseWriter, r *http.Request, bucket, key string) {
	var (
		tags map[string]string
		err  error
	)

	versionID := r.URL.Query().Get("versionId")

	if versionID != "" && h.versionTags != nil {
		tags, err = h.versionTags.GetObjectVersionTagging(r.Context(), bucket, key, versionID)
	} else {
		tags, err = h.bucket.GetObjectTagging(r.Context(), bucket, key)
	}

	if taggingFailed(w, err, versionID) {
		return
	}

	resp := tagging{Xmlns: xmlns}
	// Sort keys for a deterministic response ordering.
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	for _, k := range keys {
		resp.TagSet = append(resp.TagSet, tagXML{Key: k, Value: tags[k]})
	}

	wire.WriteXML(w, http.StatusOK, resp)
}

func (h *Handler) deleteObjectTagging(w http.ResponseWriter, r *http.Request, bucket, key string) {
	var err error

	versionID := r.URL.Query().Get("versionId")

	if versionID != "" && h.versionTags != nil {
		err = h.versionTags.DeleteObjectVersionTagging(r.Context(), bucket, key, versionID)
	} else {
		err = h.bucket.DeleteObjectTagging(r.Context(), bucket, key)
	}

	if taggingFailed(w, err, versionID) {
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// taggingFailed writes the error of an object tagging call and reports whether
// there was one. Without one it names the version the call was about.
func taggingFailed(w http.ResponseWriter, err error, versionID string) bool {
	switch {
	case err == nil:
		if versionID != "" {
			w.Header().Set("X-Amz-Version-Id", versionID)
		}

		return false
	case writeDeleteMarker(w, err, versionID):
	default:
		writeErr(w, err)
	}

	return true
}
