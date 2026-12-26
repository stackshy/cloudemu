package gcp

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
)

const googleapisSuffix = ".googleapis.com"

// NormalizeAlias resolves the opt-in path alias before routing. When the first
// path segment ends in ".googleapis.com" it returns a request without that
// segment, with the host recorded as the API hint of sharedpath. Any other
// request is returned as it is.
func NormalizeAlias(r *http.Request) *http.Request {
	host, rest, ok := splitAlias(r.URL.Path)
	if !ok {
		return r
	}

	out := r.WithContext(sharedpath.WithHost(r.Context(), host))
	u := *r.URL
	u.Path = rest

	if u.RawPath != "" {
		if _, rawRest, rawOK := splitAlias(u.RawPath); rawOK {
			u.RawPath = rawRest
		} else {
			u.RawPath = ""
		}
	}

	out.URL = &u

	return out
}

// splitAlias splits "/<host>.googleapis.com/rest" into the host and "/rest".
// It reports false for any path whose first segment is not a googleapis host.
func splitAlias(path string) (host, rest string, ok bool) {
	if len(path) < len(googleapisSuffix)+1 || path[0] != '/' {
		return "", "", false
	}

	seg := path[1:]
	rest = "/"

	if i := strings.IndexByte(seg, '/'); i >= 0 {
		seg, rest = seg[:i], seg[i:]
	}

	if len(seg) <= len(googleapisSuffix) || !strings.HasSuffix(strings.ToLower(seg), googleapisSuffix) {
		return "", "", false
	}

	return seg, rest, true
}
