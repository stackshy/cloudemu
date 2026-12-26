package ocirest

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Codec writes the errors of the OCI REST APIs.
type Codec struct{}

// OCI is the codec of every OCI service.
var OCI Codec //nolint:gochecknoglobals // an immutable codec

// WriteError writes err as OCI answers it.
func (Codec) WriteError(w http.ResponseWriter, r *http.Request, err error) {
	WriteDriverError(w, r, err)
}

// WriteNotImplemented answers an operation cloudemu does not have.
func (c Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	c.WriteError(w, r, wire.NotImplementedError(r))
}
