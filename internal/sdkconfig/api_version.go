package sdkconfig

import "strings"

// WithAPIVersion returns rawURL, a URL or a path, with api-version=version when
// it carries none. A test that builds a raw Azure request passes the version the
// SDK of the service sends; a test about api-version itself spells its URL out.
func WithAPIVersion(rawURL, version string) string {
	_, query, found := strings.Cut(rawURL, "?")

	switch {
	case !found:
		return rawURL + "?api-version=" + version
	case strings.Contains("&"+query, "&api-version="):
		return rawURL
	}

	return rawURL + "&api-version=" + version
}
