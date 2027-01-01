package gcp

import (
	"net/http"
	"path"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/gcp/iam"
	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
)

// discoveryPrefix roots the Discovery API documents.
const discoveryPrefix = "/discovery/v1/apis"

// isPublicPath reports whether a request is served without credentials: a POST
// to the token endpoint (a caller cannot hold a token before it gets one), API
// discovery, a GET of service-account public keys and the /_cloudemu control
// plane (it has its own admin token). GCS signed URLs are not exempt: the
// emulator does not verify their signatures, so exempting them would let any
// request through.
func isPublicPath(method, p string) bool {
	// A non-canonical path ("/a/../b", "//x") is never exempt.
	if path.Clean(p) != p {
		return false
	}

	if oauth.IsTokenPath(p) {
		return method == http.MethodPost
	}

	if iam.IsPublicKeyPath(p) {
		return method == http.MethodGet
	}

	return p == "/$discovery/rest" ||
		p == discoveryPrefix || strings.HasPrefix(p, discoveryPrefix+"/") ||
		strings.HasPrefix(p, "/_cloudemu/")
}
