// Package workrequests records and reads OCI work requests in handler tests that
// build one mock instead of a whole provider.
package workrequests

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Registry holds the work requests of an OCI handler test that builds
// one mock instead of a whole provider. Wrap the mock in its API with Chain.
type Registry struct {
	Chain   *intercept.Chain
	records *operations.Mock
}

// New returns an empty registry and the chain that records in it.
func New(opts *config.Options) *Registry {
	records := operations.New(opts.Clock, operations.Limits{})

	return &Registry{Chain: intercept.New(opts, "oci", intercept.WithOperations(records)), records: records}
}

// Get returns the work request id as the poller renders it.
func (w *Registry) Get(id string) (ocirest.WorkRequestBody, bool) {
	op, err := w.records.GetOperation(context.Background(), id)
	if err != nil {
		return ocirest.WorkRequestBody{}, false
	}

	return ocirest.WorkRequest(op), true
}

// List returns the work requests of one compartment, oldest first.
func (w *Registry) List(compartmentID string) []ocirest.WorkRequestBody {
	ops, err := w.records.ListOperations(context.Background(), compartmentID, opdriver.Filter{Kind: opdriver.KindWorkRequest})
	if err != nil {
		return nil
	}

	out := make([]ocirest.WorkRequestBody, 0, len(ops))
	for i := range ops {
		out = append(out, ocirest.WorkRequest(&ops[i]))
	}

	return out
}

// everything is a handler that takes every request, also one the routes of the
// handler it wraps leave to another service.
type everything struct{ server.Handler }

// Routes implements server.Handler.
func (everything) Routes() []server.Route {
	return []server.Route{{
		Service: "oci", Catchall: true, Owns: func(*http.Request) bool { return true }, Codec: ocirest.Codec{},
	}}
}

// Serve serves every request with h through the server's dispatcher, which is
// what gives a request the slot its work request is rendered from.
func Serve(h server.Handler) http.Handler {
	return server.MustNew(servetest.OpenGates("oci"), everything{h})
}
