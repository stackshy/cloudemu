// Package ocm implements the Red Hat OpenShift Cluster Manager (OCM) REST API
// that the `rosa` CLI and OCM SDK drive — the /api/clusters_mgmt/v1 cluster
// surface plus the SSO token endpoint. It is a server.Handler registered on the
// AWS server (ROSA is AWS-hosted); its paths (/api/clusters_mgmt/, /auth/realms/)
// are disjoint from every AWS SDK path, so registration is collision-free.
//
// Coverage:
//
//	POST   /auth/realms/{realm}/protocol/openid-connect/token          — SSO token (rosa login)
//	POST   /api/clusters_mgmt/v1/clusters                              — Create cluster
//	GET    /api/clusters_mgmt/v1/clusters                              — List clusters
//	GET    /api/clusters_mgmt/v1/clusters/{id}                         — Describe cluster
//	DELETE /api/clusters_mgmt/v1/clusters/{id}                         — Delete cluster
//	GET    /api/clusters_mgmt/v1/clusters/{id}/credentials             — Admin kubeconfig
//	GET    /api/clusters_mgmt/v1/clusters/{id}/status                  — Cluster state (rosa delete)
//	GET    /api/clusters_mgmt/v1/cloud_providers/aws/regions           — AWS regions (rosa checks its region)
//
// cloudemu is unauthenticated: the token endpoint mints a token for any
// credentials so `rosa login` succeeds, and the cluster ops don't verify it.
package ocm

import (
	"context"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
	"github.com/stackshy/cloudemu/v2/server"
)

const (
	clustersPrefix = "/api/clusters_mgmt/v1/clusters"
	awsRegionsPath = "/api/clusters_mgmt/v1/cloud_providers/aws/regions"
	tokenSuffix    = "/protocol/openid-connect/token"

	// clustersMgmtRoot and accountsMgmtRoot are the whole OCM API areas the
	// handler claims, so an OCM path it does not implement (versions,
	// current_account, ...) gets an OCM error envelope instead of falling through
	// to the S3 handler's NoSuchBucket XML.
	clustersMgmtRoot = "/api/clusters_mgmt/"
	accountsMgmtRoot = "/api/accounts_mgmt/"
)

// Backend is the OCM surface the handler needs. In production it is the
// provider's *ocm.API, so every cluster call runs the interceptors.
type Backend interface {
	CreateCluster(ctx context.Context, input ocm.ClusterInput) (*ocm.Cluster, error)
	GetCluster(ctx context.Context, id string) (*ocm.Cluster, error)
	ListClusters(ctx context.Context) []ocm.Cluster
	DeleteCluster(ctx context.Context, id string) error
	Kubeconfig(ctx context.Context, id string) ([]byte, error)
	MintToken() ocm.AccessToken
}

// Handler serves the OCM REST API against a Backend.
type Handler struct {
	be Backend
}

// New returns an OCM handler backed by be.
func New(be Backend) *Handler {
	return &Handler{be: be}
}

// Matches returns true for OCM cluster-management and SSO token paths.
func (*Handler) Matches(r *http.Request) bool {
	p := r.URL.Path

	return strings.HasPrefix(p, clustersMgmtRoot) || strings.HasPrefix(p, accountsMgmtRoot) ||
		(strings.HasPrefix(p, "/auth/realms/") && strings.HasSuffix(p, tokenSuffix))
}

// Routes declares the OCM cluster and account management areas and the SSO
// token endpoint of every realm.
func (*Handler) Routes() []server.Route {
	return []server.Route{
		{Service: routeService, Match: server.Match{PathPrefix: clustersMgmtRoot}},
		{Service: routeService, Match: server.Match{PathPrefix: accountsMgmtRoot}},
		{Service: routeService, Match: server.Match{Template: "/auth/realms/{realm}" + tokenSuffix}},
	}
}

// routeService is the service name of the OCM routes.
const routeService = "ocm"

// ServeHTTP routes the request by path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path

	if strings.HasPrefix(p, "/auth/realms/") && strings.HasSuffix(p, tokenSuffix) {
		h.serveToken(w, r)

		return
	}

	if p == awsRegionsPath && r.Method == http.MethodGet {
		serveAWSRegions(w)

		return
	}

	if p != clustersPrefix && !strings.HasPrefix(p, clustersPrefix+"/") {
		writeOCMError(w, http.StatusNotFound, "OCM path not implemented: "+p)

		return
	}

	h.serveClustersPath(w, r, p)
}

// serveClustersPath routes a path under /api/clusters_mgmt/v1/clusters.
func (h *Handler) serveClustersPath(w http.ResponseWriter, r *http.Request, p string) {
	// Strip the clusters prefix; what remains selects collection / item / sub.
	rest := strings.Trim(strings.TrimPrefix(p, clustersPrefix), "/")

	if rest == "" {
		h.serveClusterCollection(w, r)

		return
	}

	parts := strings.Split(rest, "/")

	switch {
	case len(parts) == 1:
		h.serveCluster(w, r, parts[0])
	case len(parts) == 2 && parts[1] == "credentials":
		h.serveCredentials(w, r, parts[0])
	case len(parts) == 2 && parts[1] == "status" && r.Method == http.MethodGet:
		h.getClusterStatus(w, r, parts[0])
	default:
		writeOCMError(w, http.StatusNotFound, "OCM sub-resource not found: "+rest)
	}
}

func (h *Handler) serveClusterCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createCluster(w, r)
	case http.MethodGet:
		h.listClusters(w, r)
	default:
		writeOCMError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) serveCluster(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.getCluster(w, r, id)
	case http.MethodDelete:
		h.deleteCluster(w, r, id)
	default:
		writeOCMError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) serveCredentials(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeOCMError(w, http.StatusMethodNotAllowed, "method not allowed")

		return
	}

	h.getCredentials(w, r, id)
}
