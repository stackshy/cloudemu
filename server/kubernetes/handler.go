// Package kubernetes serves the HTTP API of the shared Kubernetes data plane.
// The clusters and their state live in providers/kubernetes. This package
// takes the cluster UID off the URL, answers the OpenAPI documents and hands
// the rest of the request to the cluster. Under --enforce-auth the listeners
// put the authenticate stage (Gate) in front of it.
package kubernetes

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// Handler is the HTTP front of one APIServer. The AWS, Azure and GCP servers
// and the Kubernetes listener each mount one over the same APIServer, so a
// kubeconfig from any provider reaches the same clusters.
type Handler struct {
	api *k8s.APIServer
}

// New returns the HTTP front of api.
func New(api *k8s.APIServer) *Handler {
	return &Handler{api: api}
}

// Matches reports whether r is rooted under the /k8s/ prefix. The cloud
// servers use it to route requests into the data plane.
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, k8s.PathPrefix)
}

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

	state.ServeHTTP(w, r)
}
