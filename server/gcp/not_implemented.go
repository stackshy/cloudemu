package gcp

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// writeNotImplemented answers a request no route claims with Google's 501
// UNIMPLEMENTED envelope.
func writeNotImplemented(w http.ResponseWriter, r *http.Request) {
	gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented",
		"cloudemu does not implement "+r.Method+" "+r.URL.Path+".")
}
