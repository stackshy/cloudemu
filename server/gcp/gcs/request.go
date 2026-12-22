package gcs

import (
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// downloadAPIPrefix is the media download form of the JSON API path.
const downloadAPIPrefix = "/download" + jsonAPIPrefix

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

// knownFields reports whether every name in a `fields` selector exists on the
// resource, as GCS rejects an unknown field.
func knownFields(v any, selector string) bool {
	if decoded, err := url.QueryUnescape(selector); err == nil {
		selector = decoded
	}

	return selector == "" || selectorFits(reflect.TypeOf(v), selector)
}

func selectorFits(t reflect.Type, selector string) bool {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
	}

	// Maps and verbatim JSON accept any member name.
	if t.Kind() != reflect.Struct {
		return true
	}

	for _, part := range splitSelector(selector) {
		name, rest := splitMember(part)

		if name = strings.TrimSpace(name); name == "*" {
			continue
		}

		field, ok := jsonField(t, name)
		if !ok || (rest != "" && !selectorFits(field, rest)) {
			return false
		}
	}

	return true
}

// splitMember splits "a/b" or "a(b,c)" into the member name and its
// sub-selector.
func splitMember(part string) (name, rest string) {
	i := strings.IndexAny(part, "/(")
	if i < 0 {
		return part, ""
	}

	rest = part[i+1:]
	if part[i] == '(' {
		rest = strings.TrimSuffix(rest, ")")
	}

	return part[:i], rest
}

// splitSelector splits on the commas outside parentheses.
func splitSelector(selector string) []string {
	var (
		parts []string
		depth int
		start int
	)

	for i, c := range selector {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, selector[start:i])
				start = i + 1
			}
		}
	}

	return append(parts, selector[start:])
}

func jsonField(t reflect.Type, name string) (reflect.Type, bool) {
	for i := range t.NumField() {
		tag, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if tag == name {
			return t.Field(i).Type, true
		}
	}

	return nil, false
}
