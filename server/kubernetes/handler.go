// Package kubernetes serves the HTTP API of the shared Kubernetes data plane.
// The clusters and their state live in providers/kubernetes. This package
// takes the cluster UID off the URL, answers the OpenAPI documents, parses
// the generic registry verbs into engine requests and hands the rest of the
// request to the cluster. Under --enforce-auth the listeners put the
// authenticate stage (Gate) in front of it.
package kubernetes

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// Handler is the HTTP front of one APIServer. The AWS, Azure and GCP servers
// and the Kubernetes listener each mount one over the same APIServer, so a
// kubeconfig from any provider reaches the same clusters.
type Handler struct {
	api *k8s.APIServer
	// listener is set for the Kubernetes listener, which also answers the
	// prefix-less OpenAPI follow-ups.
	listener bool
}

// New returns the HTTP front of api for a cloud port, which serves it under
// /k8s/.
func New(api *k8s.APIServer) *Handler {
	return &Handler{api: api}
}

// NewListener returns the HTTP front of api for the Kubernetes listener. It
// serves what New serves, the /openapi/ documents kubectl fetches by the
// server-relative URLs of the v3 discovery document, and a Kubernetes 404
// Status for every other path.
func NewListener(api *k8s.APIServer) *Handler {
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

	state := h.api.Lookup(uid)
	if state == nil {
		k8sstatus.WriteError(w, cerrors.New(cerrors.NotFound, "k8s api: unknown cluster "+uid))

		return
	}

	// The OpenShift OAuth server (oc login) advertises the cluster's absolute
	// URL, which only this layer knows: the host and the UID.
	base := wire.RequestScheme(r) + "://" + r.Host + k8s.PathPrefix + uid

	// The cluster sees the standard Kubernetes paths (/api/v1/...,
	// /apis/apps/v1/...) without the cluster prefix.
	r.URL.Path = rest

	if state.ServeOAuth(w, r, base) {
		return
	}

	h.serveCluster(w, r, uid, state)
}
