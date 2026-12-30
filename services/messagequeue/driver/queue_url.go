package driver

import (
	"net/url"
	"strings"
)

// SplitQueueURL returns the parts of a queue URL, scheme://host/account/name.
// Any other shape is not a queue URL, including one with a query or fragment.
func SplitQueueURL(queueURL string) (host, account, name string, ok bool) {
	u, err := url.Parse(queueURL)
	if err != nil || u.Host == "" || !pathOnly(u) {
		return "", "", "", false
	}

	account, name, ok = strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	if !ok || account == "" || name == "" || strings.Contains(name, "/") {
		return "", "", "", false
	}

	return u.Host, account, name, true
}

// pathOnly reports whether u has no user, query or fragment.
func pathOnly(u *url.URL) bool {
	return u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}
