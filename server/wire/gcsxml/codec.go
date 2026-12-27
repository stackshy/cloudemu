package gcsxml

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// Codec writes the errors of the Cloud Storage XML API.
type Codec struct{}

// WriteError writes err as the XML API answers it.
func (Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) { WriteCErr(w, err) }

// WriteNotImplemented answers a request cloudemu does not serve.
func (Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	WriteCErr(w, wire.NotImplementedError(r))
}

// RefuseProject returns the refusal of p, as the JSON API words it.
func (Codec) RefuseProject(p *gcprest.MissingProject) error {
	return gcprest.StorageAPI.RefuseProject(p)
}
