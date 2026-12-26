package gcs

import (
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// downloadAPIPrefix is the media download form of the JSON API path.
const downloadAPIPrefix = "/download" + jsonAPIPrefix

const (
	paramIfMetagenerationMatch    = "ifMetagenerationMatch"
	paramIfMetagenerationNotMatch = "ifMetagenerationNotMatch"
	paramMaxResults               = "maxResults"

	// reasonInvalidParameter is the GCS error reason for a bad URL parameter.
	reasonInvalidParameter = "invalidParameter"
)

// invalidParameterError reports an integer query parameter with another value.
type invalidParameterError struct {
	name, value string
	// want describes the accepted values.
	want string
}

func (e *invalidParameterError) Error() string {
	return "Invalid value '" + e.value + "' for query parameter " + e.name + ": must be " + e.want + "."
}

// queryInt64 reads an optional integer query parameter, nil when absent.
func queryInt64(q url.Values, name string) (*int64, error) {
	v := q.Get(name)
	if v == "" {
		return nil, nil //nolint:nilnil // an absent parameter is not an error
	}

	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return nil, &invalidParameterError{name: name, value: v, want: "an integer"}
	}

	return &n, nil
}

// pageSize reads maxResults, an unsigned 32-bit integer; an absent or zero one
// selects def.
func pageSize(q url.Values, def int) (int, error) {
	n, err := queryInt64(q, paramMaxResults)
	if err != nil {
		return 0, err
	}

	if n == nil || *n == 0 {
		return def, nil
	}

	if *n < 0 || *n > math.MaxUint32 {
		return 0, &invalidParameterError{
			name: paramMaxResults, value: q.Get(paramMaxResults), want: "an integer from 0 to 4294967295",
		}
	}

	return int(*n), nil
}

// bucketPrecondition reads the metageneration conditions of a bucket request.
func bucketPrecondition(q url.Values) (pre storagedriver.GCSPrecondition, err error) {
	if pre.IfMetagenerationMatch, err = queryInt64(q, paramIfMetagenerationMatch); err != nil {
		return pre, err
	}

	pre.IfMetagenerationNotMatch, err = queryInt64(q, paramIfMetagenerationNotMatch)

	return pre, err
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
