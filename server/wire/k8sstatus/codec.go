package k8sstatus

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Codec writes the errors of the Kubernetes API as a metav1.Status.
type Codec struct{}

// WriteError writes err as an API server answers it.
func (Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) { WriteError(w, err) }

// WriteNotImplemented answers an endpoint cloudemu does not have.
func (Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	WriteError(w, wire.NotImplementedError(r))
}
