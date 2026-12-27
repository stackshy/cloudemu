package gcs

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// downloadAPIPrefix is the media download form of the JSON API path.
const downloadAPIPrefix = "/download" + jsonAPIPrefix

// IsJSONAPIPath reports whether path is on the JSON API: its metadata, upload,
// resumable upload or download form.
func IsJSONAPIPath(path string) bool {
	return strings.HasPrefix(path, jsonAPIPrefix) || strings.HasPrefix(path, downloadAPIPrefix) ||
		strings.HasPrefix(strings.TrimPrefix(path, resumablePathPrefix), uploadAPIPrefix)
}

// queryBool reads a boolean query parameter; gcloud sends "True".
func queryBool(q url.Values, name string) bool {
	v, err := strconv.ParseBool(q.Get(name))

	return err == nil && v
}

// fromDownloadPath maps /download/storage/v1/... onto the JSON API path.
func fromDownloadPath(r *http.Request) *http.Request {
	if !strings.HasPrefix(r.URL.Path, downloadAPIPrefix) {
		return r
	}

	r2 := r.Clone(r.Context())
	r2.URL.Path = strings.TrimPrefix(r.URL.Path, "/download")
	r2.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, "/download")

	return r2
}

// corsPreflight answers an OPTIONS request on the XML endpoint from the
// bucket's CORS rules; a non-matching preflight gets no CORS headers.
func (h *Handler) corsPreflight(w http.ResponseWriter, r *http.Request, bucket string) {
	origin, method := r.Header.Get("Origin"), r.Header.Get("Access-Control-Request-Method")

	for _, rule := range h.corsView(r.Context(), bucket) {
		if !matchesAny(rule.Origin, origin) || !matchesAny(rule.Method, method) {
			continue
		}

		hdr := w.Header()
		hdr.Set("Access-Control-Allow-Origin", origin)
		hdr.Set("Access-Control-Allow-Methods", strings.Join(rule.Method, ", "))

		if len(rule.ResponseHeader) > 0 {
			hdr.Set("Access-Control-Allow-Headers", strings.Join(rule.ResponseHeader, ", "))
		}

		hdr.Set("Access-Control-Max-Age", strconv.Itoa(rule.MaxAgeSeconds))

		break
	}

	w.WriteHeader(http.StatusOK)
}

func matchesAny(allowed []string, v string) bool {
	return v != "" && (slices.Contains(allowed, "*") || slices.Contains(allowed, v))
}
