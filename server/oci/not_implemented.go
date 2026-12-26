package oci

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
)

// writeNotImplemented answers a request no route claims with OCI's 501
// NotImplemented error and a request id.
func writeNotImplemented(w http.ResponseWriter, r *http.Request) {
	ocirest.WriteDriverError(w, r, cerrors.Newf(cerrors.Unimplemented, "cloudemu does not implement %s %s.", r.Method, r.URL.Path))
}
