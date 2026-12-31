package gcp

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
)

const projectParam = "project"

// projectNumbers finds the project a project number names.
type projectNumbers interface {
	IDForNumber(number string) (string, bool)
}

// normalizeProjectNumber lets a request name its project by number wherever it
// may use the ID: where the API names the project in the path, and in the
// project query parameter. The number is replaced with the ID, which is what
// every service keys on. A signed URL is left as it is: its signature covers
// the path and the query.
func normalizeProjectNumber(d *Drivers) server.Normalizer {
	numbers, ok := d.ResourceManager.(projectNumbers)

	return func(r *http.Request) *http.Request {
		query := r.URL.Query()
		if !ok || query.Has("X-Goog-Signature") || query.Has("Signature") {
			return r
		}

		escaped, inPath := byProjectID(numbers, r.URL.EscapedPath())
		id, inQuery := idOfNumber(numbers, query.Get(projectParam))

		if !inPath && !inQuery {
			return r
		}

		u := *r.URL

		if inPath {
			path, err := url.PathUnescape(escaped)
			if err != nil {
				return r
			}

			u.Path, u.RawPath = path, escaped
		}

		if inQuery {
			query.Set(projectParam, id)
			u.RawQuery = query.Encode()
		}

		out := r.WithContext(r.Context())
		out.URL = &u

		return out
	}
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
	version := 1

	if len(segs) > version && segs[version] == "upload" {
		version++
	}

	if len(segs) > version && slices.Contains(strings.Fields("bigquery compute dns sql storage"), segs[version]) {
		version++
	}

	i := version + 2

	return i, len(segs) > i && isAPIVersion(segs[version]) && segs[version+1] == projectsSegment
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
