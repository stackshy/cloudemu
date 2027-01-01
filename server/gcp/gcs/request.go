package gcs

import (
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// downloadAPIPrefix is the media download form of the JSON API path.
const downloadAPIPrefix = "/download" + jsonAPIPrefix

const (
	paramIfMetagenerationMatch    = "ifMetagenerationMatch"
	paramIfMetagenerationNotMatch = "ifMetagenerationNotMatch"
	paramIfGenerationMatch        = "ifGenerationMatch"
	paramIfGenerationNotMatch     = "ifGenerationNotMatch"
	paramGeneration               = "generation"
	paramMaxResults               = "maxResults"
)

// invalidParameterError reports an integer query parameter or header with
// another value.
type invalidParameterError struct {
	// name is the parameter with its kind, such as "query parameter generation".
	name, value string
	// want describes the accepted values.
	want string
}

func (e *invalidParameterError) Error() string {
	return "Invalid value '" + e.value + "' for " + e.name + ": must be " + e.want + "."
}

func (e *invalidParameterError) Unwrap() error {
	return cerrors.NewReason(cerrors.InvalidArgument, storagedriver.GCSReasonInvalidParameter, e.Error())
}

// queryInt64 reads an optional integer query parameter, nil when absent.
func queryInt64(q url.Values, name string) (*int64, error) {
	return optionalInt64("query parameter "+name, q.Get(name))
}

// optionalInt64 parses the value of an optional integer parameter, nil when
// empty; name is the parameter with its kind, for the error.
func optionalInt64(name, v string) (*int64, error) {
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
// selects def. A value above the 32-bit int range is capped, so it stays
// positive where int has 32 bits.
func pageSize(q url.Values, def int) (int, error) {
	v, err := queryInt64(q, paramMaxResults)
	if err != nil {
		return 0, err
	}

	if v == nil || *v == 0 {
		return def, nil
	}

	n := *v
	if n < 0 || n > math.MaxUint32 {
		return 0, &invalidParameterError{
			name: "query parameter " + paramMaxResults, value: q.Get(paramMaxResults), want: "an integer from 0 to 4294967295",
		}
	}

	if n > math.MaxInt32 {
		return math.MaxInt32, nil
	}

	return int(n), nil
}

// int64Param names an optional integer query parameter and where its value goes.
type int64Param struct {
	name string
	dst  **int64
}

// readInt64Params reads the given parameters, stopping at the first one that is
// not an integer.
func readInt64Params(q url.Values, params ...int64Param) error {
	for _, p := range params {
		v, err := queryInt64(q, p.name)
		if err != nil {
			return err
		}

		*p.dst = v
	}

	return nil
}

// bucketPrecondition reads the metageneration conditions of a bucket request.
func bucketPrecondition(q url.Values) (pre storagedriver.GCSPrecondition, err error) {
	err = readInt64Params(q,
		int64Param{paramIfMetagenerationMatch, &pre.IfMetagenerationMatch},
		int64Param{paramIfMetagenerationNotMatch, &pre.IfMetagenerationNotMatch},
	)

	return pre, err
}

// objectPrecondition reads the generation and metageneration conditions of an
// object request. Each is a nil pointer when absent.
func objectPrecondition(q url.Values) (pre storagedriver.GCSPrecondition, err error) {
	err = readInt64Params(q,
		int64Param{paramIfGenerationMatch, &pre.IfGenerationMatch},
		int64Param{paramIfGenerationNotMatch, &pre.IfGenerationNotMatch},
		int64Param{paramIfMetagenerationMatch, &pre.IfMetagenerationMatch},
		int64Param{paramIfMetagenerationNotMatch, &pre.IfMetagenerationNotMatch},
	)

	return pre, err
}

// readPrecondition extracts the conditional-read preconditions. The Go client
// sends them on the JSON metadata request as query params but on the media
// download as x-goog-if-* headers, so both are consulted (query wins).
func readPrecondition(r *http.Request) (storagedriver.GCSPrecondition, error) {
	pre, err := objectPrecondition(r.URL.Query())
	if err != nil {
		return pre, err
	}

	for _, p := range []int64Param{
		{"X-Goog-If-Generation-Match", &pre.IfGenerationMatch},
		{"X-Goog-If-Generation-Not-Match", &pre.IfGenerationNotMatch},
		{"X-Goog-If-Metageneration-Match", &pre.IfMetagenerationMatch},
		{"X-Goog-If-Metageneration-Not-Match", &pre.IfMetagenerationNotMatch},
	} {
		if *p.dst != nil {
			continue
		}

		if *p.dst, err = optionalInt64("header "+p.name, r.Header.Get(p.name)); err != nil {
			return pre, err
		}
	}

	return pre, nil
}

// objectGeneration reads the ?generation object-revision selector; nil (and a
// meaningless generation=0) select the live object.
func objectGeneration(q url.Values) (*int64, error) {
	g, err := queryInt64(q, paramGeneration)
	if g != nil && *g == 0 {
		return nil, err
	}

	return g, err
}

// readSelector reads the generation and preconditions of an object read.
func readSelector(r *http.Request) (gen *int64, pre storagedriver.GCSPrecondition, err error) {
	if gen, err = objectGeneration(r.URL.Query()); err != nil {
		return nil, pre, err
	}

	pre, err = readPrecondition(r)

	return gen, pre, err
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
