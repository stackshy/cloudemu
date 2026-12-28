// Package kubernetes serves the HTTP API of the shared Kubernetes data plane.
// The clusters and their state live in providers/kubernetes, an engine that
// speaks no HTTP. This package takes the cluster UID off the URL, answers the
// OpenAPI documents and OpenShift's OAuth server, parses every other request
// for the engine and writes its answer: an object, a Table, a watch stream or
// an exec session. NewServer puts the gates in front of it, and Mounted puts
// that server on the port of a cloud.
package kubernetes

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// API is the Kubernetes engine the handler serves. *k8s.APIServer implements it.
type API interface {
	Do(ctx context.Context, cluster string, req k8s.Request) (*k8s.Result, error)
	Watch(ctx context.Context, cluster string, req k8s.Request) (k8s.Watch, error)
	Exec(ctx context.Context, cluster string, req k8s.ExecRequest, open func() (k8s.Streams, error)) error
	Discovery(ctx context.Context, cluster string) (k8s.Discovery, error)
	Lookup(uid string) *k8s.ClusterState
	Credentials(uid string) (k8sdriver.ClusterCredentials, bool)
	VerifyToken(uid, token string) bool
	OAuthTokenUser(uid, token string) string
	Login(uid, user, password string) (token string, ok bool)
	Clock() config.Clock
}

// Handler is the HTTP front of one APIServer. NewServer puts the gates in front
// of it.
type Handler struct{ api API }

// New returns the HTTP front of api, without authentication: the clusters under
// /k8s/, the /openapi/ documents kubectl fetches by the server-relative URLs of
// the v3 discovery document, and a Kubernetes 404 Status for every other path.
func New(api API) *Handler {
	return &Handler{api: api}
}

// openAPIPrefix roots the OpenAPI documents on the Kubernetes listener.
const openAPIPrefix = "/openapi/"

// routeService is the service name of the Kubernetes routes.
const routeService = "kubernetes"

// Routes declares /k8s/, /openapi/ and a catch-all: a Kubernetes server serves
// nothing else, so any other path gets the Kubernetes 404 Status from this
// handler.
func (*Handler) Routes() []server.Route {
	return server.WithCodec(k8sstatus.Codec{}, []server.Route{
		{Service: routeService, Match: server.Match{PathPrefix: k8s.PathPrefix}},
		{Service: routeService, Match: server.Match{PathPrefix: openAPIPrefix}},
		{Service: routeService, Catchall: true, Owns: everyPath},
	})
}

// everyPath claims every request on the Kubernetes listener.
func everyPath(*http.Request) bool { return true }

// ServeHTTP peels off /k8s/{uid} and dispatches the rest of the URL into the
// matching cluster. Unknown UIDs return 404 in the Kubernetes Status shape so
// client-go decodes the error correctly.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// OpenAPI requests may arrive without the /k8s/<uid> prefix, so answer them
	// here before the UID dispatch (which would 404 on the missing cluster
	// segment).
	if h.serveOpenAPI(w, r) {
		return
	}

	uid, rest, ok := clusterPath(r.URL.Path)
	if !ok {
		k8sstatus.WriteError(w, cerrors.New(cerrors.NotFound, "cluster UID missing from path"))

		return
	}

	cluster, known := h.api.Credentials(uid)
	if !known {
		k8sstatus.WriteError(w, cerrors.New(cerrors.NotFound, "unknown cluster "+uid))

		return
	}

	// The cluster sees the standard Kubernetes paths (/api/v1/...,
	// /apis/apps/v1/...) without the cluster prefix.
	r.URL.Path = rest

	if cluster.Flavor == k8sdriver.FlavorOpenShift && isOAuthPath(rest) {
		h.serveOAuth(w, r, uid, wire.RequestScheme(r)+"://"+r.Host+k8s.PathPrefix+uid)

		return
	}

	h.serveCluster(w, r, uid)
}
