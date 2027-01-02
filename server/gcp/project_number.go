package gcp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
)

const (
	projectParam = "project"
	// maxReferenceBody is the largest body searched for references.
	maxReferenceBody = 1 << 20
)

// projectNumbers finds the project a project number names.
type projectNumbers interface {
	IDForNumber(number string) (string, bool)
}

// normalizeProjectNumber lets a request name its project by number wherever it
// may use the ID: where the API names the project in the path, in the project
// query parameter, and in the references of a Compute Engine body. The number is
// replaced with the ID, which is what every service keys on. A signed URL is
// left as it is: its signature covers the path and the query. So is a Firestore
// path: its client matches the document names in an answer with those it sent. And
// so are the logs, sinks and metrics of Cloud Logging, whose bodies and filters
// hold full log names.
func normalizeProjectNumber(d *Drivers) server.Normalizer {
	numbers, ok := d.ResourceManager.(projectNumbers)

	return func(r *http.Request) *http.Request {
		query := r.URL.Query()
		if !ok || query.Has("X-Goog-Signature") || query.Has("Signature") {
			return r
		}

		escaped, inPath := byProjectID(numbers, r.URL.EscapedPath())
		id, inQuery := idOfNumber(numbers, query.Get(projectParam))

		body, inBody := computeBodyByProjectID(numbers, r)
		if !inPath && !inQuery && !inBody {
			return r
		}

		u := *r.URL

		if inPath && !setEscapedPath(&u, escaped) {
			return r
		}

		if inQuery {
			query.Set(projectParam, id)
			u.RawQuery = query.Encode()
		}

		return rewritten(r, &u, body)
	}
}

// rewritten is r with the URL u and, when body is set, that body.
func rewritten(r *http.Request, u *url.URL, body []byte) *http.Request {
	out := r.WithContext(r.Context())
	out.URL = u

	if body != nil {
		out.Body = io.NopCloser(bytes.NewReader(body))
		out.ContentLength = int64(len(body))
	}

	return out
}

// setEscapedPath sets the path of u from its escaped form.
func setEscapedPath(u *url.URL, escaped string) bool {
	path, err := url.PathUnescape(escaped)
	if err != nil {
		return false
	}

	u.Path, u.RawPath = path, escaped

	return true
}

func idOfNumber(numbers projectNumbers, number string) (string, bool) {
	if _, err := strconv.ParseUint(number, 10, 64); err != nil {
		return "", false
	}

	return numbers.IDForNumber(number)
}

// projectSegment is where the escaped path split at "/" names its project:
// right after "projects" behind the API version that starts the path, alone or
// after the name of its API. A bucket or object path has none, whatever an
// object is called.
func projectSegment(segs []string) (int, bool) {
	if i, ok := knativeNamespaceSegment(segs); ok {
		return i, true
	}

	version := 1

	if len(segs) > version && segs[version] == "upload" {
		version++
	}

	if len(segs) > version && slices.Contains(strings.Fields("bigquery compute dns sql storage"), segs[version]) {
		version++
	}

	i := version + 2

	if len(segs) > i+1 && version == 1 && keepsNumber(segs[version], segs[i+1]) {
		return i, false
	}

	return i, len(segs) > i && isAPIVersion(segs[version]) && segs[version+1] == projectsSegment
}

// knativeNamespaceSegment is where a Cloud Run v1 path,
// /apis/{api}/v1/namespaces/{project}/..., names its project.
func knativeNamespaceSegment(segs []string) (int, bool) {
	const api, namespaces, project = 2, 4, 5

	if len(segs) <= project || segs[1] != "apis" || segs[namespaces] != "namespaces" {
		return 0, false
	}

	return project, segs[api] == "serving.knative.dev" || segs[api] == "run.googleapis.com"
}

// keepsNumber reports whether the calls on a collection of a project keep the
// project number the caller sent.
func keepsNumber(version, collection string) bool {
	collection, _, _ = strings.Cut(collection, ":")

	switch collection {
	case "databases": // Firestore
		return true
	case "logs", "sinks", "metrics", "exclusions":
		return version == "v2"
	default:
		return false
	}
}

// byProjectID returns the escaped path with the project number that names the
// project replaced by the project ID.
func byProjectID(numbers projectNumbers, path string) (string, bool) {
	segs := strings.Split(path, "/")

	i, ok := projectSegment(segs)
	if !ok {
		return path, false
	}

	number, verb, hasVerb := strings.Cut(segs[i], ":")

	id, ok := idOfNumber(numbers, number)
	if !ok {
		return path, false
	}

	if hasVerb {
		id += ":" + verb
	}

	segs[i] = id

	return strings.Join(segs, "/"), true
}

// computeReference matches a string that starts as a reference to a Compute
// Engine resource of a project named by number. Another value, such as the name
// of a secret, does not match.
var computeReference = regexp.MustCompile(`^((?:https?://[^/]+/compute/(?:v1|beta)/)?projects/)([0-9]+)(/(?:global|regions|zones)/)`)

// isFreeForm reports whether the field of a Compute body holds the caller's own
// text, which is never a reference: metadata, its item values and the like.
func isFreeForm(field string) bool {
	return slices.Contains([]string{"description", "labels", "metadata", "value"}, field)
}

// computeBodyByProjectID returns the JSON body of a Compute Engine write with
// the project numbers in its references replaced by IDs. A reference there can
// be in one of many fields, and each is looked up by the project's ID. Without a
// number to replace, it returns nil and the request keeps its body.
func computeBodyByProjectID(numbers projectNumbers, r *http.Request) ([]byte, bool) {
	if !hasComputeBody(r) {
		return nil, false
	}

	body, err := io.ReadAll(r.Body)
	// The handler reads the body again, whatever is found here.
	r.Body = io.NopCloser(bytes.NewReader(body))

	if err != nil {
		return nil, false
	}

	var doc any

	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()

	if dec.Decode(&doc) != nil {
		return nil, false
	}

	changed := false
	doc = referencesByProjectID(numbers, doc, &changed)

	if !changed {
		return nil, false
	}

	var out bytes.Buffer

	// The default escapes &, < and > as six bytes each, which can push a body over
	// the limit of its handler.
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)

	err = enc.Encode(doc)

	return out.Bytes(), err == nil
}

// referencesByProjectID replaces the numbers in the references under v and
// sets changed when it did.
func referencesByProjectID(numbers projectNumbers, v any, changed *bool) any {
	switch t := v.(type) {
	case map[string]any:
		for field, e := range t {
			if !isFreeForm(field) {
				t[field] = referencesByProjectID(numbers, e, changed)
			}
		}
	case []any:
		for i := range t {
			t[i] = referencesByProjectID(numbers, t[i], changed)
		}
	case string:
		parts := computeReference.FindStringSubmatch(t)
		if parts == nil {
			break
		}

		if id, ok := idOfNumber(numbers, parts[2]); ok {
			*changed = true

			return parts[1] + id + parts[3] + t[len(parts[0]):]
		}
	}

	return v
}

// hasComputeBody reports whether r writes a Compute Engine body worth reading.
func hasComputeBody(r *http.Request) bool {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		return r.Body != nil && strings.HasPrefix(r.URL.Path, "/compute/") &&
			r.ContentLength > 0 && r.ContentLength <= maxReferenceBody
	default:
		return false
	}
}
