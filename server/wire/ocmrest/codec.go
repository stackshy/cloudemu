package ocmrest

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Codec writes the errors of the OpenShift Cluster Manager API.
type Codec struct{}

// OCM is the codec of the OCM API.
var OCM Codec //nolint:gochecknoglobals // an immutable codec

// WriteError writes err as OCM answers it.
func (Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) { WriteCErr(w, err) }

// WriteNotImplemented answers an endpoint cloudemu does not have.
func (Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	WriteCErr(w, wire.NotImplementedError(r))
}
