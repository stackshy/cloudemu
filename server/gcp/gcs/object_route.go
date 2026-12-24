package gcs

import (
	"net/http"
	"net/url"
	"strings"
)

const (
	verbCompose   = "compose"
	verbRewriteTo = "rewriteTo"
	verbCopyTo    = "copyTo"
	verbRestore   = "restore"

	// copyTailSegments is the minimum number of segments after a copy verb:
	// b/{dstBucket}/o/{dstObject}.
	copyTailSegments = 4
)

// objectVerb is an object sub-resource operation recognized in a request path.
type objectVerb struct {
	name   string
	object string
	// tail holds the decoded segments following a rewriteTo/copyTo verb.
	tail []string
}

// objectVerbRoute finds a compose/restore/rewriteTo/copyTo verb in the object part of a
// JSON API path. The raw (still percent-encoded) path is consulted so that an
// object literally named "a/compose/b", sent as a%2Fcompose%2Fb, stays one
// segment and is not mistaken for a verb. A verb is also only recognized in its
// real position (compose last, rewriteTo/copyTo followed by b/{bucket}/o/{key}).
func objectVerbRoute(r *http.Request) (objectVerb, bool) {
	_, tail, found := strings.Cut(r.URL.EscapedPath(), "/o/")
	if !found || r.Method != http.MethodPost {
		return objectVerb{}, false
	}

	segs := strings.Split(tail, "/")

	for i := 1; i < len(segs); i++ {
		if isVerbAt(segs, i) {
			return verbFor(segs[i], segs, i)
		}
	}

	return objectVerb{}, false
}

// isVerbAt reports whether segs[i] is a verb in its real position.
func isVerbAt(segs []string, i int) bool {
	switch segs[i] {
	case verbCompose, verbRestore:
		return i == len(segs)-1
	case verbRewriteTo, verbCopyTo:
		return len(segs)-i > copyTailSegments && segs[i+1] == "b" && segs[i+3] == "o"
	default:
		return false
	}
}

func verbFor(name string, segs []string, i int) (objectVerb, bool) {
	object, ok := unescapeSegments(segs[:i])
	if !ok {
		return objectVerb{}, false
	}

	tail, ok := unescapeSegments(segs[i+1:])
	if !ok {
		return objectVerb{}, false
	}

	return objectVerb{name: name, object: strings.Join(object, "/"), tail: tail}, true
}

func unescapeSegments(segs []string) ([]string, bool) {
	out := make([]string, len(segs))

	for i, s := range segs {
		u, err := url.PathUnescape(s)
		if err != nil {
			return nil, false
		}

		out[i] = u
	}

	return out, true
}
