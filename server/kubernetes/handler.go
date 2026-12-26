// Package kubernetes serves the HTTP API of the shared Kubernetes data plane.
// The clusters and their state live in providers/kubernetes, an engine that
// speaks no HTTP. This package takes the cluster UID off the URL, answers the
// OpenAPI documents and OpenShift's OAuth server, parses every other request
// for the engine and writes its answer: an object, a Table, a watch stream or
// an exec session. Under --enforce-auth the listeners put the
// authenticate stage (Gate) in front of it.
package kubernetes

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// API is the Kubernetes engine the handler serves. *k8s.APIServer implements it.
type API interface {
	Do(ctx context.Context, cluster string, req k8s.Request) (*k8s.Result, error)
	Watch(ctx context.Context, cluster string, req k8s.Request) (k8s.Watch, error)
	Exec(ctx context.Context, cluster string, req k8s.ExecRequest, open func() (k8s.Streams, error)) error
	Discovery(ctx context.Context, cluster string) (k8s.Discovery, error)
	Lookup(uid string) *k8s.ClusterState
	Credentials(uid string) (k8s.ClusterCredentials, bool)
	OAuthTokenUser(uid, token string) string
	MintOAuthToken(uid, user string) string
}

// Handler is the HTTP front of one APIServer. The AWS, Azure and GCP servers
// and the Kubernetes listener each mount one over the same APIServer, so a
// kubeconfig from any provider reaches the same clusters.
type Handler struct {
	api API
	// listener is set for the Kubernetes listener, which also answers the
	// prefix-less OpenAPI follow-ups.
	listener bool
}

// New returns the HTTP front of api for a cloud port, which serves it under
// /k8s/.
func New(api API) *Handler {
	return &Handler{api: api}
}

// NewListener returns the HTTP front of api for the Kubernetes listener. It
// serves what New serves, the /openapi/ documents kubectl fetches by the
// server-relative URLs of the v3 discovery document, and a Kubernetes 404
// Status for every other path.
func NewListener(api API) *Handler {
	return &Handler{api: api, listener: true}
}

// Matches reports whether r is rooted under the /k8s/ prefix. The cloud
// servers use it to route requests into the data plane.
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, k8s.PathPrefix)
}

// openAPIPrefix roots the OpenAPI documents on the Kubernetes listener.
const openAPIPrefix = "/openapi/"

// routeService is the service name of the Kubernetes routes.
const routeService = "kubernetes"

// Routes declares /k8s/ and, on the Kubernetes listener, /openapi/ and a
// catch-all: the listener serves nothing else, so any other path gets the
// Kubernetes 404 Status from this handler.
func (h *Handler) Routes() []server.Route {
	routes := []server.Route{{Service: routeService, Match: server.Match{PathPrefix: k8s.PathPrefix}}}

	if h.listener {
		routes = append(routes,
			server.Route{Service: routeService, Match: server.Match{PathPrefix: openAPIPrefix}},
			server.Route{Service: routeService, Catchall: true, Owns: everyPath},
		)
	}

	return routes
}

// everyPath claims every request on the Kubernetes listener.
func everyPath(*http.Request) bool { return true }

// ServeHTTP peels off /k8s/{uid} and dispatches the rest of the URL into the
// matching cluster. Unknown UIDs return 404 in the Kubernetes Status shape so
// client-go decodes the error correctly.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// OpenAPI is cluster-independent and its v3 serverRelativeURL follow-ups
	// arrive without the /k8s/<uid> prefix, so answer them here before the UID
	// dispatch (which would 404 on the missing cluster segment).
	if serveOpenAPI(w, r, h.openAPIVersion(r.URL.Path)) {
		return
	}

	uid, rest, ok := clusterPath(r.URL.Path)
	if !ok {
		k8sstatus.WriteError(w, cerrors.New(cerrors.NotFound, "k8s api: cluster UID missing from path"))

		return
	}

	cluster, known := h.api.Credentials(uid)
	if !known {
		k8sstatus.WriteError(w, cerrors.New(cerrors.NotFound, "k8s api: unknown cluster "+uid))

		return
	}

	// The cluster sees the standard Kubernetes paths (/api/v1/...,
	// /apis/apps/v1/...) without the cluster prefix.
	r.URL.Path = rest

	if cluster.Flavor == k8s.FlavorOpenShift && isOAuthPath(rest) {
		h.serveOAuth(w, r, uid, wire.RequestScheme(r)+"://"+r.Host+k8s.PathPrefix+uid)

		return
	}

	h.serveCluster(w, r, uid)
}
