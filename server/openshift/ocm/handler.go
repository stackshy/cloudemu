// Package ocm implements the Red Hat OpenShift Cluster Manager (OCM) REST API
// that the `rosa` CLI and OCM SDK drive — the /api/clusters_mgmt/v1 cluster
// surface plus the SSO token endpoint. server/openshift puts it behind gates of
// its own and mounts it on the AWS port, where rosa finds it (see Paths).
//
// Coverage:
//
//	POST   /auth/realms/{realm}/protocol/openid-connect/token          — SSO token (rosa login)
//	POST   /api/clusters_mgmt/v1/clusters                              — Create cluster
//	GET    /api/clusters_mgmt/v1/clusters                              — List clusters
//	GET    /api/clusters_mgmt/v1/clusters/{id}                         — Describe cluster
//	DELETE /api/clusters_mgmt/v1/clusters/{id}                         — Delete cluster
//	GET    /api/clusters_mgmt/v1/clusters/{id}/credentials             — Admin kubeconfig
//	POST/GET            /api/clusters_mgmt/v1/clusters/{id}/identity_providers[/{idp}]                    — Identity providers
//	DELETE              /api/clusters_mgmt/v1/clusters/{id}/identity_providers/{idp}
//	POST/GET            /api/clusters_mgmt/v1/clusters/{id}/identity_providers/{idp}/htpasswd_users[/{user}]
//	PATCH/DELETE        /api/clusters_mgmt/v1/clusters/{id}/identity_providers/{idp}/htpasswd_users/{user}
//	GET    /api/clusters_mgmt/v1/clusters/{id}/status                  — Cluster state (rosa delete)
//	GET    /api/clusters_mgmt/v1/cloud_providers/aws/regions           — AWS regions (rosa checks its region)
//
// Without --enforce-auth the token endpoint mints a token for any credentials,
// so `rosa login` succeeds, and the cluster operations take any.
package ocm

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/oauth2"
	"github.com/stackshy/cloudemu/v2/server/wire/ocmrest"
	ocmdriver "github.com/stackshy/cloudemu/v2/services/ocm/driver"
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

// Handler serves the OCM REST API against an OCM driver. In production it is the
// provider's *ocm.API, so every cluster call runs the interceptors.
type Handler struct {
	be ocmdriver.OCM
}

// New returns an OCM handler backed by be.
func New(be ocmdriver.OCM) *Handler {
	return &Handler{be: be}
}

// AuthOffline is the scheme of the token endpoint: the caller trades an offline
// token or a client secret for an access token.
const AuthOffline server.AuthScheme = "ocm-offline-token"

// tokenTemplate is the SSO token endpoint of every realm.
const tokenTemplate = "/auth/realms/{realm}" + tokenSuffix

// Paths are the paths of the OCM API, for the port the server is mounted on.
func Paths() []server.Match {
	return []server.Match{{PathPrefix: clustersMgmtRoot}, {PathPrefix: accountsMgmtRoot}, {Template: tokenTemplate}}
}

// Routes declares the OCM cluster and account management areas and the SSO
// token endpoint of every realm.
func (*Handler) Routes() []server.Route {
	return server.WithCodec(ocmrest.OCM, []server.Route{
		{Service: routeService, Match: server.Match{PathPrefix: clustersMgmtRoot}},
		{Service: routeService, Match: server.Match{PathPrefix: accountsMgmtRoot}},
		{Service: routeService, Match: server.Match{Template: tokenTemplate}, Auth: AuthOffline, Codec: oauth2.Codec{}},
	})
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
		writeCErr(w, cerrors.New(cerrors.NotFound, "OCM path not implemented: "+p))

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
	case parts[1] == identityProvidersPath:
		h.serveIdentityProviders(w, r, parts[0], parts[2:])
	case len(parts) == 2 && parts[1] == "status" && r.Method == http.MethodGet:
		h.getClusterStatus(w, r, parts[0])
	default:
		writeCErr(w, cerrors.New(cerrors.NotFound, "OCM sub-resource not found: "+rest))
	}
}

func (h *Handler) serveClusterCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createCluster(w, r)
	case http.MethodGet:
		h.listClusters(w, r)
	default:
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, ocmrest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) serveCluster(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.getCluster(w, r, id)
	case http.MethodDelete:
		h.deleteCluster(w, r, id)
	default:
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, ocmrest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) serveCredentials(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, ocmrest.ReasonMethodNotAllowed, "method not allowed"))

		return
	}

	h.getCredentials(w, r, id)
}
