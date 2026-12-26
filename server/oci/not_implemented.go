package oci

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
)

// writeNotImplemented answers a request no route claims with OCI's 501
// NotImplemented error and a request id.
func writeNotImplemented(w http.ResponseWriter, r *http.Request) {
	ocirest.WriteError(w, r, http.StatusNotImplemented, "NotImplemented",
		"cloudemu does not implement "+r.Method+" "+r.URL.Path+".")
}
