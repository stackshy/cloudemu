package bigtableadmin

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// routeService is the API the gRPC services belong to, as the REST routes name it.
const routeService = "bigtableadmin"

// Handler declares the gRPC services to the server of the GCP port, whose
// stages every call runs (see server/grpc.Pipeline). The gRPC transport then
// calls the servers Register attached.
type Handler struct{}

// NewHandler returns the handler that declares the services.
func NewHandler() *Handler { return &Handler{} }

// Routes implements server.Handler.
func (*Handler) Routes() []server.Route {
	names := serviceNames()
	routes := make([]server.Route, 0, len(names))

	for _, name := range names {
		routes = append(routes, server.Route{Service: routeService, Match: server.Match{GRPCService: name}})
	}

	return server.WithCodec(gcprest.OnePlatform, routes)
}

// ServeHTTP implements server.Handler. No HTTP request reaches a gRPC route.
func (*Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	gcprest.OnePlatform.WriteNotImplemented(w, r)
}
