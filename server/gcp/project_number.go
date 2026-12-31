package gcp

import (
	"net/http"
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
// may use the ID: in "/v1/projects/{p}/..." and in the project query parameter.
// The number is replaced with the ID, which is what every service keys on.
func normalizeProjectNumber(d *Drivers) server.Normalizer {
	numbers, ok := d.ResourceManager.(projectNumbers)

	return func(r *http.Request) *http.Request {
		if !ok {
			return r
		}

		path, inPath := byProjectID(numbers, r.URL.Path)
		query := r.URL.Query()
		id, inQuery := idOfNumber(numbers, query.Get(projectParam))

		if !inPath && !inQuery {
			return r
		}

		u := *r.URL
		u.Path, u.RawPath = path, ""

		if escaped, found := byProjectID(numbers, r.URL.RawPath); found {
			u.RawPath = escaped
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

// byProjectID returns path with the project number that follows "projects"
// replaced by the project ID.
func byProjectID(numbers projectNumbers, path string) (string, bool) {
	segs := strings.Split(path, "/")

	for i := 1; i+1 < len(segs); i++ {
		if segs[i] != projectsSegment || !isAPIVersion(segs[i-1]) {
			continue
		}

		number, verb, hasVerb := strings.Cut(segs[i+1], ":")

		id, ok := idOfNumber(numbers, number)
		if !ok {
			return path, false
		}

		if hasVerb {
			id += ":" + verb
		}

		segs[i+1] = id

		return strings.Join(segs, "/"), true
	}

	return path, false
}
