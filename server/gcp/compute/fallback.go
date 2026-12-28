package compute

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// Fallback claims any /compute/v1/ request that no real compute-space handler
// (instances, networks, load balancing, …) matched, and answers with a proper
// GCP JSON error envelope instead of the dispatcher's bare-text 501 with the
// wrong Content-Type.
type Fallback struct{}

// NewFallback returns the compute-space catch-all handler.
func NewFallback() *Fallback { return &Fallback{} }

// claims reports whether the request targets the compute API URL space.
func (*Fallback) claims(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, gcprest.BasePrefix)
}

// Routes declares every compute path; the routes of the implemented resource
// types are more specific.
func (h *Fallback) Routes() []server.Route {
	return server.WithCodec(gcprest.LegacyAPI, sharedpath.Routes(sharedpath.Compute, h.claims,
		gcprest.BasePrefix+"**",
	))
}

// ServeHTTP writes a GCP-style JSON 501 for an unimplemented compute path.
func (*Fallback) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "not implemented: "+r.Method+" "+r.URL.Path))
}
