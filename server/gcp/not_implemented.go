package gcp

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// writeNotImplemented answers a request no route claims with Google's 501
// UNIMPLEMENTED envelope.
func writeNotImplemented(w http.ResponseWriter, r *http.Request) {
	gcprest.WriteCErr(w, cerrors.Newf(cerrors.Unimplemented, "cloudemu does not implement %s %s.", r.Method, r.URL.Path))
}
