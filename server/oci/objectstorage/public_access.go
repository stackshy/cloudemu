package objectstorage

import (
	"context"
	"net/http"
)

// anonymousKey marks a request the authenticate stage let through without
// credentials.
type anonymousKey struct{}

// IsAnonymousRead reports whether r is a read a public bucket may serve
// without credentials: GetObject, HeadObject or ListObjects.
func IsAnonymousRead(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}

	rt, ok := parsePath(r.URL.Path)
	if !ok || rt.PARToken != "" || rt.Bucket == "" || rt.Sub != subObjects {
		return false
	}

	return rt.Rest != "" || r.Method == http.MethodGet
}

// Anonymous marks r as made without credentials. The handler then serves it
// only if the bucket's public access allows the read.
func Anonymous(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), anonymousKey{}, true))
}

func isAnonymous(ctx context.Context) bool {
	v, _ := ctx.Value(anonymousKey{}).(bool)
	return v
}

// publicReadOK applies the bucket's public access to an anonymous request and
// writes the error when it does not allow the read.
func (h *Handler) publicReadOK(w http.ResponseWriter, r *http.Request, rt *route) bool {
	if !isAnonymous(r.Context()) {
		return true
	}

	if err := h.extras.AllowAnonymousRead(r.Context(), rt.Bucket, rt.Rest == ""); err != nil {
		writeDriverError(w, r, err)
		return false
	}

	return true
}
