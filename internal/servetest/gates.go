package servetest

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// OpenGates are gates that let every request through, for a test that serves
// a few handlers without the rest of their cloud. ns run on every request
// before it is routed.
func OpenGates(cloud string, ns ...server.Normalizer) server.Gates {
	const scheme server.AuthScheme = "open"

	return server.Gates{
		Cloud: cloud, Clock: config.RealClock{}, Codec: plainCodec{}, Normalizers: ns,
		DefaultAuth: scheme, Authenticators: map[server.AuthScheme]server.Authenticator{scheme: openAuth{}},
		Admit: server.NoAdmission{}, Scope: requestScope{}, Authorize: openAuth{},
		Containers: server.NoContainers{}, Locks: server.NoLocks{}, Audit: noRecords{},
	}
}

// openAuth accepts every caller.
type openAuth struct{}

func (openAuth) Scope(*http.Request, *server.Call) error { return nil }

func (openAuth) Authenticate(r *http.Request, _ *server.Call) (context.Context, error) {
	return r.Context(), nil
}

func (openAuth) Authorize(r *http.Request, _ *server.Call) (context.Context, error) {
	return r.Context(), nil
}

// requestScope leaves the scope of the request context as it is.
type requestScope struct{}

func (requestScope) Resolve(r *http.Request, c *server.Call) (context.Context, scope.Request, error) {
	c.Resource = r.URL.Path
	req, _ := scope.FromContext(r.Context())

	return r.Context(), req, nil
}

type noRecords struct{}

func (noRecords) Records(server.Stage) bool { return false }

func (noRecords) Begin(*http.Request, *server.Call) func(server.Result) {
	return func(server.Result) {}
}

// plainCodec writes errors as text.
type plainCodec struct{}

func (plainCodec) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	http.Error(w, err.Error(), http.StatusBadRequest)
}

func (plainCodec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	http.Error(w, r.Method+" "+r.URL.Path+" is not implemented", http.StatusNotImplemented)
}
